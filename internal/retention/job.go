package retention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
)

// advisoryKey serialises retention runs across processes (ASCII "retentn1").
const advisoryKey int64 = 0x7265_7465_6e74_6e31

// ErrRunning means a retention run is already in progress.
var ErrRunning = errors.New("a retention run is already in progress")

// Defaults of Job.
const (
	DefaultBatch       = 5000
	DefaultPause       = 250 * time.Millisecond
	DefaultBudget      = 10 * time.Minute
	DefaultEvery       = 24 * time.Hour
	DefaultLockTimeout = 3 * time.Second
	DefaultStmtTimeout = 60 * time.Second
	staleRunAfter      = 2 * time.Hour
)

// Run triggers.
const (
	TriggerSchedule = "schedule"
	TriggerAPI      = "api"
)

// Job applies the retention policies: daily from the engine role, and on demand.
type Job struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	Reg   *Registry
	// Batch bounds the rows one purge call deletes; each call is its own
	// transaction. Pause is the rest between two calls, so the database is
	// never kept busy. Budget bounds the time spent on one policy in one run
	// (what is left goes in the next run). LockTimeout and StatementTimeout
	// bound how long a call may wait for a lock or run.
	Batch            int
	Pause            time.Duration
	Budget           time.Duration
	LockTimeout      time.Duration
	StatementTimeout time.Duration
	// Every is the interval between scheduled runs (default 24 h).
	Every time.Duration
}

func (j *Job) reg() *Registry {
	if j.Reg != nil {
		return j.Reg
	}
	return Default
}

func (j *Job) clock() clock.Clock {
	if j.Clock != nil {
		return j.Clock
	}
	return clock.Real{}
}

func (j *Job) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}

func orDefault[T ~int | ~int64](v, d T) T {
	if v > 0 {
		return v
	}
	return d
}

// Result is the outcome of one policy in one run.
type Result struct {
	Key     string     `json:"key"`
	Title   string     `json:"title,omitempty"`
	Days    int        `json:"days"`
	Cutoff  *time.Time `json:"cutoff,omitempty"`
	Deleted int64      `json:"deleted"`
	Batches int        `json:"batches"`
	// Skipped is set for a policy that keeps its data forever.
	Skipped bool `json:"skipped,omitempty"`
	// Unfinished says the time budget ended before everything older than the cutoff was gone.
	Unfinished bool   `json:"unfinished,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Run is a row of retention_run.
type Run struct {
	ID         int64      `json:"id"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Trigger    string     `json:"trigger"`
	StartedBy  string     `json:"startedBy,omitempty"`
	Status     string     `json:"status"`
	Results    []Result   `json:"results"`
	Error      string     `json:"error,omitempty"`
}

// acquire takes the cross-process lock on a dedicated connection.
func (j *Job) acquire(ctx context.Context) (release func(), err error) {
	conn, err := j.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, advisoryKey).Scan(&got); err != nil {
		conn.Release()
		return nil, err
	}
	if !got {
		conn.Release()
		return nil, ErrRunning
	}
	return func() {
		// Unlock with a context that outlives a cancelled run.
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, advisoryKey); err != nil {
			conn.Conn().Close(uctx) //nolint:errcheck // closing the session drops the lock
		}
		conn.Release()
	}, nil
}

// begin acquires the lock and records the run. The caller must call finish.
func (j *Job) begin(ctx context.Context, trigger, by string) (id int64, release func(), err error) {
	release, err = j.acquire(ctx)
	if err != nil {
		return 0, nil, err
	}
	now := j.clock().Now()
	// A run that died leaves a 'running' row behind; it is stale after a while.
	if _, err := j.Pool.Exec(ctx, `UPDATE retention_run SET status='error', finished_at=$1, error='abandoned: the process stopped during the run'
		WHERE status='running' AND started_at < $2`, now, now.Add(-staleRunAfter)); err != nil {
		release()
		return 0, nil, err
	}
	if err := j.Pool.QueryRow(ctx, `INSERT INTO retention_run (started_at, trigger, started_by, status) VALUES ($1,$2,$3,'running') RETURNING id`,
		now, trigger, by).Scan(&id); err != nil {
		release()
		return 0, nil, err
	}
	return id, release, nil
}

