package retention

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves /api/v1/admin/retention and /api/v1/admin/purge. Every
// route needs the admin role.
type Handlers struct {
	Auth     Authorizer
	Settings *SettingsStore
	Job      *Job
	Purge    *PurgeService
	// TSDBURL is the metrics store, for its effective retention.
	TSDBURL string
	HTTP    *http.Client
	Clock   clock.Clock

	mu    sync.Mutex
	jobs  map[string]*purgeJob
	order []string
}

type purgeJob struct {
	ID         string     `json:"jobId"`
	State      string     `json:"state"` // running, done, failed
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	By         string     `json:"by"`
	Scope      Resolved   `json:"scope"`
	Outcome    *Outcome   `json:"outcome"`
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/retention", h.Auth.Require(auth.RoleAdmin, h.getRetention))
	mux.Handle("PUT /api/v1/admin/retention", h.Auth.Require(auth.RoleAdmin, h.putRetention))
	mux.Handle("POST /api/v1/admin/retention/run", h.Auth.Require(auth.RoleAdmin, h.runRetention))
	mux.Handle("POST /api/v1/admin/purge", h.Auth.Require(auth.RoleAdmin, h.purge))
	mux.Handle("GET /api/v1/admin/purge/{id}", h.Auth.Require(auth.RoleAdmin, h.getPurge))
}

func (h *Handlers) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return time.Now()
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

func validation(w http.ResponseWriter, r *http.Request, ve *ValidationError) {
	fes := make([]httpx.FieldError, len(ve.Fields))
	for i, f := range ve.Fields {
		fes[i] = httpx.FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
	}
	httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request", fes...)
}

// ---- retention -----------------------------------------------------------------

// VMBody is the metrics store's retention with the explanation the UI shows.
type VMBody struct {
	VMInfo
	// Flag and DeployVariable say where the value is set; the monitor only reads it.
	Flag           string `json:"flag"`
	DeployVariable string `json:"deployVariable"`
	Explanation    string `json:"explanation"`
}

const vmExplanation = "Metrics are kept by VictoriaMetrics, which drops data older than its -retentionPeriod. " +
	"The monitor cannot trim metrics by age or change this value. Set VM_RETENTION in the deployment " +
	"(deploy/compose/.env) and restart VictoriaMetrics to change it. A bare number is months; 90d, 26w and 1y also work."

func (h *Handlers) body(ctx context.Context) (map[string]any, error) {
	items, err := h.Settings.List(ctx)
	if err != nil {
		return nil, err
	}
	runs, err := h.Job.Runs(ctx, 5)
	if err != nil {
		return nil, err
	}
	var last *Run
	running := false
	for i := range runs {
		if runs[i].Status == "running" {
			running = true
		}
		if last == nil && runs[i].Status != "running" {
			last = &runs[i]
		}
	}
	return map[string]any{
		"items":   items,
		"etag":    ETag(items),
		"lastRun": last,
		"running": running,
		"runs":    runs,
		"victoriaMetrics": VMBody{VMInfo: FetchVMInfo(ctx, h.HTTP, h.TSDBURL), Flag: "-retentionPeriod",
			DeployVariable: "VM_RETENTION", Explanation: vmExplanation},
		"scheduleEveryHours": int(orDefault(h.Job.Every, DefaultEvery) / time.Hour),
	}, nil
}

func (h *Handlers) getRetention(w http.ResponseWriter, r *http.Request) {
	b, err := h.body(r.Context())
	if err != nil {
		h.fail(w, r, "read the retention settings")
		return
	}
	w.Header().Set("ETag", b["etag"].(string))
	httpx.WriteJSON(w, http.StatusOK, b)
}

type putRetentionReq struct {
	Items []Change `json:"items"`
}

func (h *Handlers) putRetention(w http.ResponseWriter, r *http.Request) {
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the settings you edited")
		return
	}
	var req putRetentionReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	actor := "system"
	p := auth.PrincipalFrom(r.Context())
	if p != nil {
		actor = p.Username
	}
	before, after, err := h.Settings.Update(r.Context(), match, req.Items, actor, h.now())
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		validation(w, r, ve)
		return
	case errors.Is(err, ErrPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		h.fail(w, r, "store the retention settings")
		return
	}
	days := func(items []Setting) map[string]int {
		m := map[string]int{}
		for _, it := range items {
			m[it.Key] = it.Days
		}
		return m
	}
	h.Auth.Audit(r.Context(), p, "retention.update", "retention_setting", days(before), days(after))
	b, err := h.body(r.Context())
	if err != nil {
		h.fail(w, r, "read the retention settings")
		return
	}
	w.Header().Set("ETag", b["etag"].(string))
	httpx.WriteJSON(w, http.StatusOK, b)
}

