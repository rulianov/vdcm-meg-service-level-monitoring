package query

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/netendpoint"
)

// Incidents, acknowledgement and comments (docs/API_SPEC.md §3.4).

// auditor is implemented by the real auth service; the read-only test guards
// do not have it, and then nothing is audited.
type auditor interface {
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

func (h *Handlers) audit(r *http.Request, action, target string, before, after any) {
	if a, ok := h.Auth.(auditor); ok {
		a.Audit(r.Context(), auth.PrincipalFrom(r.Context()), action, target, before, after)
	}
}

func actorOf(r *http.Request) string {
	if p := auth.PrincipalFrom(r.Context()); p != nil {
		return p.Username
	}
	return "system"
}

func (h *Handlers) registerIncidents(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/incidents", h.Auth.Require(auth.RoleViewer, h.incidents))
	mux.Handle("POST /api/v1/incidents/ack", h.Auth.Require(auth.RoleOperator, h.ackIncidents))
	mux.Handle("POST /api/v1/incidents/ack-matching", h.Auth.Require(auth.RoleOperator, h.ackIncidentsMatching))
	mux.Handle("POST /api/v1/alarms/ack", h.Auth.Require(auth.RoleOperator, h.ackAlarms))
	mux.Handle("POST /api/v1/alarms/ack-matching", h.Auth.Require(auth.RoleOperator, h.ackAlarmsMatching))
	mux.Handle("POST /api/v1/alarms/delete", h.Auth.Require(auth.RoleEngineer, h.deleteAlarms))
	mux.Handle("GET /api/v1/incidents/{id}", h.Auth.Require(auth.RoleViewer, h.incident))
	mux.Handle("GET /api/v1/incidents/{id}/services", h.Auth.Require(auth.RoleViewer, h.incidentServices))
	mux.Handle("POST /api/v1/incidents/{id}/ack", h.Auth.Require(auth.RoleOperator, h.ackIncident))
	mux.Handle("DELETE /api/v1/incidents/{id}/ack", h.Auth.Require(auth.RoleOperator, h.unackIncident))
	mux.Handle("POST /api/v1/incidents/{id}/comments", h.Auth.Require(auth.RoleOperator, h.commentIncident))
	mux.Handle("POST /api/v1/alarms/{id}/ack", h.Auth.Require(auth.RoleOperator, h.ackAlarm))
	mux.Handle("DELETE /api/v1/alarms/{id}/ack", h.Auth.Require(auth.RoleOperator, h.unackAlarm))
	mux.Handle("DELETE /api/v1/alarms/{id}", h.Auth.Require(auth.RoleEngineer, h.deleteAlarm))
	mux.Handle("GET /api/v1/alarms/{id}/comments", h.Auth.Require(auth.RoleViewer, h.alarmComments))
	mux.Handle("POST /api/v1/alarms/{id}/comments", h.Auth.Require(auth.RoleOperator, h.commentAlarm))
}

// ---- shapes ------------------------------------------------------------------

type affectedService struct {
	ServiceID string `json:"serviceId"`
	Name      string `json:"name"`
	Health    string `json:"health,omitempty"`
	Impact    string `json:"impact"`
}

type incidentBody struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	State    string `json:"state"`
	Root     struct {
		AlarmID  string    `json:"alarmId"`
		Name     string    `json:"name"`
		Category string    `json:"category,omitempty"`
		Subject  entityRef `json:"subject"`
	} `json:"root"`
	OpenedAt         time.Time  `json:"openedAt"`
	ResolvedAt       *time.Time `json:"resolvedAt,omitempty"`
	Ack              *ackInfo   `json:"ack,omitempty"`
	AffectedServices struct {
		Count int               `json:"count"`
		Items []affectedService `json:"items,omitempty"`
	} `json:"affectedServices"`
	AlarmCount int  `json:"alarmCount"`
	Flapping   bool `json:"flapping"`
	// DeviceTags are the tags of the incident's devices (root alarm's device and the devices of the services it
	// affects): sorted, de-duplicated without regard to case, [] when none has a tag.
	DeviceTags []string `json:"deviceTags"`
}

