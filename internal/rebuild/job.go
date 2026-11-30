package rebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
)

// Audit actions.
const (
	AuditStart  = "rebuild.start"
	AuditFinish = "rebuild.finish"
)

// Errors of Start.
var (
	// ErrBusy: another run is in progress.
	ErrBusy = errors.New("a rebuild is already running")
	// ErrNoJob: no run has this ID.
	ErrNoJob = errors.New("no such rebuild")
)

// PlanChangedError: the services a run would change are not the ones of the dry run that was confirmed.
type PlanChangedError struct{ Plan Plan }

func (e *PlanChangedError) Error() string {
	return "the plan changed since it was reviewed: review the new plan and confirm again"
}

// ConfirmError: the confirmation text is not the one the plan asks for.
type ConfirmError struct{ Want string }

func (e *ConfirmError) Error() string { return fmt.Sprintf("type %q to confirm", e.Want) }

// StartRequest starts a run.
type StartRequest struct {
	Options
	// Digest is the digest of the dry run that was reviewed.
	Digest string `json:"digest"`
	// Confirm is the confirmation text (Plan.ConfirmWith).
	Confirm string `json:"confirm"`
}

func (s *Service) stale() time.Duration {
	if s.Stale > 0 {
		return s.Stale
	}
	return 2 * time.Minute
}

func (s *Service) parallel() int {
	if s.Parallel > 0 {
		return s.Parallel
	}
	return 3
}

func (s *Service) busyWait() (every, total time.Duration) {
	every, total = s.BusyRetry, s.BusyWait
	if every <= 0 {
		every = 3 * time.Second
	}
	if total <= 0 {
		total = 3 * time.Minute
	}
	return every, total
}

func (s *Service) record(ctx context.Context, p *auth.Principal, action, target string, before, after any) {
	if s.Record != nil {
		s.Record(ctx, p, action, target, before, after)
	}
}

// stepLabels are the steps as the UI names them.
var stepLabels = []struct{ id, label string }{
	{StepSnapshot, "Save a snapshot point"},
	{StepDiscover, "Read every device again"},
	{StepSync, "Form the services of each device"},
	{StepGroup, "Form the services across devices"},
	{StepPaths, "Recompute every path"},
	{StepVerify, "Verify against a fresh computation"},
}

// Start checks the confirmation against a new dry run and starts a run in the background. The run is recorded in rebuild_job and
// in the audit log (rebuild.start, then rebuild.finish).
func (s *Service) Start(ctx context.Context, p *auth.Principal, req StartRequest) (Job, error) {
	plan, err := s.Plan(ctx, req.Options)
	if err != nil {
		return Job{}, err
	}
	if plan.Running != nil {
		return Job{}, ErrBusy
	}
	if req.Digest != plan.Digest {
		return Job{}, &PlanChangedError{Plan: plan}
	}
	if req.Confirm != plan.ConfirmWith {
		return Job{}, &ConfirmError{Want: plan.ConfirmWith}
	}
	now := s.now()
	steps := make([]Step, 0, len(stepLabels))
	for _, l := range stepLabels {
		st := Step{ID: l.id, Label: l.label, State: StepPending}
		if l.id == StepDiscover && !req.Rediscover {
			st.State, st.Detail = StepSkipped, "not asked for"
		}
		steps = append(steps, st)
	}
	sum := PlanSummary{Digest: plan.Digest, ServicesLive: plan.Services.Live, Changed: len(plan.Services.Changed),
		Created: len(plan.Services.Created), Retired: len(plan.Services.Retired), PathsNew: len(plan.Paths.New),
		ForwardsMoved: plan.Services.ForwardsMoved}
	by := "system"
	if p != nil {
		by = p.Username
	}
	opts, _ := json.Marshal(req.Options)
	sb, _ := json.Marshal(sum)
	stb, _ := json.Marshal(steps)
	var id string
	err = s.Pool.QueryRow(ctx, `INSERT INTO rebuild_job (requested_by, options, plan, state, steps, started_at, heartbeat_at)
		VALUES ($1, $2::jsonb, $3::jsonb, 'running', $4::jsonb, $5, $5) RETURNING id::text`, by, opts, sb, stb, now).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Job{}, ErrBusy
	}
	if err != nil {
		return Job{}, err
	}
	job := Job{JobSummary: JobSummary{ID: id, State: StateRunning, RequestedBy: by, Options: req.Options, StartedAt: now}, Plan: sum, Steps: steps}
	s.record(ctx, p, AuditStart, "rebuild/"+id, map[string]any{"inventory": plan.Inventory, "plan": sum},
		map[string]any{"options": req.Options, "jobId": id})
	base := s.Base
	if base == nil {
		base = context.Background()
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.run(base, p, job)
	}()
	return job, nil
}

