package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

// Processing status polling (docs/TASKS.md M3-07). The status of each
// processing service and packager is one request, and a vDCM can carry
// hundreds, so the poller visits a few per tick in turn: the cost is
// PerTick requests per ProcessingTick however many services there are, and
// every service is visited again after ceil(n / PerTick) ticks.
const (
	ProcessingTick = 10 * time.Second
	// DefaultPerTick makes 0.5 requests per second for the status, on top of
	// the 0.4 per second the other loops cost (docs/ARCHITECTURE.md §10.1).
	DefaultPerTick = 5
	// processingFresh is how long a status is shown without being renewed
	// (a service that was removed drops out of the list by itself).
	processingFresh = 15 * time.Minute
	listTTL         = time.Minute
)

// StatusGetter is the part of the adapter client the poller uses.
type StatusGetter interface {
	GetJSON(ctx context.Context, path string, v any) error
}

// ProcEntity is a processing service or packager as discovery stored it.
type ProcEntity struct {
	ID       string // entity id
	NativeID string // the device's own id
	Kind     string // processing_service or packager
	Family   string // abr, abr_encode, linear_transcode, linear_encode, decode; empty for a packager
	Name     string
}

// EntityLister returns the processing services and packagers of a vDCM.
type EntityLister func(ctx context.Context, vdcmID string) ([]ProcEntity, error)

// statusPath is the Status resource of a processing family. The lab devices
// use these generations; a device that answers differently (404, 403 for a
// guest account on the decode services) is reported per service, not guessed.
func statusPath(e ProcEntity) (path, family string, ok bool) {
	base := ""
	if e.Kind == "packager" {
		base, family = "/api/v2/Packagers/", "packager"
	} else {
		family = e.Family
		switch e.Family {
		case "abr":
			base = "/api/v3/ABRServices/"
		case "abr_encode":
			base = "/api/v3/ABREncodeServices/"
		case "linear_transcode":
			base = "/api/v2/LinearTranscodeServices/"
		case "linear_encode":
			base = "/api/v2/LinearEncodeServices/"
		case "decode":
			base = "/api/v2/DecodeServices/"
		default:
			return "", family, false
		}
	}
	return base + url.PathEscape(e.NativeID) + "/Status?openAlarms=FromLevel", family, true
}

// statusDTO reads both shapes of a Status answer: a processing service has an
// object under "processing", a packager a string and a list of formats.
type statusDTO struct {
	Processing json.RawMessage `json:"processing"`
	Formats    []struct {
		Type    string `json:"type"`
		Publish string `json:"publish"`
	} `json:"formats"`
}

type processingFlags struct {
	InputPresent     *bool `json:"inputPresent"`
	ProcessingActive *bool `json:"processingActive"`
	ServiceLoss      *bool `json:"serviceLoss"`
	ServiceInBackup  *bool `json:"serviceInBackup"`
	ServiceInAlarm   *bool `json:"serviceInAlarm"`
}

func parseStatus(e ProcEntity, family string, d statusDTO, at time.Time) ProcessingStatus {
	s := ProcessingStatus{EntityID: e.ID, Name: e.Name, Kind: e.Kind, Family: family, At: at}
	var f processingFlags
	if len(d.Processing) > 0 && d.Processing[0] == '{' && json.Unmarshal(d.Processing, &f) == nil {
		s.InputPresent, s.ProcessingActive, s.ServiceLoss = f.InputPresent, f.ProcessingActive, f.ServiceLoss
		s.InBackup, s.InAlarm = f.ServiceInBackup, f.ServiceInAlarm
	}
	for _, fm := range d.Formats {
		s.Publish = append(s.Publish, FormatPublish{Format: fm.Type, Publish: fm.Publish})
	}
	return s
}

// ProcessingPoller polls the status of processing services and packagers.
type ProcessingPoller struct {
	List     EntityLister
	Recorder *Recorder
	// PerTick is the number of services visited per tick; default DefaultPerTick.
	PerTick int
	Clock   clock.Clock

	mu     sync.Mutex
	states map[string]*pollState
}

