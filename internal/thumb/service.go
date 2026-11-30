package thumb

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/devgate"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
)

// Errors a caller maps to a status.
var (
	// ErrNoPosition: the service has no such position on its current path.
	ErrNoPosition = errors.New("no such thumbnail position on the service")
	// ErrNoCredential is what a ReaderSource returns for a vDCM without a usable read credential.
	ErrNoCredential = errors.New("thumb: no usable read credential")
)

// PathSource gives the current path of a service (path.Store).
type PathSource interface {
	Current(ctx context.Context, serviceID string) (path.Stored, error)
}

// FactsSource gives the entities and in-device edges of a service.
type FactsSource interface {
	Facts(ctx context.Context, serviceID string) (Facts, error)
}

// Reader is the read-only session with one vDCM (*vdcm.Client). It has no method that writes.
type Reader interface {
	Thumbnail(ctx context.Context, ref vdcm.ThumbnailRef) (vdcm.Image, error)
	ThumbnailSettings(ctx context.Context) (vdcm.ThumbnailSettings, error)
}

// ReaderSource opens (or reuses) the read session of a vDCM.
type ReaderSource func(ctx context.Context, vdcmID string) (Reader, error)

// SettingsSource reads the global setting "thumbnails".
type SettingsSource func(ctx context.Context) (appsettings.Thumbnails, error)

// Limits are the fixed bounds of the service; the kill switch, the refresh
// pace and the captures per device come from the global setting.
type Limits struct {
	// FetchTimeout bounds one capture including the wait for a free slot.
	FetchTimeout time.Duration
	// StaleFor is how long the last good picture is served when a capture fails.
	StaleFor time.Duration
	// ErrorTTL is how long a failed capture (or a failing device) is not retried.
	ErrorTTL time.Duration
	// MinFresh is the shortest time between two captures of the same stream, even for a forced refresh.
	MinFresh time.Duration
	// PerDeviceRate is captures per second per device.
	PerDeviceRate float64
	// GlobalConcurrency is captures at the same time over all devices.
	GlobalConcurrency int
	// CacheEntries bounds the pictures kept in memory.
	CacheEntries int
	// DeviceFactsTTL is how long a device's thumbnail switch and IP stream mode are remembered.
	DeviceFactsTTL time.Duration
	// PlanTTL is how long the positions of a service are remembered.
	PlanTTL time.Duration
	// SettingsTTL is how long the global setting is remembered.
	SettingsTTL time.Duration
}

