package alarm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
)

// Lifecycle moves alarms along when time alone has passed: a raise soak that
// ran out (soaking -> open), a clear hold that ran out (clearing -> cleared)
// and a flapping alarm that has been stable for its hold-down. Observations
// are applied by the Ingestor; this is the other half of the state machine.
type Lifecycle struct {
	Pool   *pgxpool.Pool
	Clock  clock.Clock
	Log    *slog.Logger
	Params ParamSource
}

// TickResult counts what one Tick changed.
type TickResult struct {
	Opened, Cleared, FlapEnded int
}

// Changed reports whether anything moved.
func (r TickResult) Changed() bool { return r.Opened+r.Cleared+r.FlapEnded > 0 }

// Tick applies the passing of time to every alarm that has a timer running.
// Rows an ingestion transaction holds are skipped and picked up next time.
func (t *Lifecycle) Tick(ctx context.Context) (TickResult, error) {
	var res TickResult
	now := t.Clock.Now()
	tx, err := t.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `SELECT id::text, category, name, coalesce(type_id,0), state, cond_active,
		coalesce(cond_changed_at, opened_at), coalesce(state_since, opened_at), flap_times, flap_count, suppressed
		FROM alarm WHERE state IN ('soaking','clearing','flapping') FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return res, err
	}
	type due struct {
		id   string
		life Life
		fx   []Effect
	}
	var changed []due
	for rows.Next() {
		var id, cat, name string
		var typeID int
		var l Life
		if err := rows.Scan(&id, &cat, &name, &typeID, &l.State, &l.Cond, &l.CondSince, &l.StateSince, &l.Times, &l.FlapCount, &l.Suppressed); err != nil {
			rows.Close()
			return res, err
		}
		var p Params
		if t.Params != nil {
			p = t.Params.For(ctx, Category(cat), typeID, name)
		} else {
			p = DefaultParams(Category(cat))
		}
		before := l.State
		fx := l.Tick(now, p)
		if len(fx) == 0 && l.State == before {
			continue
		}
		changed = append(changed, due{id: id, life: l, fx: fx})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	if len(changed) == 0 {
		return res, nil
	}
	b := &pgx.Batch{}
	for _, c := range changed {
		var clearedAt any
		switch c.life.State {
		case StateOpen:
			res.Opened++
		case StateCleared:
			res.Cleared++
			clearedAt = c.life.ClearedAt
		}
		for _, e := range c.fx {
			if e.Kind == "flap_end" {
				res.FlapEnded++
			}
		}
		b.Queue(`UPDATE alarm SET state=$2, state_since=$3, flap_times=coalesce($4::timestamptz[], '{}'::timestamptz[]), cleared_at=$5, updated_at=$6, missed_polls=0 WHERE id = $1::uuid`,
			c.id, c.life.State, c.life.StateSince, c.life.Times, clearedAt, now)
		for _, e := range c.fx {
			p, _ := json.Marshal(e.Payload)
			if e.Payload == nil {
				p = []byte("{}")
			}
			b.Queue(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,'engine',$4::jsonb)`,
				c.id, e.At, e.Kind, p)
		}
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return res, fmt.Errorf("advance alarms: %w", err)
	}
	return res, tx.Commit(ctx)
}

// Run ticks every interval until ctx is cancelled.
func (t *Lifecycle) Run(ctx context.Context, interval time.Duration) {
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for {
		if res, err := t.Tick(ctx); err != nil && ctx.Err() == nil && t.Log != nil {
			t.Log.Warn("advancing alarms", "error", err.Error())
		} else if res.Changed() && t.Log != nil {
			t.Log.Debug("alarms advanced", "opened", res.Opened, "cleared", res.Cleared, "flap_ended", res.FlapEnded)
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}
