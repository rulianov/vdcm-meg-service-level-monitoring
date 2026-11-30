package diskhealth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/retention"
)

// Cleanup stages, in the order they are tried.
const (
	StageRetentionNow = "retention_now"
	StagePathVersions = "path_versions"
	StageLogs         = "logs"
	StageHistory      = "history"
	StageVacuum       = "vacuum"
)

// StageInfo describes a stage for the settings page.
type StageInfo struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Keeps says in plain words what the stage never touches.
	Keeps string `json:"keeps"`
	// Effect says what the stage does for the disk: "frees space now" or "stops growth; the space is reused".
	Effect    string `json:"effect"`
	DefaultOn bool   `json:"defaultOn"`
}

var stageInfos = []StageInfo{
	{StageRetentionNow, "Apply the retention periods now",
		"Runs the regular data retention immediately, with the periods set under Data and retention, instead of waiting for the daily run. Also drops monthly partitions that are empty.",
		"Anything newer than the retention periods; open alarms and incidents; current state.",
		"Dropped partitions free disk space at once. Deleted rows are reused by new data, which stops the growth.", true},
	{StagePathVersions, "Trim superseded service path versions",
		"Deletes old versions of service paths: the newest versions of each service and everything from the last days are kept.",
		"The current path of every service, the newest versions per service, and everything newer than the days set below.",
		"Rows are reused by new data (stops the growth); disk space is returned only by the vacuum stage.", true},
	{StageLogs, "Trim delivery logs and mask counters",
		"Deletes finished notification deliveries and their attempts, and daily alarm-mask counters, older than the days set below.",
		"Deliveries that are queued, being sent or waiting for a retry; deliveries of an open incident; the audit log, always.",
		"Rows are reused by new data (stops the growth); disk space is returned only by the vacuum stage.", true},
	{StageHistory, "Trim old alarm and incident history",
		"Deletes cleared alarms and their events, resolved incidents, closed health intervals and timeline events older than the days set below. History that people read, so it is off unless you switch it on.",
		"Every open alarm; every alarm and event that belongs to an incident that is not resolved; unresolved incidents; open health intervals; current state.",
		"Rows are reused by new data (stops the growth); partitions that become empty are dropped and free disk space.", false},
	{StageVacuum, "Return space from small tables (vacuum full)",
		"Rewrites small tables that the stages above emptied by a third or more, which returns their free space to the disk. It needs room for a copy of the table and locks the table for a moment.",
		"Large tables (never rewritten), and any table when there is not room for a copy plus 1 GiB.",
		"Returns disk space to the filesystem for the tables it rewrites.", false},
}

// Stages lists the stages in order.
func Stages() []StageInfo { return append([]StageInfo(nil), stageInfos...) }

func stageByID(id string) (StageInfo, bool) {
	for _, s := range stageInfos {
		if s.ID == id {
			return s, true
		}
	}
	return StageInfo{}, false
}

// StageResult is what a stage did (or, in a dry run, would do).
type StageResult struct {
	Rows int64 `json:"rows"`
	// Bytes is what the stage gave back to the disk (the vacuum stage); 0 for the stages that delete rows.
	Bytes int64 `json:"bytes,omitempty"`
	// Tables is the row count per table or policy.
	Tables map[string]int64 `json:"tables"`
	Notes  []string         `json:"notes"`
	// Unfinished says the time budget ended before everything was done; a later run continues.
	Unfinished bool `json:"unfinished,omitempty"`
}

func (r *StageResult) add(table string, n int64) {
	if r.Tables == nil {
		r.Tables = map[string]int64{}
	}
	r.Tables[table] += n
	r.Rows += n
}

func (r *StageResult) note(format string, a ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, a...))
}

// Action is one run of a stage, as the history shows it.
type Action struct {
	ID         int64       `json:"id"`
	StartedAt  time.Time   `json:"startedAt"`
	FinishedAt *time.Time  `json:"finishedAt"`
	Trigger    string      `json:"trigger"`
	Actor      string      `json:"actor"`
	Stage      string      `json:"stage"`
	DryRun     bool        `json:"dryRun"`
	Status     string      `json:"status"`
	Rows       int64       `json:"rows"`
	Reason     string      `json:"reason"`
	FreeBefore *int64      `json:"freeBeforeBytes"`
	Result     StageResult `json:"result"`
	Error      string      `json:"error,omitempty"`
}

