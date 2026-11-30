package pids

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/devgate"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/platform/clock"
)

// Entity is what the monitor knows of the input or output a PID list is asked for.
type Entity struct {
	ID       string
	VDCMID   string
	VDCMName string
	Kind     string
	// NativeID is the device resource id (the id in the device's path).
	NativeID string
	Label    string
	Protocol string
	// Endpoint is the real network endpoint of an SRT, RIST or Zixi input or output; nil for the rest.
	Endpoint *netendpoint.Endpoint
	// ONID and TSID are the entity's ON ID and TS ID when the inventory has them.
	ONID, TSID *int
	// DeviceEnabled and RESTState are the registry's view of the vDCM: a disabled device, or one whose REST API is
	// known to be down, is not asked.
	DeviceEnabled bool
	RESTState     string
}

// Child is a service entity contained in a TS entity, with the SID it carries.
type Child struct {
	EntityID string
	NativeID string
	SID      *int
}

// Related is what ties the programmes of a TS to the monitor's own entities and services.
type Related struct {
	// Children are the input services of a source or the output services of an output TS.
	Children []Child
	// Members are the entity ids of the monitor service the window was opened from (nil when none was named).
	Members map[string]bool
}

// EntitySource gives the entities (PGEntities).
type EntitySource interface {
	// Entity returns ErrNoEntity when there is no such entity.
	Entity(ctx context.Context, id string) (Entity, error)
	// Related returns the contained services of a TS entity and, when serviceID is not empty, the member entities
	// of that service.
	Related(ctx context.Context, entityID, serviceID string) (Related, error)
}

// AlarmSource gives the open alarms bound to an entity, to the services it contains and to the TS it belongs to
// (PGAlarms). It is a database read.
type AlarmSource interface {
	OpenAlarms(ctx context.Context, entityID string) ([]Alarm, error)
}

// Reader is the read-only session with one vDCM (*vdcm.Client). It has no method that writes: the adapter has none
// for the PUT of a PID list or the bit rate reset.
type Reader interface {
	PIDs(ctx context.Context, ref vdcm.PIDRef) (vdcm.PIDStructure, error)
	PIDBitrates(ctx context.Context, ref vdcm.PIDRef) (vdcm.PIDBitrates, error)
}

// ReaderSource opens (or reuses) the read session of a vDCM. It returns ErrNoCredential for a vDCM without a usable
// read credential.
type ReaderSource func(ctx context.Context, vdcmID string) (Reader, error)

// SettingsSource reads the global setting "pids".
type SettingsSource func(ctx context.Context) (appsettings.Pids, error)

// Limits are the fixed bounds of the service.
type Limits struct {
	// FetchTimeout bounds one device read including the wait for a free slot.
	FetchTimeout time.Duration
	// StructureTTL is how long a read PID structure is served to every viewer before the device is asked again.
	StructureTTL time.Duration
	// BitrateTTL is the same for the per-PID bit rates.
	BitrateTTL time.Duration
	// StaleFor is how long the last good answer is served when a read fails.
	StaleFor time.Duration
	// ErrorTTL is how long a failed read (or a failing device) is not retried.
	ErrorTTL time.Duration
	// MinFresh is the shortest time between two reads of the same entity, even for a forced refresh.
	MinFresh time.Duration
	// PerDeviceRate is device reads per second per device; PerDeviceConcurrency is reads at the same time.
	PerDeviceRate        float64
	PerDeviceConcurrency int
	// CacheEntries bounds the answers kept in memory (per kind of answer).
	CacheEntries int
	// SettingsTTL is how long the global setting is remembered.
	SettingsTTL time.Duration
}