const incidentCols = `
SELECT i.id::text, i.title, i.kind, i.severity, i.state, i.opened_at, i.resolved_at, i.ack_by, i.ack_at, i.ack_comment, i.ack_stale, i.flapping,
  coalesce(i.root_alarm_id::text,''), coalesce(ra.name,''), coalesce(ra.category,''),
  coalesce(v.id::text,''), coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host, ''),
  coalesce(e.id::text,''), coalesce(e.kind,''), coalesce(nullif(e.name,''), e.sw_ref, ''), coalesce(e.protocol,''), e.attrs->'netEndpoint',
  (SELECT count(*) FROM incident_service s WHERE s.incident_id = i.id AND (i.state = 'resolved' OR s.until IS NULL)),
  (SELECT count(*) FROM incident_alarm ia WHERE ia.incident_id = i.id AND (i.state = 'resolved' OR ia.removed_at IS NULL))`

const incidentJoins = `
LEFT JOIN alarm ra ON ra.id = i.root_alarm_id
LEFT JOIN vdcm v ON v.id = ra.vdcm_id
LEFT JOIN entity e ON e.id = ra.entity_id`

const incidentSQL = incidentCols + `
FROM incident i` + incidentJoins

// incidentPageSQL is incidentSQL over one page of the incidents that match where, in the list order. When the filter
// only looks at the incident itself, the page is cut first and the root alarm, vDCM and entity are joined for its rows
// only; joining first made a list of the resolved incidents (tens of thousands) read the alarm table for all of them.
// A filter on the root alarm or entity (the text search) needs the joins to decide, so it keeps the plain form.
func incidentPageSQL(where string, limit, offset int) string {
	order := ` ORDER BY (i.state = 'resolved'), ` + incidentSeverityRank + `, i.opened_at DESC, i.id`
	page := ` LIMIT ` + strconv.Itoa(limit) + ` OFFSET ` + strconv.Itoa(offset)
	if strings.Contains(where, "ra.") || strings.Contains(where, "e.") {
		return incidentSQL + ` WHERE ` + where + order + page
	}
	return incidentCols + ` FROM (SELECT * FROM incident i WHERE ` + where + order + page + `) i` + incidentJoins + order
}

func scanIncident(row pgx.Row) (incidentBody, error) {
	var b incidentBody
	var ackBy, ackComment *string
	var ackAt *time.Time
	var ackStale bool
	var net []byte
	err := row.Scan(&b.ID, &b.Title, &b.Kind, &b.Severity, &b.State, &b.OpenedAt, &b.ResolvedAt, &ackBy, &ackAt, &ackComment, &ackStale, &b.Flapping,
		&b.Root.AlarmID, &b.Root.Name, &b.Root.Category,
		&b.Root.Subject.VDCMID, &b.Root.Subject.VDCMName, &b.Root.Subject.EntityID, &b.Root.Subject.Kind, &b.Root.Subject.Label, &b.Root.Subject.Protocol, &net,
		&b.AffectedServices.Count, &b.AlarmCount)
	if err != nil {
		return b, err
	}
	b.Root.Subject.Endpoint = netendpoint.FromJSON(b.Root.Subject.Kind, b.Root.Subject.Protocol, net)
	if b.Root.Subject.EntityID == "" {
		b.Root.Subject.Label = b.Root.Subject.VDCMName
	}
	if ackBy != nil && ackAt != nil {
		b.Ack = &ackInfo{By: *ackBy, At: *ackAt, Comment: deref(ackComment), Stale: ackStale}
	}
	return b, nil
}

const incidentSeverityRank = `CASE i.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END`