// Start records a run and executes it in the background; it returns the run
// id at once, or ErrRunning. The run is not bound to the caller's context.
func (j *Job) Start(ctx context.Context, trigger, by string) (int64, error) {
	id, release, err := j.begin(ctx, trigger, by)
	if err != nil {
		return 0, err
	}
	go func() {
		defer release()
		j.execute(context.Background(), id)
	}()
	return id, nil
}

// RunOnce executes a run and waits for it.
func (j *Job) RunOnce(ctx context.Context, trigger, by string) (Run, error) {
	id, release, err := j.begin(ctx, trigger, by)
	if err != nil {
		return Run{}, err
	}
	defer release()
	j.execute(ctx, id)
	return j.GetRun(ctx, id)
}

// execute runs the policies and records the outcome in the run row.
func (j *Job) execute(ctx context.Context, runID int64) {
	var results []Result
	var runErr string
	st := &SettingsStore{Pool: j.Pool, Reg: j.reg()}

	// Keep the monthly partitions of the partitioned tables created ahead.
	for _, t := range j.reg().Partitioned() {
		n, err := j.ensurePartitions(ctx, t)
		r := Result{Key: "partitions:" + t, Title: "Partitions of " + t, Deleted: int64(n)}
		if err != nil {
			r.Error = err.Error()
			j.log().Warn("creating partitions", "table", t, "error", err.Error())
		}
		results = append(results, r)
	}

	settings, err := st.List(ctx)
	if err != nil {
		runErr = "reading the retention settings: " + err.Error()
	}
	for _, s := range settings {
		if ctx.Err() != nil {
			runErr = "cancelled"
			break
		}
		p, _ := j.reg().Policy(s.Key)
		results = append(results, j.apply(ctx, p, s.Days))
	}

	status := "ok"
	for _, r := range results {
		if r.Error != "" {
			status = "error"
		}
	}
	if runErr != "" {
		status = "error"
	}
	b, _ := json.Marshal(results)
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := j.Pool.Exec(fctx, `UPDATE retention_run SET finished_at=$2, status=$3, results=$4::jsonb, error=$5 WHERE id=$1`,
		runID, j.clock().Now(), status, string(b), runErr); err != nil {
		j.log().Error("recording the retention run", "error", err.Error())
	}
	var deleted int64
	for _, r := range results {
		deleted += r.Deleted
	}
	j.log().Info("retention run finished", "run", runID, "status", status, "rows", deleted)
}

func (j *Job) ensurePartitions(ctx context.Context, table string) (int, error) {
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := j.limits(ctx, tx); err != nil {
		return 0, err
	}
	n, err := EnsureMonthPartitions(ctx, tx, table, j.clock().Now(), 1, 3)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// limits sets the lock and statement timeouts of the transaction.
func (j *Job) limits(ctx context.Context, tx pgx.Tx) error {
	lt := orDefault(j.LockTimeout, DefaultLockTimeout)
	stt := orDefault(j.StatementTimeout, DefaultStmtTimeout)
	_, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'; SET LOCAL statement_timeout = '%dms'`,
		lt.Milliseconds(), stt.Milliseconds()))
	return err
}

