package alarm

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
)

// classDefaults are the timing defaults per category. They are what the
// migration seeds into alarm_class_policy and what is used when the table is
// unreachable or has no row. Loss alarms raise at once and clear after a short
// hold; informational and minor alarms soak longer (docs/ARCHITECTURE.md §8.3).
var classDefaults = map[Category]Params{
	CatLoss:       classParams(0, 10),
	CatETR290P1:   classParams(5, 15),
	CatETR290P2:   classParams(15, 15),
	CatETR290P3:   classParams(15, 15),
	CatAV:         classParams(5, 15),
	CatRedundancy: classParams(5, 15),
	CatEquipment:  classParams(5, 15),
	CatCA:         classParams(15, 15),
	CatPackager:   classParams(5, 15),
	CatTiming:     classParams(5, 15),
	CatLicence:    classParams(30, 30),
	CatOther:      classParams(15, 15),
}

func classParams(raise, clear int) Params {
	return Params{RaiseSoak: time.Duration(raise) * time.Second, ClearSoak: time.Duration(clear) * time.Second,
		FlapCount: 5, FlapWindow: 10 * time.Minute, FlapHold: 5 * time.Minute}
}

// DefaultParams returns the built-in parameters of a category.
func DefaultParams(c Category) Params {
	if p, ok := classDefaults[c]; ok {
		return p
	}
	return classParams(15, 15)
}

// ParamSource says which timing parameters an alarm gets.
type ParamSource interface {
	// For resolves the parameters of an alarm by category, then the more
	// specific alarm ID or name.
	For(ctx context.Context, category Category, typeID int, name string) Params
}

// BuiltinParams uses the built-in defaults only.
type BuiltinParams struct{}

// For implements ParamSource.
func (BuiltinParams) For(_ context.Context, c Category, _ int, _ string) Params {
	return DefaultParams(c)
}

// NoSoak is a ParamSource with no raise soak and no clear hold for anything
// and a flap threshold that does not trigger in practice. It is for tests that
// are about something else than timing.
type NoSoak struct{}

// For implements ParamSource.
func (NoSoak) For(context.Context, Category, int, string) Params {
	return Params{FlapCount: 1 << 20, FlapWindow: time.Minute, FlapHold: time.Minute}
}

// PGParams reads alarm_class_policy and alarm_policy, cached for TTL so that
// ingestion does not query on every alarm. A change made through the admin
// API is seen within the TTL. If the tables cannot be read the built-in
// defaults apply.
type PGParams struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	TTL   time.Duration // default 30 s

	mu      sync.Mutex
	loaded  time.Time
	classes map[string]Params
	byType  map[int]partial
	byName  map[string]partial
}

// partial is an alarm_policy row: only the columns that are set.
type partial struct {
	raise, clear, flapCount, flapWindow, flapHold *int
}

func (p partial) apply(base Params) Params {
	if p.raise != nil {
		base.RaiseSoak = time.Duration(*p.raise) * time.Second
	}
	if p.clear != nil {
		base.ClearSoak = time.Duration(*p.clear) * time.Second
	}
	if p.flapCount != nil {
		base.FlapCount = *p.flapCount
	}
	if p.flapWindow != nil {
		base.FlapWindow = time.Duration(*p.flapWindow) * time.Second
	}
	if p.flapHold != nil {
		base.FlapHold = time.Duration(*p.flapHold) * time.Second
	}
	return base
}

// Invalidate drops the cache; the next lookup reads the tables.
func (s *PGParams) Invalidate() {
	s.mu.Lock()
	s.loaded = time.Time{}
	s.mu.Unlock()
}

func (s *PGParams) load(ctx context.Context) {
	now := s.Clock.Now()
	ttl := s.TTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	if s.classes != nil && now.Sub(s.loaded) < ttl {
		return
	}
	classes := map[string]Params{}
	byType, byName := map[int]partial{}, map[string]partial{}
	ok := true
	if rows, err := s.Pool.Query(ctx, `SELECT category, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s FROM alarm_class_policy`); err == nil {
		for rows.Next() {
			var c string
			var r, cl, fc, fw, fh int
			if rows.Scan(&c, &r, &cl, &fc, &fw, &fh) == nil {
				classes[c] = Params{RaiseSoak: time.Duration(r) * time.Second, ClearSoak: time.Duration(cl) * time.Second,
					FlapCount: fc, FlapWindow: time.Duration(fw) * time.Second, FlapHold: time.Duration(fh) * time.Second}
			}
		}
		rows.Close()
	} else {
		ok = false
	}
	if rows, err := s.Pool.Query(ctx, `SELECT type_id, lower(name), raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s FROM alarm_policy`); err == nil {
		for rows.Next() {
			var t *int
			var n *string
			var p partial
			if rows.Scan(&t, &n, &p.raise, &p.clear, &p.flapCount, &p.flapWindow, &p.flapHold) == nil {
				if t != nil {
					byType[*t] = p
				} else if n != nil {
					byName[*n] = p
				}
			}
		}
		rows.Close()
	} else {
		ok = false
	}
	if !ok { // keep what we had; try again soon
		if s.classes == nil {
			s.classes, s.byType, s.byName = map[string]Params{}, byType, byName
		}
		s.loaded = now.Add(-ttl + 5*time.Second)
		return
	}
	s.classes, s.byType, s.byName, s.loaded = classes, byType, byName, now
}

// For implements ParamSource.
func (s *PGParams) For(ctx context.Context, c Category, typeID int, name string) Params {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load(ctx)
	base, ok := s.classes[string(c)]
	if !ok {
		if base, ok = s.classes["*"]; !ok {
			base = DefaultParams(c)
		}
	}
	if p, ok := s.byType[typeID]; ok && typeID != 0 {
		return p.apply(base)
	}
	if p, ok := s.byName[strings.ToLower(name)]; ok {
		return p.apply(base)
	}
	return base
}
