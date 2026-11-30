package hostid

import (
	"context"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// Resolver keeps the resolution table: the DNS answers of the names the platform is interested in. It is asynchronous:
// Observe never waits for a lookup, Table never waits either, and the lookups run on a bounded pool with a timeout of their own.
// What it keeps is chosen so that the engine that reads the table cannot flap:
//
//   - a positive answer lives for TTL; a name that did not resolve is asked again after NegativeTTL, which doubles with every
//     further failure up to MaxNegativeTTL;
//   - when a lookup fails, the last good answer stays usable (state "stale") for StaleFor, so a DNS outage never splits what it joined;
//   - an answer that differs from the one in force replaces it only when a second lookup, made soon after, gives the same set
//     (anti-flap), so one odd answer of a load-balanced name changes nothing;
//   - answers are sorted and de-duplicated, so the same set is the same table.
type Resolver struct {
	// Lookup resolves one name (default: the system resolver, which honours /etc/hosts of the container).
	Lookup func(ctx context.Context, host string) ([]string, error)
	Clock  clock.Clock
	// TTL (10 min, at least 30 s), NegativeTTL (1 min), MaxNegativeTTL (10 min), StaleFor (6 h), Timeout (2 s per lookup),
	// Workers (4), MaxNames (4096), Recheck (how soon a differing answer is looked up again, 15 s).
	TTL, NegativeTTL, MaxNegativeTTL, StaleFor, Timeout, Recheck time.Duration
	Workers, MaxNames                                            int
	// Chunk is how many names one round of lookups takes before the answers are applied and OnChange is told (default 64), so that the first
	// answers of a large table are visible after one chunk and not after all of it.
	Chunk int
	// OnChange is called (never under a lock) when the usable addresses of some name changed: an answer that appeared, moved or went away. A
	// lookup that fails and succeeds again (ok, stale, ok) changes none.
	OnChange func()

	mu      sync.Mutex
	entries map[string]*entry
	wake    chan struct{}
}

type entry struct {
	addrs     []string // the answer in force (good), sorted
	state     string
	good      bool      // addrs hold a real answer
	goodAt    time.Time // when addrs was last confirmed
	next      time.Time // when to look up again
	fails     int
	cand      []string   // a differing answer waiting for a second sighting
	differing int        // consecutive lookups that gave an answer other than addrs
	recent    [][]string // the last answers that differed from addrs
	rotating  bool       // the name's answers keep changing (a round-robin set): addrs is the union of what was seen
	seen      time.Time
	inflight  bool
	everAsked bool
}

func (r *Resolver) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return time.Now()
}

func dur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (r *Resolver) ttl() time.Duration {
	t := dur(r.TTL, 10*time.Minute)
	if t < 30*time.Second {
		t = 30 * time.Second
	}
	return t
}

func (r *Resolver) init() {
	if r.entries == nil {
		r.entries = map[string]*entry{}
		r.wake = make(chan struct{}, 1)
	}
}

// Observe says which names the platform wants answers for now. It returns at once. Names that are IP literals or not hosts are ignored;
// names not observed for a day are forgotten; more than MaxNames names are not taken.
func (r *Resolver) Observe(names []string) {
	now := r.now()
	r.mu.Lock()
	r.init()
	max := r.MaxNames
	if max <= 0 {
		max = 4096
	}
	added := false
	for _, n := range names {
		h, ok := Canon(n)
		if !ok || h.IsIP() || h.Local() {
			continue
		}
		e := r.entries[h.Text]
		if e == nil {
			if len(r.entries) >= max {
				continue
			}
			e = &entry{state: StatePending}
			r.entries[h.Text] = e
			added = true
		}
		e.seen = now
	}
	for n, e := range r.entries {
		if now.Sub(e.seen) > 24*time.Hour {
			delete(r.entries, n)
		}
	}
	r.mu.Unlock()
	if added {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

// Table returns the table as it is now: every observed name with its state. It never blocks on a lookup.
func (r *Resolver) Table() map[string]Resolution {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]Resolution, len(r.entries))
	now := r.now()
	for n, e := range r.entries {
		out[n] = r.view(e, now)
	}
	return out
}

func (r *Resolver) view(e *entry, now time.Time) Resolution {
	switch {
	case e.good && e.state == StateOK:
		return Resolution{Addrs: append([]string(nil), e.addrs...), State: StateOK}
	case e.good && e.state == StateStale && now.Sub(e.goodAt) <= dur(r.StaleFor, 6*time.Hour):
		return Resolution{Addrs: append([]string(nil), e.addrs...), State: StateStale}
	case e.state == StatePending:
		return Resolution{State: StatePending}
	}
	return Resolution{State: StateNegative}
}

