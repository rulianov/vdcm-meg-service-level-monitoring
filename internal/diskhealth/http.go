package diskhealth

import (
	"context"
	"errors"
	"net/http"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves the disk space endpoints.
//
//	GET  /api/v1/system/storage           viewer    disks, what PostgreSQL and VictoriaMetrics take, growth and estimate
//	GET  /api/v1/admin/storage/settings   engineer  thresholds and cleanup settings, with the ETag
//	PUT  /api/v1/admin/storage/settings   admin     change them (If-Match)
//	GET  /api/v1/admin/storage/cleanup    engineer  the stages and the history of the actions
//	POST /api/v1/admin/storage/cleanup    engineer  a preview ({"dryRun": true}); an administrator for a real run
type Handlers struct {
	Auth    Authorizer
	Service *Service
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/system/storage", h.Auth.Require(auth.RoleViewer, h.getStorage))
	mux.Handle("GET /api/v1/admin/storage/settings", h.Auth.Require(auth.RoleEngineer, h.getSettings))
	mux.Handle("PUT /api/v1/admin/storage/settings", h.Auth.Require(auth.RoleAdmin, h.putSettings))
	mux.Handle("GET /api/v1/admin/storage/cleanup", h.Auth.Require(auth.RoleEngineer, h.getCleanup))
	mux.Handle("POST /api/v1/admin/storage/cleanup", h.Auth.Require(auth.RoleEngineer, h.postCleanup))
}

// AlarmState is an open disk alarm as the alarm table has it.
type AlarmState struct {
	Name     string    `json:"name"`
	Severity string    `json:"severity"`
	Subject  string    `json:"subject"`
	OpenedAt time.Time `json:"openedAt"`
	State    string    `json:"state"`
}

// IssueView is a health issue.
type IssueView struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// CleanupSummary is the cleanup state in the storage report.
type CleanupSummary struct {
	Enabled bool    `json:"enabled"`
	DryRun  bool    `json:"dryRun"`
	Last    *Action `json:"last"`
}

// Report is the answer of GET /system/storage.
type Report struct {
	CheckedAt time.Time `json:"checkedAt"`
	// Source is "sampler" (the monitor's own one-minute loop) or "on-demand" (measured for this request).
	Source string `json:"source"`
	// Level is the state of the worst disk: ok, low or critical.
	Level           string       `json:"level"`
	Disks           []Disk       `json:"disks"`
	Postgres        PGSizes      `json:"postgres"`
	VictoriaMetrics VMSizes      `json:"victoriametrics"`
	Unmeasured      []Unmeasured `json:"unmeasured"`
	Thresholds      Thresholds   `json:"thresholds"`
	// ClearMarginPercent is the hysteresis in percentage points: a level ends only that far above its threshold.
	ClearMarginPercent float64 `json:"clearMarginPercent"`
	// Alarms are the disk alarms that are open now, read from the alarm table.
	Alarms []AlarmState `json:"alarms"`
	Issues []IssueView  `json:"issues"`
	// SampleSeconds is how often the disks are measured.
	SampleSeconds int            `json:"sampleSeconds"`
	Cleanup       CleanupSummary `json:"cleanup"`
	Notices       []string       `json:"notices"`
}

// Report builds the storage report.
func (s *Service) Report(ctx context.Context) Report {
	snap, v, set, fromLoop := s.Current(ctx)
	fcs := s.forecasts(ctx, snap)
	disks := make([]Disk, len(snap.Disks))
	copy(disks, snap.Disks)
	for i := range disks {
		disks[i].Forecast = fcs[disks[i].ID]
		if disks[i].Volumes == nil {
			disks[i].Volumes = []string{}
		}
		if disks[i].Components == nil {
			disks[i].Components = []Slice{}
		}
		if f := disks[i].Forecast; f != nil && f.Windows == nil {
			f.Windows = []Growth{}
		}
	}
	r := Report{
		CheckedAt: snap.At, Source: "on-demand", Level: v.Level.String(), Disks: disks, Postgres: snap.Postgres, VictoriaMetrics: snap.VM,
		Unmeasured: snap.Unmeasured, Thresholds: set.Thresholds, ClearMarginPercent: ClearMarginPercent, SampleSeconds: int(SampleInterval / time.Second),
		Alarms: []AlarmState{}, Issues: []IssueView{}, Notices: []string{},
		Cleanup: CleanupSummary{Enabled: set.Cleanup.Enabled, DryRun: set.Cleanup.DryRun},
	}
	if r.Disks == nil {
		r.Disks = []Disk{}
	}
	if r.Unmeasured == nil {
		r.Unmeasured = []Unmeasured{}
	}
	if r.Postgres.TopTables == nil {
		r.Postgres.TopTables = []TableSize{}
	}
	if fromLoop {
		r.Source = "sampler"
	}
	for _, is := range s.Issues(ctx) {
		r.Issues = append(r.Issues, IssueView(is))
	}
	if snap.VM.ReadOnly {
		r.Notices = append(r.Notices, "VictoriaMetrics has put itself into read-only mode because its disk is almost full: it refuses new data until space is freed.")
	}
	if !snap.Postgres.WALKnown && snap.Postgres.Reachable {
		r.Notices = append(r.Notices, "The size of the PostgreSQL write-ahead log cannot be read with this database role, so it is not included in the PostgreSQL figure.")
	}
	if !fromLoop {
		r.Notices = append(r.Notices, "The alarm state follows the thresholds at this moment only: the sampling loop (engine role) does not run in this process.")
	}
	if s.Pool != nil {
		r.Alarms = s.openAlarms(ctx)
	}
	if s.Cleaner != nil && s.Cleaner.Pool != nil {
		if acts, err := s.Cleaner.Actions(ctx, 1); err == nil && len(acts) > 0 {
			r.Cleanup.Last = &acts[0]
		}
	}
	return r
}

func (s *Service) openAlarms(ctx context.Context) []AlarmState {
	out := []AlarmState{}
	rows, err := s.Pool.Query(ctx, `SELECT name, severity, subject, opened_at, state FROM alarm
		WHERE vdcm_id = $1::uuid AND origin = 'monitor' AND state <> 'cleared' AND starts_with(identity_key, 'sys|') ORDER BY opened_at`, SystemVDCMID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var a AlarmState
		if rows.Scan(&a.Name, &a.Severity, &a.Subject, &a.OpenedAt, &a.State) == nil {
			out = append(out, a)
		}
	}
	return out
}

func (h *Handlers) getStorage(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, h.Service.Report(r.Context()))
}