// AuditFunc writes an audit-log entry; auth.Service.Audit has this shape. A nil principal is the system.
type AuditFunc func(ctx context.Context, p *auth.Principal, action, target string, before, after any)

// Defaults of Cleaner.
const (
	defaultBatch       = 5000
	defaultPause       = 100 * time.Millisecond
	defaultBudget      = 2 * time.Minute
	defaultLockTimeout = 3 * time.Second
	defaultStmtTimeout = 60 * time.Second
	// cleanupLockKey serialises cleanups across processes (ASCII "diskcln1").
	cleanupLockKey int64 = 0x6469_736b_636c_6e31
	historyKeep          = 1000
)

// ErrBusy means another cleanup is running.
var ErrBusy = errors.New("another cleanup is already running")

// Cleaner runs the cleanup stages.
type Cleaner struct {
	Pool      *pgxpool.Pool
	Retention *retention.Job
	Registry  *retention.Registry
	Audit     AuditFunc
	Clock     clock.Clock
	Log       *slog.Logger

	// Runner replaces Run, for tests of the automatic path.
	Runner func(ctx context.Context, req Request) (Action, error)

	Batch       int
	Pause       time.Duration
	Budget      time.Duration
	LockTimeout time.Duration
	StmtTimeout time.Duration

	mu         sync.Mutex
	lastChange time.Time        // when an automatic stage last changed (or, in a dry run, found) something
	done       map[string]bool  // stages finished in this episode
	episode    map[string]int64 // rows deleted per table in this episode, for the vacuum stage
	exhausted  bool             // the "nothing left" note was written for this episode
}

func (c *Cleaner) clock() clock.Clock {
	if c.Clock != nil {
		return c.Clock
	}
	return clock.Real{}
}

func (c *Cleaner) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

func (c *Cleaner) registry() *retention.Registry {
	if c.Registry != nil {
		return c.Registry
	}
	return retention.Default
}

func (c *Cleaner) batch() int {
	if c.Batch > 0 {
		return c.Batch
	}
	return defaultBatch
}

func (c *Cleaner) budget() time.Duration {
	if c.Budget > 0 {
		return c.Budget
	}
	return defaultBudget
}

// Request is one run of a stage.
type Request struct {
	Stage   string
	DryRun  bool
	Trigger string // "auto" or "manual"
	// Principal is the user of a manual run; nil is the system.
	Principal *auth.Principal
	Reason    string
	// Free is the free space of the worst disk when the run starts, and Settings the cleanup settings in force.
	Free     uint64
	Settings Cleanup
}

func (r Request) actor() string {
	if r.Principal != nil {
		return r.Principal.Username
	}
	return "system"
}

// Running is a stage that has taken the cleanup lock and written its history row but has not executed yet.
type Running struct {
	c       *Cleaner
	req     Request
	conn    *pgxpool.Conn
	action  Action
	release func()
}

// Action is the history row as it was written: status "running".
func (r *Running) Action() Action { return r.action }

// Begin takes the cleanup lock (ErrBusy when another cleanup holds it) and writes the history row. Execute must follow.
func (c *Cleaner) Begin(ctx context.Context, req Request) (*Running, error) {
	st, ok := stageByID(req.Stage)
	if !ok {
		return nil, fmt.Errorf("no such cleanup stage: %q", req.Stage)
	}
	conn, err := c.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, cleanupLockKey).Scan(&got); err != nil {
		conn.Release()
		return nil, err
	}
	if !got {
		conn.Release()
		return nil, ErrBusy
	}
	r := &Running{c: c, req: req, conn: conn}
	r.release = func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, cleanupLockKey); err != nil {
			conn.Conn().Close(uctx) //nolint:errcheck // closing the session drops the lock
		}
		conn.Release()
	}
	started := c.clock().Now()
	r.action = Action{StartedAt: started, Trigger: req.Trigger, Actor: req.actor(), Stage: st.ID, DryRun: req.DryRun, Status: "running", Reason: req.Reason}
	if req.Free > 0 {
		f := int64(req.Free)
		r.action.FreeBefore = &f
	}
	if err := c.Pool.QueryRow(ctx, `INSERT INTO disk_cleanup_action (started_at, trigger, actor, stage, dry_run, status, reason, free_before_bytes)
		VALUES ($1,$2,$3,$4,$5,'running',$6,$7) RETURNING id`, started, r.action.Trigger, r.action.Actor, r.action.Stage, r.action.DryRun, r.action.Reason, r.action.FreeBefore).Scan(&r.action.ID); err != nil {
		r.release()
		return nil, err
	}
	return r, nil
}