// DefaultLimits are used for every field left zero.
func DefaultLimits() Limits {
	return Limits{
		FetchTimeout: 8 * time.Second, StructureTTL: 30 * time.Second, BitrateTTL: 5 * time.Second, StaleFor: 2 * time.Minute,
		ErrorTTL: 10 * time.Second, MinFresh: time.Second, PerDeviceRate: 4, PerDeviceConcurrency: 2, CacheEntries: 2000,
		SettingsTTL: 10 * time.Second,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.FetchTimeout <= 0 {
		l.FetchTimeout = d.FetchTimeout
	}
	if l.StructureTTL <= 0 {
		l.StructureTTL = d.StructureTTL
	}
	if l.BitrateTTL <= 0 {
		l.BitrateTTL = d.BitrateTTL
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
	if l.PerDeviceConcurrency <= 0 {
		l.PerDeviceConcurrency = d.PerDeviceConcurrency
	}
	if l.CacheEntries <= 0 {
		l.CacheEntries = d.CacheEntries
	}
	if l.SettingsTTL <= 0 {
		l.SettingsTTL = d.SettingsTTL
	}
	return l
}

// Service reads the PID list and the PID bit rates of entities on demand.
type Service struct {
	Entities EntitySource
	Alarms   AlarmSource
	Readers  ReaderSource
	Settings SettingsSource
	Limits   Limits
	Clock    clock.Clock
	Log      *slog.Logger

	once sync.Once
	lim  Limits

	mu    sync.Mutex
	gates map[string]*devgate.Gate
	cfg   cfgEntry

	structs cache[vdcm.PIDStructure]
	rates   cache[vdcm.PIDBitrates]
}

type cfgEntry struct {
	at  time.Time
	val appsettings.Pids
	ok  bool
}

func (s *Service) init() {
	s.once.Do(func() {
		s.lim = s.Limits.withDefaults()
		s.gates = map[string]*devgate.Gate{}
		if s.Clock == nil {
			s.Clock = clock.Real{}
		}
		if s.Log == nil {
			s.Log = slog.Default()
		}
	})
}

func (s *Service) now() time.Time { return s.Clock.Now() }

// config returns the global setting, read from the database at most every SettingsTTL. When the database cannot be
// read the last value (or the default, on) applies.
func (s *Service) config(ctx context.Context) appsettings.Pids {
	s.init()
	s.mu.Lock()
	c := s.cfg
	s.mu.Unlock()
	if c.ok && s.now().Sub(c.at) < s.lim.SettingsTTL {
		return c.val
	}
	v := appsettings.DefaultPids()
	if c.ok {
		v = c.val
	}
	if s.Settings != nil {
		if got, err := s.Settings(ctx); err == nil {
			v = got
		} else {
			s.Log.Warn("pids: reading the setting failed; the previous value stays", "error", err.Error())
		}
	}
	s.mu.Lock()
	s.cfg = cfgEntry{at: s.now(), val: v, ok: true}
	s.mu.Unlock()
	return v
}

// Enabled reports the kill switch.
func (s *Service) Enabled(ctx context.Context) bool { return s.config(ctx).Enabled }

func (s *Service) gate(vdcmID string) *devgate.Gate {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[vdcmID]
	if !ok {
		g = devgate.NewGate(s.lim.PerDeviceRate)
		s.gates[vdcmID] = g
	}
	return g
}

// resolve finds the entity and checks that a PID list can be asked for it, without any device call.
func (s *Service) resolve(ctx context.Context, entityID string) (Entity, error) {
	s.init()
	if !s.config(ctx).Enabled {
		return Entity{}, &Error{Code: ReasonDisabled}
	}
	ent, err := s.Entities.Entity(ctx, entityID)
	if errors.Is(err, ErrNoEntity) {
		return Entity{}, &Error{Code: ReasonNoEntity}
	}
	if err != nil {
		return Entity{}, err
	}
	if !vdcm.HasPIDList(vdcm.Kind(ent.Kind)) || strings.TrimSpace(ent.NativeID) == "" {
		return Entity{}, &Error{Code: ReasonNotSupported, Detail: "no PID list for kind " + ent.Kind}
	}
	if !ent.DeviceEnabled || ent.RESTState == "down" {
		return Entity{}, &Error{Code: ReasonDeviceUnreachable, Detail: "the device is disabled or its REST API is down"}
	}
	return ent, nil
}

func sideOf(kind string) string {
	if kind == string(vdcm.KindOutputTS) || kind == string(vdcm.KindOutputService) {
		return SideOutput
	}
	return SideInput
}

// Structure returns the PID structure of an entity: the device is read when no answer younger than StructureTTL is
// held. fresh asks for a new read even though the held one is still valid; it is bounded by MinFresh, by the
// coalescing and by the limits of the device. serviceID, when not empty, is the monitor service the window was opened
// from: its programme gets ofThisService.
//
// Errors are *Error (a reason code) or the error of the entity source.
func (s *Service) Structure(ctx context.Context, entityID, serviceID string, fresh bool) (Structure, error) {
	ent, err := s.resolve(ctx, entityID)
	if err != nil {
		return Structure{}, err
	}
	got, err := readThrough(ctx, s, &s.structs, "pids", ent, s.lim.StructureTTL, fresh,
		func(ctx context.Context, rd Reader, ref vdcm.PIDRef) (vdcm.PIDStructure, error) {
			return rd.PIDs(ctx, ref)
		})
	if err != nil {
		return Structure{}, err
	}
	programs, unref, emm, custom := buildPrograms(got.val)
	out := Structure{
		EntityID: ent.ID, Kind: ent.Kind, Side: sideOf(ent.Kind), Label: ent.Label, Protocol: ent.Protocol, Endpoint: ent.Endpoint,
		VDCMID: ent.VDCMID, VDCMName: ent.VDCMName, ReadAt: got.at, Cached: got.cached, Stale: got.stale,
		Programs: programs, Unreferenced: unref, EMM: emm, Custom: custom, Alarms: []Alarm{}, Warnings: []string{},
	}
	if ent.ONID != nil || ent.TSID != nil {
		out.TS = &TSInfo{ONID: ent.ONID, TSID: ent.TSID}
	}
	if got.val.Dropped > 0 {
		out.Warnings = append(out.Warnings, WarnIgnoredEntries)
	}
	s.linkServices(ctx, ent, serviceID, &out)
	s.joinAlarms(ctx, ent, &out)
	return out, nil
}

// linkServices ties each programme to the monitor's service entity and marks the one of the service the window was
// opened from. A failure only leaves the links out.
func (s *Service) linkServices(ctx context.Context, ent Entity, serviceID string, out *Structure) {
	switch vdcm.Kind(ent.Kind) {
	case vdcm.KindInputService, vdcm.KindOutputService:
		for i := range out.Programs {
			out.Programs[i].ServiceEntityID, out.Programs[i].OfThisService = ent.ID, true
		}
		return
	}
	rel, err := s.Entities.Related(ctx, ent.ID, serviceID)
	if err != nil {
		s.Log.Warn("pids: reading the services of an entity failed", "entity", ent.ID, "error", err.Error())
		out.Warnings = append(out.Warnings, "services_unavailable")
		return
	}
	for i := range out.Programs {
		p := &out.Programs[i]
		for _, c := range rel.Children {
			byUUID := p.serviceUUID != "" && strings.EqualFold(p.serviceUUID, c.NativeID)
			bySID := p.serviceUUID == "" && c.SID != nil && p.SID != nil && *c.SID == *p.SID
			if byUUID || bySID {
				p.ServiceEntityID = c.EntityID
				p.OfThisService = rel.Members[c.EntityID]
				break
			}
		}
	}
}

// joinAlarms adds the open alarms of the entity and marks the PIDs they name. No device call.
func (s *Service) joinAlarms(ctx context.Context, ent Entity, out *Structure) {
	if s.Alarms == nil {
		return
	}
	alarms, err := s.Alarms.OpenAlarms(ctx, ent.ID)
	if err != nil {
		s.Log.Warn("pids: reading the open alarms failed", "entity", ent.ID, "error", err.Error())
		out.Warnings = append(out.Warnings, "alarms_unavailable")
		return
	}
	for i := range alarms {
		if alarms[i].PIDs == nil {
			alarms[i].PIDs = []string{}
		}
	}
	out.Alarms = orEmpty(alarms)
	markAlarms(alarmPIDs(alarms), out.Programs, out.Unreferenced, out.EMM, out.Custom)
}

// Bitrates returns the per-PID bit rates of an entity: the device is read when no answer younger than BitrateTTL
// is held. fresh is bounded like Structure's.
func (s *Service) Bitrates(ctx context.Context, entityID string, fresh bool) (Bitrates, error) {
	ent, err := s.resolve(ctx, entityID)
	if err != nil {
		return Bitrates{}, err
	}
	got, err := readThrough(ctx, s, &s.rates, "rates", ent, s.lim.BitrateTTL, fresh,
		func(ctx context.Context, rd Reader, ref vdcm.PIDRef) (vdcm.PIDBitrates, error) {
			v, err := rd.PIDBitrates(ctx, ref)
			if err == nil && len(v.PIDs) == 0 {
				// Key names only, never a value: enough to see what the device answered with.
				s.Log.Debug("pids: the device sent no per-PID bit rates", "vdcm", ent.VDCMID, "kind", ent.Kind,
					"keys", strings.Join(v.Keys, ","), "dropped", v.Dropped)
			}
			return v, err
		})
	if err != nil {
		return Bitrates{}, err
	}
	out := Bitrates{
		EntityID: ent.ID, Kind: ent.Kind, VDCMID: ent.VDCMID, VDCMName: ent.VDCMName, ObservedAt: got.at, Cached: got.cached, Stale: got.stale,
		Unit: UnitMbit, Since: SinceReset, PIDs: make([]PIDRate, 0, len(got.val.PIDs)), Warnings: []string{},
		Total: ratesPtr(got.val.Total), Payload: ratesPtr(got.val.Payload), Stuffing: ratesPtr(got.val.Stuffing),
	}
	for _, p := range got.val.PIDs {
		out.PIDs = append(out.PIDs, PIDRate{PID: p.PID, Name: p.Name, ESType: p.ESType, Rates: rates(p.PIDRates)})
	}
	if got.val.Dropped > 0 {
		out.Warnings = append(out.Warnings, WarnIgnoredEntries)
	}
	if len(out.PIDs) == 0 {
		// The device answered, but with no per-PID rows: the totals (when there are any) are all there is.
		out.Warnings = append(out.Warnings, WarnNoPIDRates)
	}
	return out, nil
}

// InvalidateDevice forgets what is held about one device (a device edit or removal).
func (s *Service) InvalidateDevice(vdcmID string) {
	s.init()
	prefix := vdcmID + "|"
	s.structs.dropPrefix(prefix)
	s.rates.dropPrefix(prefix)
	s.mu.Lock()
	if g, ok := s.gates[vdcmID]; ok {
		g.ClearDown()
	}
	s.mu.Unlock()
}