// ---- settings ---------------------------------------------------------------------------

func (h *Handlers) settingsBody(ctx context.Context) (map[string]any, string, error) {
	set, meta, err := h.Service.Settings.Get(ctx)
	if err != nil {
		return nil, "", err
	}
	stages := make([]map[string]any, 0, len(stageInfos))
	for _, st := range stageInfos {
		stages = append(stages, map[string]any{"id": st.ID, "title": st.Title, "description": st.Description, "keeps": st.Keeps, "effect": st.Effect,
			"defaultOn": st.DefaultOn, "enabled": set.Cleanup.Stages[st.ID]})
	}
	etag := ETag(set)
	return map[string]any{"settings": set, "meta": meta, "etag": etag, "defaults": DefaultSettings(), "bounds": SettingBounds, "stages": stages,
		"sampleSeconds": int(SampleInterval / time.Second), "clearMarginPercent": ClearMarginPercent}, etag, nil
}

func (h *Handlers) getSettings(w http.ResponseWriter, r *http.Request) {
	b, etag, err := h.settingsBody(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the disk settings")
		return
	}
	w.Header().Set("ETag", etag)
	httpx.WriteJSON(w, http.StatusOK, b)
}

func (h *Handlers) putSettings(w http.ResponseWriter, r *http.Request) {
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the settings you edited")
		return
	}
	var req Settings
	if !httpx.Decode(w, r, &req) {
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	before, after, err := h.Service.Settings.Put(r.Context(), match, req, actor)
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		fes := make([]httpx.FieldError, len(ve.Fields))
		for i, f := range ve.Fields {
			fes[i] = httpx.FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
		}
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request", fes...)
		return
	case errors.Is(err, ErrPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the disk settings")
		return
	}
	h.Auth.Audit(r.Context(), p, "disk.settings.update", SettingsKey, before, after)
	b, etag, err := h.settingsBody(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the disk settings")
		return
	}
	w.Header().Set("ETag", etag)
	httpx.WriteJSON(w, http.StatusOK, b)
}

