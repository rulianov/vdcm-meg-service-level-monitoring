package metrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// The setting "metrics" (docs/API_SPEC.md §8.3): one app_setting row with the custom metrics and the charts hidden by
// default. Engineers read it, an administrator replaces it.

const customKey = "metrics"

// ErrCustomPrecondition means the setting changed since the caller read it.
var ErrCustomPrecondition = errors.New("the custom metrics changed since you read them")

// CustomMeta says who changed the setting and when.
type CustomMeta struct {
	UpdatedAt *time.Time `json:"updatedAt"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

// CustomPersist is where the setting is kept: *CustomStore (app_setting) in the product, a fake in the tests.
type CustomPersist interface {
	Get(ctx context.Context) (CustomSetting, CustomMeta, error)
	Put(ctx context.Context, ifMatch string, next CustomSetting, by string) (CustomSetting, error)
}

// CustomStore reads and writes the setting in app_setting.
type CustomStore struct{ Pool *pgxpool.Pool }

func normalise(s CustomSetting) CustomSetting {
	s.Version = 1
	if s.Metrics == nil {
		s.Metrics = []CustomMetric{}
	}
	if s.DefaultHidden == nil {
		s.DefaultHidden = []string{}
	}
	return s
}

// CustomETag identifies a value of the setting.
func CustomETag(s CustomSetting) string {
	b, _ := json.Marshal(normalise(s))
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:16] + `"`
}

func decodeCustom(raw []byte) CustomSetting {
	var v CustomSetting
	if json.Unmarshal(raw, &v) != nil {
		return normalise(CustomSetting{}) // a hand-edited row that is not JSON counts as no setting
	}
	return normalise(v)
}

// Get returns the setting; with no row, the empty one.
func (s *CustomStore) Get(ctx context.Context) (CustomSetting, CustomMeta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, customKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return normalise(CustomSetting{}), CustomMeta{}, nil
	}
	if err != nil {
		return CustomSetting{}, CustomMeta{}, err
	}
	return decodeCustom(raw), CustomMeta{UpdatedAt: &at, UpdatedBy: by}, nil
}

// Put stores the setting when ifMatch is "" or the ETag of the one in force. It returns the setting before. An advisory
// lock serialises two writers, so the check and the write cannot interleave.
func (s *CustomStore) Put(ctx context.Context, ifMatch string, next CustomSetting, by string) (CustomSetting, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return CustomSetting{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, customKey); err != nil {
		return CustomSetting{}, err
	}
	before := normalise(CustomSetting{})
	var raw []byte
	switch err := tx.QueryRow(ctx, `SELECT value FROM app_setting WHERE key = $1`, customKey).Scan(&raw); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return CustomSetting{}, err
	default:
		before = decodeCustom(raw)
	}
	if ifMatch != "" && CustomETag(before) != ifMatch {
		return before, ErrCustomPrecondition
	}
	b, _ := json.Marshal(normalise(next))
	if _, err := tx.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, customKey, b, by); err != nil {
		return CustomSetting{}, err
	}
	return before, tx.Commit(ctx)
}

// Load reads the setting and applies it to the runtime unless it is the one already applied (etag). It is what the
// background refresh calls, so that a save on another process reaches this one.
func (c *Custom) Load(ctx context.Context, st CustomPersist, appliedETag *string) error {
	v, _, err := st.Get(ctx)
	if err != nil {
		return err
	}
	if tag := CustomETag(v); tag != *appliedETag {
		c.Apply(v)
		*appliedETag = tag
	}
	return nil
}

// Run applies the stored setting now and then every interval until ctx ends. A failed read keeps the catalogue in force.
func (c *Custom) Run(ctx context.Context, st CustomPersist, every time.Duration) {
	var applied string
	read := func() {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := c.Load(rctx, st, &applied); err != nil && ctx.Err() == nil {
			c.log.Warn("reading the custom metrics", "error", err.Error())
		}
	}
	read()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			read()
		}
	}
}

// PreviewSeries asks the store how many series one block gets from a metric (the most, over everything stored). known is
// false when the store cannot say (not configured, did not answer); nothing is then refused.
func (s *Service) PreviewSeries(ctx context.Context, m *Metric) (n int, known bool) {
	if s == nil || s.Store == nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rs, err := s.Store.Query(ctx, m.PreviewExpr(), s.clock().Now())
	if err != nil {
		s.log().Warn("previewing a custom metric", "metric", m.Key, "error", err.Error())
		return 0, false
	}
	for _, r := range rs {
		n = max(n, int(r.Point.V))
	}
	return n, true
}

// CustomAuth is the part of auth.Service the handlers use.
type CustomAuth interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// CustomHandlers serves /api/v1/settings/metrics.
type CustomHandlers struct {
	Auth    CustomAuth
	Store   CustomPersist
	Runtime *Custom
	// Service answers the preview (its time-series store).
	Service *Service
}

// Register mounts the routes.
func (h *CustomHandlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/settings/metrics", h.Auth.Require(auth.RoleEngineer, h.get))
	mux.Handle("PUT /api/v1/settings/metrics", h.Auth.Require(auth.RoleAdmin, h.put))
	mux.Handle("GET /api/v1/settings/metrics/families", h.Auth.Require(auth.RoleEngineer, h.families))
	mux.Handle("POST /api/v1/settings/metrics/preview", h.Auth.Require(auth.RoleAdmin, h.preview))
}

