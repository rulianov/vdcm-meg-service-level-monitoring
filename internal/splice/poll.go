package splice

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// Poll timing and bounds.
const (
	// PollInterval is the period of the splice_poll loop.
	PollInterval = 30 * time.Second
	// DefaultPerTick is the most DpiStatus reads of one device per tick: at most 20 per 30 s, 0.67 requests per second
	// at the very most, and none for a device without a DPI channel. The channels beyond it are read on the next tick.
	DefaultPerTick = 20
	// NotOfferedFor is how long a service whose DpiStatus was refused (403, 404, 409, 410) is left alone.
	NotOfferedFor = time.Hour
)

// PollResult is the outcome of one tick.
type PollResult struct {
	Channels   int // channels of the device with a DPI mode
	Read       int // DpiStatus reads sent
	Observed   int // reads that answered with a status
	NotOffered int // reads the device refused
	Failed     int // reads that failed for another reason (the stored state is left as it was)
	Changed    int // state changes recorded as events (and passed to OnChange)
}

// Poller reads DpiStatus of the splice channels of a device, a bounded number per tick, in turn.
type Poller struct {
	Q      Queryer
	Reader ReaderSource
	// PerTick is the most reads per tick; default DefaultPerTick.
	PerTick int
	// NotOfferedFor defaults to the constant of that name.
	NotOfferedFor time.Duration
	// OnChange, if set, is called after every state change that is written as an event (a change between known states,
	// or the first sight of a channel in insertion or alternate); the wiring can refresh a path or a finding.
	OnChange func(Change)
	Clock    clock.Clock
	Log      *slog.Logger

	mu  sync.Mutex
	dev map[string]*pollState
}

type pollState struct {
	mu     sync.Mutex // one tick of a device at a time
	cursor int
	skip   map[string]time.Time // output service entity id -> do not poll before
}

func (p *Poller) clock() clock.Clock {
	if p.Clock != nil {
		return p.Clock
	}
	return clock.Real{}
}

func (p *Poller) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

func (p *Poller) perTick() int {
	if p.PerTick > 0 {
		return p.PerTick
	}
	return DefaultPerTick
}

func (p *Poller) state(vdcmID string) *pollState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dev == nil {
		p.dev = map[string]*pollState{}
	}
	st := p.dev[vdcmID]
	if st == nil {
		st = &pollState{skip: map[string]time.Time{}}
		p.dev[vdcmID] = st
	}
	return st
}

// Tick reads the next channels of the device and records what it finds. A device that cannot be reached returns the
// error and leaves the stored state as it was; a refused or failing service never fails the tick.
func (p *Poller) Tick(ctx context.Context, vdcmID string) (PollResult, error) {
	var res PollResult
	chans, err := ListPollable(ctx, p.Q, vdcmID)
	if err != nil {
		return res, err
	}
	res.Channels = len(chans)
	if len(chans) == 0 {
		return res, nil
	}
	st := p.state(vdcmID)
	st.mu.Lock()
	defer st.mu.Unlock()
	now := p.clock().Now()

	// The channels that are not in their hour of silence, taken in turn from the cursor.
	var due []Channel
	for _, c := range chans {
		if until, ok := st.skip[c.EntityID]; ok && now.Before(until) {
			continue
		}
		delete(st.skip, c.EntityID)
		due = append(due, c)
	}
	if len(due) == 0 {
		return res, nil
	}
	// A tick takes the next PerTick channels from the cursor and does not wrap: the last tick of a round is shorter
	// rather than repeating channels already read, so a round costs one read per channel.
	total := len(due)
	start := st.cursor % total
	end := start + p.perTick()
	if end > total {
		end = total
	}
	st.cursor = end % total
	due = due[start:end]

	r, err := p.Reader(ctx, vdcmID)
	if err != nil {
		return res, err
	}
	for _, c := range due {
		res.Read++
		ds, offered, rerr := r.DpiStatus(ctx, c.NativeID)
		if rerr != nil {
			if fatal(rerr) || ctx.Err() != nil {
				return res, rerr
			}
			res.Failed++
			continue
		}
		var o Observation
		if offered {
			res.Observed++
			o = Observation{State: vdcm.NormalizeSpliceSource(ds.Source), LastError: ds.Error, NextSpliceS: ds.NextSpliceInterval, AdServers: ds.AdServers}
		} else {
			res.NotOffered++
			st.skip[c.EntityID] = now.Add(orDur(p.NotOfferedFor, NotOfferedFor))
		}
		at := p.clock().Now()
		rr, werr := Record(ctx, p.Q, c.EntityID, o, at)
		if werr != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			// A database problem is not a device problem: log it and go on.
			p.log().Warn("recording splice state", "vdcm", vdcmID, "service", c.EntityID, "error", werr.Error())
			continue
		}
		if rr.Found && rr.Event {
			res.Changed++
			if p.OnChange != nil {
				p.OnChange(Change{VDCMID: vdcmID, ServiceEntityID: c.EntityID, Name: c.Name, From: rr.Prev, To: o.State, Error: o.LastError, At: at})
			}
		}
	}
	return res, nil
}
