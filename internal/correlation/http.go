package correlation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves the correlation and HA group endpoints (docs/API_SPEC.md
// §3.5 and §3.6).
type Handlers struct {
	Pool  *pgxpool.Pool
	Auth  Authorizer
	Clock clock.Clock
	// Engine, if set, is asked for a run after a decision or a change that
	// affects correlation, and computes the list of unbound keys. Without it
	// the periodic loop of the engine role picks the change up.
	Engine *Engine
}

func (h *Handlers) ha() *HAStore { return &HAStore{Pool: h.Pool} }

func (h *Handlers) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return time.Now()
}

func (h *Handlers) changed() {
	if h.Engine != nil {
		h.Engine.Trigger()
	}
}

// Register mounts the routes under /api/v1.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/correlation/links", h.Auth.Require(auth.RoleViewer, h.listLinks))
	mux.Handle("GET /api/v1/correlation/review", h.Auth.Require(auth.RoleViewer, h.review))
	mux.Handle("POST /api/v1/correlation/links/{id}/confirm", h.Auth.Require(auth.RoleOperator, h.decide(StatusPinned, "confirm")))
	mux.Handle("POST /api/v1/correlation/links/{id}/pin", h.Auth.Require(auth.RoleOperator, h.decide(StatusPinned, "confirm")))
	mux.Handle("POST /api/v1/correlation/links/{id}/reject", h.Auth.Require(auth.RoleOperator, h.decide(StatusRejected, "reject")))
	mux.Handle("POST /api/v1/correlation/links/{id}/reset", h.Auth.Require(auth.RoleOperator, h.reset))
	mux.Handle("GET /api/v1/correlation/rules", h.Auth.Require(auth.RoleEngineer, h.getRules))
	mux.Handle("PUT /api/v1/correlation/rules", h.Auth.Require(auth.RoleEngineer, h.putRules))
	mux.Handle("GET /api/v1/correlation/unbound", h.Auth.Require(auth.RoleEngineer, h.unbound))
	mux.Handle("GET /api/v1/correlation/explain", h.Auth.Require(auth.RoleViewer, h.explain))
	mux.Handle("GET /api/v1/correlation/identity", h.Auth.Require(auth.RoleViewer, h.identity))
	h.registerOverrides(mux)

	mux.Handle("GET /api/v1/ha-groups", h.Auth.Require(auth.RoleViewer, h.listGroups))
	mux.Handle("GET /api/v1/ha-groups/suggestions", h.Auth.Require(auth.RoleEngineer, h.suggestions))
	mux.Handle("POST /api/v1/ha-groups/suggestions/{id}/confirm", h.Auth.Require(auth.RoleEngineer, h.confirmSuggestion))
	mux.Handle("POST /api/v1/ha-groups/suggestions/{id}/dismiss", h.Auth.Require(auth.RoleEngineer, h.dismissSuggestion))
	mux.Handle("GET /api/v1/ha-groups/suggestions/dismissed", h.Auth.Require(auth.RoleEngineer, h.listDismissed))
	mux.Handle("DELETE /api/v1/ha-groups/suggestions/dismissed/{id}", h.Auth.Require(auth.RoleEngineer, h.restoreSuggestion))
	mux.Handle("POST /api/v1/ha-groups", h.Auth.Require(auth.RoleEngineer, h.createGroup))
	mux.Handle("GET /api/v1/ha-groups/{id}", h.Auth.Require(auth.RoleViewer, h.getGroup))
	mux.Handle("PATCH /api/v1/ha-groups/{id}", h.Auth.Require(auth.RoleEngineer, h.updateGroup))
	mux.Handle("DELETE /api/v1/ha-groups/{id}", h.Auth.Require(auth.RoleEngineer, h.deleteGroup))
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
	_ = err // the request log middleware has the status; the cause stays out of the response
}

// ---- links -------------------------------------------------------------------