// CustomLimits tell the form how far it can go.
type CustomLimits struct {
	Metrics             int `json:"metrics"`
	Matchers            int `json:"matchers"`
	Labels              int `json:"labels"`
	SeriesPerSubject    int `json:"seriesPerSubject"`
	DefaultHiddenCharts int `json:"defaultHidden"`
}

var customLimits = CustomLimits{MaxCustomMetrics, MaxCustomMatchers, MaxCustomLabels, MaxSeriesPerSubject, MaxDefaultHidden}

type customBody struct {
	CustomSetting
	CustomMeta
	// Skipped are stored rows that do not validate (the inventory or the catalogue changed under them): they are not in
	// the Explorer until fixed or removed.
	Skipped []CustomError `json:"skipped"`
	ETag    string        `json:"etag"`
	Limits  CustomLimits  `json:"limits"`
}

func (h *CustomHandlers) respond(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.Get(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	etag := CustomETag(v)
	w.Header().Set("ETag", etag)
	skipped := h.Runtime.env.validate(v)
	if skipped == nil {
		skipped = []CustomError{}
	}
	httpx.WriteJSON(w, http.StatusOK, customBody{CustomSetting: v, CustomMeta: m, Skipped: skipped, ETag: etag, Limits: customLimits})
}

func (h *CustomHandlers) get(w http.ResponseWriter, r *http.Request) { h.respond(w, r) }

func fieldErrors(errs []CustomError) []httpx.FieldError {
	out := make([]httpx.FieldError, len(errs))
	for i, e := range errs {
		f := e.Field
		if e.Index >= 0 {
			f = fmt.Sprintf("metrics[%d].%s", e.Index, e.Field)
		}
		out[i] = httpx.FieldError{Field: f, Code: "invalid", Message: e.Message}
	}
	return out
}

// customPut is the body of the PUT. A part that is left out keeps its stored value, so the two blocks of the admin page
// can be saved on their own.
type customPut struct {
	Version       int             `json:"version"`
	Metrics       *[]CustomMetric `json:"metrics"`
	DefaultHidden *[]string       `json:"defaultHidden"`
}

func (h *CustomHandlers) put(w http.ResponseWriter, r *http.Request) {
	var body customPut
	if !httpx.Decode(w, r, &body) {
		return
	}
	before, _, err := h.Store.Get(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	req := normalise(CustomSetting{Version: body.Version, Metrics: before.Metrics, DefaultHidden: before.DefaultHidden})
	if body.Metrics != nil {
		req.Metrics = *body.Metrics
	}
	if body.DefaultHidden != nil {
		req.DefaultHidden = *body.DefaultHidden
	}
	if body.Version != 0 {
		req.Version = body.Version
	}
	if errs := h.Runtime.env.validate(req); len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "some custom metrics are not valid", fieldErrors(errs)...)
		return
	}
	req.DefaultHidden, _ = cleanHidden(req.DefaultHidden)
	// A new or changed metric must not return too many series for one block.
	old := map[string]CustomMetric{}
	for _, m := range before.Metrics {
		old[m.ID] = m
	}
	var big []CustomError
	for i, c := range req.Metrics {
		if prev, ok := old[c.ID]; ok && reflect.DeepEqual(prev, c) {
			continue
		}
		m, _, cerr := h.Runtime.env.build(c, i)
		if cerr != nil {
			continue
		}
		if n, known := h.Service.PreviewSeries(r.Context(), m); known && n > MaxSeriesPerSubject {
			big = append(big, CustomError{Index: i, ID: c.ID, Field: "labels", Message: SeriesLimitMessage(n)})
		}
	}
	if len(big) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "a custom metric returns too many series", fieldErrors(big)...)
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	prev, err := h.Store.Put(r.Context(), r.Header.Get("If-Match"), req, actor)
	switch {
	case errors.Is(err, ErrCustomPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.Runtime.Apply(req)
	h.Auth.Audit(r.Context(), p, "settings.metrics.update", "app_setting:metrics", prev, normalise(req))
	h.respond(w, r)
}

type scopeEntry struct {
	ID       string       `json:"id"`
	Title    string       `json:"title"`
	Sections []SectionRef `json:"sections"`
}

func (h *CustomHandlers) families(w http.ResponseWriter, r *http.Request) {
	env := h.Runtime.env
	elig := env.eligibleSections()
	scopes := make([]scopeEntry, 0, len(scopeDefs))
	for _, sc := range scopeDefs {
		scopes = append(scopes, scopeEntry{ID: sc.ID, Title: sc.Title, Sections: elig[sc.ID]})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"families": env.fams.Entries(env.base), "scopes": scopes, "limits": customLimits})
}

type previewAnswer struct {
	// Series is the most series one block (or device) gets from the metric; Known is false when the store could not say.
	Series int  `json:"series"`
	Known  bool `json:"known"`
	Limit  int  `json:"limit"`
	OK     bool `json:"ok"`
}

func (h *CustomHandlers) preview(w http.ResponseWriter, r *http.Request) {
	var c CustomMetric
	if !httpx.Decode(w, r, &c) {
		return
	}
	m, _, cerr := h.Runtime.env.build(c, 0)
	if cerr != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "this metric is not valid", fieldErrors([]CustomError{{Index: -1, Field: cerr.Field, Message: cerr.Message}})...)
		return
	}
	n, known := h.Service.PreviewSeries(r.Context(), m)
	httpx.WriteJSON(w, http.StatusOK, previewAnswer{Series: n, Known: known, Limit: MaxSeriesPerSubject, OK: !known || n <= MaxSeriesPerSubject})
}