// Run executes one stage and records it. It returns the action even when the stage failed (Status "error").
func (c *Cleaner) Run(ctx context.Context, req Request) (Action, error) {
	r, err := c.Begin(ctx, req)
	if err != nil {
		return Action{}, err
	}
	return r.Execute(ctx), nil
}

// Execute runs the stage, records the outcome (history row, audit entry, event) and releases the lock.
func (r *Running) Execute(ctx context.Context) Action {
	c, req, a := r.c, r.req, r.action
	defer r.release()
	sctx, cancel := context.WithTimeout(ctx, c.budget()+30*time.Second)
	res, runErr := c.execute(sctx, a.Stage, req)
	cancel()

	fin := c.clock().Now()
	a.FinishedAt, a.Result, a.Rows, a.Status = &fin, res, res.Rows, "ok"
	if runErr != nil {
		a.Status, a.Error = "error", runErr.Error()
		c.log().Warn("disk cleanup stage failed", "stage", a.Stage, "error", runErr.Error())
	}
	if a.Result.Tables == nil {
		a.Result.Tables = map[string]int64{}
	}
	if a.Result.Notes == nil {
		a.Result.Notes = []string{}
	}
	c.finish(ctx, a)
	c.record(ctx, req, a)
	return a
}

// finish stores the outcome of the action and keeps the history table small.
func (c *Cleaner) finish(ctx context.Context, a Action) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	detail, _ := json.Marshal(a.Result)
	if _, err := c.Pool.Exec(ctx, `UPDATE disk_cleanup_action SET finished_at=$2, status=$3, rows_affected=$4, detail=$5::jsonb, error=$6 WHERE id=$1`,
		a.ID, a.FinishedAt, a.Status, a.Rows, string(detail), a.Error); err != nil {
		c.log().Error("recording the cleanup action", "error", err.Error())
	}
	if _, err := c.Pool.Exec(ctx, `DELETE FROM disk_cleanup_action WHERE id <= (SELECT max(id) FROM disk_cleanup_action) - $1`, historyKeep); err != nil {
		c.log().Warn("trimming the cleanup history", "error", err.Error())
	}
}

// record writes the audit-log entry and the timeline event of an action.
func (c *Cleaner) record(ctx context.Context, req Request, a Action) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	summary := map[string]any{"stage": a.Stage, "dryRun": a.DryRun, "status": a.Status, "rows": a.Rows, "tables": a.Result.Tables, "reason": a.Reason, "trigger": a.Trigger}
	if c.Audit != nil {
		c.Audit(ctx, req.Principal, "disk.cleanup", "disk_cleanup_action/"+fmt.Sprint(a.ID), nil, summary)
	}
	payload, _ := json.Marshal(summary)
	if _, err := c.Pool.Exec(ctx, `INSERT INTO event (at, kind, actor, payload) VALUES ($1, 'disk_cleanup', $2, $3::jsonb)`, c.clock().Now(), a.Actor, string(payload)); err != nil {
		c.log().Warn("writing the cleanup event", "error", err.Error())
	}
	level := slog.LevelInfo
	if a.Status == "error" {
		level = slog.LevelWarn
	}
	c.log().Log(ctx, level, "disk cleanup", "stage", a.Stage, "dry_run", a.DryRun, "status", a.Status, "rows", a.Rows, "trigger", a.Trigger, "actor", a.Actor)
}

