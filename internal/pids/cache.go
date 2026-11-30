package pids

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/devgate"
)

// busyTTL is how long a "busy" failure is remembered and the device left alone after it answered busy.
const busyTTL = 2 * time.Second

// item is the memory kept for one answer of one entity: the last good value and the last failure.
type item[T any] struct {
	val T
	has bool
	at  time.Time // when the value was read

	errCode string
	errAt   time.Time
}

// cache holds the answers of one kind (structure or bit rates), keyed by device, entity and kind, so every viewer
// of the same entity shares one.
type cache[T any] struct {
	mu      sync.Mutex
	m       map[string]*item[T]
	flights devgate.Flights
}

func (c *cache[T]) snapshot(k string) (item[T], bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.m[k]
	if p == nil {
		return item[T]{}, false
	}
	return *p, true
}

func (c *cache[T]) record(k string, v T, ok bool, code string, now time.Time, max int, staleFor time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*item[T]{}
	}
	p := c.m[k]
	if p == nil {
		p = &item[T]{}
		c.m[k] = p
	}
	if ok {
		*p = item[T]{val: v, has: true, at: now}
	} else {
		p.errCode, p.errAt = code, now
	}
	c.trim(max, now, staleFor)
}

// trim keeps the memory bounded: answers nobody needs any more go first, then the oldest.
func (c *cache[T]) trim(max int, now time.Time, staleFor time.Duration) {
	if len(c.m) <= max {
		return
	}
	for k, p := range c.m {
		if now.Sub(newest(p)) > staleFor {
			delete(c.m, k)
		}
	}
	for len(c.m) > max {
		var oldestK string
		var oldest time.Time
		for k, p := range c.m {
			if t := newest(p); oldestK == "" || t.Before(oldest) {
				oldestK, oldest = k, t
			}
		}
		delete(c.m, oldestK)
	}
}

func newest[T any](p *item[T]) time.Time {
	if p.errAt.After(p.at) {
		return p.errAt
	}
	return p.at
}

func (c *cache[T]) dropPrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		if strings.HasPrefix(k, prefix) {
			delete(c.m, k)
		}
	}
}

// answer is a value read from a device, as served.
type answer[T any] struct {
	val    T
	at     time.Time
	cached bool
	stale  bool
}

type outcome[T any] struct {
	val  T
	at   time.Time
	code string
}

// readThrough serves one answer of an entity from the cache or from the device.
//
// A held answer younger than ttl is served; fresh asks for a new read anyway, bounded by MinFresh. A read that
// failed a moment ago is not repeated for every viewer. A viewer who arrives while a read is under way waits for it;
// one who arrives just after it ended finds its result held, not a second read. When the read fails the last good
// answer is served, marked stale, for up to StaleFor; otherwise the failure is an *Error with its reason code.
func readThrough[T any](ctx context.Context, s *Service, c *cache[T], kind string, ent Entity, ttl time.Duration, fresh bool,
	call func(context.Context, Reader, vdcm.PIDRef) (T, error)) (answer[T], error) {
	k := ent.VDCMID + "|" + kind + "|" + ent.Kind + "|" + ent.NativeID
	now := s.now()
	snap, _ := c.snapshot(k)
	age := now.Sub(snap.at)
	if snap.has && age < ttl && (!fresh || age < s.lim.MinFresh) {
		return answer[T]{val: snap.val, at: snap.at, cached: true}, nil
	}
	errTTL := s.lim.ErrorTTL
	if snap.errCode == ReasonBusy {
		errTTL = busyTTL // Retry-After says 2 s: the next try must not be answered from a 10 s memory
	}
	if snap.errCode != "" && now.Sub(snap.errAt) < errTTL && snap.errAt.After(snap.at) {
		return failed(s, snap, snap.errCode, now)
	}
	reuse := ttl
	if fresh {
		reuse = s.lim.MinFresh
	}
	v, err := c.flights.Do(ctx, k, func() (any, error) {
		return fetchOnce(s, c, k, ent, reuse, call), nil
	})
	if err != nil { // this viewer left; the read goes on for the others
		return answer[T]{}, err
	}
	res := v.(outcome[T])
	if res.code == "" {
		return answer[T]{val: res.val, at: res.at, cached: res.at.Before(now)}, nil
	}
	cur, _ := c.snapshot(k)
	return failed(s, cur, res.code, s.now())
}

