package mask

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
)

// Masker is what the alarm paths ask before they store an alarm. It must be
// cheap and must not block: it is called for every alarm that is about to be
// created, from the collectors.
type Masker interface {
	// Masked reports whether an active mask blocks the observation and which
	// one. Implementations count the hit.
	Masked(o Observation) (maskID string, masked bool)
}

// Defaults of Cache.
const (
	DefaultRefreshEvery = 5 * time.Second
	DefaultFlushEvery   = 10 * time.Second
	DefaultExpandEvery  = 30 * time.Second
)

// Cache is the in-memory Masker: the enabled rules with their scopes
// expanded, refreshed from the database every few seconds and at once when
// this process changes a rule (Invalidate). A rule created by another process
// takes effect within RefreshEvery. Hits are counted in memory and written in
// batches.
type Cache struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// RefreshEvery and FlushEvery default to DefaultRefreshEvery and DefaultFlushEvery.
	// The rules are reloaded every RefreshEvery; the scope of a rule that did not change is expanded
	// again only every ExpandEvery (default DefaultExpandEvery), because it costs queries.
	RefreshEvery, FlushEvery, ExpandEvery time.Duration

	snap atomic.Pointer[snapshot]
	wake chan struct{}
	once sync.Once

	hitMu sync.Mutex
	hits  map[hitKey]*hitCount
}

type snapshot struct{ rules []*Compiled }

type hitKey struct {
	mask string
	day  string // YYYY-MM-DD, UTC
}

type hitCount struct {
	n    int64
	last time.Time
}

var _ Masker = (*Cache)(nil)

func (c *Cache) clock() clock.Clock {
	if c.Clock != nil {
		return c.Clock
	}
	return clock.Real{}
}

func (c *Cache) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

func (c *Cache) init() { c.once.Do(func() { c.wake = make(chan struct{}, 1) }) }

// Invalidate asks the running loop for an immediate refresh.
func (c *Cache) Invalidate() {
	c.init()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Masked implements Masker.
func (c *Cache) Masked(o Observation) (string, bool) {
	s := c.snap.Load()
	if s == nil || len(s.rules) == 0 {
		return "", false
	}
	now := c.clock().Now()
	for _, r := range s.rules {
		if e := r.Rule.ExpiresAt; e != nil && !e.After(now) {
			continue
		}
		if r.Matches(o) {
			c.countHit(r.Rule.ID, now)
			return r.Rule.ID, true
		}
	}
	return "", false
}

func (c *Cache) countHit(id string, now time.Time) {
	k := hitKey{mask: id, day: now.UTC().Format("2006-01-02")}
	c.hitMu.Lock()
	defer c.hitMu.Unlock()
	if c.hits == nil {
		c.hits = map[hitKey]*hitCount{}
	}
	h := c.hits[k]
	if h == nil {
		h = &hitCount{}
		c.hits[k] = h
	}
	h.n++
	h.last = now
}

// Refresh reloads the enabled rules and expands their scopes. A rule whose
// scope cannot be expanded keeps its previous expansion.
func (c *Cache) Refresh(ctx context.Context) error {
	now := c.clock().Now()
	rows, err := c.Pool.Query(ctx, `SELECT `+ruleColumns+` FROM alarm_mask m
		WHERE m.enabled AND (m.expires_at IS NULL OR m.expires_at > $1) ORDER BY m.created_at, m.id`, now)
	if err != nil {
		return err
	}
	var rules []Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			rows.Close()
			return err
		}
		rules = append(rules, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	prev := map[string]*Compiled{}
	if s := c.snap.Load(); s != nil {
		for _, r := range s.rules {
			prev[r.Rule.ID] = r
		}
	}
	next := &snapshot{rules: make([]*Compiled, 0, len(rules))}
	g := PGGraph{Q: c.Pool}
	expandEvery := c.ExpandEvery
	if expandEvery <= 0 {
		expandEvery = DefaultExpandEvery
	}
	for _, r := range rules {
		old := prev[r.ID]
		if old != nil && old.Rule.UpdatedAt.Equal(r.UpdatedAt) && now.Sub(old.ExpandedAt) < expandEvery {
			cp := *old  // readers hold the old pointer: never write through it
			cp.Rule = r // hits and the like changed; the selector and scope did not
			next.rules = append(next.rules, &cp)
			continue
		}
		comp, err := Compile(ctx, g, r)
		if err != nil {
			c.log().Warn("expanding the scope of an alarm mask", "mask", r.ID, "error", err.Error())
			if old != nil {
				cp := *old
				cp.Rule = r
				next.rules = append(next.rules, &cp)
			}
			continue
		}
		comp.ExpandedAt = now
		next.rules = append(next.rules, comp)
	}
	c.snap.Store(next)
	return nil
}

// Flush writes the counted hits. Hits that could not be written are kept for the next time.
func (c *Cache) Flush(ctx context.Context) error {
	c.hitMu.Lock()
	pending := c.hits
	c.hits = nil
	c.hitMu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for k, h := range pending {
		b.Queue(`UPDATE alarm_mask SET hits = hits + $2, last_hit_at = greatest(coalesce(last_hit_at, $3), $3) WHERE id=$1::uuid`, k.mask, h.n, h.last)
		b.Queue(`INSERT INTO alarm_mask_hit_daily (mask_id, day, hits) SELECT id, $2::date, $3 FROM alarm_mask WHERE id=$1::uuid
			ON CONFLICT (mask_id, day) DO UPDATE SET hits = alarm_mask_hit_daily.hits + EXCLUDED.hits`, k.mask, k.day, h.n)
	}
	if err := c.Pool.SendBatch(ctx, b).Close(); err != nil {
		c.hitMu.Lock()
		if c.hits == nil {
			c.hits = map[hitKey]*hitCount{}
		}
		for k, h := range pending {
			cur := c.hits[k]
			if cur == nil {
				c.hits[k] = h
				continue
			}
			cur.n += h.n
			if h.last.After(cur.last) {
				cur.last = h.last
			}
		}
		c.hitMu.Unlock()
		return err
	}
	return nil
}

// Run loads the rules, then keeps them fresh and writes the hits until ctx
// ends. A failure to read is logged and the previous rules stay in force.
func (c *Cache) Run(ctx context.Context) {
	c.init()
	refresh := c.RefreshEvery
	if refresh <= 0 {
		refresh = DefaultRefreshEvery
	}
	flush := c.FlushEvery
	if flush <= 0 {
		flush = DefaultFlushEvery
	}
	load := func() {
		if err := c.Refresh(ctx); err != nil && ctx.Err() == nil {
			c.log().Warn("refreshing the alarm masks", "error", err.Error())
		}
	}
	load()
	rt, ft := time.NewTicker(refresh), time.NewTicker(flush)
	defer rt.Stop()
	defer ft.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := c.Flush(fctx); err != nil {
				c.log().Warn("writing the alarm mask hits", "error", err.Error())
			}
			cancel()
			return
		case <-rt.C:
			load()
		case <-c.wake:
			load()
		case <-ft.C:
			if err := c.Flush(ctx); err != nil && ctx.Err() == nil {
				c.log().Warn("writing the alarm mask hits", "error", err.Error())
			}
		}
	}
}
