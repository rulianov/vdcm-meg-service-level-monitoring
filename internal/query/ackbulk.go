package query

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/devicetag"
)

// Bulk acknowledge of incidents and alarms (docs/API_SPEC.md §3.4, task M5-07).
//
//   - POST /incidents/ack and POST /alarms/ack take up to MaxBulkAck ids and answer, for every id, what happened.
//   - POST /incidents/ack-matching and POST /alarms/ack-matching acknowledge what a filter matches *now*:
//     the server evaluates the filter itself, a dry run shows the count, and the real call needs that count
//     and the typed phrase "ACK <count>" back.
//
// Transaction semantics: one request is one transaction. Things that cannot be acknowledged (unknown, ended,
// already acknowledged) are reported per id and are not errors; they never undo the others. A database error
// rolls the whole request back and nothing is acknowledged. Replaying a request is harmless: what is already
// acknowledged is reported as such and left as it was (its first acknowledger and comment stay).

// Limits of the bulk endpoints.
const (
	// MaxBulkAck is the most ids one request may name.
	MaxBulkAck = 200
	// MaxAckMatching is the most items an acknowledge-by-filter may touch; a larger match is refused so that
	// a filter typed too loosely cannot acknowledge the whole fleet.
	MaxAckMatching = 1000
)

// Statuses of one id in a bulk acknowledge.
const (
	ackDone      = "acknowledged"
	ackAlready   = "already_acknowledged"
	ackEnded     = "ended" // a resolved incident, a cleared alarm
	ackNotFound  = "not_found"
	maxCommentCh = 4000
)

type bulkItem struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type bulkCounts struct {
	Requested           int `json:"requested"`
	Acknowledged        int `json:"acknowledged"`
	AlreadyAcknowledged int `json:"alreadyAcknowledged"`
	Ended               int `json:"ended"`
	NotFound            int `json:"notFound"`
}

type bulkResponse struct {
	// Acknowledged, AlreadyAcknowledged and Skipped list ids by outcome; Skipped holds the ended and the unknown
	// ones (the answer of the first version of POST /incidents/ack had acknowledged and skipped).
	Acknowledged        []string   `json:"acknowledged"`
	AlreadyAcknowledged []string   `json:"alreadyAcknowledged"`
	Skipped             []string   `json:"skipped"`
	Results             []bulkItem `json:"results"`
	Counts              bulkCounts `json:"counts"`
}

