package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/registry"
)

// Alarm loop intervals (docs/ARCHITECTURE.md §5.2).
const (
	AlarmCursorInterval = 5 * time.Second
	AlarmOpenInterval   = 60 * time.Second
	tzRefreshInterval   = time.Hour
)

// AlarmLoops ingests the alarms of every vDCM: the history cursor every 5 s
// for new messages and the open set every 60 s (and after a gap) as the
// authority on what is open now.
type AlarmLoops struct {
	Pool     *ClientPool
	Store    registry.Store
	DB       *pgxpool.Pool
	Ingestor *alarm.Ingestor
	Log      *slog.Logger
	// StatusAlarms reports the setting RedundancyModel.StatusAlarms (WP11, docs/REDUNDANCY_DELTAS.md 4.2); nil means
	// false. While it is true the Status calls of the 30 s status loop carry ?openAlarms=FromLevel (the same calls,
	// no new ones) and the alarms in their answers are reconciled with the open set. The status loop and these loops
	// share one client per vDCM (ClientPool), which is how the two meet; the loops of package health need no change.
	StatusAlarms func(ctx context.Context) bool
}

// targetAlarms is the per-vDCM state shared by its two loops.
type targetAlarms struct {
	mu         sync.Mutex
	cursor     vdcm.AlarmCursor
	tzAt       time.Time
	reconciled bool
	// statusSeq is the Status read the last reconcile looked at: the same read is not a second observation.
	statusSeq uint64
}

// Factory returns the loops of one vDCM.
func (l *AlarmLoops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		st := &targetAlarms{}
		return []collector.Loop{
			{
				Name: "alarm_cursor", Class: collector.ClassREST, Interval: AlarmCursorInterval, Timeout: 20 * time.Second,
				Run: func(ctx context.Context) error { return l.pollHistory(ctx, t.ID, st) },
			},
			{
				Name: "alarm_open", Class: collector.ClassREST, Interval: AlarmOpenInterval, Timeout: 30 * time.Second,
				Run: func(ctx context.Context) error {
					st.mu.Lock()
					defer st.mu.Unlock()
					return l.reconcile(ctx, t.ID, st)
				},
			},
		}
	}
}

func (l *AlarmLoops) client(ctx context.Context, id string) (*vdcm.Client, error) {
	c, err := l.Pool.Client(ctx, id)
	if errors.Is(err, ErrNoCredential) {
		return nil, fmt.Errorf("%w: %v", vdcm.ErrAuth, err)
	}
	return c, err
}

// reconcile reads the open set and makes the live alarms match it. The caller
// holds st.mu.
func (l *AlarmLoops) reconcile(ctx context.Context, id string, st *targetAlarms) error {
	c, err := l.client(ctx, id)
	if err != nil {
		return err
	}
	if time.Since(st.tzAt) > tzRefreshInterval {
		l.refreshTimeZone(ctx, id)
		st.tzAt = time.Now()
	}
	on := l.syncStatusAlarms(ctx, c)
	open, err := c.OpenAlarms(ctx)
	if err != nil {
		return err
	}
	var res alarm.Result
	if on {
		res, err = l.reconcileWithStatus(ctx, id, c, st, open)
	} else {
		res, err = l.Ingestor.ReconcileOpen(ctx, id, open)
	}
	if err != nil {
		return fmt.Errorf("reconcile alarms: %w", err)
	}
	st.reconciled = true
	l.logResult("open set", id, res)
	return nil
}

// syncStatusAlarms makes the shared client read (or stop reading) the Status alarms as the setting says, and
// reports the setting. It is a switch in memory; no request is made here.
func (l *AlarmLoops) syncStatusAlarms(ctx context.Context, c *vdcm.Client) bool {
	on := l.StatusAlarms != nil && l.StatusAlarms(ctx)
	c.SetStatusAlarms(on)
	return on
}