// Actions returns the latest actions, newest first.
func (c *Cleaner) Actions(ctx context.Context, limit int) ([]Action, error) {
	rows, err := c.Pool.Query(ctx, `SELECT id, started_at, finished_at, trigger, actor, stage, dry_run, status, rows_affected, reason, free_before_bytes, detail, error
		FROM disk_cleanup_action ORDER BY started_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Action{}
	for rows.Next() {
		var a Action
		var detail []byte
		if err := rows.Scan(&a.ID, &a.StartedAt, &a.FinishedAt, &a.Trigger, &a.Actor, &a.Stage, &a.DryRun, &a.Status, &a.Rows, &a.Reason, &a.FreeBefore, &detail, &a.Error); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(detail, &a.Result)
		if a.Result.Tables == nil {
			a.Result.Tables = map[string]int64{}
		}
		if a.Result.Notes == nil {
			a.Result.Notes = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- the automatic path -----------------------------------------------------------------

// AutoStep is called every sample. While the disk is critical it runs the next enabled stage, at most one that
// changes something per call and not sooner than MinMinutesBetweenStages after the last one; when the disk is no longer
// critical the episode ends. It reports whether it ran something.
func (c *Cleaner) AutoStep(ctx context.Context, level Level, free uint64, reason string, set Cleanup) bool {
	c.mu.Lock()
	if level != LevelCritical {
		c.done, c.episode, c.exhausted, c.lastChange = nil, nil, false, time.Time{}
		c.mu.Unlock()
		return false
	}
	if !set.Enabled {
		c.mu.Unlock()
		return false
	}
	if c.done == nil {
		c.done = map[string]bool{}
	}
	gap := time.Duration(set.MinMinutesBetweenStages) * time.Minute
	if !c.lastChange.IsZero() && c.clock().Now().Sub(c.lastChange) < gap {
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()

	ran := false
	for _, st := range stageInfos {
		if !set.Stages[st.ID] {
			continue
		}
		c.mu.Lock()
		skip := c.done[st.ID]
		c.mu.Unlock()
		if skip {
			continue
		}
		run := c.Run
		if c.Runner != nil {
			run = c.Runner
		}
		a, err := run(ctx, Request{Stage: st.ID, DryRun: set.DryRun, Trigger: "auto", Reason: reason, Free: free, Settings: set})
		if errors.Is(err, ErrBusy) {
			return ran
		}
		if err != nil {
			c.log().Warn("disk cleanup could not run", "stage", st.ID, "error", err.Error())
			return ran
		}
		ran = true
		c.mu.Lock()
		if a.Status == "ok" && !a.Result.Unfinished {
			c.done[st.ID] = true
		}
		changed := a.Rows > 0 || a.Result.Bytes > 0 || a.Status == "error"
		if changed {
			c.lastChange = c.clock().Now()
		}
		c.mu.Unlock()
		if changed {
			return true // one stage that did something per cycle; the next one waits for the space to show
		}
	}
	// Every enabled stage has run and the disk is still critical.
	c.mu.Lock()
	allDone := true
	for _, st := range stageInfos {
		if set.Stages[st.ID] && !c.done[st.ID] {
			allDone = false
		}
	}
	first := allDone && !c.exhausted
	if first {
		c.exhausted = true
	}
	c.mu.Unlock()
	if first {
		c.noteExhausted(ctx, reason, free)
	}
	return ran
}

// noteExhausted leaves one record per episode saying the automatic cleanup has nothing more it may do.
func (c *Cleaner) noteExhausted(ctx context.Context, reason string, free uint64) {
	now := c.clock().Now()
	res := StageResult{Tables: map[string]int64{}, Notes: []string{"every enabled stage has run and the disk is still critical: free space by hand (docs/ARCHITECTURE.md §13.4, runbook)"}}
	detail, _ := json.Marshal(res)
	f := int64(free)
	c.log().Error("automatic disk cleanup has nothing more to do and the disk is still critical", "free_bytes", free)
	if c.Pool == nil {
		return
	}
	if _, err := c.Pool.Exec(ctx, `INSERT INTO disk_cleanup_action (started_at, finished_at, trigger, actor, stage, dry_run, status, reason, free_before_bytes, detail)
		VALUES ($1,$1,'auto','system','-',false,'skipped',$2,$3,$4::jsonb)`, now, reason, f, string(detail)); err != nil {
		c.log().Warn("recording the end of the automatic cleanup", "error", err.Error())
	}
}

// maybeClean starts the automatic path in the background so the sampling loop is never held up.
func (s *Service) maybeClean(ctx context.Context, v Verdict, snap Snapshot, set Settings) {
	if s.Cleaner == nil || s.Cleaner.Pool == nil {
		return
	}
	reason := "disk critical"
	var free uint64
	if v.Worst != nil {
		reason, free = Subject(*v.Worst), v.Worst.FreeBytes
	}
	s.mu.Lock()
	if s.cleaning {
		s.mu.Unlock()
		return
	}
	s.cleaning = true
	s.mu.Unlock()
	go func() {
		defer func() { s.mu.Lock(); s.cleaning = false; s.mu.Unlock() }()
		s.Cleaner.AutoStep(ctx, v.Level, free, reason, set.Cleanup)
	}()
}

// ---- executing a stage ------------------------------------------------------------------

func (c *Cleaner) execute(ctx context.Context, stage string, req Request) (StageResult, error) {
	var res StageResult
	var err error
	switch stage {
	case StageRetentionNow:
		err = c.stageRetention(ctx, req, &res)
	case StagePathVersions:
		err = c.runDeletes(ctx, req.DryRun, pathDeletes(req.Settings, c.clock().Now()), &res)
	case StageLogs:
		err = c.runDeletes(ctx, req.DryRun, logDeletes(req.Settings, c.clock().Now()), &res)
	case StageHistory:
		err = c.stageHistory(ctx, req, &res)
	case StageVacuum:
		err = c.stageVacuum(ctx, req, &res)
	default:
		err = fmt.Errorf("no such cleanup stage: %q", stage)
	}
	if !req.DryRun {
		c.mu.Lock()
		if c.episode == nil {
			c.episode = map[string]int64{}
		}
		for t, n := range res.Tables {
			c.episode[t] += n
		}
		c.mu.Unlock()
	}
	return res, err
}

// del is one table and the condition of the rows that may go. The count of a dry run and the delete use the same text.
type del struct {
	table, label, cond string
	args               []any
}

// The hard rules live in these conditions: nothing here can match an open alarm, a current path version, or a row of
// an unresolved incident. They are exercised against real data in the integration test.

func pathDeletes(set Cleanup, now time.Time) []del {
	cutoff := now.Add(-time.Duration(set.PathKeepDays) * 24 * time.Hour)
	return []del{{
		table: "service_path", label: "service_path",
		// Keep the newest K versions of the service (the current one is always among them) and anything newer than the cutoff.
		cond: `computed_at < $1 AND version < coalesce((SELECT min(k.version) FROM (SELECT v.version FROM service_path v
			WHERE v.service_id = service_path.service_id ORDER BY v.version DESC LIMIT $2) k), 0)`,
		args: []any{cutoff, set.PathKeepVersions},
	}}
}

// openIncident is true for an incident that still needs its data.
const openIncidentFor = `(incident_id IS NULL OR NOT EXISTS (SELECT 1 FROM incident i WHERE i.id = incident_id AND i.state <> 'resolved'))`

func logDeletes(set Cleanup, now time.Time) []del {
	cutoff := now.Add(-time.Duration(set.LogsDays) * 24 * time.Hour)
	finished := `SELECT d.id FROM notification_delivery d WHERE d.status IN ('sent','dead','suppressed') AND d.created_at < $1
		AND (d.incident_id IS NULL OR NOT EXISTS (SELECT 1 FROM incident i WHERE i.id = d.incident_id AND i.state <> 'resolved'))`
	return []del{
		{table: "notification_attempt", label: "notification_attempt", cond: `at < $1 AND delivery_id IN (` + finished + `)`, args: []any{cutoff}},
		{table: "notification_delivery", label: "notification_delivery", cond: `created_at < $1 AND status IN ('sent','dead','suppressed') AND ` + openIncidentFor, args: []any{cutoff}},
		{table: "alarm_mask_hit_daily", label: "alarm_mask_hit_daily", cond: `day < ($1::timestamptz)::date`, args: []any{cutoff}},
	}
}

// alarmHistoryCond selects the cleared alarms older than $1 that no unresolved incident needs.
const alarmHistoryCond = `state = 'cleared' AND cleared_at < $1
	AND NOT EXISTS (SELECT 1 FROM incident i WHERE i.id = alarm.incident_id AND i.state <> 'resolved')
	AND NOT EXISTS (SELECT 1 FROM incident_alarm ia JOIN incident i ON i.id = ia.incident_id WHERE ia.alarm_id = alarm.id AND i.state <> 'resolved')`

func historyDeletes(set Cleanup, now time.Time) []del {
	cutoff := now.Add(-time.Duration(set.HistoryDays) * 24 * time.Hour)
	return []del{
		{table: "incident", label: "incident", cond: `state = 'resolved' AND resolved_at < $1`, args: []any{cutoff}},
		{table: "state_interval", label: "state_interval", cond: `to_at IS NOT NULL AND to_at < $1`, args: []any{cutoff}},
		{table: "event", label: "event", cond: `at < $1`, args: []any{cutoff}},
	}
}

func (c *Cleaner) limits(ctx context.Context, tx pgx.Tx) error {
	lt, st := c.LockTimeout, c.StmtTimeout
	if lt <= 0 {
		lt = defaultLockTimeout
	}
	if st <= 0 {
		st = defaultStmtTimeout
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'; SET LOCAL statement_timeout = '%dms'`, lt.Milliseconds(), st.Milliseconds()))
	return err
}