// runner is one run in this process.
type runner struct {
	s   *Service
	id  string
	opt Options

	mu    sync.Mutex
	steps []Step
	res   Result
}

func (r *runner) set(ctx context.Context, id, state, detail string) {
	r.mu.Lock()
	now := r.s.now()
	for i := range r.steps {
		if r.steps[i].ID != id {
			continue
		}
		st := &r.steps[i]
		if state == StepRunning && st.StartedAt == nil {
			st.StartedAt = &now
		}
		if state == StepDone || state == StepFailed || state == StepSkipped {
			st.FinishedAt = &now
		}
		st.State = state
		if detail != "" || state != StepRunning {
			st.Detail = detail
		}
	}
	b, _ := json.Marshal(r.steps)
	r.mu.Unlock()
	if _, err := r.s.Pool.Exec(ctx, `UPDATE rebuild_job SET steps = $2::jsonb, heartbeat_at = $3 WHERE id = $1::uuid AND state = 'running'`,
		r.id, b, now); err != nil && ctx.Err() == nil {
		r.s.log().Warn("rebuild: progress not written", "job", r.id, "error", err.Error())
	}
}

// run executes the steps of a job. Each step commits on its own; a failed step ends the run (state failed), a stopped server ends it
// as interrupted. Nothing is resumed: a new run starts from the beginning, which every step allows (each one only brings the stored
// state in line with what is computed, and writes nothing when it already is).
func (s *Service) run(base context.Context, p *auth.Principal, job Job) {
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	r := &runner{s: s, id: job.ID, opt: job.Options, steps: append([]Step(nil), job.Steps...)} // its own copy: Start returns job to the caller
	hb := make(chan struct{})
	go func() { // heartbeat: another process marks the run interrupted when it stops
		defer close(hb)
		t := time.NewTicker(s.stale() / 4)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.Pool.Exec(ctx, `UPDATE rebuild_job SET heartbeat_at = $2 WHERE id = $1::uuid AND state = 'running'`, job.ID, s.now())
			}
		}
	}()
	err := func() (err error) {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("internal error: %v", v)
			}
		}()
		for _, st := range []struct {
			id string
			fn func(context.Context, *runner) (string, error)
		}{
			{StepSnapshot, s.stepSnapshot}, {StepDiscover, s.stepDiscover}, {StepSync, s.stepSync},
			{StepGroup, s.stepGroup}, {StepPaths, s.stepPaths}, {StepVerify, s.stepVerify},
		} {
			if st.id == StepDiscover && !r.opt.Rediscover {
				continue
			}
			r.set(ctx, st.id, StepRunning, "")
			detail, err := st.fn(ctx, r)
			var sk skipped
			if errors.As(err, &sk) {
				r.set(ctx, st.id, StepSkipped, string(sk))
				continue
			}
			if err != nil {
				r.set(context.WithoutCancel(ctx), st.id, StepFailed, shortErr(err))
				return err
			}
			r.set(ctx, st.id, StepDone, detail)
		}
		return nil
	}()
	cancel()
	<-hb
	end := context.WithoutCancel(base)
	state, msg := StateDone, ""
	switch {
	case err != nil && base.Err() != nil:
		state, msg = StateInterrupted, "the monitor stopped while the rebuild ran; nothing is resumed: run it again"
	case err != nil:
		state, msg = StateFailed, shortErr(err)
	}
	r.mu.Lock()
	res := r.res
	r.mu.Unlock()
	rb, _ := json.Marshal(res)
	if _, werr := s.Pool.Exec(end, `UPDATE rebuild_job SET state = $2, error = $3, result = $4::jsonb, finished_at = $5, heartbeat_at = $5
		WHERE id = $1::uuid AND state = 'running'`, job.ID, state, msg, rb, s.now()); werr != nil {
		s.log().Error("rebuild: the end of the run was not written", "job", job.ID, "error", werr.Error())
	}
	s.record(end, p, AuditFinish, "rebuild/"+job.ID, map[string]any{"options": job.Options, "plan": job.Plan},
		map[string]any{"state": state, "error": msg, "result": res})
	if err != nil {
		s.log().Warn("rebuild ended", "job", job.ID, "state", state, "error", err.Error())
	} else {
		s.log().Info("rebuild done", "job", job.ID, "services_created", res.ServicesCreated, "services_updated", res.ServicesUpdated,
			"services_retired", res.ServicesRetired, "paths_new", res.PathsNew, "remaining", res.Remaining)
	}
}