// reconcileWithStatus reconciles the union of the open set and the Status alarms the status loop read. The Status
// alarms come from memory: no request is made for them. A Status read that failed, is stale, or is the very one the
// last reconcile used holds the status-only alarms (they are neither raised from old data nor counted missed); an
// unsupported resource simply lists nothing.
func (l *AlarmLoops) reconcileWithStatus(ctx context.Context, id string, c *vdcm.Client, st *targetAlarms, open []vdcm.RawAlarm) (alarm.Result, error) {
	sa, info, _ := c.StatusAlarms(ctx)
	fresh := info.Seq != st.statusSeq
	opts := alarm.ReconcileOpts{Status: sa, HoldStatus: info.Incomplete || !fresh}
	if info.Incomplete {
		l.log().Debug("status alarms incomplete, status-only alarms are held", "vdcm", id, "why", info.Reason)
	}
	res, err := l.Ingestor.ReconcileOpenOpts(ctx, id, open, opts)
	if err == nil {
		st.statusSeq = info.Seq
	}
	return res, err
}

func (l *AlarmLoops) pollHistory(ctx context.Context, id string, st *targetAlarms) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	c, err := l.client(ctx, id)
	if err != nil {
		return err
	}
	l.syncStatusAlarms(ctx, c) // every 5 s: the status loop reads the setting through the shared client
	if !st.cursor.Started {
		// Establish the truth from the open set first, then start the cursor at
		// "now": history is never replayed (docs/TEST_PLAN.md ALM-05).
		if err := l.reconcile(ctx, id, st); err != nil {
			return err
		}
		page, err := c.AlarmsSince(ctx, vdcm.AlarmCursor{})
		if err != nil {
			return err
		}
		st.cursor = page.Next
		return nil
	}
	page, err := c.AlarmsSince(ctx, st.cursor)
	if err != nil {
		return err
	}
	if len(page.Alarms) > 0 {
		res, err := l.Ingestor.ApplyHistory(ctx, id, page.Alarms)
		if err != nil {
			return fmt.Errorf("apply alarm history: %w", err)
		}
		l.logResult("history", id, res)
	}
	st.cursor = page.Next
	if page.Gap {
		// The cursor fell out of the device's buffer: messages may have been
		// missed. The open set repairs the state.
		l.log().Warn("alarm history gap, resynchronising from the open set", "vdcm", id)
		return l.reconcile(ctx, id, st)
	}
	return nil
}

func (l *AlarmLoops) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

func (l *AlarmLoops) logResult(src, id string, r alarm.Result) {
	if r.Raised+r.Cleared+r.InferredClears == 0 {
		return
	}
	// Occurrences that ended inside their raise soak (blips) and raises of alarms
	// that were clearing or flapping are routine noise: debug level.
	level := slog.LevelInfo
	if r.Blips >= r.Raised && r.Cleared <= r.Blips+r.Reraised {
		level = slog.LevelDebug
	}
	l.log().Log(context.Background(), level, "alarms updated", "source", src, "vdcm", id, "raised", r.Raised, "cleared", r.Cleared,
		"inferred_clears", r.InferredClears, "blips", r.Blips, "reraised", r.Reraised,
		"bound", r.Bound+r.BoundByTS, "on_vdcm", r.OnVDCM, "unbound", r.Unbound)
}

// refreshTimeZone stores the device's UTC offset, read from its host metrics.
func (l *AlarmLoops) refreshTimeZone(ctx context.Context, id string) {
	v, err := l.Store.Get(ctx, id)
	if err != nil {
		return
	}
	off, err := vdcm.FetchTimeZoneOffset(ctx, v.MgmtHost, v.MetricsHostPort, 5*time.Second)
	if err != nil {
		l.log().Warn("could not read the device time zone; alarm times use first sight", "vdcm", id, "error", err.Error())
		return
	}
	if err := storeTimeZone(ctx, l.DB, id, off); err != nil {
		l.log().Warn("storing the device time zone", "vdcm", id, "error", err.Error())
	}
}

// storeTimeZone records a device's UTC offset in seconds on its row. It writes
// only when the value changed. The hourly fetch above and the host-metrics
// scrape (ScrapeSink) both use it, so the column has one writer's logic.
func storeTimeZone(ctx context.Context, db *pgxpool.Pool, id string, off int) error {
	_, err := db.Exec(ctx, `UPDATE vdcm SET tz_offset_s=$2 WHERE id = $1::uuid AND tz_offset_s IS DISTINCT FROM $2`, id, off)
	return err
}

// Compose joins loop factories into one.
func Compose(fs ...collector.LoopFactory) collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		var out []collector.Loop
		for _, f := range fs {
			out = append(out, f(t)...)
		}
		return out
	}
}