// ---- cleanup ----------------------------------------------------------------------------

func (h *Handlers) getCleanup(w http.ResponseWriter, r *http.Request) {
	set, _, err := h.Service.Settings.Get(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the disk settings")
		return
	}
	acts := []Action{}
	if h.Service.Cleaner != nil && h.Service.Cleaner.Pool != nil {
		if acts, err = h.Service.Cleaner.Actions(r.Context(), 50); err != nil {
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the cleanup history")
			return
		}
	}
	stages := make([]map[string]any, 0, len(stageInfos))
	for _, st := range stageInfos {
		stages = append(stages, map[string]any{"id": st.ID, "title": st.Title, "description": st.Description, "keeps": st.Keeps, "effect": st.Effect,
			"defaultOn": st.DefaultOn, "enabled": set.Cleanup.Stages[st.ID]})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": set.Cleanup.Enabled, "dryRun": set.Cleanup.DryRun, "stages": stages, "actions": acts})
}

type cleanupReq struct {
	Stage string `json:"stage"`
	// DryRun is required: a request that forgets it must not delete anything.
	DryRun *bool `json:"dryRun"`
}

func (h *Handlers) postCleanup(w http.ResponseWriter, r *http.Request) {
	var req cleanupReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if _, ok := stageByID(req.Stage); !ok {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request", httpx.FieldError{Field: "stage", Code: "unknown", Message: "no such cleanup stage"})
		return
	}
	if req.DryRun == nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request", httpx.FieldError{Field: "dryRun", Code: "required", Message: "say whether this is a preview (true) or a real run (false)"})
		return
	}
	p := auth.PrincipalFrom(r.Context())
	if !*req.DryRun && (p == nil || !p.Role.AtLeast(auth.RoleAdmin)) {
		httpx.WriteProblem(w, r, http.StatusForbidden, "a real cleanup needs the administrator role; a preview is open to engineers")
		return
	}
	c := h.Service.Cleaner
	if c == nil || c.Pool == nil {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "the cleanup is not available in this process")
		return
	}
	set, _, err := h.Service.Settings.Get(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the disk settings")
		return
	}
	snap, v, _, _ := h.Service.Current(r.Context())
	var free uint64
	who := "system"
	if p != nil {
		who = p.Username
	}
	reason := "requested by " + who
	if v.Worst != nil {
		free = v.Worst.FreeBytes
		reason += "; " + Subject(*v.Worst)
	} else if len(snap.Disks) > 0 {
		free = snap.Disks[0].FreeBytes
	}
	run, err := c.Begin(r.Context(), Request{Stage: req.Stage, DryRun: *req.DryRun, Trigger: "manual", Principal: p, Reason: reason, Free: free, Settings: set.Cleanup})
	switch {
	case errors.Is(err, ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not start the cleanup")
		return
	}
	if *req.DryRun {
		// A preview only counts: it answers within the request.
		httpx.WriteJSON(w, http.StatusOK, run.Execute(r.Context()))
		return
	}
	// A real run can take minutes and must not depend on the browser staying connected.
	go run.Execute(context.Background())
	httpx.WriteJSON(w, http.StatusAccepted, run.Action())
}