func summarize(items []bulkItem) bulkResponse {
	r := bulkResponse{Acknowledged: []string{}, AlreadyAcknowledged: []string{}, Skipped: []string{}, Results: items}
	r.Counts.Requested = len(items)
	for _, it := range items {
		switch it.Status {
		case ackDone:
			r.Acknowledged = append(r.Acknowledged, it.ID)
			r.Counts.Acknowledged++
		case ackAlready:
			r.AlreadyAcknowledged = append(r.AlreadyAcknowledged, it.ID)
			r.Counts.AlreadyAcknowledged++
		case ackEnded:
			r.Skipped = append(r.Skipped, it.ID)
			r.Counts.Ended++
		default:
			r.Skipped = append(r.Skipped, it.ID)
			r.Counts.NotFound++
		}
	}
	return r
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// dedupe removes repeated ids, keeping the first of each.
func dedupe(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// bulkComment validates the one comment of a bulk request.
func bulkComment(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	c := strings.TrimSpace(raw)
	if len([]rune(c)) > maxCommentCh {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the comment is too long",
			httpx.FieldError{Field: "comment", Code: "too_long", Message: "at most 4000 characters"})
		return "", false
	}
	return c, true
}

func nullable(c string) any {
	if c == "" {
		return nil
	}
	return c
}

// ackIncidentBatch acknowledges the open incidents among ids inside tx and says what became of each id.
// A stale acknowledgement (the incident escalated after it) counts as not acknowledged: acknowledging
// again is what the operator wants.
func ackIncidentBatch(ctx context.Context, tx pgx.Tx, ids []string, by, comment string, at time.Time) ([]bulkItem, error) {
	ids = dedupe(ids)
	var candidates []string
	for _, id := range ids {
		if uuidRe.MatchString(id) {
			candidates = append(candidates, strings.ToLower(id))
		}
	}
	type row struct {
		state string
		stale bool
	}
	found := map[string]row{}
	rows, err := tx.Query(ctx, `SELECT id::text, state, ack_stale FROM incident WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, candidates)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var r row
		if err := rows.Scan(&id, &r.state, &r.stale); err != nil {
			rows.Close()
			return nil, err
		}
		found[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items := make([]bulkItem, 0, len(ids))
	var todo []string
	for _, id := range ids {
		r, ok := found[strings.ToLower(id)]
		switch {
		case !ok:
			items = append(items, bulkItem{ID: id, Status: ackNotFound, Message: "no such incident"})
		case r.state == "resolved":
			items = append(items, bulkItem{ID: id, Status: ackEnded, Message: "the incident is resolved"})
		case r.state == "acknowledged" && !r.stale:
			items = append(items, bulkItem{ID: id, Status: ackAlready, Message: "already acknowledged"})
		default:
			items = append(items, bulkItem{ID: id, Status: ackDone})
			todo = append(todo, strings.ToLower(id))
		}
	}
	if len(todo) == 0 {
		return items, nil
	}
	c := nullable(comment)
	if _, err := tx.Exec(ctx, `UPDATE incident SET state='acknowledged', ack_by=$2, ack_at=$3, ack_comment=$4, ack_stale=false, updated_at=$3
		WHERE id = ANY($1::uuid[])`, todo, by, at, c); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE alarm SET ack_by=$2, ack_at=$3, ack_comment=$4, updated_at=$3
		WHERE incident_id = ANY($1::uuid[]) AND state IN ('soaking','open','flapping','clearing')`, todo, by, at, c); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO event (at, kind, incident_id, actor, payload)
		SELECT $1::timestamptz, 'ack', x::uuid, $3::text, $4::jsonb FROM unnest($2::text[]) AS x`,
		at, todo, by, mustJSON(map[string]any{"comment": comment, "bulk": true})); err != nil {
		return nil, err
	}
	if comment != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO alarm_comment (incident_id, author, body, created_at)
			SELECT x::uuid, $2::text, $3::text, $4::timestamptz FROM unnest($1::text[]) AS x`, todo, by, comment, at); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// ackAlarmBatch is ackIncidentBatch for alarms. An alarm is acknowledged while it counts or soaks; a cleared
// one cannot be.
func ackAlarmBatch(ctx context.Context, tx pgx.Tx, ids []string, by, comment string, at time.Time) ([]bulkItem, error) {
	ids = dedupe(ids)
	var candidates []string
	for _, id := range ids {
		if uuidRe.MatchString(id) {
			candidates = append(candidates, strings.ToLower(id))
		}
	}
	type row struct {
		state string
		acked bool
	}
	found := map[string]row{}
	rows, err := tx.Query(ctx, `SELECT id::text, state, ack_at IS NOT NULL FROM alarm WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, candidates)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var r row
		if err := rows.Scan(&id, &r.state, &r.acked); err != nil {
			rows.Close()
			return nil, err
		}
		found[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	items := make([]bulkItem, 0, len(ids))
	var todo []string
	for _, id := range ids {
		r, ok := found[strings.ToLower(id)]
		switch {
		case !ok:
			items = append(items, bulkItem{ID: id, Status: ackNotFound, Message: "no such alarm"})
		case r.state == "cleared":
			items = append(items, bulkItem{ID: id, Status: ackEnded, Message: "the alarm has cleared"})
		case r.acked:
			items = append(items, bulkItem{ID: id, Status: ackAlready, Message: "already acknowledged"})
		default:
			items = append(items, bulkItem{ID: id, Status: ackDone})
			todo = append(todo, strings.ToLower(id))
		}
	}
	if len(todo) == 0 {
		return items, nil
	}
	c := nullable(comment)
	if _, err := tx.Exec(ctx, `UPDATE alarm SET ack_by=$2, ack_at=$3, ack_comment=$4, updated_at=$3 WHERE id = ANY($1::uuid[])`, todo, by, at, c); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload)
		SELECT x::uuid, $1::timestamptz, 'ack', 'operator', $3::jsonb FROM unnest($2::text[]) AS x`,
		at, todo, mustJSON(map[string]any{"by": by, "comment": comment, "bulk": true})); err != nil {
		return nil, err
	}
	if comment != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO alarm_comment (alarm_id, author, body, created_at)
			SELECT x::uuid, $2::text, $3::text, $4::timestamptz FROM unnest($1::text[]) AS x`, todo, by, comment, at); err != nil {
			return nil, err
		}
	}
	return items, nil
}

type bulkAckRequest struct {
	IDs     []string `json:"ids"`
	Comment string   `json:"comment,omitempty"`
}

func (h *Handlers) bulkAck(w http.ResponseWriter, r *http.Request, what string, batch func(context.Context, pgx.Tx, []string, string, string, time.Time) ([]bulkItem, error), action string) {
	var req bulkAckRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > MaxBulkAck {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, fmt.Sprintf("ids must hold between 1 and %d %ss", MaxBulkAck, what),
			httpx.FieldError{Field: "ids", Code: "invalid", Message: fmt.Sprintf("1 to %d IDs", MaxBulkAck)})
		return
	}
	comment, ok := bulkComment(w, r, req.Comment)
	if !ok {
		return
	}
	ctx, now, by := r.Context(), h.Clock.Now(), actorOf(r)
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "acknowledge the "+what+"s", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	items, err := batch(ctx, tx, req.IDs, by, comment, now)
	if err != nil {
		h.fail(w, r, "acknowledge the "+what+"s", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.fail(w, r, "acknowledge the "+what+"s", err)
		return
	}
	resp := summarize(items)
	h.auditBulk(r, action, "", comment, resp, nil)
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// auditBulk writes the one audit record of a batch: the counts and the ids by outcome, never one record per item.
func (h *Handlers) auditBulk(r *http.Request, action, phrase, comment string, resp bulkResponse, filter map[string][]string) {
	after := map[string]any{
		"comment": comment, "counts": resp.Counts,
		"acknowledged": resp.Acknowledged, "alreadyAcknowledged": resp.AlreadyAcknowledged, "skipped": resp.Skipped,
	}
	if filter != nil {
		after["filter"] = filter
	}
	target := "batch"
	if phrase != "" {
		target = "batch " + phrase
	}
	h.audit(r, action, target, nil, after)
}

func (h *Handlers) ackIncidents(w http.ResponseWriter, r *http.Request) {
	h.bulkAck(w, r, "incident", ackIncidentBatch, "incident.ack_bulk")
}

func (h *Handlers) ackAlarms(w http.ResponseWriter, r *http.Request) {
	h.bulkAck(w, r, "alarm", ackAlarmBatch, "alarm.ack_bulk")
}

// ---- acknowledge everything that matches a filter -------------------------------------------------------

type matchRequest struct {
	// Filter holds the query parameters of GET /incidents or GET /alarms, each with a list of values.
	Filter map[string][]string `json:"filter"`
	// DryRun only counts. The real call needs ExpectedCount (what the dry run said) and Confirm ("ACK <count>").
	DryRun        bool   `json:"dryRun"`
	ExpectedCount *int   `json:"expectedCount"`
	Confirm       string `json:"confirm"`
	Comment       string `json:"comment,omitempty"`
}

type matchSpec struct {
	what    string
	action  string
	allowed []string
	filter  func(url.Values, *devicetag.Selection) (string, []any, string)
	from    string
	alias   string
	// eligible limits the match to what an acknowledge can still change.
	eligible string
	sample   string // columns of the sample rows: id, title
	order    string
	batch    func(context.Context, pgx.Tx, []string, string, string, time.Time) ([]bulkItem, error)
}

var incidentMatch = matchSpec{
	what: "incident", action: "incident.ack_matching",
	allowed:  []string{"state", "severity", "vdcmId", "serviceId", "acknowledged", "from", "to", "q", "qWord", "qRegex", "deviceTag"},
	filter:   incidentFilter,
	from:     incidentFrom,
	alias:    "i",
	eligible: "(i.state = 'open' OR (i.state = 'acknowledged' AND i.ack_stale))",
	sample:   "i.id::text, i.title",
	order:    "i.opened_at DESC, i.id",
	batch:    ackIncidentBatch,
}

var alarmMatch = matchSpec{
	what: "alarm", action: "alarm.ack_matching",
	allowed: []string{"state", "suppressed", "incidentId", "role", "impact", "acknowledged", "severity", "category", "vdcmId", "entityId",
		"name", "serviceId", "bound", "from", "to", "q", "qWord", "qRegex", "deviceTag"},
	filter:   alarmFilter,
	from:     "FROM alarm a",
	alias:    "a",
	eligible: "(a.state IN ('soaking','open','flapping','clearing') AND a.ack_at IS NULL)",
	sample:   "a.id::text, a.name",
	order:    "a.opened_at DESC, a.id",
	batch:    ackAlarmBatch,
}

type matchSample struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func (h *Handlers) ackMatching(w http.ResponseWriter, r *http.Request, sp matchSpec) {
	var req matchRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	q := url.Values{}
	for k, vs := range req.Filter {
		known := false
		for _, a := range sp.allowed {
			known = known || a == k
		}
		if !known {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "unknown filter "+k,
				httpx.FieldError{Field: "filter." + k, Code: "unknown", Message: "not a filter of the " + sp.what + " list"})
			return
		}
		q[k] = vs
	}
	comment, ok := bulkComment(w, r, req.Comment)
	if !ok {
		return
	}
	// The device tag filter of the list the user looks at applies to "acknowledge everything that matches" as well:
	// the bulk acknowledge must not reach beyond the tags on screen.
	sel, ok := h.selection(w, r, q)
	if !ok {
		return
	}
	where, args, problem := sp.filter(h.expandServiceIDs(r.Context(), q), sel)
	if problem != "" {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, problem, httpx.FieldError{Field: "filter", Code: "invalid", Message: problem})
		return
	}
	where = "(" + where + ") AND " + sp.eligible
	ctx := r.Context()

	if req.DryRun {
		var n int
		if err := h.Pool.QueryRow(ctx, `SELECT count(*) `+sp.from+` WHERE `+where, args...).Scan(&n); err != nil {
			h.fail(w, r, "count the "+sp.what+"s", err)
			return
		}
		rows, err := h.Pool.Query(ctx, `SELECT `+sp.sample+` `+sp.from+` WHERE `+where+` ORDER BY `+sp.order+` LIMIT 5`, args...)
		if err != nil {
			h.fail(w, r, "list the "+sp.what+"s", err)
			return
		}
		defer rows.Close()
		sample := []matchSample{}
		for rows.Next() {
			var s matchSample
			if err := rows.Scan(&s.ID, &s.Title); err != nil {
				h.fail(w, r, "list the "+sp.what+"s", err)
				return
			}
			sample = append(sample, s)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"matching": n, "limit": MaxAckMatching, "tooMany": n > MaxAckMatching,
			"confirmPhrase": fmt.Sprintf("ACK %d", n), "sample": sample})
		return
	}

	if req.ExpectedCount == nil || *req.ExpectedCount < 1 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "expectedCount is required: run the preview first (dryRun) and send its count",
			httpx.FieldError{Field: "expectedCount", Code: "required", Message: "the count the preview showed"})
		return
	}
	want := fmt.Sprintf("ACK %d", *req.ExpectedCount)
	if req.Confirm != want {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, `confirm must be exactly "`+want+`"`,
			httpx.FieldError{Field: "confirm", Code: "mismatch", Message: `type "` + want + `"`})
		return
	}
	if *req.ExpectedCount > MaxAckMatching {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, fmt.Sprintf("more than %d match: narrow the filters", MaxAckMatching))
		return
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "acknowledge the "+sp.what+"s", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// The filter is evaluated again here, inside the transaction that locks what it finds.
	rows, err := tx.Query(ctx, `SELECT `+sp.alias+`.id::text `+sp.from+` WHERE `+where+` ORDER BY `+sp.alias+`.id LIMIT `+fmt.Sprint(MaxAckMatching+1)+
		` FOR UPDATE OF `+sp.alias, args...)
	if err != nil {
		h.fail(w, r, "acknowledge the "+sp.what+"s", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			h.fail(w, r, "acknowledge the "+sp.what+"s", err)
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		h.fail(w, r, "acknowledge the "+sp.what+"s", err)
		return
	}
	if len(ids) != *req.ExpectedCount {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"title": "Conflict", "status": http.StatusConflict,
			"detail":   fmt.Sprintf("the filter matches %d %ss now, not %d: look at the preview again", len(ids), sp.what, *req.ExpectedCount),
			"instance": r.URL.Path, "matching": len(ids)})
		return
	}
	items, err := sp.batch(ctx, tx, ids, actorOf(r), comment, h.Clock.Now())
	if err != nil {
		h.fail(w, r, "acknowledge the "+sp.what+"s", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.fail(w, r, "acknowledge the "+sp.what+"s", err)
		return
	}
	resp := summarize(items)
	h.auditBulk(r, sp.action, want, comment, resp, req.Filter)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"matching": len(ids), "acknowledged": resp.Acknowledged, "alreadyAcknowledged": resp.AlreadyAcknowledged,
		"skipped": resp.Skipped, "results": resp.Results, "counts": resp.Counts})
}

func (h *Handlers) ackIncidentsMatching(w http.ResponseWriter, r *http.Request) {
	h.ackMatching(w, r, incidentMatch)
}

func (h *Handlers) ackAlarmsMatching(w http.ResponseWriter, r *http.Request) {
	h.ackMatching(w, r, alarmMatch)
}