// affected lists the services of incidents (up to perIncident each, worst
// first) with one query.
func (h *Handlers) affected(ctx context.Context, ids []string, perIncident int) map[string][]affectedService {
	out := map[string][]affectedService{}
	if len(ids) == 0 {
		return out
	}
	rows, err := h.Pool.Query(ctx, `SELECT s2.incident_id::text, s.id::text, s.name, s.health, s2.impact FROM incident_service s2
		JOIN service s ON s.id = s2.service_id JOIN incident i ON i.id = s2.incident_id
		WHERE s2.incident_id = ANY($1::uuid[]) AND (i.state = 'resolved' OR s2.until IS NULL)
		ORDER BY s2.incident_id, CASE s2.impact WHEN 'service' THEN 0 ELSE 1 END,
		  CASE s.health WHEN 'ALARM' THEN 0 WHEN 'WARNING' THEN 1 ELSE 2 END, s.name`, ids)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var inc string
		var a affectedService
		if rows.Scan(&inc, &a.ServiceID, &a.Name, &a.Health, &a.Impact) == nil && (perIncident <= 0 || len(out[inc]) < perIncident) {
			out[inc] = append(out[inc], a)
		}
	}
	return out
}

// ---- list and detail ----------------------------------------------------------

// incidentFilter turns the filter parameters of GET /incidents into a WHERE clause over incident i (with the
// joins incidentFrom provides). The bulk acknowledge of everything that matches reads the filter the same way.
func incidentFilter(q url.Values, sel *devicetag.Selection) (where string, args []any, problem string) {
	var filter []string
	add := func(cond string, v any) {
		args = append(args, v)
		filter = append(filter, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	// addID adds a condition on an identifier: the uuid column is compared itself so that its index serves the
	// query, and a value that is not a UUID matches nothing.
	addID := func(cond string, v string) {
		if httpx.IsUUID(v) {
			add(cond, v)
		} else {
			filter = append(filter, "false")
		}
	}
	// addIDs is addID for a list: one value that is not a UUID makes the filter match nothing.
	addIDs := func(cond string, vs []string) {
		for _, v := range vs {
			if !httpx.IsUUID(v) {
				filter = append(filter, "false")
				return
			}
		}
		add(cond, vs)
	}
	switch st := q.Get("state"); st {
	case "", "open":
		filter = append(filter, "i.state IN ('open','acknowledged')")
	case "acknowledged", "resolved":
		add("i.state = ?", st)
	case "all":
	default:
		return "", nil, "state must be open, acknowledged, resolved or all"
	}
	if v := q["severity"]; len(v) > 0 {
		add("i.severity = ANY(?)", v)
	}
	if v := q.Get("vdcmId"); v != "" {
		addID(`EXISTS (SELECT 1 FROM incident_alarm ia JOIN alarm a ON a.id = ia.alarm_id WHERE ia.incident_id = i.id AND a.vdcm_id = ?::uuid)`, v)
	}
	if v := q["serviceId"]; len(v) > 0 {
		// Widened to every member of the merged service by the handler (expandServiceIDs).
		addIDs(`EXISTS (SELECT 1 FROM incident_service s WHERE s.incident_id = i.id AND s.service_id = ANY(?::uuid[]))`, v)
	}
	switch q.Get("acknowledged") {
	case "true":
		filter = append(filter, "i.ack_at IS NOT NULL")
	case "false":
		filter = append(filter, "i.ack_at IS NULL")
	}
	if sel.On() {
		args = append(args, sel.DeviceIDs)
		filter = append(filter, incidentOnDevicesSQL("$"+strconv.Itoa(len(args))))
	}
	// from / to: the incident was open at any time in the range (listfilter.go).
	if problem := timeRangeFilter(q, "i.opened_at", "i.resolved_at", add); problem != "" {
		return "", nil, problem
	}
	terms, names, mode, problem := filterParts(q)
	if problem != "" {
		return "", nil, problem
	}
	textFilter(mode, terms, incidentTermSQL, incidentTermPatternSQL, add)
	for _, n := range names { // "Service Loss" in quotes: exactly the name of the root-cause alarm (or the incident's title)
		add("(lower(ra.name) = lower(?::text) OR lower(i.title) = lower(?::text))", n)
	}
	where = "true"
	if len(filter) > 0 {
		where = strings.Join(filter, " AND ")
	}
	return where, args, ""
}

// incidentFrom is the FROM clause incidentFilter's WHERE needs.
const incidentFrom = `FROM incident i LEFT JOIN alarm ra ON ra.id = i.root_alarm_id LEFT JOIN entity e ON e.id = ra.entity_id`

func (h *Handlers) incidents(w http.ResponseWriter, r *http.Request) {
	r, cancel := withFilterTimeout(r)
	defer cancel()
	sel, ok := h.selection(w, r, r.URL.Query())
	if !ok {
		return
	}
	where, args, problem := incidentFilter(h.expandServiceIDs(r.Context(), r.URL.Query()), sel)
	if problem != "" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, problem)
		return
	}
	var total int
	if err := h.Pool.QueryRow(r.Context(), `SELECT count(*) `+incidentFrom+` WHERE `+where, args...).Scan(&total); err != nil {
		h.fail(w, r, "count incidents", err)
		return
	}
	limit, off := limitOf(r, 100, 500), offsetOf(r)
	rows, err := h.Pool.Query(r.Context(), incidentPageSQL(where, limit, off), args...)
	if err != nil {
		h.fail(w, r, "list incidents", err)
		return
	}
	defer rows.Close()
	items := []incidentBody{}
	var ids []string
	for rows.Next() {
		b, err := scanIncident(rows)
		if err != nil {
			h.fail(w, r, "read incidents", err)
			return
		}
		items = append(items, b)
		ids = append(ids, b.ID)
	}
	rows.Close()
	aff := h.affected(r.Context(), ids, 5)
	tags := h.incidentsDeviceTags(r.Context(), ids)
	for i := range items {
		items[i].AffectedServices.Items = aff[items[i].ID]
		items[i].DeviceTags = tags[items[i].ID]
		if items[i].DeviceTags == nil {
			items[i].DeviceTags = []string{}
		}
	}
	resp := map[string]any{"items": items, "total": total}
	if off+len(items) < total {
		resp["nextCursor"] = strconv.Itoa(off + len(items))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type hopGroup struct {
	VDCMID   string      `json:"vdcmId"`
	VDCMName string      `json:"vdcmName"`
	Alarms   []alarmBody `json:"alarms"`
}

type timelineItem struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Actor   string    `json:"actor,omitempty"`
	AlarmID string    `json:"alarmId,omitempty"`
}

type commentBody struct {
	ID        string    `json:"id"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
	AlarmID   string    `json:"alarmId,omitempty"`
	AlarmName string    `json:"alarmName,omitempty"`
}

func (h *Handlers) incident(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	ctx := r.Context()
	inc, err := scanIncident(h.Pool.QueryRow(ctx, incidentSQL+` WHERE i.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	} else if err != nil {
		h.fail(w, r, "read the incident", err)
		return
	}
	inc.AffectedServices.Items = h.affected(ctx, []string{id}, 0)[id]
	inc.DeviceTags = h.incidentsDeviceTags(ctx, []string{id})[id]
	if inc.DeviceTags == nil {
		if inc.DeviceTags = h.incidentsDeviceTags(r.Context(), []string{id})[id]; inc.DeviceTags == nil {
			inc.DeviceTags = []string{}
		}
	}

	members, err := h.queryAlarms(ctx, `a.id IN (SELECT alarm_id FROM incident_alarm ia JOIN incident i2 ON i2.id = ia.incident_id
		WHERE ia.incident_id = $1::uuid AND (i2.state = 'resolved' OR ia.removed_at IS NULL))`, []any{id}, 1000, 0)
	if err != nil {
		h.fail(w, r, "read the incident's alarms", err)
		return
	}
	var root *alarmBody
	byHop := map[string]*hopGroup{}
	var order []string
	for i := range members {
		a := members[i]
		if a.ID == inc.Root.AlarmID {
			c := a
			root = &c
			continue
		}
		g := byHop[a.Subject.VDCMID]
		if g == nil {
			g = &hopGroup{VDCMID: a.Subject.VDCMID, VDCMName: a.Subject.VDCMName, Alarms: []alarmBody{}}
			byHop[a.Subject.VDCMID] = g
			order = append(order, a.Subject.VDCMID)
		}
		g.Alarms = append(g.Alarms, a)
	}
	groups := make([]hopGroup, 0, len(order))
	for _, v := range order {
		groups = append(groups, *byHop[v])
	}

	// Timeline: the incident's own events, the state changes of its alarms
	// (not every flap cycle) and the comments.
	tl := []timelineItem{}
	if rows, err := h.Pool.Query(ctx, `SELECT at, kind, actor, payload FROM event WHERE incident_id = $1::uuid ORDER BY at LIMIT 200`, id); err == nil {
		for rows.Next() {
			var t timelineItem
			var p []byte
			if rows.Scan(&t.At, &t.Kind, &t.Actor, &p) == nil {
				t.Text = incidentEventText(t.Kind, p)
				tl = append(tl, t)
			}
		}
		rows.Close()
	}
	if rows, err := h.Pool.Query(ctx, `SELECT ev.at, ev.kind, a.name, a.id::text FROM alarm_event ev JOIN alarm a ON a.id = ev.alarm_id
		JOIN incident_alarm ia ON ia.alarm_id = a.id WHERE ia.incident_id = $1::uuid
		  AND ev.kind IN ('raised','cleared','flap_start','flap_end','blip')
		ORDER BY ev.at LIMIT 300`, id); err == nil {
		for rows.Next() {
			var t timelineItem
			var name string
			if rows.Scan(&t.At, &t.Kind, &name, &t.AlarmID) == nil {
				t.Text, t.Kind = name+" "+map[string]string{"raised": "opened", "cleared": "cleared", "flap_start": "started flapping",
					"flap_end": "stopped flapping", "blip": "blipped"}[t.Kind], "alarm."+t.Kind
				tl = append(tl, t)
			}
		}
		rows.Close()
	}
	comments := h.commentsOf(ctx, `c.incident_id = $1::uuid OR c.alarm_id IN (SELECT alarm_id FROM incident_alarm WHERE incident_id = $1::uuid)`, id)
	for _, c := range comments {
		txt := c.Text
		if c.AlarmName != "" {
			txt = c.AlarmName + ": " + txt
		}
		tl = append(tl, timelineItem{At: c.At, Kind: "comment", Text: txt, Actor: c.Author, AlarmID: c.AlarmID})
	}
	sort.SliceStable(tl, func(i, j int) bool { return tl[i].At.Before(tl[j].At) })

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"incident": inc, "rootAlarm": root, "consequential": groups, "services": inc.AffectedServices.Items,
		"timeline": tl, "comments": comments, "deviceTags": inc.DeviceTags,
	})
}