// skipped is returned by a step that did not apply; the text says why.
type skipped string

func (s skipped) Error() string { return string(s) }

// shortErr is an error for the UI: one line, bounded.
func shortErr(err error) string {
	m := strings.ReplaceAll(err.Error(), "\n", " ")
	if len(m) > 300 {
		m = m[:300] + "…"
	}
	return m
}

// stepSnapshot saves every live service with its members, name, anchor, identity and latest path version with the run.
func (s *Service) stepSnapshot(ctx context.Context, r *runner) (string, error) {
	snap := Snapshot{TakenAt: s.now(), Model: s.model(ctx), Services: []SnapshotService{}}
	rows, err := s.Pool.Query(ctx, `SELECT s.id::text, s.name, s.name_source, s.anchor_key, s.channel_id, s.functions, s.tags,
		s.identity_basis, s.identity_confidence, s.identity_reason, s.created_at,
		coalesce((SELECT max(version) FROM service_path p WHERE p.service_id = s.id), 0),
		coalesce((SELECT array_agg(m.entity_id::text ORDER BY m.entity_id) FROM service_member m WHERE m.service_id = s.id), '{}'),
		coalesce((SELECT array_agg(m.role ORDER BY m.entity_id) FROM service_member m WHERE m.service_id = s.id), '{}')
		FROM service s WHERE s.retired_at IS NULL ORDER BY s.id`)
	if err != nil {
		return "", err
	}
	members := 0
	for rows.Next() {
		var x SnapshotService
		var ents, roles []string
		if err := rows.Scan(&x.ID, &x.Name, &x.NameSource, &x.Anchor, &x.ChannelID, &x.Functions, &x.Tags, &x.IdentityBasis,
			&x.IdentityConfidence, &x.IdentityReason, &x.CreatedAt, &x.PathVersion, &ents, &roles); err != nil {
			rows.Close()
			return "", err
		}
		x.Members = make(map[string]string, len(ents))
		for i, e := range ents {
			x.Members[e] = roles[i]
		}
		members += len(ents)
		snap.Services = append(snap.Services, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	if _, err := s.Pool.Exec(ctx, `UPDATE rebuild_job SET snapshot = $2::jsonb WHERE id = $1::uuid`, r.id, b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d services with %d members saved", len(snap.Services), members), nil
}

type device struct{ id, name string }

// devices lists the enabled devices that are not removed, by name.
func (s *Service) devices(ctx context.Context) ([]device, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name FROM vdcm WHERE removed_at IS NULL AND enabled ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (device, error) {
		var d device
		err := row.Scan(&d.id, &d.name)
		return d, err
	})
}

// stepDiscover reads every enabled device again through the normal discovery (read-only on the device). A device that cannot be read
// is reported and its stored inventory is used; it does not fail the run.
func (s *Service) stepDiscover(ctx context.Context, r *runner) (string, error) {
	if s.Discover == nil {
		return "", skipped("this process does not run the collector role: the stored inventory is used")
	}
	devs, err := s.devices(ctx)
	if err != nil {
		return "", err
	}
	var mu sync.Mutex
	done, failed := 0, []string{}
	progress := func() string {
		d := fmt.Sprintf("%d of %d devices read", done, len(devs))
		if len(failed) > 0 {
			sort.Strings(failed)
			d += fmt.Sprintf("; %d could not be read (stored inventory used): %s", len(failed), strings.Join(failed, "; "))
		}
		return d
	}
	sem := make(chan struct{}, s.parallel())
	var wg sync.WaitGroup
	for _, d := range devs {
		wg.Add(1)
		sem <- struct{}{}
		go func(d device) {
			defer wg.Done()
			defer func() { <-sem }()
			err := s.discoverOne(ctx, d.id)
			mu.Lock()
			if err != nil {
				failed = append(failed, d.name+": "+shortErr(err))
			} else {
				done++
			}
			detail := progress()
			mu.Unlock()
			r.set(ctx, StepDiscover, StepRunning, detail)
		}(d)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	r.mu.Lock()
	r.res.Devices, r.res.Discovered, r.res.DiscoverFailed = len(devs), done, len(failed)
	r.mu.Unlock()
	return progress(), nil
}

// discoverOne runs one discovery, waiting for one that is already running on the device to end first.
func (s *Service) discoverOne(ctx context.Context, id string) error {
	every, total := s.busyWait()
	deadline := time.Now().Add(total)
	for {
		err := s.Discover(ctx, id)
		if !errors.Is(err, discovery.ErrBusy) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// syncAll runs the Syncer of every enabled device, by ID.
func (s *Service) syncAll(ctx context.Context) (created, updated, retired int, err error) {
	devs, err := s.devices(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].id < devs[j].id })
	for _, d := range devs {
		res, err := s.Syncer.Sync(ctx, d.id)
		if err != nil {
			return created, updated, retired, fmt.Errorf("services of %s: %w", d.name, err)
		}
		created, updated, retired = created+res.Created, updated+res.Updated, retired+res.Retired
	}
	return created, updated, retired, nil
}

func (s *Service) stepSync(ctx context.Context, r *runner) (string, error) {
	c, u, x, err := s.syncAll(ctx)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.res.ServicesCreated += c
	r.res.ServicesUpdated += u
	r.res.ServicesRetired += x
	r.mu.Unlock()
	return fmt.Sprintf("%d created, %d updated, %d retired", c, u, x), nil
}

// settleRounds bounds the rounds of Syncers and engine after the grouping.
const settleRounds = 3

// stepGroup forms the services across devices (the fresh round when regrouping), then lets the Syncers and the regular round settle.
func (s *Service) stepGroup(ctx context.Context, r *runner) (string, error) {
	var first correlation.ApplyResult
	var err error
	if r.opt.Regroup {
		first, err = s.Engine.RunFresh(ctx)
	} else {
		first, err = s.Engine.RunOnce(ctx, true)
	}
	if err != nil {
		return "", err
	}
	c, u, x, fw := first.ServicesCreated, first.ServicesUpdated, first.ServicesRetired, first.ForwardsMoved
	settled := false
	for i := 0; i < settleRounds && !settled; i++ {
		sc, su, sx, err := s.syncAll(ctx)
		if err != nil {
			return "", err
		}
		res, err := s.Engine.RunOnce(ctx, true)
		if err != nil {
			return "", err
		}
		c, u, x, fw = c+sc+res.ServicesCreated, u+su+res.ServicesUpdated, x+sx+res.ServicesRetired, fw+res.ForwardsMoved
		settled = sc+su+sx == 0 && !res.Changed()
	}
	r.mu.Lock()
	r.res.ServicesCreated += c
	r.res.ServicesUpdated += u
	r.res.ServicesRetired += x
	r.res.ForwardsMoved += fw
	r.res.Settled = settled
	r.mu.Unlock()
	d := fmt.Sprintf("%d created, %d updated, %d retired, %d masks/silences/windows forwarded", c, u, x, fw)
	if !settled {
		d += "; the engines still changed something in the last round (see the verify step)"
	}
	return d, nil
}

func (s *Service) stepPaths(ctx context.Context, r *runner) (string, error) {
	res, err := s.Paths.Refresh(ctx, nil)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.res.PathsNew, r.res.PathsUnchanged = res.Created, res.Unchanged
	r.mu.Unlock()
	return fmt.Sprintf("%d services: %d new versions, %d unchanged, %d without stages", res.Services, res.Created, res.Unchanged, res.Empty), nil
}

// stepVerify runs the grouping step again as a trial (fresh when regrouping) and counts the services it would still create, change or
// retire: 0 means the installation now holds what a fresh computation of the stored inventory gives.
func (s *Service) stepVerify(ctx context.Context, r *runner) (string, error) {
	n, err := s.Remaining(ctx, r.opt.Regroup)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.res.Remaining = n
	r.mu.Unlock()
	if n == 0 {
		return "the services are what a fresh computation of the stored inventory gives", nil
	}
	return fmt.Sprintf("%d services would still change (the inventory changed during the run, or two writers disagree): run again or report it", n), nil
}

// Remaining is the number of services the grouping step (fresh when regroup is set) would create, update or retire now, computed in a
// transaction that is rolled back.
func (s *Service) Remaining(ctx context.Context, regroup bool) (int, error) {
	n := 0
	err := s.trial(ctx, regroup, func(_ pgx.Tx, res correlation.ApplyResult, _ correlation.Snapshot) error {
		n = res.ServicesCreated + res.ServicesUpdated + res.ServicesRetired
		return nil
	})
	return n, err
}

// markStale marks the runs whose process stopped (no heartbeat within Stale) as interrupted, with their running step failed.
func (s *Service) markStale(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, steps FROM rebuild_job WHERE state = 'running' AND heartbeat_at < $1`, s.now().Add(-s.stale()))
	if err != nil {
		return err
	}
	type row struct {
		id    string
		steps []Step
	}
	var stale []row
	for rows.Next() {
		var x row
		var b []byte
		if err := rows.Scan(&x.id, &b); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal(b, &x.steps)
		stale = append(stale, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := s.now()
	for _, x := range stale {
		for i := range x.steps {
			if x.steps[i].State == StepRunning {
				x.steps[i].State, x.steps[i].Detail, x.steps[i].FinishedAt = StepFailed, "interrupted", &now
			}
		}
		b, _ := json.Marshal(x.steps)
		if _, err := s.Pool.Exec(ctx, `UPDATE rebuild_job SET state = 'interrupted', steps = $2::jsonb, finished_at = $3,
			error = 'the monitor stopped while the rebuild ran (no heartbeat); nothing is resumed: run it again'
			WHERE id = $1::uuid AND state = 'running'`, x.id, b, now); err != nil {
			return err
		}
		s.log().Warn("rebuild: a run whose process stopped is marked interrupted", "job", x.id)
	}
	return nil
}

// runningJob is the run in progress, nil when none is.
func (s *Service) runningJob(ctx context.Context) (*JobSummary, error) {
	list, err := s.list(ctx, `WHERE state = 'running'`, 1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// List returns the most recent runs, newest first.
func (s *Service) List(ctx context.Context, limit int) ([]JobSummary, error) {
	if err := s.markStale(ctx); err != nil {
		return nil, err
	}
	return s.list(ctx, "", limit)
}

func (s *Service) list(ctx context.Context, where string, limit int) ([]JobSummary, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, state, requested_by, options, started_at, finished_at, error FROM rebuild_job `+where+
		` ORDER BY started_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (JobSummary, error) {
		var j JobSummary
		var opts []byte
		err := row.Scan(&j.ID, &j.State, &j.RequestedBy, &opts, &j.StartedAt, &j.FinishedAt, &j.Error)
		_ = json.Unmarshal(opts, &j.Options)
		return j, err
	})
}

// Get returns one run.
func (s *Service) Get(ctx context.Context, id string) (Job, error) {
	if err := s.markStale(ctx); err != nil {
		return Job{}, err
	}
	var j Job
	var opts, plan, steps, res []byte
	err := s.Pool.QueryRow(ctx, `SELECT id::text, state, requested_by, options, started_at, finished_at, error, plan, steps, result,
		snapshot IS NOT NULL FROM rebuild_job WHERE id = $1::uuid`, id).
		Scan(&j.ID, &j.State, &j.RequestedBy, &opts, &j.StartedAt, &j.FinishedAt, &j.Error, &plan, &steps, &res, &j.HasSnapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNoJob
	}
	if err != nil {
		return Job{}, err
	}
	_ = json.Unmarshal(opts, &j.Options)
	_ = json.Unmarshal(plan, &j.Plan)
	_ = json.Unmarshal(steps, &j.Steps)
	if j.Steps == nil {
		j.Steps = []Step{}
	}
	if len(res) > 0 && string(res) != "null" {
		j.Result = &Result{}
		_ = json.Unmarshal(res, j.Result)
	}
	return j, nil
}

// SnapshotOf returns the snapshot point of a run as stored (JSON).
func (s *Service) SnapshotOf(ctx context.Context, id string) ([]byte, error) {
	var b []byte
	err := s.Pool.QueryRow(ctx, `SELECT snapshot FROM rebuild_job WHERE id = $1::uuid AND snapshot IS NOT NULL`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoJob
	}
	return b, err
}
