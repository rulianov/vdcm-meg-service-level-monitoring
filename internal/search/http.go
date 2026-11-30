// Package search serves the top-bar search: GET /api/v1/search (docs/API_SPEC.md §3.2a).
//
// One parameterised query per result group, each with a LIMIT and the true total from a window count.
// Matching is a case-insensitive substring test with strpos(), so the user's text is never a LIKE
// pattern ("_" and "%" are ordinary characters) and no escaping is needed.
package search

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/textmatch"
)

const (
	minQueryRunes  = 2
	maxQueryRunes  = 120
	defaultPerKind = 8
	maxPerKind     = 20
	queryTimeout   = 5 * time.Second
	snippetRunes   = 100
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the search API.
type Handlers struct {
	Pool *pgxpool.Pool
	Auth Guard
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/search", h.Auth.Require(auth.RoleViewer, h.search))
}

// Item is one search hit. The ids are what the UI needs to route to the hit.
type Item struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle,omitempty"`
	MatchedOn string `json:"matchedOn"`
	// Matched is the text that matched (shortened around the match), for highlighting.
	Matched string `json:"matched,omitempty"`
	// Marks says which parts of Title, Subtitle and Matched to highlight, for a whole-word or regular-expression search.
	Marks     *Marks `json:"marks,omitempty"`
	Health    string `json:"health,omitempty"`
	Severity  string `json:"severity,omitempty"`
	ServiceID string `json:"serviceId,omitempty"`
	VDCMID    string `json:"vdcmId,omitempty"`
	EntityID  string `json:"entityId,omitempty"`
}

// Group is the hits of one kind: service, vdcm, address or alarm.
type Group struct {
	Kind  string `json:"kind"`
	Total int    `json:"total"`
	Items []Item `json:"items"`
}

// Response is the body of GET /search.
type Response struct {
	Query  string  `json:"query"`
	Groups []Group `json:"groups"`
	// Filtered is true when the answer was narrowed by the `deviceTag` filter, so the UI can offer to search all
	// devices; DeviceTags names what it was narrowed to (the tags as asked, then "none").
	Filtered   bool     `json:"filtered"`
	DeviceTags []string `json:"deviceTags,omitempty"`
	// Mode echoes how the text was matched when it was not as a substring: "word" or "regex".
	Mode string `json:"mode,omitempty"`
}