func incidentEventText(kind string, payload []byte) string {
	var p map[string]any
	_ = json.Unmarshal(payload, &p)
	switch kind {
	case "incident_opened":
		return "Incident opened"
	case "incident_escalated":
		if s, _ := p["severity"].(string); s != "" {
			return "Incident escalated to " + s
		}
		return "Incident escalated"
	case "incident_resolved":
		return "Incident resolved"
	case "ack":
		if c, _ := p["comment"].(string); c != "" {
			return "Acknowledged: " + c
		}
		return "Acknowledged"
	case "unack":
		return "Acknowledgement removed"
	}
	return kind
}

func (h *Handlers) incidentServices(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	var exists bool
	if err := h.Pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM incident WHERE id = $1::uuid)`, id).Scan(&exists); err != nil || !exists {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	items := h.affected(r.Context(), []string{id}, 0)[id]
	if items == nil {
		items = []affectedService{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// ---- comments -----------------------------------------------------------------

func (h *Handlers) commentsOf(ctx context.Context, cond string, arg any) []commentBody {
	out := []commentBody{}
	rows, err := h.Pool.Query(ctx, `SELECT c.id::text, c.author, c.body, c.created_at, coalesce(c.alarm_id::text,''), coalesce(a.name,'')
		FROM alarm_comment c LEFT JOIN alarm a ON a.id = c.alarm_id WHERE `+cond+` ORDER BY c.created_at, c.id`, arg)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c commentBody
		if rows.Scan(&c.ID, &c.Author, &c.Text, &c.At, &c.AlarmID, &c.AlarmName) == nil {
			out = append(out, c)
		}
	}
	return out
}

func (h *Handlers) alarmComments(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	var exists bool
	if err := h.Pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM alarm WHERE id = $1::uuid)`, id).Scan(&exists); err != nil || !exists {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	items := h.commentsOf(r.Context(), `c.alarm_id = $1::uuid`, id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type commentRequest struct {
	Text string `json:"text"`
}

// commentText validates a comment; it writes the problem itself on failure.
func commentText(w http.ResponseWriter, r *http.Request, s string) (string, bool) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the comment is empty",
			httpx.FieldError{Field: "text", Code: "required", Message: "write something"})
	case len([]rune(s)) > 4000:
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the comment is too long",
			httpx.FieldError{Field: "text", Code: "too_long", Message: "at most 4000 characters"})
	default:
		return s, true
	}
	return "", false
}

