package audit

import (
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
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

// Limits of the API.
const (
	DefaultLimit = 50
	MaxLimit     = 200
	// CountCap bounds the work of "how many matches": above it the total is
	// reported as capped.
	CountCap = 10000
	// ExportCap is the most rows one CSV export contains.
	ExportCap = 50000
	// facetWindow is how far back the filter bar looks for actors and actions.
	facetWindow = 90 * 24 * time.Hour
)

// Handlers serves /api/v1/audit-log (administrators only).
type Handlers struct {
	Source Source
	Auth   Authorizer
	Clock  clock.Clock
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/audit-log", h.Auth.Require(auth.RoleAdmin, h.list))
	mux.Handle("GET /api/v1/audit-log/facets", h.Auth.Require(auth.RoleAdmin, h.facets))
	mux.Handle("GET /api/v1/audit-log/export.csv", h.Auth.Require(auth.RoleAdmin, h.export))
	mux.Handle("GET /api/v1/audit-log/{id}", h.Auth.Require(auth.RoleAdmin, h.get))
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (h *Handlers) now() time.Time {
	if h.Clock == nil {
		return time.Now()
	}
	return h.Clock.Now()
}

// parseFilter reads the filters of a request; it answers 400 itself when one is malformed.
func parseFilter(w http.ResponseWriter, r *http.Request) (Filter, bool) {
	q := r.URL.Query()
	f := Filter{
		Actor:    strings.TrimSpace(q.Get("actor")),
		Action:   strings.TrimSpace(q.Get("action")),
		Category: strings.TrimSpace(q.Get("category")),
		Target:   strings.TrimSpace(q.Get("target")),
		Q:        strings.TrimSpace(q.Get("q")),
	}
	for name, v := range map[string]string{"actor": f.Actor, "action": f.Action, "category": f.Category, "target": f.Target, "q": f.Q} {
		if len(v) > 200 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, name+" is too long (at most 200 characters)")
			return f, false
		}
	}
	for name, dst := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if v := q.Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				httpx.WriteProblem(w, r, http.StatusBadRequest, name+" must be an RFC 3339 time, for example 2026-11-06T08:00:00Z")
				return f, false
			}
			*dst = t.UTC()
		}
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.From.Before(f.To) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "from must be before to")
		return f, false
	}
	return f, true
}

func encodeCursor(c Cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
}

func decodeCursor(s string) (*Cursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, false
	}
	at, id, ok := strings.Cut(string(b), "|")
	if !ok || !uuidRE.MatchString(id) {
		return nil, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil, false
	}
	return &Cursor{At: t, ID: id}, true
}

type listResponse struct {
	Items []Entry `json:"items"`
	// Total is the number of matches, at most CountCap; TotalCapped says it was cut.
	Total       int    `json:"total"`
	TotalCapped bool   `json:"totalCapped"`
	NextCursor  string `json:"nextCursor,omitempty"`
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	f, ok := parseFilter(w, r)
	if !ok {
		return
	}
	limit := DefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxLimit {
			httpx.WriteProblem(w, r, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
			return
		}
		limit = n
	}
	var cur *Cursor
	if v := r.URL.Query().Get("cursor"); v != "" {
		if cur, ok = decodeCursor(v); !ok {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "cursor is not valid")
			return
		}
	}
	ctx := r.Context()
	// One extra row tells whether another page exists without a second query.
	items, err := h.Source.List(ctx, f, cur, limit+1)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit log")
		return
	}
	resp := listResponse{Items: items}
	if len(items) > limit {
		resp.Items = items[:limit]
		last := resp.Items[limit-1]
		resp.NextCursor = encodeCursor(Cursor{At: last.At, ID: last.ID})
	}
	if total, err := h.Source.Count(ctx, f, CountCap+1); err == nil {
		resp.Total, resp.TotalCapped = min(total, CountCap), total > CountCap
	} else {
		resp.Total = -1 // unknown: the page itself is still valid
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !uuidRE.MatchString(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such audit entry")
		return
	}
	e, err := h.Source.Get(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such audit entry")
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit log")
	default:
		httpx.WriteJSON(w, http.StatusOK, e)
	}
}

func (h *Handlers) facets(w http.ResponseWriter, r *http.Request) {
	f, err := h.Source.Facets(r.Context(), h.now().Add(-facetWindow))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit log")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, f)
}

// csvCell neutralises spreadsheet formulas: a cell that starts with one of
// these characters would be executed by Excel or Sheets when the file is opened.
func csvCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func compact(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	return string(raw)
}

// export streams the matching entries as CSV, newest first, at most ExportCap
// rows. The export is itself recorded in the audit log.
func (h *Handlers) export(w http.ResponseWriter, r *http.Request) {
	f, ok := parseFilter(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	matches, err := h.Source.Count(ctx, f, ExportCap+1)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit log")
		return
	}
	rows := min(matches, ExportCap)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="audit-log-%s.csv"`, h.now().UTC().Format("20060102T150405Z")))
	if matches > ExportCap {
		w.Header().Set("X-Export-Truncated", "true")
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "time", "actor", "ip", "action", "target", "before", "after"})
	err = h.Source.Each(ctx, f, ExportCap, func(e Entry) error {
		return cw.Write([]string{e.ID, e.At.UTC().Format(time.RFC3339), csvCell(e.Actor), csvCell(e.IP), csvCell(e.Action),
			csvCell(e.Target), csvCell(compact(e.Before)), csvCell(compact(e.After))})
	})
	cw.Flush()
	if err != nil { // headers are gone; the truncated body is the signal
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "audit_log.export", "audit_log", nil, map[string]any{
		"rows": rows, "truncated": matches > ExportCap,
		"filter": map[string]any{"actor": f.Actor, "action": f.Action, "category": f.Category, "target": f.Target, "q": f.Q,
			"from": timeOrEmpty(f.From), "to": timeOrEmpty(f.To)},
	})
}

func timeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