func (h *Handlers) search(w http.ResponseWriter, r *http.Request) {
	q := strings.Join(strings.Fields(r.URL.Query().Get("q")), " ")
	n := utf8.RuneCountInString(q)
	if n > maxQueryRunes {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "q must be at most "+strconv.Itoa(maxQueryRunes)+" characters")
		return
	}
	limit := defaultPerKind
	if v := r.URL.Query().Get("limit"); v != "" {
		l, err := strconv.Atoi(v)
		if err != nil || l < 1 || l > maxPerKind {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "limit must be between 1 and "+strconv.Itoa(maxPerKind))
			return
		}
		limit = l
	}
	resp := Response{Query: q, Groups: []Group{}}
	// The device tag filter: devices outside it are left out of every group (a service stays when any of its devices
	// is inside). Resolved before the length check so that a bad request is an error either way.
	var devices []string // nil: not filtered
	if len(r.URL.Query()["deviceTag"]) > 0 {
		sel, err := devicetag.NewResolver(devicetag.NewPGStore(h.Pool)).FromQuery(r.Context(), r.URL.Query())
		if devicetag.WriteProblem(w, r, err) {
			return
		}
		if sel.On() {
			devices, resp.Filtered, resp.DeviceTags = sel.DeviceIDs, true, sel.Names()
		}
	}
	if n < minQueryRunes {
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}
	// How the text is matched: a substring (default), whole words or a regular expression, whatever the case.
	mode := textmatch.FromQuery(r.URL.Query())
	sq := query{param: q, raw: q}
	if mode.Pattern() {
		param, problem := mode.One(q, maxQueryRunes)
		if problem == "" && mode.Regex && textmatch.MatchesEmpty(q) {
			problem = "q is a pattern that matches every text: say what to look for"
		}
		if problem != "" {
			httpx.WriteProblem(w, r, http.StatusBadRequest, problem)
			return
		}
		sq = query{param: param, raw: q, pattern: true, regex: mode.Regex, marker: newMarker(mode, q)}
		resp.Mode = "word"
		if mode.Regex {
			resp.Mode = "regex"
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	finders := []func(context.Context, *pgxpool.Pool, query, int, []string) (Group, error){findServices, findVDCMs, findAddresses, findAlarms}
	groups := make([]Group, len(finders))
	errs := make([]error, len(finders))
	var wg sync.WaitGroup
	for i, f := range finders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			groups[i], errs[i] = f(ctx, h.Pool, sq, limit, devices)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		switch {
		case textmatch.IsPatternError(err): // the database refused the pattern (too complex, or its syntax differs)
			httpx.WriteProblem(w, r, http.StatusBadRequest, "q is not a regular expression the database accepts: simplify it")
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "the search took too long: "+tooLongHint(sq.pattern))
		default:
			// The pool error may carry connection details: it is not sent.
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not search")
		}
		return
	}
	for _, g := range groups {
		if g.Total > 0 {
			resp.Groups = append(resp.Groups, g)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func tooLongHint(pattern bool) string {
	if pattern {
		return "narrow the pattern"
	}
	return "try again, or type more"
}

// qq is the lower-cased query text.
const qq = `lower($1::text)`

// A search runs in one of two ways. Plain (the default) is a case-insensitive substring test with strpos(). In the
// other, $1 is a regular expression (whole word or regular expression: internal/textmatch) tested with `~*`, case
// ignored; "exact" and "prefix" have no meaning for a pattern, so a match ranks 2 and no match 9. Every SQL below is
// built for both; the plain one is the text it always was.

// hit is the condition "the text expr matches".
func hit(pattern bool, expr string) string {
	if pattern {
		return `(` + expr + `) ~* $1::text`
	}
	return `strpos(lower(` + expr + `), ` + qq + `) > 0`
}

// rankOf ranks the text expr against the query: 0 exact, 1 prefix, 2 substring, 9 no match (or NULL).
func rankOf(pattern bool, expr string) string {
	if pattern {
		return `CASE WHEN coalesce(` + expr + `, '') ~* $1::text THEN 2 ELSE 9 END`
	}
	return `CASE strpos(lower(coalesce(` + expr + `, '')), ` + qq + `) WHEN 0 THEN 9 WHEN 1 THEN CASE WHEN lower(` + expr + `) = ` + qq + ` THEN 0 ELSE 1 END ELSE 2 END`
}

// rankOfMatched is the rank of a value that is known to match (the WHERE of the same query says so).
func rankOfMatched(pattern bool, expr string) string {
	if pattern {
		return `2`
	}
	return `CASE WHEN lower(` + expr + `) = lower($1::text) THEN 0 WHEN strpos(lower(` + expr + `), lower($1::text)) = 1 THEN 1 ELSE 2 END`
}

// valuesOf builds the rows (ord, label, value) of a VALUES list.
func valuesOf(fields []field) string {
	rows := make([]string, len(fields))
	for i, f := range fields {
		rows[i] = "(" + strconv.Itoa(i) + ", '" + f.label + "', " + f.expr + ")"
	}
	return strings.Join(rows, ",\n ")
}

// bestOf is a LATERAL subquery (alias h) that keeps the best matching row of a VALUES list; its columns are
// label, val, ord and rnk.
func bestOf(pattern bool, values string) string {
	return `LATERAL (
  SELECT t.label, t.val, t.ord, ` + rankOf(pattern, "t.val") + ` AS rnk
  FROM (VALUES ` + values + `) AS t(ord, label, val)
  WHERE ` + hit(pattern, "t.val") + `
  ORDER BY rnk, t.ord LIMIT 1) h`
}

type field struct{ label, expr string }

// entityFields are the texts of an entity that search looks at: its name (first) and the address-like
// attributes the adapter stores.
var entityFields = []field{
	{"name", "e.name"},
	{"TS address", "e.attrs->>'metricTS'"},
	{"network address", "e.attrs->>'netAddress'"},
	{"sender", "e.attrs->>'sender'"},
	{"source IP", "e.attrs->>'sourceIp'"},
	{"target IP", "e.attrs->>'targetIp'"},
	{"destination", "e.attrs->>'destination'"},
	{"destination URL", "e.attrs->>'destinationUrl'"},
	{"URL", "e.attrs->>'url'"},
	{"interface", "e.attrs->>'interface'"},
	{"channel ID", "e.attrs->>'channelId'"},
	{"service name", "e.attrs->>'serviceUserName'"},
	{"system name", "e.attrs->>'serviceSystemName'"},
	{"stream name", "e.attrs->>'streamName'"},
	{"alternate source IPs", "e.attrs->>'altSourceIps'"},
}

// attrRankSQL is the best rank over the attribute fields (everything after the name) of an entity.
func attrRankSQL(pattern bool) string {
	rs := make([]string, 0, len(entityFields)-1)
	for _, f := range entityFields[1:] {
		rs = append(rs, rankOf(pattern, f.expr))
	}
	return "LEAST(" + strings.Join(rs, ", ") + ")"
}

// entityRankedSQL is phase one of the entity search: one cheap pass over the entities that computes the best
// rank of the name (nr) and of the attributes (ar), for the few rows that pass the pre-filter. Phase two
// (bestOf) then finds the matching field for the rows that are actually shown.
//
// The pre-filter renders name and attrs once, which is a superset of every field. JSON escapes quote,
// backslash and control characters in that rendering: for a query containing one of those ($3 = true) it is
// switched off and the exact ranks decide alone. Kinds with generic names (profiles, packager formats,
// processing) are not searched.
//
// In the pattern variant the pre-filter tests the text as typed ($5, a plain substring), which every whole-word hit
// contains; for a regular expression it is no superset ("^ts", "a|b") and $3 is true: the ranks decide alone.
func entityRankedSQL(pattern bool) string {
	pre := qq
	if pattern {
		pre = `lower($5::text)`
	}
	return `SELECT e.id, e.vdcm_id, e.kind, e.name, ` + attrRankSQL(pattern) + ` AS ar, ` + rankOf(pattern, "e.name") + ` AS nr
  FROM entity e
  WHERE e.removed_at IS NULL AND e.kind NOT IN ('profile','packager_format','processing_service')
    AND ($3::bool OR strpos(lower(e.name || ' ' || e.attrs::text), ` + pre + `) > 0)`
}

// jsonUnsafe reports whether q contains text that JSON rendering would change.
func jsonUnsafe(q string) bool {
	return strings.ContainsFunc(q, func(r rune) bool { return r == '"' || r == '\\' || r < 0x20 })
}

const healthRankSQL = `CASE health WHEN 'ALARM' THEN 0 WHEN 'WARNING' THEN 1 WHEN 'UNKNOWN' THEN 2 WHEN 'MAINTENANCE' THEN 3 ELSE 4 END`

// servicesSQL: entity ranks are reduced to the best entity per service, merged with the service's own name and
// channel id, and cut to the page; only for those rows the matching field is looked up.
func servicesSQL(pattern bool) string {
	own := hit(pattern, "s.name || ' ' || s.channel_id")
	if pattern { // a pattern is tested on each text, not on the two joined by a space
		own = `(` + hit(true, "s.name") + ` OR ` + hit(true, "s.channel_id") + `)`
	}
	return `
WITH sh AS (
  SELECT DISTINCT ON (m.service_id) m.service_id, x.id AS eid, x.rnk
  FROM (SELECT r.id, LEAST(r.ar, r.nr) AS rnk FROM (` + entityRankedSQL(pattern) + `) r WHERE LEAST(r.ar, r.nr) < 9) x
  JOIN service_member m ON m.entity_id = x.id
  ORDER BY m.service_id, x.rnk, x.id
), cand AS (
  SELECT s.id, s.name, s.channel_id, s.health, sh.eid,
         LEAST(` + rankOf(pattern, "s.name") + `, ` + rankOf(pattern, "s.channel_id") + `, coalesce(sh.rnk, 9)) AS rnk
  FROM service s LEFT JOIN sh ON sh.service_id = s.id
  WHERE s.retired_at IS NULL AND (sh.service_id IS NOT NULL OR ` + own + `)
    AND ($4::uuid[] IS NULL OR EXISTS (SELECT 1 FROM service_member lm JOIN entity le ON le.id = lm.entity_id
                                        WHERE lm.service_id = s.id AND le.vdcm_id = ANY($4::uuid[])))
), top AS (
  SELECT *, count(*) OVER () AS total FROM cand
  ORDER BY rnk, ` + healthRankSQL + `, name, id LIMIT $2
)
SELECT top.id::text, top.name, top.channel_id, top.health, b.label, b.val, b.ord, coalesce(e.name, ''), top.total
FROM top
LEFT JOIN entity e ON e.id = top.eid
LEFT JOIN ` + bestOf(pattern, valuesOf(entityFields)) + ` ON true
CROSS JOIN LATERAL (
  SELECT t.label, t.val, t.ord, ` + rankOf(pattern, "t.val") + ` AS rnk
  FROM (VALUES (0, 'name', top.name), (1, 'channel ID', top.channel_id), (2, h.label, h.val)) AS t(ord, label, val)
  WHERE ` + hit(pattern, "t.val") + `
  ORDER BY rnk, t.ord LIMIT 1) b
ORDER BY top.rnk, ` + strings.ReplaceAll(healthRankSQL, "health", "top.health") + `, top.name, top.id`
}

// healthOrder ranks a health state, worst first.
func healthOrder(h string) int {
	switch h {
	case "ALARM":
		return 0
	case "WARNING":
		return 1
	case "UNKNOWN":
		return 2
	case "MAINTENANCE":
		return 3
	}
	return 4
}

// findServices lists the services that match. Services that read the same input service are one merged service
// (internal/servicegroup), so their hits are one hit: the best one speaks for the group, the id is the group id and
// the health the worst of the group. The query takes some more rows than asked for so that collapsing does not leave
// the list short; total is then an upper bound when members of one group are not all among the rows read.
func findServices(ctx context.Context, pool *pgxpool.Pool, q query, limit int, devices []string) (Group, error) {
	g := Group{Kind: "service", Items: []Item{}}
	fetch := limit * 4
	if fetch > 4*maxPerKind {
		fetch = 4 * maxPerKind
	}
	rows, err := pool.Query(ctx, servicesSQL(q.pattern), q.withRaw(q.args(fetch, q.unsafeJSON(), devices))...)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	var all []Item
	for rows.Next() {
		var it Item
		var channel, label, val, via string
		var ord int
		if err := rows.Scan(&it.ID, &it.Title, &channel, &it.Health, &label, &val, &ord, &via, &g.Total); err != nil {
			return g, err
		}
		it.ServiceID = it.ID
		it.Subtitle = channel
		if ord == 2 && via != "" {
			it.Subtitle = joinNonEmpty(" · ", channel, "via "+via)
		}
		it.MatchedOn = label
		q.finish(&it, val)
		all = append(all, it)
	}
	if err := rows.Err(); err != nil {
		return g, err
	}
	rows.Close()
	mm, err := servicegroup.Load(ctx, pool)
	if err != nil {
		mm = servicegroup.Empty() // the list is still right, only with a row for each service
	}
	worst := map[string]string{}
	var members []string
	for _, it := range all {
		for _, m := range mm.Members(it.ID) {
			members = append(members, m)
		}
	}
	if hr, err := pool.Query(ctx, `SELECT id::text, health FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`, members); err == nil {
		for hr.Next() {
			var id, h string
			if hr.Scan(&id, &h) == nil {
				gid := mm.GroupOf(id)
				if cur, ok := worst[gid]; !ok || healthOrder(h) < healthOrder(cur) {
					worst[gid] = h
				}
			}
		}
		hr.Close()
	}
	seen := map[string]bool{}
	collapsed := 0
	for _, it := range all {
		gid := mm.GroupOf(it.ID)
		if seen[gid] {
			collapsed++
			continue
		}
		seen[gid] = true
		if h, ok := worst[gid]; ok {
			it.Health = h
		}
		it.ID, it.ServiceID = gid, gid
		if len(g.Items) < limit {
			g.Items = append(g.Items, it)
		}
	}
	if g.Total -= collapsed; g.Total < len(g.Items) {
		g.Total = len(g.Items)
	}
	return g, nil
}

func vdcmsSQL(pattern bool) string {
	return `
SELECT v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), v.mgmt_host, v.health, h.label, h.val, count(*) OVER ()
FROM vdcm v CROSS JOIN LATERAL (
  SELECT t.label, t.val, t.ord, ` + rankOfMatched(pattern, "t.val") + ` AS rnk
  FROM (VALUES
    (0, 'name', v.name),
    (1, 'device name', v.device_name),
    (2, 'management host', v.mgmt_host),
    (3, 'tag', (SELECT x FROM unnest(v.tags) x WHERE ` + hit(pattern, "x") + ` ORDER BY x LIMIT 1)),
    (4, 'interface address', (SELECT ip FROM vdcm_interface i CROSS JOIN LATERAL unnest(i.ip_addresses) ip
                              WHERE i.vdcm_id = v.id AND ` + hit(pattern, "ip") + ` ORDER BY ip LIMIT 1))
  ) AS t(ord, label, val)
  WHERE ` + hit(pattern, "t.val") + `
  ORDER BY rnk, t.ord LIMIT 1) h
WHERE v.removed_at IS NULL AND ($3::uuid[] IS NULL OR v.id = ANY($3::uuid[]))
ORDER BY h.rnk, h.ord, CASE v.health WHEN 'ALARM' THEN 0 WHEN 'WARNING' THEN 1 WHEN 'UNKNOWN' THEN 2 WHEN 'MAINTENANCE' THEN 3 ELSE 4 END, v.name, v.id
LIMIT $2`
}

func findVDCMs(ctx context.Context, pool *pgxpool.Pool, q query, limit int, devices []string) (Group, error) {
	g := Group{Kind: "vdcm", Items: []Item{}}
	rows, err := pool.Query(ctx, vdcmsSQL(q.pattern), q.args(limit, devices)...)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var host, label, val string
		if err := rows.Scan(&it.ID, &it.Title, &host, &it.Health, &label, &val, &g.Total); err != nil {
			return g, err
		}
		it.VDCMID = it.ID
		it.Subtitle = host
		it.MatchedOn = label
		q.finish(&it, val)
		g.Items = append(g.Items, it)
	}
	return g, rows.Err()
}

// addressFields is entityFields with the name left out for an entity that a service owns.
func addressFields() []field {
	out := slices.Clone(entityFields)
	out[0].expr = "CASE WHEN EXISTS (SELECT 1 FROM service_member m WHERE m.entity_id = e.id) THEN NULL ELSE e.name END"
	return out
}

// addressesSQL finds entities by their address-like attributes. A name alone does not make an entity an
// address hit when a service owns the entity (the service group already shows that), but an entity that no
// service owns can only be found here by its name.
func addressesSQL(pattern bool) string {
	return `
WITH hit AS (
  SELECT r.id, r.vdcm_id, r.kind, r.name,
         LEAST(r.ar, CASE WHEN r.nr < 9 AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.entity_id = r.id) THEN r.nr ELSE 9 END) AS rnk,
         count(*) OVER () AS total
  FROM (` + entityRankedSQL(pattern) + `) r
  JOIN vdcm v ON v.id = r.vdcm_id AND v.removed_at IS NULL AND ($4::uuid[] IS NULL OR v.id = ANY($4::uuid[]))
  WHERE LEAST(r.ar, CASE WHEN r.nr < 9 AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.entity_id = r.id) THEN r.nr ELSE 9 END) < 9
  ORDER BY rnk, r.name, r.id
  LIMIT $2
)
SELECT hit.id::text, hit.vdcm_id::text, hit.kind, hit.name, h.label, h.val, hit.total,
       coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), coalesce(sv.id::text, ''), coalesce(sv.name, '')
FROM hit
JOIN entity e ON e.id = hit.id
JOIN vdcm v ON v.id = hit.vdcm_id
CROSS JOIN ` + bestOf(pattern, valuesOf(addressFields())) + `
LEFT JOIN LATERAL (
  SELECT s.id, s.name FROM service_member m JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
  WHERE m.entity_id = hit.id ORDER BY s.name, s.id LIMIT 1) sv ON true
ORDER BY hit.rnk, hit.name, hit.id`
}

func findAddresses(ctx context.Context, pool *pgxpool.Pool, q query, limit int, devices []string) (Group, error) {
	g := Group{Kind: "address", Items: []Item{}}
	rows, err := pool.Query(ctx, addressesSQL(q.pattern), q.withRaw(q.args(limit, q.unsafeJSON(), devices))...)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var kind, name, label, val, vdcmName, svcName string
		if err := rows.Scan(&it.EntityID, &it.VDCMID, &kind, &name, &label, &val, &g.Total, &vdcmName, &it.ServiceID, &svcName); err != nil {
			return g, err
		}
		it.ID = it.EntityID
		it.Title = val
		it.Subtitle = joinNonEmpty(" · ", strings.ReplaceAll(kind, "_", " ")+" "+name, vdcmName, ifSet("service ", svcName))
		it.MatchedOn = label
		q.finish(&it, val)
		g.Items = append(g.Items, it)
	}
	return g, rows.Err()
}