func (h *Handlers) runRetention(w http.ResponseWriter, r *http.Request) {
	actor := "system"
	p := auth.PrincipalFrom(r.Context())
	if p != nil {
		actor = p.Username
	}
	id, err := h.Job.Start(r.Context(), TriggerAPI, actor)
	switch {
	case errors.Is(err, ErrRunning):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
		return
	case err != nil:
		h.fail(w, r, "start the retention run")
		return
	}
	h.Auth.Audit(r.Context(), p, "retention.run", "retention_run/"+strconv.FormatInt(id, 10), nil, map[string]any{"trigger": TriggerAPI})
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"runId": id})
}

// ---- purge ---------------------------------------------------------------------

type purgeReq struct {
	Scope          ScopeRequest `json:"scope"`
	IncludeMetrics *bool        `json:"includeMetrics"`
	// DryRun defaults to true: nothing is removed unless it is false.
	DryRun  *bool  `json:"dryRun"`
	Confirm string `json:"confirm"`
}

func (h *Handlers) purge(w http.ResponseWriter, r *http.Request) {
	var req purgeReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	metrics := req.IncludeMetrics == nil || *req.IncludeMetrics
	dry := req.DryRun == nil || *req.DryRun

	res, err := h.Purge.Resolve(r.Context(), req.Scope)
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		validation(w, r, ve)
		return
	case err != nil:
		h.fail(w, r, "resolve the purge scope")
		return
	}
	if dry {
		plan, err := h.Purge.Plan(r.Context(), res, metrics)
		if err != nil {
			h.fail(w, r, "plan the purge")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"dryRun": true, "plan": plan})
		return
	}
	// The scope was resolved again just now, with the merged services as they are at this moment. Refuse when it is
	// not exactly what the user was shown: a purge never deletes more or less than its preview listed.
	if needsDigest(res.Kind) {
		switch {
		case req.Scope.ExpectDigest == "":
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "preview the purge first: send scope.expectDigest from the plan",
				httpx.FieldError{Field: "scope.expectDigest", Code: "required", Message: "the digest of the plan that was reviewed"})
			return
		case req.Scope.ExpectDigest != res.Digest:
			httpx.WriteProblem(w, r, http.StatusConflict, "the services this purge covers changed since the preview; nothing was removed. Review the new plan and confirm again",
				httpx.FieldError{Field: "scope.expectDigest", Code: "stale", Message: "the services of the purge are not the ones that were previewed"})
			return
		}
	}
	if req.Confirm != res.ConfirmWith() {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "confirmation does not match",
			httpx.FieldError{Field: "confirm", Code: "mismatch", Message: "type exactly: " + res.ConfirmWith()})
		return
	}

	h.mu.Lock()
	for _, j := range h.jobs {
		if j.State == "running" {
			h.mu.Unlock()
			httpx.WriteProblem(w, r, http.StatusConflict, "another purge is still running")
			return
		}
	}
	job := &purgeJob{ID: newID(), State: "running", StartedAt: h.now(), Scope: res}
	p := auth.PrincipalFrom(r.Context())
	if p != nil {
		job.By = p.Username
	}
	if h.jobs == nil {
		h.jobs = map[string]*purgeJob{}
	}
	h.jobs[job.ID] = job
	h.order = append(h.order, job.ID)
	for len(h.order) > 20 { // keep the last few
		delete(h.jobs, h.order[0])
		h.order = h.order[1:]
	}
	h.mu.Unlock()

	h.Auth.Audit(r.Context(), p, "admin.purge.start", "purge/"+job.ID, nil, auditScope(res, metrics))
	go h.runPurge(job, p, res, metrics)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"dryRun": false, "jobId": job.ID, "state": job.State, "scope": res})
}

func auditScope(res Resolved, metrics bool) map[string]any {
	ids := make([]string, 0, len(res.Services))
	for i, s := range res.Services {
		if i >= 100 {
			break
		}
		ids = append(ids, s.ID)
	}
	requested := make([]string, len(res.Requested))
	for i, r := range res.Requested {
		requested[i] = r.ID
	}
	return map[string]any{"kind": res.Kind, "serviceCount": res.Count, "serviceIds": ids, "requestedIds": requested, "digest": res.Digest, "includeMetrics": metrics}
}

func (h *Handlers) runPurge(job *purgeJob, p *auth.Principal, res Resolved, metrics bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	out := h.Purge.Execute(ctx, res, metrics)
	now := h.now()
	h.mu.Lock()
	job.Outcome, job.FinishedAt = &out, &now
	job.State = "done"
	if out.Failed {
		job.State = "failed"
	}
	h.mu.Unlock()
	deleted := map[string]int64{}
	for _, t := range out.Tables {
		if t.Deleted > 0 || t.Error != "" {
			deleted[t.Key] = t.Deleted
		}
	}
	h.Auth.Audit(ctx, p, "admin.purge.result", "purge/"+job.ID, nil, map[string]any{
		"state": job.State, "deleted": deleted, "metrics": out.Metrics})
}

func (h *Handlers) getPurge(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	j, ok := h.jobs[r.PathValue("id")]
	var cp purgeJob
	if ok {
		cp = *j
	}
	h.mu.Unlock()
	if !ok {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such purge job (jobs are kept in memory until the monitor restarts)")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cp)
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