// DefaultLimits are used for every field left zero.
func DefaultLimits() Limits {
	return Limits{
		FetchTimeout: 8 * time.Second, StaleFor: 2 * time.Minute, ErrorTTL: 10 * time.Second, MinFresh: time.Second,
		PerDeviceRate: 4, GlobalConcurrency: 64, CacheEntries: 2000,
		DeviceFactsTTL: 5 * time.Minute, PlanTTL: 15 * time.Second, SettingsTTL: 10 * time.Second,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.FetchTimeout <= 0 {
		l.FetchTimeout = d.FetchTimeout
	}
	if l.StaleFor <= 0 {
		l.StaleFor = d.StaleFor
	}
	if l.ErrorTTL <= 0 {
		l.ErrorTTL = d.ErrorTTL
	}
	if l.MinFresh <= 0 {
		l.MinFresh = d.MinFresh
	}
	if l.PerDeviceRate <= 0 {
		l.PerDeviceRate = d.PerDeviceRate
	}
	if l.GlobalConcurrency <= 0 {
		l.GlobalConcurrency = d.GlobalConcurrency
	}
	if l.CacheEntries <= 0 {
		l.CacheEntries = d.CacheEntries
	}
	if l.DeviceFactsTTL <= 0 {
		l.DeviceFactsTTL = d.DeviceFactsTTL
	}
	if l.PlanTTL <= 0 {
		l.PlanTTL = d.PlanTTL
	}
	if l.SettingsTTL <= 0 {
		l.SettingsTTL = d.SettingsTTL
	}
	return l
}

// Service lists the thumbnail positions of services and serves their pictures.
type Service struct {
	Paths    PathSource
	Facts    FactsSource
	Readers  ReaderSource
	Settings SettingsSource
	Limits   Limits
	Clock    clock.Clock
	Log      *slog.Logger

	once   sync.Once
	lim    Limits
	global chan struct{}

	mu      sync.Mutex
	gates   map[string]*devgate.Gate
	pics    map[string]*picture
	plans   map[string]planEntry
	devices map[string]deviceEntry
	cfg     cfgEntry

	capFlights, planFlights, devFlights devgate.Flights
}

type planEntry struct {
	at      time.Time
	enabled bool
	version int
	items   []planned
}

type deviceEntry struct {
	at    time.Time
	state DeviceState
}

type cfgEntry struct {
	at  time.Time
	val appsettings.Thumbnails
	ok  bool
}

func (s *Service) init() {
	s.once.Do(func() {
		s.lim = s.Limits.withDefaults()
		s.global = make(chan struct{}, s.lim.GlobalConcurrency)
		s.gates = map[string]*devgate.Gate{}
		s.pics = map[string]*picture{}
		s.plans = map[string]planEntry{}
		s.devices = map[string]deviceEntry{}
		if s.Clock == nil {
			s.Clock = clock.Real{}
		}
		if s.Log == nil {
			s.Log = slog.Default()
		}
	})
}

func (s *Service) now() time.Time { return s.Clock.Now() }

// config returns the global setting, read from the database at most every SettingsTTL. When the
// database cannot be read the last value (or the default) applies.
func (s *Service) config(ctx context.Context) appsettings.Thumbnails {
	s.init()
	s.mu.Lock()
	c := s.cfg
	s.mu.Unlock()
	if c.ok && s.now().Sub(c.at) < s.lim.SettingsTTL {
		return c.val
	}
	v := appsettings.DefaultThumbnails()
	if c.ok {
		v = c.val
	}
	if s.Settings != nil {
		if got, err := s.Settings(ctx); err == nil && got.Validate() == nil {
			v = got
		} else if err != nil {
			s.Log.Warn("thumbnails: reading the setting failed; the previous value stays", "error", err.Error())
		}
	}
	s.mu.Lock()
	s.cfg = cfgEntry{at: s.now(), val: v, ok: true}
	s.mu.Unlock()
	return v
}

// Positions lists the places on the path of the service where a picture can be taken, with the
// reason where it cannot.
func (s *Service) Positions(ctx context.Context, serviceID string) (Listing, error) {
	s.init()
	cfg := s.config(ctx)
	version, items, err := s.positions(ctx, serviceID, cfg)
	if err != nil {
		return Listing{}, err
	}
	out := Listing{ServiceID: serviceID, Enabled: cfg.Enabled, RefreshSeconds: cfg.RefreshSeconds, PathVersion: version,
		Positions: make([]Position, 0, len(items))}
	for _, p := range items {
		pos := p.Position
		if p.Supported {
			pos.Last = s.lastOutcome(key(p.VDCMID, p.ref))
		}
		out.Positions = append(out.Positions, pos)
	}
	return out, nil
}

// positions returns the planned positions of a service, remembered for PlanTTL.
func (s *Service) positions(ctx context.Context, serviceID string, cfg appsettings.Thumbnails) (int, []planned, error) {
	s.mu.Lock()
	pe, ok := s.plans[serviceID]
	s.mu.Unlock()
	if ok && pe.enabled == cfg.Enabled && s.now().Sub(pe.at) < s.lim.PlanTTL {
		return pe.version, pe.items, nil
	}
	v, err := s.planFlights.Do(ctx, serviceID, func() (any, error) {
		// Detached from the caller on purpose: see devgate.Flights.
		pctx, cancel := context.WithTimeout(context.Background(), s.lim.FetchTimeout+5*time.Second)
		defer cancel()
		return s.buildPlan(pctx, serviceID, cfg.Enabled)
	})
	if err != nil {
		return 0, nil, err
	}
	pe = v.(planEntry)
	s.mu.Lock()
	s.plans[serviceID] = pe
	s.trimPlans()
	s.mu.Unlock()
	return pe.version, pe.items, nil
}

func (s *Service) buildPlan(ctx context.Context, serviceID string, enabled bool) (planEntry, error) {
	st, err := s.Paths.Current(ctx, serviceID)
	if err != nil {
		return planEntry{}, err
	}
	facts, err := s.Facts.Facts(ctx, serviceID)
	if err != nil {
		return planEntry{}, err
	}
	devs := map[string]DeviceState{}
	if enabled { // the kill switch means no request to any device, not even for its settings
		devs = s.deviceStates(ctx, st)
	}
	return planEntry{at: s.now(), enabled: enabled, version: st.Version, items: plan(st.Graph, facts, devs, enabled)}, nil
}

// trimPlans keeps the plan memory bounded: one small entry per service looked at.
func (s *Service) trimPlans() {
	const max = 5000
	if len(s.plans) <= max {
		return
	}
	for id, p := range s.plans {
		if s.now().Sub(p.at) > s.lim.PlanTTL {
			delete(s.plans, id)
		}
	}
	for len(s.plans) > max {
		for id := range s.plans {
			delete(s.plans, id)
			break
		}
	}
}

// deviceStates collects the thumbnail facts of the devices on the path. A device the monitor
// already knows to be unreachable is not asked.
func (s *Service) deviceStates(ctx context.Context, st path.Stored) map[string]DeviceState {
	reach := map[string]bool{}
	var ids []string
	for _, stg := range st.Stages {
		for _, h := range stg.Hops {
			if _, seen := reach[h.VDCM.ID]; !seen {
				ids = append(ids, h.VDCM.ID)
			}
			reach[h.VDCM.ID] = h.VDCM.Reachable
		}
	}
	sort.Strings(ids)
	out := make(map[string]DeviceState, len(ids))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, id := range ids {
		if !reach[id] {
			mu.Lock()
			out[id] = DeviceState{Reachable: false}
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ds := s.deviceState(ctx, id)
			mu.Lock()
			out[id] = ds
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// deviceState returns the thumbnail switch and IP stream mode of a device, remembered for
// DeviceFactsTTL (ErrorTTL after a failure).
func (s *Service) deviceState(ctx context.Context, id string) DeviceState {
	s.mu.Lock()
	de, ok := s.devices[id]
	s.mu.Unlock()
	if ok {
		ttl := s.lim.DeviceFactsTTL
		if !de.state.Reachable || de.state.Reason != "" {
			ttl = s.lim.ErrorTTL
		}
		if s.now().Sub(de.at) < ttl {
			return de.state
		}
	}
	v, err := s.devFlights.Do(ctx, id, func() (any, error) {
		fctx, cancel := context.WithTimeout(context.Background(), s.lim.FetchTimeout)
		defer cancel()
		return s.readDevice(fctx, id), nil
	})
	if err != nil { // the caller left
		return DeviceState{Reachable: true}
	}
	st := v.(DeviceState)
	s.mu.Lock()
	s.devices[id] = deviceEntry{at: s.now(), state: st}
	s.mu.Unlock()
	return st
}

func (s *Service) readDevice(ctx context.Context, id string) DeviceState {
	if g := s.gate(id); g != nil {
		if code, down := g.Down(s.now()); down && code == ReasonDeviceUnreachable {
			return DeviceState{Reachable: false}
		}
	}
	rd, err := s.Readers(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNoCredential) {
			return DeviceState{Reachable: true, Reason: ReasonNoCredential}
		}
		return DeviceState{Reachable: false}
	}
	set, err := rd.ThumbnailSettings(ctx)
	if err != nil {
		code := errCode(err)
		if code == ReasonNoCredential {
			return DeviceState{Reachable: true, Reason: ReasonNoCredential}
		}
		return DeviceState{Reachable: false}
	}
	return DeviceState{Reachable: true, Settings: set}
}

func (s *Service) gate(id string) *devgate.Gate {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[id]
	if !ok {
		g = devgate.NewGate(s.lim.PerDeviceRate)
		s.gates[id] = g
	}
	return g
}

// errCode maps an adapter error to a reason code.
func errCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		return ReasonDeviceUnreachable
	case errors.Is(err, vdcm.ErrAuth), errors.Is(err, ErrNoCredential):
		return ReasonNoCredential
	case errors.Is(err, vdcm.ErrBusy):
		return ReasonBusy
	case errors.Is(err, vdcm.ErrForbidden):
		return ReasonNotPermitted
	case errors.Is(err, vdcm.ErrNotSupported):
		return ReasonNoVideo
	}
	return ReasonFetchFailed
}

// InvalidateDevice forgets what is remembered about one device: its thumbnail
// switch and IP stream mode (DeviceFactsTTL), every service's planned positions
// (they embed those facts) and the failed captures of its streams. It is called
// after the monitor switched the thumbnail service of the device on, so that the
// next listing asks the device again instead of showing
// device_thumbnails_disabled for up to five minutes. Pictures that were captured
// are kept.
func (s *Service) InvalidateDevice(vdcmID string) {
	s.init()
	prefix := vdcmID + "|"
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, vdcmID)
	for id := range s.plans {
		delete(s.plans, id)
	}
	for k, p := range s.pics {
		if strings.HasPrefix(k, prefix) && p.data == nil {
			delete(s.pics, k)
		}
	}
	if g, ok := s.gates[vdcmID]; ok {
		g.ClearDown()
	}
}