// alarmsSQL searches the open alarms only (open, flapping, clearing): name, subject and the top-level
// values of the detail document.
func alarmsSQL(pattern bool) string {
	return `
SELECT a.id::text, a.name, a.severity, a.vdcm_id::text, coalesce(a.entity_id::text, ''),
       coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), a.subject, h.label, h.val, count(*) OVER ()
FROM alarm a JOIN vdcm v ON v.id = a.vdcm_id
CROSS JOIN LATERAL (
  SELECT t.label, t.val, t.ord, ` + rankOfMatched(pattern, "t.val") + ` AS rnk
  FROM (VALUES
    (0, 'name', a.name),
    (1, 'subject', a.subject),
    (2, 'detail', CASE WHEN jsonb_typeof(a.detail) = 'object' THEN
        (SELECT kv.value FROM jsonb_each_text(a.detail) kv WHERE ` + hit(pattern, "kv.value") + ` ORDER BY kv.key LIMIT 1) END)
  ) AS t(ord, label, val)
  WHERE ` + hit(pattern, "t.val") + `
  ORDER BY rnk, t.ord LIMIT 1) h
WHERE a.state IN ('open','flapping','clearing') AND ($3::uuid[] IS NULL OR a.vdcm_id = ANY($3::uuid[]))
ORDER BY h.rnk, CASE a.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END, a.opened_at DESC, a.id
LIMIT $2`
}