func (c *Cleaner) tableExists(ctx context.Context, table string) (bool, error) {
	var ok bool
	err := c.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&ok)
	return ok, err
}

func (c *Cleaner) count(ctx context.Context, d del) (int64, error) {
	if ok, err := c.tableExists(ctx, d.table); err != nil || !ok {
		return 0, err
	}
	var n int64
	err := c.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s`, d.table, d.cond), d.args...).Scan(&n)
	return n, err
}

// deleteOnce deletes one batch in its own short transaction.
func (c *Cleaner) deleteOnce(ctx context.Context, d del) (int64, error) {
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := c.limits(ctx, tx); err != nil {
		return 0, err
	}
	n, err := retention.DeleteRows(ctx, tx, d.table, d.cond, c.batch(), d.args...)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

func (c *Cleaner) pause(ctx context.Context) bool {
	p := c.Pause
	if p <= 0 {
		p = defaultPause
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(p):
		return true
	}
}

// runDeletes counts (dry run) or deletes, table after table, in bounded batches, until the stage's time budget ends.
func (c *Cleaner) runDeletes(ctx context.Context, dry bool, dels []del, res *StageResult) error {
	deadline := time.Now().Add(c.budget())
	for _, d := range dels {
		if dry {
			n, err := c.count(ctx, d)
			if err != nil {
				return fmt.Errorf("%s: %w", d.label, err)
			}
			res.add(d.label, n)
			continue
		}
		for {
			n, err := c.deleteOnce(ctx, d)
			if err != nil {
				return fmt.Errorf("%s: %w", d.label, err)
			}
			res.add(d.label, n)
			if n < int64(c.batch()) {
				break
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				res.Unfinished = true
				res.note("%s: time budget used up, a later run continues", d.label)
				return nil
			}
			if !c.pause(ctx) {
				res.Unfinished = true
				return nil
			}
		}
	}
	return nil
}

// ---- stage: retention now ----------------------------------------------------------------

func (c *Cleaner) stageRetention(ctx context.Context, req Request, res *StageResult) error {
	reg := c.registry()
	st := &retention.SettingsStore{Pool: c.Pool, Reg: reg}
	items, err := st.List(ctx)
	if err != nil {
		return err
	}
	if req.DryRun {
		// The policies' own purge functions are the only authority on what they delete, so the preview runs one batch of
		// each and rolls it back. The figure is "at least" when a batch was full.
		now := c.clock().Now()
		for _, it := range items {
			p, ok := reg.Policy(it.Key)
			if !ok || it.Days <= 0 {
				continue
			}
			tx, err := c.Pool.Begin(ctx)
			if err != nil {
				return err
			}
			if err := c.limits(ctx, tx); err != nil {
				tx.Rollback(ctx) //nolint:errcheck
				return err
			}
			b, perr := p.Purge(ctx, retention.Env{DB: tx, Now: now, Cutoff: now.Add(-time.Duration(it.Days) * 24 * time.Hour), Limit: c.batch()})
			tx.Rollback(ctx) //nolint:errcheck // a preview never keeps its changes
			if perr != nil {
				return fmt.Errorf("%s: %w", it.Key, perr)
			}
			res.add(it.Key, b.Deleted)
			if b.More {
				res.note("%s: at least this many (the preview looks at one batch of %d)", it.Key, c.batch())
			}
		}
		return nil
	}
	if c.Retention == nil {
		return errors.New("the retention job is not available in this process")
	}
	id, err := c.Retention.Start(ctx, retention.TriggerAPI, "disk cleanup")
	if errors.Is(err, retention.ErrRunning) {
		res.note("a retention run is already in progress; it does this work")
		return nil
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(c.budget())
	for {
		run, err := c.Retention.GetRun(ctx, id)
		if err != nil {
			return err
		}
		if run.Status != "running" {
			for _, r := range run.Results {
				if len(r.Key) >= 11 && r.Key[:11] == "partitions:" {
					continue
				}
				if r.Deleted > 0 {
					res.add(r.Key, r.Deleted)
				}
				if r.Error != "" {
					res.note("%s: %s", r.Key, r.Error)
				}
				res.Unfinished = res.Unfinished || r.Unfinished
			}
			if run.Error != "" {
				return errors.New(run.Error)
			}
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			res.Unfinished = true
			res.note("the retention run %d is still going on in the background", id)
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

// ---- stage: history ----------------------------------------------------------------------

// deleteAlarmsOnce deletes one batch of old cleared alarms with their events, in one transaction.
func (c *Cleaner) deleteAlarmsOnce(ctx context.Context, cutoff time.Time) (alarms, events int64, err error) {
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := c.limits(ctx, tx); err != nil {
		return 0, 0, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM alarm WHERE `+alarmHistoryCond+` ORDER BY cleared_at LIMIT $2`, cutoff, c.batch())
	if err != nil {
		return 0, 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(ids) == 0 {
		return 0, 0, nil
	}
	tag, err := tx.Exec(ctx, `DELETE FROM alarm_event WHERE alarm_id = ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		return 0, 0, err
	}
	events = tag.RowsAffected()
	// The state is checked again: an alarm that raised again between the select and now is not 'cleared' any more.
	tag, err = tx.Exec(ctx, `DELETE FROM alarm WHERE id = ANY($1::text[]::uuid[]) AND state = 'cleared'`, ids)
	if err != nil {
		return 0, 0, err
	}
	return tag.RowsAffected(), events, tx.Commit(ctx)
}

func (c *Cleaner) stageHistory(ctx context.Context, req Request, res *StageResult) error {
	now := c.clock().Now()
	cutoff := now.Add(-time.Duration(req.Settings.HistoryDays) * 24 * time.Hour)
	if req.DryRun {
		n, err := c.count(ctx, del{table: "alarm", cond: alarmHistoryCond, args: []any{cutoff}})
		if err != nil {
			return fmt.Errorf("alarm: %w", err)
		}
		res.add("alarm", n)
		res.note("their events go with them (not counted in a preview)")
		return c.runDeletes(ctx, true, historyDeletes(req.Settings, now), res)
	}
	deadline := time.Now().Add(c.budget())
	for {
		a, e, err := c.deleteAlarmsOnce(ctx, cutoff)
		if err != nil {
			return fmt.Errorf("alarm: %w", err)
		}
		res.add("alarm", a)
		res.add("alarm_event", e)
		if a < int64(c.batch()) {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil || !c.pause(ctx) {
			res.Unfinished = true
			res.note("alarm: time budget used up, a later run continues")
			return nil
		}
	}
	// Partitions of the event tables that are now empty are dropped: the one step here that gives disk space back.
	for _, t := range []string{"alarm_event", "event", "state_interval"} {
		if err := c.dropEmptyPartitions(ctx, t, cutoff, res); err != nil {
			return err
		}
	}
	if err := c.runDeletes(ctx, false, historyDeletes(req.Settings, now), res); err != nil {
		return err
	}
	for _, t := range []string{"event", "state_interval"} {
		if err := c.dropEmptyPartitions(ctx, t, cutoff, res); err != nil {
			return err
		}
	}
	return nil
}

func (c *Cleaner) dropEmptyPartitions(ctx context.Context, table string, before time.Time, res *StageResult) error {
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := c.limits(ctx, tx); err != nil {
		return err
	}
	n, err := retention.DropEmptyPartitionsBefore(ctx, tx, table, before)
	if err != nil {
		return fmt.Errorf("%s partitions: %w", table, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if n > 0 {
		res.note("dropped %d empty partition(s) of %s: disk space returned", n, table)
	}
	return nil
}

// ---- stage: vacuum -----------------------------------------------------------------------

type vacuumCandidate struct {
	Table      string
	Bytes      int64
	Live, Dead int64
	Deleted    int64
	Fraction   float64
}

// vacuumCandidates lists the ordinary tables that are worth rewriting: small enough, and emptied by a third or more,
// either by the stages of this episode or by what is dead in them (statistics).
func (c *Cleaner) vacuumCandidates(ctx context.Context, maxBytes int64) ([]vacuumCandidate, error) {
	rows, err := c.Pool.Query(ctx, `SELECT s.relname, pg_total_relation_size(s.relid), s.n_live_tup, s.n_dead_tup
		FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid
		WHERE c.relkind = 'r' AND NOT c.relispartition AND s.schemaname = 'public'
		  AND pg_total_relation_size(s.relid) BETWEEN $1 AND $2`, int64(minVacuumBytes), maxBytes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []vacuumCandidate
	c.mu.Lock()
	ep := make(map[string]int64, len(c.episode))
	for k, v := range c.episode {
		ep[k] = v
	}
	c.mu.Unlock()
	for rows.Next() {
		var v vacuumCandidate
		if err := rows.Scan(&v.Table, &v.Bytes, &v.Live, &v.Dead); err != nil {
			return nil, err
		}
		v.Deleted = ep[v.Table]
		gone := v.Deleted
		if v.Dead > gone {
			gone = v.Dead
		}
		if total := gone + v.Live; total > 0 {
			v.Fraction = float64(gone) / float64(total)
		}
		if v.Fraction >= minVacuumFraction {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out, rows.Err()
}

const (
	minVacuumBytes    = 16 << 20
	minVacuumFraction = 0.30
	vacuumRoomExtra   = 1 << 30
)

func (c *Cleaner) stageVacuum(ctx context.Context, req Request, res *StageResult) error {
	cands, err := c.vacuumCandidates(ctx, int64(req.Settings.VacuumMaxTableMB)<<20)
	if err != nil {
		return err
	}
	if len(cands) == 0 {
		res.note("no table is both small enough and emptied enough to be worth rewriting")
		return nil
	}
	free := int64(req.Free)
	for _, v := range cands {
		// A rewrite writes the new copy before the old file goes: it needs the table's size again, plus a margin.
		if free < 2*v.Bytes+vacuumRoomExtra {
			res.note("%s (%s): not enough free space for a copy, skipped", v.Table, Bytes(uint64(v.Bytes)))
			continue
		}
		if req.DryRun {
			res.note("%s (%s, about %.0f %% of it is free space): would be rewritten", v.Table, Bytes(uint64(v.Bytes)), v.Fraction*100)
			continue
		}
		before := v.Bytes
		if err := c.vacuumFull(ctx, v.Table); err != nil {
			res.note("%s: %s", v.Table, err.Error())
			continue
		}
		var after int64
		_ = c.Pool.QueryRow(ctx, `SELECT pg_total_relation_size($1::regclass)`, pgx.Identifier{v.Table}.Sanitize()).Scan(&after)
		if after < before {
			res.Bytes += before - after
		}
		res.note("%s: %s -> %s", v.Table, Bytes(uint64(before)), Bytes(uint64(after)))
		free -= before // the copy used space until the old file went; stay conservative within the run
	}
	return nil
}

// vacuumFull rewrites one table on a connection of its own, with a short lock timeout so it skips instead of queueing
// behind traffic.
func (c *Cleaner) vacuumFull(ctx context.Context, table string) error {
	conn, err := c.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET lock_timeout = '2s'; SET statement_timeout = '10min'`); err != nil {
		return err
	}
	defer func() {
		// The connection returns to the pool: put the limits back.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(rctx, `RESET lock_timeout; RESET statement_timeout`)
	}()
	_, err = conn.Exec(ctx, `VACUUM (FULL) `+pgx.Identifier{table}.Sanitize())
	return err
}