func (h *Handlers) commentAlarm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	var req commentRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	text, ok := commentText(w, r, req.Text)
	if !ok {
		return
	}
	var c commentBody
	err := h.Pool.QueryRow(r.Context(), `INSERT INTO alarm_comment (alarm_id, author, body, created_at)
		SELECT a.id, $2, $3, $4 FROM alarm a WHERE a.id = $1::uuid RETURNING id::text, author, body, created_at`,
		id, actorOf(r), text, h.Clock.Now()).Scan(&c.ID, &c.Author, &c.Text, &c.At)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	} else if err != nil {
		h.fail(w, r, "add the comment", err)
		return
	}
	c.AlarmID = id
	_, _ = h.Pool.Exec(r.Context(), `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'comment','operator',$3::jsonb)`,
		id, c.At, mustJSON(map[string]any{"by": c.Author, "commentId": c.ID}))
	h.audit(r, "alarm.comment", id, nil, map[string]any{"commentId": c.ID})
	httpx.WriteJSON(w, http.StatusCreated, c)
}

func (h *Handlers) commentIncident(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	var req commentRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	text, ok := commentText(w, r, req.Text)
	if !ok {
		return
	}
	var c commentBody
	err := h.Pool.QueryRow(r.Context(), `INSERT INTO alarm_comment (incident_id, author, body, created_at)
		SELECT i.id, $2, $3, $4 FROM incident i WHERE i.id = $1::uuid RETURNING id::text, author, body, created_at`,
		id, actorOf(r), text, h.Clock.Now()).Scan(&c.ID, &c.Author, &c.Text, &c.At)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	} else if err != nil {
		h.fail(w, r, "add the comment", err)
		return
	}
	h.audit(r, "incident.comment", id, nil, map[string]any{"commentId": c.ID})
	httpx.WriteJSON(w, http.StatusCreated, c)
}