func findAlarms(ctx context.Context, pool *pgxpool.Pool, q query, limit int, devices []string) (Group, error) {
	g := Group{Kind: "alarm", Items: []Item{}}
	rows, err := pool.Query(ctx, alarmsSQL(q.pattern), q.args(limit, devices)...)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var vdcmName, subject, label, val string
		if err := rows.Scan(&it.ID, &it.Title, &it.Severity, &it.VDCMID, &it.EntityID, &vdcmName, &subject, &label, &val, &g.Total); err != nil {
			return g, err
		}
		it.Subtitle = joinNonEmpty(" · ", subject, vdcmName)
		it.MatchedOn = label
		q.finish(&it, val)
		g.Items = append(g.Items, it)
	}
	return g, rows.Err()
}

func ifSet(prefix, v string) string {
	if v == "" {
		return ""
	}
	return prefix + v
}

func joinNonEmpty(sep string, parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, strings.TrimSpace(p))
		}
	}
	return strings.Join(out, sep)
}

// snippet returns val, shortened to about snippetRunes runes around the first match of q so a long URL
// or detail value stays readable and the highlighted part is in it.
func snippet(val, q string) string {
	r := []rune(val)
	if len(r) <= snippetRunes {
		return val
	}
	lr, qr := []rune(strings.ToLower(val)), []rune(strings.ToLower(q))
	at := 0
	if len(lr) == len(r) { // lower-casing can change the length of exotic text: then show the start
		for i := 0; i+len(qr) <= len(lr); i++ {
			if string(lr[i:i+len(qr)]) == string(qr) {
				at = i
				break
			}
		}
	}
	from := max(0, at-snippetRunes/3)
	to := min(len(r), from+snippetRunes)
	out := string(r[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(r) {
		out += "…"
	}
	return out
}