type pollState struct {
	mu       sync.Mutex
	entities []ProcEntity
	listedAt time.Time
	next     int
	cache    map[string]ProcessingStatus // by entity id
}

func (p *ProcessingPoller) clock() clock.Clock {
	if p.Clock != nil {
		return p.Clock
	}
	return clock.Real{}
}

func (p *ProcessingPoller) perTick() int {
	if p.PerTick > 0 {
		return p.PerTick
	}
	return DefaultPerTick
}

func (p *ProcessingPoller) state(id string) *pollState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.states == nil {
		p.states = map[string]*pollState{}
	}
	st := p.states[id]
	if st == nil {
		st = &pollState{cache: map[string]ProcessingStatus{}}
		p.states[id] = st
	}
	return st
}

// Loop returns the collector loop of one vDCM. It has no interface class: a
// guest account that is refused here must not change the REST reachability.
func (p *ProcessingPoller) Loop(id string, source GetterSource) collector.Loop {
	return collector.Loop{
		Name: "health_processing", Interval: ProcessingTick, Timeout: 30 * time.Second,
		Run: func(ctx context.Context) error { return p.Tick(ctx, id, source) },
	}
}

// GetterSource returns the status getter of a registered vDCM.
type GetterSource func(ctx context.Context, vdcmID string) (StatusGetter, error)

// Tick visits the next PerTick services of a vDCM and publishes the full list.
func (p *ProcessingPoller) Tick(ctx context.Context, id string, source GetterSource) error {
	st := p.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	now := p.clock().Now()

	if st.entities == nil || now.Sub(st.listedAt) > listTTL {
		es, err := p.List(ctx, id)
		if err != nil {
			return err
		}
		st.entities, st.listedAt = es, now
	}
	if len(st.entities) == 0 {
		if len(st.cache) > 0 {
			st.cache = map[string]ProcessingStatus{}
			p.Recorder.SetProcessing(ctx, id, nil, now)
		}
		return nil
	}
	g, err := source(ctx, id)
	if err != nil {
		return err
	}

	n := p.perTick()
	if n > len(st.entities) {
		n = len(st.entities)
	}
	for i := 0; i < n; i++ {
		e := st.entities[st.next%len(st.entities)]
		st.next = (st.next + 1) % len(st.entities)
		path, family, ok := statusPath(e)
		if !ok {
			st.cache[e.ID] = ProcessingStatus{EntityID: e.ID, Name: e.Name, Kind: e.Kind, Family: family, At: now,
				Error: "no status resource is known for this kind of service"}
			continue
		}
		var d statusDTO
		if err := g.GetJSON(ctx, path, &d); err != nil {
			if fatal(err) || ctx.Err() != nil {
				return err
			}
			st.cache[e.ID] = ProcessingStatus{EntityID: e.ID, Name: e.Name, Kind: e.Kind, Family: family, At: now, Error: readError(err)}
			continue
		}
		st.cache[e.ID] = parseStatus(e, family, d, now)
	}

	known := map[string]bool{}
	for _, e := range st.entities {
		known[e.ID] = true
	}
	items := make([]ProcessingStatus, 0, len(st.cache))
	for key, s := range st.cache {
		if !known[key] || now.Sub(s.At) > processingFresh {
			delete(st.cache, key)
			continue
		}
		items = append(items, s)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].EntityID < items[j].EntityID
	})
	p.Recorder.SetProcessing(ctx, id, items, now)
	return nil
}

// readError says in a few words why a status could not be read.
func readError(err error) string {
	switch {
	case errors.Is(err, vdcm.ErrForbidden):
		return "the account may not read this status (403)"
	case errors.Is(err, vdcm.ErrNotSupported):
		return "this device has no such status resource (404)"
	case errors.Is(err, vdcm.ErrDecode):
		return "the answer was not understood"
	}
	return err.Error()
}