// ---- acknowledge --------------------------------------------------------------

type ackRequest struct {
	Comment string `json:"comment,omitempty"`
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ackComment reads the optional comment of an ack request. An empty body is
// fine: {"comment"} is optional.
func ackComment(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req ackRequest
	if r.ContentLength != 0 {
		if !httpx.Decode(w, r, &req) {
			return "", false
		}
	}
	c := strings.TrimSpace(req.Comment)
	if len([]rune(c)) > 4000 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the comment is too long",
			httpx.FieldError{Field: "comment", Code: "too_long", Message: "at most 4000 characters"})
		return "", false
	}
	return c, true
}

// ackIncidentTx acknowledges one incident and its active alarms. It returns
// false when the incident does not exist or is resolved.
func (h *Handlers) ackIncidentTx(ctx context.Context, tx pgx.Tx, id, by, comment string, at time.Time) (found, resolved bool, err error) {
	var state string
	if err = tx.QueryRow(ctx, `SELECT state FROM incident WHERE id = $1::uuid FOR UPDATE`, id).Scan(&state); errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	if state == "resolved" {
		return true, true, nil
	}
	var c any
	if comment != "" {
		c = comment
	}
	if _, err = tx.Exec(ctx, `UPDATE incident SET state='acknowledged', ack_by=$2, ack_at=$3, ack_comment=$4, ack_stale=false, updated_at=$3 WHERE id = $1::uuid`, id, by, at, c); err != nil {
		return true, false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE alarm SET ack_by=$2, ack_at=$3, ack_comment=$4, updated_at=$3
		WHERE incident_id = $1::uuid AND state IN ('soaking','open','flapping','clearing')`, id, by, at, c); err != nil {
		return true, false, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO event (at, kind, incident_id, actor, payload) VALUES ($1,'ack',$2::uuid,$3,$4::jsonb)`,
		at, id, by, mustJSON(map[string]any{"comment": comment})); err != nil {
		return true, false, err
	}
	if comment != "" {
		_, err = tx.Exec(ctx, `INSERT INTO alarm_comment (incident_id, author, body, created_at) VALUES ($1::uuid,$2,$3,$4)`, id, by, comment, at)
	}
	return true, false, err
}