// EntityRef names an entity in a response.
type EntityRef struct {
	EntityID  string `json:"entityId"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	VDCMID    string `json:"vdcmId"`
	VDCMName  string `json:"vdcmName"`
	NativeID  string `json:"nativeId,omitempty"`
	MetricTS  string `json:"metricTS,omitempty"`
	Interface string `json:"interface,omitempty"`
}

// LinkBody is the JSON form of a link.
type LinkBody struct {
	ID          string      `json:"id"`
	From        EntityRef   `json:"from"`
	To          EntityRef   `json:"to"`
	Rule        string      `json:"rule"`
	Confidence  float64     `json:"confidence"`
	Status      string      `json:"status"`
	Provisional bool        `json:"provisional"`
	Resolution  string      `json:"resolution"`
	Explanation Explanation `json:"explanation"`
	DecidedBy   string      `json:"decidedBy,omitempty"`
	DecidedAt   *time.Time  `json:"decidedAt,omitempty"`
	UpdatedAt   time.Time   `json:"updatedAt"`
}

const linkSelect = `
SELECT l.id::text, l.rule, l.confidence, l.status, l.explanation, coalesce(l.decided_by,''), l.decided_at, l.updated_at,
  f.id::text, f.kind, f.name, f.vdcm_id::text, fv.name, coalesce(f.attrs->>'metricTS',''), coalesce(f.attrs->>'interface',''),
  t.id::text, t.kind, t.name, t.vdcm_id::text, tv.name, coalesce(t.attrs->>'metricTS',''), coalesce(t.attrs->>'interface','')
FROM link l
JOIN entity f ON f.id=l.from_entity JOIN vdcm fv ON fv.id=f.vdcm_id
JOIN entity t ON t.id=l.to_entity   JOIN vdcm tv ON tv.id=t.vdcm_id`

func scanLink(row pgx.Row) (LinkBody, error) {
	var l LinkBody
	var conf float32
	var raw []byte
	err := row.Scan(&l.ID, &l.Rule, &conf, &l.Status, &raw, &l.DecidedBy, &l.DecidedAt, &l.UpdatedAt,
		&l.From.EntityID, &l.From.Kind, &l.From.Name, &l.From.VDCMID, &l.From.VDCMName, &l.From.MetricTS, &l.From.Interface,
		&l.To.EntityID, &l.To.Kind, &l.To.Name, &l.To.VDCMID, &l.To.VDCMName, &l.To.MetricTS, &l.To.Interface)
	if err != nil {
		return l, err
	}
	l.Confidence = round2(float64(conf))
	_ = json.Unmarshal(raw, &l.Explanation)
	l.Provisional, l.Resolution = l.Explanation.Provisional, l.Explanation.Resolution
	if l.Explanation.Evidence == nil {
		l.Explanation.Evidence = []Evidence{}
	}
	for i := range l.Explanation.Evidence { // a URL token, an RTMP stream key never leaves the server (redact.go)
		l.Explanation.Evidence[i].Key = RedactKey(l.Explanation.Evidence[i].Key)
	}
	l.From.Name, l.To.Name = RedactText(l.From.Name), RedactText(l.To.Name)
	return l, nil
}

func limitOf(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func offsetOf(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// listLinks: GET /correlation/links with filters vdcmId (either end),
// entityId (either end), status, minConfidence, maxConfidence.
func (h *Handlers) listLinks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var filter []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		filter = append(filter, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if v := q.Get("vdcmId"); v != "" {
		add("(f.vdcm_id::text = ? OR t.vdcm_id::text = ?)", v)
	}
	if v := q.Get("entityId"); v != "" {
		add("(l.from_entity::text = ? OR l.to_entity::text = ?)", v)
	}
	if v := q["status"]; len(v) > 0 {
		for _, s := range v {
			if s != StatusAuto && s != StatusPinned && s != StatusRejected && s != StatusAmbiguous {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "status must be auto, pinned, rejected or ambiguous")
				return
			}
		}
		add("l.status = ANY(?)", v)
	}
	for param, op := range map[string]string{"minConfidence": ">=", "maxConfidence": "<="} {
		if v := q.Get(param); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 || f > 1 {
				httpx.WriteProblem(w, r, http.StatusBadRequest, param+" must be a number between 0 and 1")
				return
			}
			add("round(l.confidence::numeric, 2) "+op+" ?", f)
		}
	}
	where := ""
	if len(filter) > 0 {
		where = " WHERE " + strings.Join(filter, " AND ")
	}
	var total int
	if err := h.Pool.QueryRow(r.Context(), `SELECT count(*) FROM link l JOIN entity f ON f.id=l.from_entity JOIN entity t ON t.id=l.to_entity`+where, args...).Scan(&total); err != nil {
		h.fail(w, r, "count links", err)
		return
	}
	limit, off := limitOf(r, 200, 1000), offsetOf(r)
	rows, err := h.Pool.Query(r.Context(), linkSelect+where+` ORDER BY l.updated_at DESC, l.id LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(off), args...)
	if err != nil {
		h.fail(w, r, "list links", err)
		return
	}
	defer rows.Close()
	items := []LinkBody{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			h.fail(w, r, "read links", err)
			return
		}
		items = append(items, l)
	}
	resp := map[string]any{"items": items, "total": total}
	if off+len(items) < total {
		resp["nextCursor"] = strconv.Itoa(off + len(items))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- review queue -------------------------------------------------------------

// ReviewCandidate is one possible sender of an input.
type ReviewCandidate struct {
	LinkID      string      `json:"linkId"`
	From        EntityRef   `json:"from"`
	Confidence  float64     `json:"confidence"`
	Status      string      `json:"status"`
	Provisional bool        `json:"provisional"`
	Explanation Explanation `json:"explanation"`
}

// ReviewItem is an input that needs a decision.
type ReviewItem struct {
	// Kind is "ambiguous" (several unrelated senders) or "low_confidence" (one
	// sender, but the evidence disagrees).
	Kind        string            `json:"kind"`
	Input       EntityRef         `json:"input"`
	Candidates  []ReviewCandidate `json:"candidates"`
	Explanation string            `json:"explanation"`
	// Suggestion proposes declaring the candidates' vDCMs an HA group, when
	// they share most of their output keys.
	Suggestion *HASuggestion `json:"suggestion,omitempty"`
}

// review: GET /correlation/review, built from the stored links.
func (h *Handlers) review(w http.ResponseWriter, r *http.Request) {
	rows, err := h.Pool.Query(r.Context(), linkSelect+` WHERE l.status = 'ambiguous'
		OR (l.status = 'auto' AND (l.explanation->'notes' ? 'channel_conflict' OR l.explanation->'notes' ? 'sender_mismatch'))
		ORDER BY t.vdcm_id, t.id, l.confidence DESC, l.id`)
	if err != nil {
		h.fail(w, r, "read the review queue", err)
		return
	}
	defer rows.Close()
	var order []string
	byInput := map[string]*ReviewItem{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			h.fail(w, r, "read the review queue", err)
			return
		}
		it := byInput[l.To.EntityID]
		if it == nil {
			kind := "ambiguous"
			if l.Status != StatusAmbiguous {
				kind = "low_confidence"
			}
			it = &ReviewItem{Kind: kind, Input: l.To, Candidates: []ReviewCandidate{}}
			byInput[l.To.EntityID] = it
			order = append(order, l.To.EntityID)
		}
		it.Candidates = append(it.Candidates, ReviewCandidate{LinkID: l.ID, From: l.From, Confidence: l.Confidence, Status: l.Status,
			Provisional: l.Provisional, Explanation: l.Explanation})
	}
	if err := rows.Err(); err != nil {
		h.fail(w, r, "read the review queue", err)
		return
	}
	rows.Close()
	var sugg []HASuggestion
	if len(order) > 0 {
		if sugg, err = h.ha().Suggestions(r.Context()); err != nil {
			h.fail(w, r, "compute HA suggestions", err)
			return
		}
	}
	items := make([]ReviewItem, 0, len(order))
	for _, id := range order {
		it := byInput[id]
		it.Explanation = explainReview(*it)
		it.Suggestion = suggestionFor(*it, sugg)
		items = append(items, *it)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// suggestionFor finds a suggestion that covers all vDCMs among the candidates.
func suggestionFor(it ReviewItem, sugg []HASuggestion) *HASuggestion {
	devs := map[string]bool{}
	for _, c := range it.Candidates {
		devs[c.From.VDCMID] = true
	}
	if len(devs) < 2 {
		return nil
	}
	for i := range sugg {
		n := 0
		for _, m := range sugg[i].Members {
			if devs[m.VDCMID] {
				n++
			}
		}
		if n == len(devs) {
			return &sugg[i]
		}
	}
	return nil
}

func explainReview(it ReviewItem) string {
	label := it.Input.MetricTS
	if label == "" {
		label = it.Input.Name
	}
	var from []string
	for _, c := range it.Candidates {
		from = append(from, c.From.VDCMName)
	}
	sort.Strings(from)
	if it.Kind == "low_confidence" && len(it.Candidates) > 0 {
		c := it.Candidates[0]
		return fmt.Sprintf("%s on %s matches %s, but %s", label, it.Input.VDCMName, c.From.VDCMName, strings.Join(notesText(c.Explanation.Notes), "; "))
	}
	s := fmt.Sprintf("%s on %s is sent by %d unrelated devices (%s).", label, it.Input.VDCMName, len(from), strings.Join(from, ", "))
	if len(it.Candidates) > 0 {
		if sd := it.Candidates[0].Explanation.Sender; sd == nil || len(sd.Named) == 0 {
			s += " The input names no sender address, so the group address alone cannot tell which one feeds it."
		} else {
			s += " The input names the sender " + strings.Join(sd.Named, ", ") + ", which none of them is."
		}
	}
	return s + " Confirm one of them, reject the wrong ones, or declare the devices an HA group."
}

func notesText(notes []string) []string {
	text := map[string]string{
		"channel_conflict": "the channel IDs on the two ends differ",
		"sender_mismatch":  "the sender address the input names belongs to no registered device",
		"weak_key":         "the key names the stream without saying where it is",
		"label_only":       "only the channel ID matches, no protocol key",
	}
	var out []string
	for _, n := range notes {
		if t, ok := text[n]; ok {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		out = append(out, "the evidence is weak")
	}
	return out
}

// ---- decisions ----------------------------------------------------------------

// decide pins (confirms) or rejects a link as the calling operator.
func (h *Handlers) decide(status, verb string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		p := auth.PrincipalFrom(r.Context())
		actor := "system"
		if p != nil {
			actor = p.Username
		}
		before, err := scanLink(h.Pool.QueryRow(r.Context(), linkSelect+` WHERE l.id::text = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteProblem(w, r, http.StatusNotFound, "no such link")
			return
		} else if err != nil {
			h.fail(w, r, "read the link", err)
			return
		}
		tag, err := h.Pool.Exec(r.Context(), `UPDATE link SET status=$2, decided_by=$3, decided_at=$4, updated_at=$4 WHERE id::text=$1`, id, status, actor, h.now())
		if err != nil || tag.RowsAffected() == 0 {
			h.fail(w, r, verb+" the link", err)
			return
		}
		after, err := scanLink(h.Pool.QueryRow(r.Context(), linkSelect+` WHERE l.id::text = $1`, id))
		if err != nil {
			h.fail(w, r, "read the link", err)
			return
		}
		h.Auth.Audit(r.Context(), p, "correlation.link."+verb, id,
			map[string]any{"status": before.Status, "from": before.From.EntityID, "to": before.To.EntityID},
			map[string]any{"status": after.Status, "decidedBy": actor})
		h.changed()
		httpx.WriteJSON(w, http.StatusOK, after)
	}
}

// reset removes an operator's decision: the link is computed again by the next
// engine run (and disappears if nothing supports it any more).
func (h *Handlers) reset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	before, err := scanLink(h.Pool.QueryRow(r.Context(), linkSelect+` WHERE l.id::text = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such link")
		return
	} else if err != nil {
		h.fail(w, r, "read the link", err)
		return
	}
	if before.Status != StatusPinned && before.Status != StatusRejected {
		httpx.WriteProblem(w, r, http.StatusConflict, "the link has no operator decision to reset")
		return
	}
	if _, err := h.Pool.Exec(r.Context(), `DELETE FROM link WHERE id::text=$1`, id); err != nil {
		h.fail(w, r, "reset the link", err)
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "correlation.link.reset", id,
		map[string]any{"status": before.Status, "decidedBy": before.DecidedBy}, nil)
	h.changed()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "reset": true})
}

// ---- rules --------------------------------------------------------------------

func (h *Handlers) readRules(ctx context.Context) ([]Rule, error) {
	tx, err := h.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rules, err := loadRules(ctx, tx)
	if err != nil {
		return nil, err
	}
	if rules == nil {
		rules = DefaultRules()
	}
	return rules, nil
}

func (h *Handlers) getRules(w http.ResponseWriter, r *http.Request) {
	rules, err := h.readRules(r.Context())
	if err != nil {
		h.fail(w, r, "read the rules", err)
		return
	}
	w.Header().Set("ETag", ETag(rules))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": rules, "defaults": rules[0].ID == "default-channel_id"})
}

type putRulesReq struct {
	Items []Rule `json:"items"`
}

func (h *Handlers) putRules(w http.ResponseWriter, r *http.Request) {
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the list you edited")
		return
	}
	var req putRulesReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if err := ValidateRules(req.Items); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid rules", httpx.FieldError{Field: "items", Code: "invalid", Message: err.Error()})
		return
	}
	ctx := r.Context()
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "store the rules", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE correlation_rule IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		h.fail(w, r, "store the rules", err)
		return
	}
	cur, err := loadRules(ctx, tx)
	if err != nil {
		h.fail(w, r, "store the rules", err)
		return
	}
	if cur == nil {
		cur = DefaultRules()
	}
	if ETag(cur) != match {
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, "the rules changed since you read them")
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM correlation_rule`); err != nil {
		h.fail(w, r, "store the rules", err)
		return
	}
	for _, rule := range req.Items {
		norm, _ := json.Marshal(rule.Normalisation)
		params, _ := json.Marshal(rule.Params)
		if _, err := tx.Exec(ctx, `INSERT INTO correlation_rule (priority, key_type, enabled, normalisation, params) VALUES ($1,$2,$3,$4::jsonb,$5::jsonb)`,
			rule.Priority, rule.KeyType, rule.Enabled, norm, params); err != nil {
			h.fail(w, r, "store the rules", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		h.fail(w, r, "store the rules", err)
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "correlation.rules.replace", "correlation_rule",
		map[string]any{"count": len(cur)}, map[string]any{"count": len(req.Items)})
	h.changed()
	rules, err := h.readRules(ctx)
	if err != nil {
		h.fail(w, r, "read the rules", err)
		return
	}
	w.Header().Set("ETag", ETag(rules))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": rules})
}

// unbound: GET /correlation/unbound lists the keys left out of matching and
// the components that were split. It runs the computation on the stored state.
func (h *Handlers) unbound(w http.ResponseWriter, r *http.Request) {
	if h.Engine == nil {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "the correlation engine is not available in this process")
		return
	}
	_, out, err := h.Engine.Compute(r.Context())
	if err != nil {
		h.fail(w, r, "compute", err)
		return
	}
	nonID := out.NonIdentifying
	if nonID == nil {
		nonID = []NonIdentifying{}
	}
	over := out.Services.Oversized
	if over == nil {
		over = []string{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"nonIdentifyingKeys": nonID, "oversizedComponents": over})
}

// ---- HA groups ------------------------------------------------------------------

func (h *Handlers) listGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := h.ha().List(r.Context(), h.Pool, "")
	if err != nil {
		h.fail(w, r, "list HA groups", err)
		return
	}
	if gs == nil {
		gs = []HAGroupState{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": gs, "total": len(gs)})
}

func (h *Handlers) getGroup(w http.ResponseWriter, r *http.Request) {
	gs, err := h.ha().List(r.Context(), h.Pool, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, "read the HA group", err)
		return
	}
	if len(gs) == 0 {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such HA group")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, gs[0])
}

func (h *Handlers) suggestions(w http.ResponseWriter, r *http.Request) {
	s, err := h.ha().Suggestions(r.Context())
	if err != nil {
		h.fail(w, r, "compute suggestions", err)
		return
	}
	if s == nil {
		s = []HASuggestion{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": s, "total": len(s)})
}

// dismissReq is the optional body of a dismissal.
type dismissReq struct {
	Note string `json:"note"`
}

// dismissSuggestion: POST /ha-groups/suggestions/{id}/dismiss says "these devices are not a pair" (the suggestion is
// not proposed again, whatever its evidence, until it is restored). 404 when the suggestion is not proposed now, 422
// for a note over MaxDismissNote characters. Dismissing again changes the note. Audited as ha_suggestion.dismiss with
// the devices and the note.
func (h *Handlers) dismissSuggestion(w http.ResponseWriter, r *http.Request) {
	var req dismissReq
	if r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpx.MaxBody))
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
		}
	}
	if len([]rune(strings.TrimSpace(req.Note))) > MaxDismissNote {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "note: at most "+strconv.Itoa(MaxDismissNote)+" characters")
		return
	}
	sugg, err := h.ha().AllSuggestions(r.Context())
	if err != nil {
		h.fail(w, r, "compute suggestions", err)
		return
	}
	var s *HASuggestion
	for i := range sugg {
		if sugg[i].ID == r.PathValue("id") {
			s = &sugg[i]
		}
	}
	if s == nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such suggestion: it was confirmed already, or the devices changed; read GET /ha-groups/suggestions again")
		return
	}
	p := auth.PrincipalFrom(r.Context())
	by := ""
	if p != nil {
		by = p.Username
	}
	d, err := h.ha().Dismiss(r.Context(), *s, by, req.Note)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "note: at most "+strconv.Itoa(MaxDismissNote)+" characters")
			return
		}
		h.fail(w, r, "dismiss the suggestion", err)
		return
	}
	h.Auth.Audit(r.Context(), p, "ha_suggestion.dismiss", d.ID, nil, map[string]any{"devices": d.Members, "note": d.Note})
	httpx.WriteJSON(w, http.StatusOK, d)
}

// listDismissed: GET /ha-groups/suggestions/dismissed.
func (h *Handlers) listDismissed(w http.ResponseWriter, r *http.Request) {
	d, err := h.ha().Dismissed(r.Context())
	if err != nil {
		h.fail(w, r, "list dismissed suggestions", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": d, "total": len(d)})
}

// restoreSuggestion: DELETE /ha-groups/suggestions/dismissed/{id} undoes a dismissal (204; 404 when there is none).
// Audited as ha_suggestion.restore.
func (h *Handlers) restoreSuggestion(w http.ResponseWriter, r *http.Request) {
	d, err := h.ha().Restore(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrNoDismissal) {
			httpx.WriteProblem(w, r, http.StatusNotFound, "no such dismissed suggestion")
			return
		}
		h.fail(w, r, "restore the suggestion", err)
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "ha_suggestion.restore", d.ID, map[string]any{"devices": d.Members, "note": d.Note}, nil)
	w.WriteHeader(http.StatusNoContent)
}

// confirmReq is the optional body of a confirmation: the operator may rename the group, choose the mode of a pair and
// give the roles the devices do not say (two Live/Live devices do not say which is the main).
type confirmReq struct {
	Name    string       `json:"name"`
	Mode    string       `json:"mode"`
	Members []MemberSpec `json:"members"`
}

// confirmSuggestion: POST /ha-groups/suggestions/{id}/confirm turns one detected suggestion into a real group, in one
// call. The suggestion is computed again now, so the evidence is the current one: 404 when it is gone (the devices
// changed, or the group exists already). The group is created with detected = true. Nothing creates a group
// otherwise: the monitor only proposes.
func (h *Handlers) confirmSuggestion(w http.ResponseWriter, r *http.Request) {
	var req confirmReq
	if r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpx.MaxBody))
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
		}
	}
	sugg, err := h.ha().Suggestions(r.Context())
	if err != nil {
		h.fail(w, r, "compute suggestions", err)
		return
	}
	var s *HASuggestion
	for i := range sugg {
		if sugg[i].ID == r.PathValue("id") {
			s = &sugg[i]
		}
	}
	if s == nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such suggestion: it was confirmed already, or the devices changed; read GET /ha-groups/suggestions again")
		return
	}
	spec := GroupSpec{Name: s.Name, Type: s.Type, Mode: s.Mode, Detected: true}
	if strings.TrimSpace(req.Name) != "" {
		spec.Name = req.Name
	}
	if req.Mode != "" {
		spec.Mode = req.Mode
	}
	roles := map[string]string{}
	for _, m := range s.Members {
		roles[m.VDCMID] = m.Role
	}
	for _, m := range req.Members {
		if _, ok := roles[m.VDCMID]; !ok {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "members: "+m.VDCMID+" is not a device of this suggestion")
			return
		}
		roles[m.VDCMID] = m.Role
	}
	for _, m := range s.Members {
		if roles[m.VDCMID] == "" {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the devices do not say which role "+m.Name+" has: send members with a role for every device")
			return
		}
		spec.Members = append(spec.Members, MemberSpec{VDCMID: m.VDCMID, Role: roles[m.VDCMID]})
	}
	id, err := h.ha().Create(r.Context(), spec)
	if err != nil {
		h.groupError(w, r, err)
		return
	}
	gs, err := h.ha().List(r.Context(), h.Pool, id)
	if err != nil || len(gs) == 0 {
		h.fail(w, r, "read the HA group", err)
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "ha_group.confirm", id, map[string]any{"suggestion": s},
		map[string]any{"name": gs[0].Name, "type": gs[0].Type, "mode": gs[0].Mode, "detected": true, "members": spec.Members})
	h.changed()
	w.Header().Set("Location", "/api/v1/ha-groups/"+id)
	httpx.WriteJSON(w, http.StatusCreated, gs[0])
}

type groupReq struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Mode is optional: active_standby (default) or active_active (a pair only).
	Mode    string       `json:"mode"`
	Members []MemberSpec `json:"members"`
}

func (h *Handlers) groupError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNoGroup):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such HA group")
	case errors.Is(err, ErrNameTaken), errors.Is(err, ErrMemberTaken):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNoVDCM), errors.Is(err, ErrInvalid):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
	default:
		h.fail(w, r, "change the HA group", err)
	}
}

func (h *Handlers) createGroup(w http.ResponseWriter, r *http.Request) {
	var req groupReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	id, err := h.ha().Create(r.Context(), GroupSpec{Name: req.Name, Type: req.Type, Mode: req.Mode, Members: req.Members})
	if err != nil {
		h.groupError(w, r, err)
		return
	}
	gs, err := h.ha().List(r.Context(), h.Pool, id)
	if err != nil || len(gs) == 0 {
		h.fail(w, r, "read the HA group", err)
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "ha_group.create", id, nil, map[string]any{"name": req.Name, "type": req.Type, "mode": gs[0].Mode, "members": req.Members})
	h.changed()
	w.Header().Set("Location", "/api/v1/ha-groups/"+id)
	httpx.WriteJSON(w, http.StatusCreated, gs[0])
}

type groupPatch struct {
	Name    *string       `json:"name"`
	Type    *string       `json:"type"`
	Mode    *string       `json:"mode"`
	Members *[]MemberSpec `json:"members"`
}

func (h *Handlers) updateGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req groupPatch
	if !httpx.Decode(w, r, &req) {
		return
	}
	before, _ := h.ha().List(r.Context(), h.Pool, id)
	if err := h.ha().Update(r.Context(), id, req.Name, req.Type, req.Mode, req.Members); err != nil {
		h.groupError(w, r, err)
		return
	}
	gs, err := h.ha().List(r.Context(), h.Pool, id)
	if err != nil || len(gs) == 0 {
		h.fail(w, r, "read the HA group", err)
		return
	}
	var prev any
	if len(before) > 0 {
		prev = before[0]
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "ha_group.update", id, prev, gs[0])
	h.changed()
	httpx.WriteJSON(w, http.StatusOK, gs[0])
}

func (h *Handlers) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	before, _ := h.ha().List(r.Context(), h.Pool, id)
	if err := h.ha().Delete(r.Context(), id); err != nil {
		h.groupError(w, r, err)
		return
	}
	var prev any
	if len(before) > 0 {
		prev = before[0]
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "ha_group.delete", id, prev, nil)
	h.changed()
	w.WriteHeader(http.StatusNoContent)
}

// ---- explain ----------------------------------------------------------------------

// explain: GET /correlation/explain?entityId=<source> says why the input was matched to its upstream or left
// without one (keys, candidates and the fate of each, the sender evaluation, the service step). Without entityId it
// answers the audit: the number of inputs of each class and the inputs of the classes asked for with `class`
// (repeatable; default: ambiguous and unresolved_upstream), at most `limit` (default 100, at most 1000). It runs the
// computation on the stored state and writes nothing.
func (h *Handlers) explain(w http.ResponseWriter, r *http.Request) {
	if h.Engine == nil {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "the correlation engine is not available in this process")
		return
	}
	snap, out, err := h.Engine.Compute(r.Context())
	if err != nil {
		h.fail(w, r, "compute", err)
		return
	}
	q := r.URL.Query()
	if id := q.Get("entityId"); id != "" {
		if !httpx.IsUUID(id) {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "entityId must be an entity ID")
			return
		}
		ex, ok := Explain(snap, id)
		if !ok {
			httpx.WriteProblem(w, r, http.StatusNotFound, "no such input")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, ex)
		return
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "limit must be between 1 and 1000")
			return
		}
		limit = n
	}
	want := map[string]bool{}
	for _, c := range q["class"] {
		if !contains(Classes, c) {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "class must be one of "+strings.Join(Classes, ", "))
			return
		}
		want[c] = true
	}
	if len(want) == 0 {
		want[ClassAmbiguous], want[ClassUnresolved] = true, true
	}
	classes := Classify(snap, out)
	counts := ClassCounts(classes)
	for _, c := range Classes {
		if _, ok := counts[c]; !ok {
			counts[c] = 0
		}
	}
	names := map[string]string{}
	for _, d := range snap.Devices {
		names[d.ID] = d.Name
	}
	type item struct {
		Input EntityInfo `json:"input"`
		Class string     `json:"class"`
	}
	items := []item{}
	for _, e := range snap.Entities {
		if c, ok := classes[e.ID]; ok && want[c] {
			items = append(items, item{EntityInfo{ID: e.ID, VDCMID: e.VDCMID, VDCMName: names[e.VDCMID], Kind: string(e.Kind), Name: e.Name, Address: e.attr("metricTS")}, c})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Input.VDCMName != items[j].Input.VDCMName {
			return items[i].Input.VDCMName < items[j].Input.VDCMName
		}
		return items[i].Input.Name < items[j].Input.Name
	})
	total := len(items)
	if total > limit {
		items = items[:limit]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"counts": counts, "items": items, "total": total})
}

// identity answers GET /correlation/identity: the identity basis and confidence of every service, the least reliable first. With
// unreliable=true only the services whose identity is not reliable (docs/DESIGN_PROGRAMME_LEVEL.md section 6). Computed on the stored state,
// nothing is written.
func (h *Handlers) identity(w http.ResponseWriter, r *http.Request) {
	if h.Engine == nil {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "the correlation engine is not available in this process")
		return
	}
	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "limit must be between 1 and 1000")
			return
		}
		limit = n
	}
	all, err := h.Engine.Identities(r.Context())
	if err != nil {
		h.fail(w, r, "compute", err)
		return
	}
	counts := map[string]int{}
	unreliable := 0
	items := []ServiceIdentity{}
	onlyUnreliable := q.Get("unreliable") == "true"
	for _, si := range all {
		counts[si.Basis]++
		if !si.Reliable {
			unreliable++
		}
		if onlyUnreliable && si.Reliable {
			continue
		}
		items = append(items, si)
	}
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"counts": counts, "unreliable": unreliable, "services": len(all), "total": total, "items": items})
}