// failed answers with the last good value, marked stale, or with the reason.
func failed[T any](s *Service, p item[T], code string, now time.Time) (answer[T], error) {
	if p.has && now.Sub(p.at) < s.lim.StaleFor {
		return answer[T]{val: p.val, at: p.at, stale: true}, nil
	}
	return answer[T]{}, &Error{Code: code}
}

// fetchOnce asks the device and records the outcome. It runs once per entity at a time (the flights) and never
// longer than FetchTimeout.
func fetchOnce[T any](s *Service, c *cache[T], k string, ent Entity, reuse time.Duration,
	call func(context.Context, Reader, vdcm.PIDRef) (T, error)) outcome[T] {
	if p, ok := c.snapshot(k); ok && p.has && s.now().Sub(p.at) < reuse {
		return outcome[T]{val: p.val, at: p.at}
	}
	rec := func(code string) outcome[T] {
		c.record(k, *new(T), false, code, s.now(), s.lim.CacheEntries, s.lim.StaleFor)
		return outcome[T]{code: code}
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.lim.FetchTimeout)
	defer cancel()
	g := s.gate(ent.VDCMID)
	if code, down := g.Down(s.now()); down {
		return rec(code)
	}
	rd, err := s.Readers(ctx, ent.VDCMID)
	if err != nil {
		if errors.Is(err, ErrNoCredential) {
			return rec(ReasonNoCredential)
		}
		return rec(ReasonDeviceUnreachable)
	}
	if err := g.Acquire(ctx, s.lim.PerDeviceConcurrency); err != nil {
		// Waiting for a free slot ran out of time: the device is saturated, not slow.
		return rec(ReasonBusy)
	}
	defer g.Release()

	val, err := call(ctx, rd, vdcm.PIDRef{Kind: vdcm.Kind(ent.Kind), NativeID: ent.NativeID})
	if err != nil {
		code := errCode(err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = ReasonTimeout // the adapter reports a cut-off connection as unreachable
		}
		switch code {
		case ReasonDeviceUnreachable, ReasonTimeout:
			g.MarkDown(code, s.now().Add(s.lim.ErrorTTL))
		case ReasonBusy:
			g.MarkDown(code, s.now().Add(busyTTL))
		}
		var se *vdcm.StatusError
		if errors.As(err, &se) {
			s.Log.Debug("pids: the device refused a read", "vdcm", ent.VDCMID, "kind", ent.Kind, "status", se.Status, "code", code)
		} else {
			s.Log.Debug("pids: a read failed", "vdcm", ent.VDCMID, "kind", ent.Kind, "code", code, "error", err.Error())
		}
		return rec(code)
	}
	g.ClearDown()
	now := s.now()
	c.record(k, val, true, "", now, s.lim.CacheEntries, s.lim.StaleFor)
	return outcome[T]{val: val, at: now}
}

// errCode maps an adapter error to a reason code (docs/DESIGN_PID_LIST.md section 4.4).
func errCode(err error) string {
	var se *vdcm.StatusError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	case errors.As(err, &se) && se.Status == http.StatusConflict:
		return ReasonConflict
	case errors.Is(err, vdcm.ErrNotSupported):
		return ReasonNotSupported
	case errors.Is(err, vdcm.ErrForbidden), errors.Is(err, vdcm.ErrAuth):
		return ReasonNotPermitted
	case errors.Is(err, vdcm.ErrBusy):
		return ReasonBusy
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		return ReasonDeviceUnreachable
	case errors.Is(err, vdcm.ErrDecode):
		return ReasonBadAnswer
	}
	return ReasonFetchFailed
}