func (h *Handlers) ackIncident(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	comment, ok := ackComment(w, r)
	if !ok {
		return
	}
	tx, err := h.Pool.Begin(r.Context())
	if err != nil {
		h.fail(w, r, "acknowledge the incident", err)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	found, resolved, err := h.ackIncidentTx(r.Context(), tx, id, actorOf(r), comment, h.Clock.Now())
	switch {
	case err != nil:
		h.fail(w, r, "acknowledge the incident", err)
		return
	case !found:
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	case resolved:
		httpx.WriteProblem(w, r, http.StatusConflict, "the incident is resolved")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.fail(w, r, "acknowledge the incident", err)
		return
	}
	h.audit(r, "incident.ack", id, nil, map[string]any{"comment": comment})
	h.respondIncident(w, r, id)
}

func (h *Handlers) respondIncident(w http.ResponseWriter, r *http.Request, id string) {
	inc, err := scanIncident(h.Pool.QueryRow(r.Context(), incidentSQL+` WHERE i.id = $1::uuid`, id))
	if err != nil {
		h.fail(w, r, "read the incident", err)
		return
	}
	inc.AffectedServices.Items = h.affected(r.Context(), []string{id}, 5)[id]
	inc.DeviceTags = []string{}
	httpx.WriteJSON(w, http.StatusOK, inc)
}

func (h *Handlers) unackIncident(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	}
	ctx := r.Context()
	now := h.Clock.Now()
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "remove the acknowledgement", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM incident WHERE id = $1::uuid FOR UPDATE`, id).Scan(&state); errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such incident")
		return
	} else if err != nil {
		h.fail(w, r, "remove the acknowledgement", err)
		return
	}
	if state != "acknowledged" {
		httpx.WriteProblem(w, r, http.StatusConflict, "the incident is not acknowledged")
		return
	}
	for _, q := range []string{
		`UPDATE incident SET state='open', ack_by=NULL, ack_at=NULL, ack_comment=NULL, ack_stale=false, updated_at=$2 WHERE id = $1::uuid`,
		`UPDATE alarm SET ack_by=NULL, ack_at=NULL, ack_comment=NULL, updated_at=$2 WHERE incident_id = $1::uuid AND state IN ('soaking','open','flapping','clearing')`,
	} {
		if _, err := tx.Exec(ctx, q, id, now); err != nil {
			h.fail(w, r, "remove the acknowledgement", err)
			return
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO event (at, kind, incident_id, actor, payload) VALUES ($1,'unack',$2::uuid,$3,'{}'::jsonb)`, now, id, actorOf(r)); err != nil {
		h.fail(w, r, "remove the acknowledgement", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.fail(w, r, "remove the acknowledgement", err)
		return
	}
	h.audit(r, "incident.unack", id, nil, nil)
	h.respondIncident(w, r, id)
}