// due lists the names whose answer is expired, sorted, and marks them in flight.
func (r *Resolver) due(now time.Time) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for n, e := range r.entries {
		if !e.inflight && !now.Before(e.next) {
			e.inflight = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Step looks up every name that is due, on at most Workers goroutines, and returns when they are done. The run loop calls it; a
// test calls it with a fake lookup and a fake clock. It reports whether the visible table changed.
func (r *Resolver) Step(ctx context.Context) bool {
	r.mu.Lock()
	r.init()
	r.mu.Unlock()
	names := r.due(r.now())
	if len(names) == 0 {
		return false
	}
	lookup := r.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	workers := r.Workers
	if workers <= 0 {
		workers = 4
	}
	chunk := r.Chunk
	if chunk <= 0 {
		chunk = 64
	}
	changedAny := false
	for len(names) > 0 {
		n := min(chunk, len(names))
		if r.stepChunk(ctx, names[:n], lookup, workers) {
			changedAny = true
			if r.OnChange != nil {
				r.OnChange()
			}
		}
		names = names[n:]
	}
	return changedAny
}

// stepChunk looks up the names on at most workers goroutines and applies the answers; it reports whether the usable addresses of some
// name changed.
func (r *Resolver) stepChunk(ctx context.Context, names []string, lookup func(context.Context, string) ([]string, error), workers int) bool {
	type result struct {
		name  string
		addrs []string
		err   error
	}
	in := make(chan string)
	out := make(chan result, len(names))
	var wg sync.WaitGroup
	for i := 0; i < workers && i < len(names); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range in {
				cctx, cancel := context.WithTimeout(ctx, dur(r.Timeout, 2*time.Second))
				raw, err := lookup(cctx, n)
				cancel()
				out <- result{n, cleanAddrs(raw), err}
			}
		}()
	}
	for _, n := range names {
		in <- n
	}
	close(in)
	wg.Wait()
	close(out)
	changed := false
	for res := range out {
		if r.apply(res.name, res.addrs, res.err) {
			changed = true
		}
	}
	return changed
}

func cleanAddrs(raw []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range raw {
		h, ok := Canon(a)
		if !ok || !h.IsIP() || h.Unspecified || seen[h.Text] {
			continue
		}
		seen[h.Text] = true
		out = append(out, h.Text)
	}
	sort.Strings(out)
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// apply records one lookup and reports whether the visible resolution of the name changed.
func (r *Resolver) apply(name string, addrs []string, err error) bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[name]
	if e == nil {
		return false
	}
	before := r.view(e, now)
	e.inflight, e.everAsked = false, true
	switch {
	case err == nil && len(addrs) > 0:
		e.fails = 0
		switch {
		case !e.good:
			e.addrs, e.good, e.goodAt, e.state, e.cand, e.differing = addrs, true, now, StateOK, nil, 0
			e.next = now.Add(r.ttl())
		case e.rotating: // a round-robin name: the union of what was seen, widened by what is new
			e.addrs = mergeSorted(e.addrs, addrs, maxRotating)
			e.goodAt, e.state, e.cand = now, StateOK, nil
			e.next = now.Add(r.ttl())
		case equal(e.addrs, addrs):
			e.goodAt, e.state, e.cand, e.differing = now, StateOK, nil, 0
			e.next = now.Add(r.ttl())
		case equal(e.cand, addrs): // the second sighting of the same new answer: it replaces the old one
			e.addrs, e.goodAt, e.state, e.cand, e.differing = addrs, now, StateOK, nil, 0
			e.next = now.Add(r.ttl())
		default: // a differing answer: keep the old one until it is seen twice, unless it never will be
			e.cand = addrs
			e.state = StateOK
			e.goodAt = now
			e.next = now.Add(dur(r.Recheck, 15*time.Second))
			e.differing++
			e.recent = append(e.recent, addrs)
			if len(e.recent) > 6 {
				e.recent = e.recent[1:]
			}
			if e.differing >= 3 { // three lookups in a row that differ from the answer in force and from each other
				union := append([]string(nil), e.addrs...)
				for _, a := range e.recent {
					union = mergeSorted(union, a, maxRotating)
				}
				e.addrs, e.rotating, e.cand, e.differing = union, true, nil, 0
				e.next = now.Add(r.ttl())
			}
		}
	default: // failed, or answered with no address
		e.fails++
		back := dur(r.NegativeTTL, time.Minute)
		for i := 1; i < e.fails && back < dur(r.MaxNegativeTTL, 10*time.Minute); i++ {
			back *= 2
		}
		if m := dur(r.MaxNegativeTTL, 10*time.Minute); back > m {
			back = m
		}
		e.next = now.Add(back)
		if e.good {
			e.state = StateStale
		} else {
			e.state = StateNegative
		}
	}
	return !sameResolution(before, r.view(e, now))
}

// sameResolution compares what the correlation can use: the usable addresses. A change of state between ok and stale, or from pending to
// negative, changes nothing it computes.
func sameResolution(a, b Resolution) bool { return equal(usableAddrs(a), usableAddrs(b)) }

func usableAddrs(r Resolution) []string {
	if !r.Usable() {
		return nil
	}
	return r.Addrs
}

// maxRotating bounds the union kept for a round-robin name. After three consecutive lookups that differ from the answer in force and are
// not seen twice, a name is rotating (a round-robin set, a CDN): the two-sightings rule would keep the first answer for ever, so its
// addresses become the union of the answers seen, widened by every later one, up to this bound. Deterministic: the same sequence of
// answers gives the same union.
const maxRotating = 32

func mergeSorted(a, b []string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, x := range l {
			if !seen[x] && len(out) < max {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Run looks up due names until ctx is cancelled: at once when a name is added and then every few seconds.
func (r *Resolver) Run(ctx context.Context) {
	r.mu.Lock()
	r.init()
	r.mu.Unlock()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		r.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.wake:
		}
	}
}

// Expire marks every entry as due now (a test, or an operator's "look again").
func (r *Resolver) Expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		e.next = time.Time{}
	}
}

// NamesIn lists the host names (not IP literals) among the given hosts, canonical, sorted, without repeats.
func NamesIn(hosts []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range hosts {
		c, ok := Canon(h)
		if !ok || c.IsIP() || c.Local() || seen[c.Text] || strings.TrimSpace(c.Text) == "" {
			continue
		}
		seen[c.Text] = true
		out = append(out, c.Text)
	}
	sort.Strings(out)
	return out
}