// apply runs one policy in bounded batches.
func (j *Job) apply(ctx context.Context, p Policy, days int) Result {
	r := Result{Key: p.Key, Title: p.Title, Days: days}
	if days <= 0 {
		r.Skipped = true
		return r
	}
	now := j.clock().Now()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	r.Cutoff = &cutoff
	budget := orDefault(j.Budget, DefaultBudget)
	started := time.Now() // the budget is real time spent, not simulated time
	batch := orDefault(j.Batch, DefaultBatch)
	for {
		b, err := j.callOnce(ctx, p, Env{Now: now, Cutoff: cutoff, Limit: batch})
		r.Deleted += b.Deleted
		r.Batches++
		if err != nil {
			r.Error = err.Error()
			j.log().Warn("retention policy failed", "policy", p.Key, "error", err.Error())
			return r
		}
		if !b.More {
			return r
		}
		if time.Since(started) >= budget || ctx.Err() != nil {
			r.Unfinished = true
			return r
		}
		if pause := j.Pause; pause > 0 {
			select {
			case <-ctx.Done():
				r.Unfinished = true
				return r
			case <-time.After(pause):
			}
		}
	}
}

// callOnce runs one purge call in its own short transaction.
func (j *Job) callOnce(ctx context.Context, p Policy, env Env) (Batch, error) {
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return Batch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := j.limits(ctx, tx); err != nil {
		return Batch{}, err
	}
	env.DB = tx
	b, err := p.Purge(ctx, env)
	if err != nil {
		return b, err
	}
	return b, tx.Commit(ctx)
}

// GetRun reads one run.
func (j *Job) GetRun(ctx context.Context, id int64) (Run, error) {
	rs, err := j.runs(ctx, `WHERE id=$1`, id)
	if err != nil {
		return Run{}, err
	}
	if len(rs) == 0 {
		return Run{}, pgx.ErrNoRows
	}
	return rs[0], nil
}

// Runs returns the latest runs, newest first.
func (j *Job) Runs(ctx context.Context, limit int) ([]Run, error) {
	return j.runs(ctx, `WHERE true ORDER BY started_at DESC, id DESC LIMIT $1`, limit)
}

func (j *Job) runs(ctx context.Context, where string, arg any) ([]Run, error) {
	rows, err := j.Pool.Query(ctx, `SELECT id, started_at, finished_at, trigger, started_by, status, results, error FROM retention_run `+where, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		var res []byte
		if err := rows.Scan(&r.ID, &r.StartedAt, &r.FinishedAt, &r.Trigger, &r.StartedBy, &r.Status, &res, &r.Error); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(res, &r.Results)
		if r.Results == nil {
			r.Results = []Result{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// failedRetryAfter is how long after a failed run the next try may come.
const failedRetryAfter = time.Hour

// Due reports whether a scheduled run should start now: no run started
// within Every, and no failed run within the last hour.
func (j *Job) Due(ctx context.Context) (bool, error) {
	var ok, failed *time.Time
	if err := j.Pool.QueryRow(ctx, `SELECT max(started_at) FILTER (WHERE status IN ('ok','running')),
		max(started_at) FILTER (WHERE status = 'error') FROM retention_run`).Scan(&ok, &failed); err != nil {
		return false, err
	}
	now := j.clock().Now()
	if ok != nil && now.Before(ok.Add(orDefault(j.Every, DefaultEvery))) {
		return false, nil
	}
	return failed == nil || !now.Before(failed.Add(failedRetryAfter)), nil
}

// Tick starts a scheduled run when one is due and none is in progress. It
// reports whether it ran.
func (j *Job) Tick(ctx context.Context) (bool, error) {
	due, err := j.Due(ctx)
	if err != nil || !due {
		return false, err
	}
	if _, err := j.RunOnce(ctx, TriggerSchedule, "system"); err != nil {
		if errors.Is(err, ErrRunning) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Run checks every few minutes whether the daily run is due, until ctx ends.
// The first check comes after a minute, so a start-up is not slowed by it.
func (j *Job) Run(ctx context.Context) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if _, err := j.Tick(ctx); err != nil && ctx.Err() == nil {
			j.log().Warn("retention check failed", "error", err.Error())
		}
		timer.Reset(10 * time.Minute)
	}
}