func (h *Handlers) ackAlarm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	comment, ok := ackComment(w, r)
	if !ok {
		return
	}
	ctx, now := r.Context(), h.Clock.Now()
	var c any
	if comment != "" {
		c = comment
	}
	tag, err := h.Pool.Exec(ctx, `UPDATE alarm SET ack_by=$2, ack_at=$3, ack_comment=$4, updated_at=$3
		WHERE id = $1::uuid AND state IN ('soaking','open','flapping','clearing')`, id, actorOf(r), now, c)
	if err != nil {
		h.fail(w, r, "acknowledge the alarm", err)
		return
	}
	if tag.RowsAffected() == 0 {
		h.alarmGone(w, r, id)
		return
	}
	_, _ = h.Pool.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'ack','operator',$3::jsonb)`,
		id, now, mustJSON(map[string]any{"by": actorOf(r), "comment": comment}))
	if comment != "" {
		_, _ = h.Pool.Exec(ctx, `INSERT INTO alarm_comment (alarm_id, author, body, created_at) VALUES ($1::uuid,$2,$3,$4)`, id, actorOf(r), comment, now)
	}
	h.audit(r, "alarm.ack", id, nil, map[string]any{"comment": comment})
	h.respondAlarm(w, r, id)
}

func (h *Handlers) unackAlarm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	ctx, now := r.Context(), h.Clock.Now()
	tag, err := h.Pool.Exec(ctx, `UPDATE alarm SET ack_by=NULL, ack_at=NULL, ack_comment=NULL, updated_at=$2
		WHERE id = $1::uuid AND ack_at IS NOT NULL AND state IN ('soaking','open','flapping','clearing')`, id, now)
	if err != nil {
		h.fail(w, r, "remove the acknowledgement", err)
		return
	}
	if tag.RowsAffected() == 0 {
		h.alarmGone(w, r, id)
		return
	}
	_, _ = h.Pool.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'unack','operator',$3::jsonb)`,
		id, now, mustJSON(map[string]any{"by": actorOf(r)}))
	h.audit(r, "alarm.unack", id, nil, nil)
	h.respondAlarm(w, r, id)
}

// alarmGone answers a failed alarm update: 404 for an unknown alarm, 409 for
// one that cannot be (un)acknowledged now.
func (h *Handlers) alarmGone(w http.ResponseWriter, r *http.Request, id string) {
	var state string
	var acked bool
	if err := h.Pool.QueryRow(r.Context(), `SELECT state, ack_at IS NOT NULL FROM alarm WHERE id = $1::uuid`, id).Scan(&state, &acked); err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	if state == "cleared" {
		httpx.WriteProblem(w, r, http.StatusConflict, "the alarm has cleared")
		return
	}
	httpx.WriteProblem(w, r, http.StatusConflict, "the alarm is not acknowledged")
}

func (h *Handlers) respondAlarm(w http.ResponseWriter, r *http.Request, id string) {
	a, err := scanAlarm(h.Pool.QueryRow(r.Context(), alarmSQL+` WHERE a.id = $1::uuid`, id))
	if err != nil {
		h.fail(w, r, "read the alarm", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, a)
}
