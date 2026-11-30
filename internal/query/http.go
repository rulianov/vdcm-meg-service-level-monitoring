// Package query serves the read-only monitor API: overview, services, alarms
// (docs/API_SPEC.md §3.2-§3.4).
package query

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/textmatch"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the read API.
type Handlers struct {
	Pool  *pgxpool.Pool
	Auth  Guard
	Clock clock.Clock
	// Settings, if set, tells how the Services list groups channels; without it the default applies.
	Settings *appsettings.Store
	// Protection tells the rule behind the notes of a protected service; nil means the default.
	Protection *appsettings.ProtectionCache
	// Paths gives the protection view of the services (service.redundancy); nil leaves it out.
	Paths ProtectionSource
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/overview", h.Auth.Require(auth.RoleViewer, h.overview))
	mux.Handle("GET /api/v1/services", h.Auth.Require(auth.RoleViewer, h.services))
	mux.Handle("GET /api/v1/services/{id}", h.Auth.Require(auth.RoleViewer, h.service))
	mux.Handle("GET /api/v1/services/{id}/issues", h.Auth.Require(auth.RoleViewer, h.serviceIssues))
	mux.Handle("GET /api/v1/alarms", h.Auth.Require(auth.RoleViewer, h.alarms))
	mux.Handle("GET /api/v1/alarms/{id}", h.Auth.Require(auth.RoleViewer, h.alarm))
	mux.Handle("GET /api/v1/vdcms/{id}/entities", h.Auth.Require(auth.RoleViewer, h.entities))
	h.registerIncidents(mux)
	h.registerAlarmPolicy(mux)
}

// ---- shapes -----------------------------------------------------------------

type entityRef struct {
	EntityID string `json:"entityId,omitempty"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Kind     string `json:"kind,omitempty"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is the real network endpoint of an SRT, RIST or Zixi input or output (internal/netendpoint), next to the
	// label, which keeps the internal port. Absent for every other entity.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
}

type issue struct {
	AlarmID  string    `json:"alarmId"`
	Title    string    `json:"title"`
	Severity string    `json:"severity"`
	Where    entityRef `json:"where"`
	Since    time.Time `json:"since"`
}

// serviceIdentity is the stored identity basis of a service.
type serviceIdentity struct {
	// Basis is sync_id, channel_id, name, generic_name or anchor (correlation.Basis*).
	Basis string `json:"basis"`
	// Confidence is 0 to 1; Reliable is Confidence >= 0.70.
	Confidence float64 `json:"confidence"`
	Reliable   bool    `json:"reliable"`
	// Reason says in words why (several sentences, "; " apart).
	Reason string `json:"reason"`
	// Service names the member the identity is that of, for a merged service whose members are not all the same.
	Service string `json:"service,omitempty"`
}

type serviceSummary struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ChannelID   string    `json:"channelId,omitempty"`
	Health      string    `json:"health"`
	HealthSince time.Time `json:"healthSince"`
	Protected   bool      `json:"protected"`
	Functions   []string  `json:"functions"`
	VDCMs       []vdcmTag `json:"vdcms"`
	WorstIssue  *issue    `json:"worstIssue,omitempty"`
	AlarmCount  int       `json:"alarmCount"`
	Tags        []string  `json:"tags"`
	// Notes say why a protected service is WARNING when no alarm does (a backup leg or backup input carries it).
	Notes []string `json:"notes,omitempty"`
	// DeviceTags are the tags of the service's devices: the sorted (without regard to case), de-duplicated union;
	// [] when none has a tag. Each device's own tags are in vdcms[].tags.
	DeviceTags []string `json:"deviceTags"`
	// The merged service (merged.go): a row speaks for every service that reads the same input service. A service
	// that shares its input with nobody is a merged service of one: MemberCount 1, no Members, no Names. ID is then
	// the group id (the smallest member id); every member id opens the same page.
	MemberCount int `json:"memberCount"`
	// Members is the breakdown, worst first; empty for a single service, capped (MembersTruncated).
	Members          []memberBrief `json:"members"`
	MembersTruncated bool          `json:"membersTruncated,omitempty"`
	// Names are the other distinct names of the members when they are not all the same ([] otherwise).
	Names []string `json:"names"`
	// HealthCounts is the number of members in each health state ({"OK": 3, "ALARM": 1}).
	HealthCounts map[string]int `json:"healthCounts"`
	// Relations are the backup relations the service takes part in (relations.go), [] when it has none. They are
	// read for the services of a page and for the detail, never for the rows that paging skips.
	Relations []serviceRelation `json:"relations"`
	// Redundancy is what the service says about its protection: whether it has a backup, whether it is on its main or
	// on a backup now, and the state of each device that carries a leg (redundancy.go). Absent for a service that holds
	// no redundancy group and outside the groups model, so every other row renders as before.
	Redundancy *path.ProtectionView `json:"redundancy,omitempty"`
	// Identity is how far the identity of the service can be trusted (docs/DESIGN_PROGRAMME_LEVEL.md sections 6 and 8): what the service is
	// based on and the confidence, as the correlation engine stored them. For a merged service the least reliable member speaks. Absent
	// until the engine has assessed the service.
	Identity *serviceIdentity `json:"identity,omitempty"`
	// holdsGroups: the service is the main service of redundancy groups (servicegroup.HoldsGroupsSQL); it only decides
	// the name of a merged service and is not sent.
	holdsGroups bool
}

// serviceGroup is the channel view of the service list: every instance of one channel (the same
// channel on separate gateways or outputs) under one row that carries the worst of them.
type serviceGroup struct {
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	ChannelID   string           `json:"channelId,omitempty"`
	Health      string           `json:"health"`
	HealthSince time.Time        `json:"healthSince"`
	Functions   []string         `json:"functions"`
	VDCMs       []vdcmTag        `json:"vdcms"`
	WorstIssue  *issue           `json:"worstIssue,omitempty"`
	AlarmCount  int              `json:"alarmCount"`
	Count       int              `json:"count"`
	Notes       []string         `json:"notes,omitempty"`
	DeviceTags  []string         `json:"deviceTags"`
	Services    []serviceSummary `json:"services"`
}

type vdcmTag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Tags are the device's own tags ([] when it has none).
	Tags []string `json:"tags"`
}

type alarmBody struct {
	ID            string          `json:"id"`
	Origin        string          `json:"origin"`
	Name          string          `json:"name"`
	Severity      string          `json:"severity"`
	VDCMSeverity  string          `json:"vdcmSeverity,omitempty"`
	Category      string          `json:"category"`
	State         string          `json:"state"`
	Impact        string          `json:"impact"`
	Role          string          `json:"role"`
	Subject       entityRef       `json:"subject"`
	SubjectText   string          `json:"subjectText,omitempty"`
	Detail        json.RawMessage `json:"detail"`
	OpenedAt      time.Time       `json:"openedAt"`
	ClearedAt     *time.Time      `json:"clearedAt,omitempty"`
	ClearInferred bool            `json:"clearInferred,omitempty"`
	FlapCount     int             `json:"flapCount"`
	Services      []serviceRef    `json:"services,omitempty"`
	IncidentID    string          `json:"incidentId,omitempty"`
	RootCauseID   string          `json:"rootCauseId,omitempty"`
	Ack           *ackInfo        `json:"ack,omitempty"`
	// StateSince is when the alarm entered its state (the soak, hold-down and
	// flap timers run from it); Suppressed marks an occurrence that ended inside
	// its raise soak and never opened.
	StateSince *time.Time `json:"stateSince,omitempty"`
	Suppressed bool       `json:"suppressed,omitempty"`
	// Raised is the raw condition: false while a cleared alarm is held (clearing)
	// or a flapping alarm is between two raises.
	Raised bool `json:"raised"`
	// PIDs are the PIDs the alarm is about (detail.measureDetail.PID, else the subject text); [] when it has none.
	PIDs []string `json:"pids"`
	// Tracking (alarmtrack.go): how to find the alarm on the vDCM and how it ended. The vDCM sends no id of its own
	// for an alarm; IdentityKey is what its raise and its clear message share. DurationSeconds is raise to clear
	// (absent while the alarm is not cleared). ClearedBy is device, inferred, mask, merged or monitor.
	// RaiseNumber and ClearNumber are the vDCM's sequence numbers of the two messages, absent when unknown.
	IdentityKey     string `json:"identityKey,omitempty"`
	IdentityText    string `json:"identityText,omitempty"`
	DurationSeconds *int64 `json:"durationSeconds,omitempty"`
	ClearedBy       string `json:"clearedBy,omitempty"`
	RaiseNumber     int    `json:"raiseNumber,omitempty"`
	ClearNumber     int    `json:"clearNumber,omitempty"`
	// DeviceTags are the tags of the alarm's device ([] when it has none).
	DeviceTags []string `json:"deviceTags"`
}

type ackInfo struct {
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Comment string    `json:"comment,omitempty"`
	Stale   bool      `json:"stale"`
}

type serviceRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Health string `json:"health"`
}

// severityRank orders alarms for display: critical first.
const severityRankSQL = `CASE a.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END`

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
	n, err := strconv.Atoi(r.URL.Query().Get("cursor"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	if textmatch.IsPatternError(err) { // a regular expression PostgreSQL refuses (too complex, or its syntax differs): the user's to fix
		httpx.WriteProblem(w, r, http.StatusBadRequest, "q is not a regular expression the database accepts: simplify it")
		return
	}
	if r.Context().Err() == nil {
		_ = err // the pool error may contain connection details: it is logged by the server, not sent
	}
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

// ---- services ---------------------------------------------------------------

// openServiceAlarmsSQL is the set of ids of the open alarms of service s (a parenthesised query, one row per alarm
// even when the alarm is reached both ways): the alarms of its member entities and, while a backup service is on air,
// the alarms the incident engine derived the service for (service.DerivedImpactSQL; only its alarm_id and service_id
// are read). The alarm count and the worst issue of a summary read it. The service table is aliased s.
const openServiceAlarmsSQL = `(
  SELECT a.id FROM service_member m JOIN alarm a ON a.entity_id = m.entity_id AND a.state IN ('open','flapping','clearing')
  WHERE m.service_id = s.id
  UNION
  SELECT a.id FROM (` + service.DerivedImpactSQL + `) d JOIN alarm a ON a.id = d.alarm_uuid AND a.state IN ('open','flapping','clearing')
  WHERE d.service_uuid = s.id)`

// summaryCols and summaryJoin are the two halves of summarySQL around "FROM service s". A paged list puts a page of
// services between them (summaryPageSQL), so that the per-service subqueries run for the rows of the page and not for
// every row the OFFSET skips.
var summaryCols = `
SELECT s.id::text, s.name, s.channel_id, s.health, s.health_since, s.protected, s.functions, s.tags,
  coalesce((SELECT jsonb_agg(DISTINCT jsonb_build_object('id', v.id::text, 'name', coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
              'tags', coalesce(to_jsonb(v.tags), '[]'::jsonb)))
            FROM service_member m JOIN entity e ON e.id=m.entity_id JOIN vdcm v ON v.id=e.vdcm_id
            WHERE m.service_id=s.id), '[]'::jsonb),
  (SELECT count(*) FROM ` + openServiceAlarmsSQL + ` u),
  w.alarm_id, w.name, w.severity, w.opened_at, w.entity_id, w.vdcm_id, w.vdcm_name, w.kind, w.label, w.protocol, w.net,
  ` + servicegroup.HoldsGroupsSQL("s") + `,
  s.identity_basis, s.identity_confidence, s.identity_reason`

const summaryJoin = `
LEFT JOIN LATERAL (
  SELECT a.id::text AS alarm_id, a.name, a.severity, a.opened_at, e.id::text AS entity_id, v.id::text AS vdcm_id,
         coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host) AS vdcm_name, e.kind, coalesce(nullif(e.name,''), e.sw_ref) AS label, e.protocol,
         e.attrs->'netEndpoint' AS net
  FROM ` + openServiceAlarmsSQL + ` u
  JOIN alarm a ON a.id = u.id
  LEFT JOIN entity e ON e.id = a.entity_id JOIN vdcm v ON v.id = a.vdcm_id
  ORDER BY ` + severityRankSQL + `, a.opened_at LIMIT 1
) w ON true`

var summarySQL = summaryCols + `
FROM service s` + summaryJoin

func scanSummary(row pgx.Row) (serviceSummary, error) {
	var s serviceSummary
	var vdcms []byte
	var wID, wName, wSev, wEnt, wVdcm, wVName, wKind, wLabel, wProto *string
	var iBasis, iReason *string
	var iConf *float32
	var wNet []byte
	var wAt *time.Time
	if err := row.Scan(&s.ID, &s.Name, &s.ChannelID, &s.Health, &s.HealthSince, &s.Protected, &s.Functions, &s.Tags, &vdcms, &s.AlarmCount,
		&wID, &wName, &wSev, &wAt, &wEnt, &wVdcm, &wVName, &wKind, &wLabel, &wProto, &wNet, &s.holdsGroups, &iBasis, &iConf, &iReason); err != nil {
		return s, err
	}
	if iBasis != nil && iConf != nil {
		// The stored value is a float32 (real); the threshold is compared in that type, as the filter identity=unreliable does in SQL (::real),
		// so that exactly 0.70 is reliable in both.
		s.Identity = &serviceIdentity{Basis: *iBasis, Confidence: float64(*iConf), Reliable: *iConf >= float32(service.ReliableIdentity)}
		if iReason != nil {
			s.Identity.Reason = *iReason
		}
		s.Identity.Confidence = math.Round(s.Identity.Confidence*100) / 100
	}
	s.MemberCount, s.Members, s.Names, s.HealthCounts = 1, []memberBrief{}, []string{}, map[string]int{s.Health: 1}
	_ = json.Unmarshal(vdcms, &s.VDCMs)
	for i := range s.VDCMs {
		if s.VDCMs[i].Tags == nil {
			s.VDCMs[i].Tags = []string{}
		}
	}
	s.DeviceTags = deviceTagsOf(s.VDCMs)
	if s.Functions == nil {
		s.Functions = []string{}
	}
	if s.Tags == nil {
		s.Tags = []string{}
	}
	if wID != nil {
		s.WorstIssue = &issue{AlarmID: *wID, Title: *wName, Severity: *wSev, Since: *wAt,
			Where: entityRef{EntityID: deref(wEnt), VDCMID: deref(wVdcm), VDCMName: deref(wVName), Kind: deref(wKind), Label: deref(wLabel), Protocol: deref(wProto),
				Endpoint: netendpoint.FromJSON(deref(wKind), deref(wProto), wNet)}}
	}
	return s, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// healthOrder sorts the worst first.
const healthOrderSQL = `CASE s.health WHEN 'ALARM' THEN 0 WHEN 'WARNING' THEN 1 WHEN 'UNKNOWN' THEN 2 WHEN 'MAINTENANCE' THEN 3 ELSE 4 END`

// serviceUnits answers GET /services: one row per merged service (merged.go), or one per service with merge=off (the
// pickers that attach a rule, a mask or a purge to a real service id). Filtering, counting, ordering and paging are
// done on the groups in SQL, so a page and the total are right whatever the groups look like.
func (h *Handlers) services(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	spec, mm, ok := h.unitFilters(w, r, q)
	if !ok {
		return
	}
	cteSQL, args := spec.cte(mm)
	if q.Get("group") == "channel" {
		h.serviceChannels(w, r, mm, cteSQL, args)
		return
	}
	var total int
	if err := h.Pool.QueryRow(r.Context(), cteSQL+` SELECT count(*) FROM u`, args...).Scan(&total); err != nil {
		h.fail(w, r, "count services", err)
		return
	}
	limit, off := limitOf(r, 100, 500), offsetOf(r)
	gids, err := h.queryStrings(r.Context(), cteSQL+` SELECT u.gid::text FROM u ORDER BY u.ho, u.nk, u.gid LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(off), args...)
	if err != nil {
		h.fail(w, r, "list services", err)
		return
	}
	units, err := h.unitSummaries(r.Context(), mm, gids, false)
	if err != nil {
		h.fail(w, r, "read services", err)
		return
	}
	h.withRelations(r.Context(), mm, units)
	items := []serviceSummary{}
	for _, g := range gids {
		if u, ok := units[g]; ok {
			items = append(items, u)
		}
	}
	resp := map[string]any{"items": items, "total": total}
	if off+len(gids) < total {
		resp["nextCursor"] = strconv.Itoa(off + len(gids))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// unitFilters reads the filter parameters of GET /services into a unitSpec and loads the merge groups (none with
// merge=off). It answers the request itself and returns false when it cannot go on.
func (h *Handlers) unitFilters(w http.ResponseWriter, r *http.Request, q url.Values) (*unitSpec, *servicegroup.Groups, bool) {
	spec := &unitSpec{}
	if states := q["state"]; len(states) > 0 {
		spec.states(states)
	}
	if mode := textmatch.FromQuery(q); strings.TrimSpace(q.Get("q")) != "" {
		t, problem := mode.One(q.Get("q"), maxFilterTextRunes)
		if problem != "" {
			httpx.WriteProblem(w, r, http.StatusBadRequest, problem)
			return nil, nil, false
		}
		// Any member's name, id or channel id, or the name or address of any entity of any member. A plain search is a
		// substring (ILIKE); whole word and regular expression are a case-insensitive pattern match (internal/textmatch).
		if mode.Pattern() {
			spec.any(`(s.name ~* ? OR s.channel_id ~* ? OR s.id::text ~* ? OR EXISTS (
			SELECT 1 FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id=s.id
			AND (e.name ~* ? OR e.attrs->>'metricTS' ~* ? OR e.attrs->>'netAddress' ~* ?)))`, t)
		} else {
			spec.any(`(s.name ILIKE '%'||?||'%' OR s.channel_id ILIKE '%'||?||'%' OR s.id::text ILIKE '%'||?||'%' OR EXISTS (
			SELECT 1 FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id=s.id
			AND (e.name ILIKE '%'||?||'%' OR e.attrs->>'metricTS' ILIKE '%'||?||'%' OR e.attrs->>'netAddress' ILIKE '%'||?||'%')))`, t)
		}
	}
	if v := q.Get("vdcmId"); v != "" {
		if httpx.IsUUID(v) { // compare the uuid column itself: a cast to text cannot use the index
			spec.any(`EXISTS (SELECT 1 FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id=s.id AND e.vdcm_id = ?::uuid)`, v)
		} else {
			spec.anyConst("false") // not an id, so no device has it
		}
	}
	if f := q["function"]; len(f) > 0 {
		spec.any("s.functions && ?::text[]", f)
	}
	// tag: a service matches when it carries any of the tags (repeatable, case-insensitive).
	if t := lowerTags(q["tag"]); len(t) > 0 {
		spec.any("EXISTS (SELECT 1 FROM unnest(s.tags) st WHERE lower(st) = ANY(?::text[]))", t)
	}
	// identity=unreliable: a service whose identity confidence is below 0.70 (a merged service when any member is). A service the engine has not
	// assessed yet is not listed: "not assessed" is not "unreliable".
	if v := q.Get("identity"); v != "" {
		if v != "unreliable" {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "identity must be unreliable")
			return nil, nil, false
		}
		spec.any("s.identity_confidence < ?::real", service.ReliableIdentity)
	}
	sel, ok := h.selection(w, r, q)
	if !ok {
		return nil, nil, false
	}
	if sel.On() {
		spec.any(serviceOnDevicesSQL("s", "?"), sel.DeviceIDs)
	}
	mm := servicegroup.Empty()
	if q.Get("merge") != "off" {
		var err error
		if mm, err = servicegroup.Load(r.Context(), h.Pool); err != nil {
			h.fail(w, r, "group services", err)
			return nil, nil, false
		}
	}
	return spec, mm, true
}

// queryStrings runs a query that returns one text column.
func (h *Handlers) queryStrings(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := h.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// normChannelSQL writes a channel id or name with case, spaces and punctuation ignored, so "AP-Bot"
// and "AP Bot" are one channel; it is empty for text without letters or digits.
func normChannelSQL(expr string) string {
	return `nullif(lower(regexp_replace(` + expr + `, '[^[:alnum:]]+', '', 'g')), '')`
}

// serviceChannels answers GET /services?group=channel: the merged services, grouped by channel as the Admin setting
// says (every instance of one channel on separate gateways or outputs under one row), worst first, paged by channel
// so a channel is never split between pages. A merged service is one instance; a channel key is that of the group's
// channel id, else its name. total is the number of channels.
func (h *Handlers) serviceChannels(w http.ResponseWriter, r *http.Request, mm *servicegroup.Groups, cteSQL string, args []any) {
	cfg := appsettings.DefaultServices()
	if h.Settings != nil {
		if v, _, err := h.Settings.Services(r.Context()); err == nil {
			cfg = v
		}
	}
	keySQL := channelKeyUnitSQL(cfg.GroupBy)
	var total int
	if err := h.Pool.QueryRow(r.Context(), cteSQL+` SELECT count(DISTINCT `+keySQL+`) FROM u`, args...).Scan(&total); err != nil {
		h.fail(w, r, "count services", err)
		return
	}
	limit, off := limitOf(r, 100, 500), offsetOf(r)
	keys, err := h.queryStrings(r.Context(), cteSQL+` SELECT k FROM (
		SELECT `+keySQL+` AS k, min(u.ho) AS ho, min(u.nk) AS nm FROM u GROUP BY 1
	) g ORDER BY ho, nm, k LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(off), args...)
	if err != nil {
		h.fail(w, r, "list services", err)
		return
	}
	items := []serviceGroup{}
	if len(keys) > 0 {
		keyArg := "$" + strconv.Itoa(len(args)+1)
		rows, err := h.Pool.Query(r.Context(), cteSQL+` SELECT u.gid::text, `+keySQL+` FROM u WHERE `+keySQL+` = ANY(`+keyArg+`)`, append(slices.Clone(args), keys)...)
		if err != nil {
			h.fail(w, r, "list services", err)
			return
		}
		keyOf := map[string]string{}
		var gids []string
		for rows.Next() {
			var id, k string
			if err := rows.Scan(&id, &k); err != nil {
				rows.Close()
				h.fail(w, r, "read services", err)
				return
			}
			keyOf[id] = k
			gids = append(gids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			h.fail(w, r, "read services", err)
			return
		}
		units, err := h.unitSummaries(r.Context(), mm, gids, false)
		if err != nil {
			h.fail(w, r, "read services", err)
			return
		}
		h.withRelations(r.Context(), mm, units)
		svs := make([]serviceSummary, 0, len(units))
		for _, u := range units {
			svs = append(svs, u)
		}
		unitOrder(svs) // worst first, so the first one speaks for the channel
		byKey := map[string]*serviceGroup{}
		for _, sv := range svs {
			k := keyOf[sv.ID]
			g := byKey[k]
			if g == nil {
				g = &serviceGroup{Key: k, Name: sv.Name, Health: sv.Health, HealthSince: sv.HealthSince, Functions: []string{}, VDCMs: []vdcmTag{}, DeviceTags: []string{}, WorstIssue: sv.WorstIssue}
				byKey[k] = g
			}
			g.add(sv)
		}
		for _, k := range keys {
			if g := byKey[k]; g != nil {
				// Without grouping a row is one service and carries its own name: the naming choice is for groups only (the
				// Admin page greys it out then), and stays saved for when grouping is turned on again.
				if cfg.NameFrom == appsettings.NameFromChannelID && cfg.GroupBy != appsettings.GroupNone {
					g.nameAfterChannelID()
				}
				items = append(items, *g)
			}
		}
	}
	resp := map[string]any{"items": items, "total": total, "grouping": cfg}
	if off+len(keys) < total {
		resp["nextCursor"] = strconv.Itoa(off + len(keys))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// nameAfterChannelID calls the group by its Channel ID, taken from its worst instance that has one.
func (g *serviceGroup) nameAfterChannelID() {
	for _, sv := range g.Services {
		if sv.ChannelID != "" {
			g.Name = sv.ChannelID
			return
		}
	}
}

// add counts one more instance of the channel and folds in what the row shows about it.
func (g *serviceGroup) add(sv serviceSummary) {
	g.Services = append(g.Services, sv)
	g.Count++
	g.AlarmCount += sv.AlarmCount
	if g.ChannelID == "" {
		g.ChannelID = sv.ChannelID
	}
	g.Notes = append(g.Notes, sv.Notes...)
	if g.WorstIssue == nil {
		g.WorstIssue = sv.WorstIssue
	}
	for _, f := range sv.Functions {
		if !slices.Contains(g.Functions, f) {
			g.Functions = append(g.Functions, f)
		}
	}
	for _, v := range sv.VDCMs {
		if !slices.ContainsFunc(g.VDCMs, func(t vdcmTag) bool { return t.ID == v.ID }) {
			g.VDCMs = append(g.VDCMs, v)
		}
	}
	g.DeviceTags = devicetag.Union(g.DeviceTags, sv.DeviceTags)
}

// service answers GET /services/{id} for the merged service the id belongs to: any member id (an old link, a deep
// link) opens the same page. service.id is the canonical id (the group id); requestedId is what was asked for, so the
// page can replace its URL. members are the entities of all the member services, each once, with the services that
// own it.
func (h *Handlers) service(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	mm, err := servicegroup.Load(r.Context(), h.Pool)
	if err != nil {
		h.fail(w, r, "group services", err)
		return
	}
	// A retired service that was merged into another opens the service that carries it now (an old link, a bookmark,
	// an incident that names it); forwardedFrom says so. Its own alarms, incidents and history stay readable by its id.
	requested := id
	var forwardedFrom any
	if to, ok := servicegroup.ForwardedTo(r.Context(), h.Pool, id); ok {
		var name string
		_ = h.Pool.QueryRow(r.Context(), `SELECT name FROM service WHERE id = $1::uuid`, id).Scan(&name)
		forwardedFrom = map[string]string{"id": id, "name": name}
		id = to
	}
	gid := mm.GroupOf(id)
	units, err := h.unitSummaries(r.Context(), mm, []string{gid}, true)
	if err != nil {
		h.fail(w, r, "read the service", err)
		return
	}
	h.withRelations(r.Context(), mm, units)
	s, ok := units[gid]
	if !ok {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	rows, err := h.Pool.Query(r.Context(), `SELECT e.id::text, e.kind, coalesce(nullif(e.name,''), e.sw_ref), e.protocol, e.attrs, m.role,
		v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), m.service_id::text
		FROM service_member m JOIN entity e ON e.id=m.entity_id JOIN vdcm v ON v.id=e.vdcm_id
		WHERE m.service_id = ANY($1::uuid[]) ORDER BY m.role, e.kind, e.name, e.id, m.service_id`, mm.Members(id))
	if err != nil {
		h.fail(w, r, "read members", err)
		return
	}
	defer rows.Close()
	type member struct {
		entityRef
		Role  string         `json:"role"`
		Attrs map[string]any `json:"attrs,omitempty"`
		// ServiceIDs are the member services the entity belongs to (the shared input belongs to all of them).
		ServiceIDs []string `json:"serviceIds"`
	}
	members := []member{}
	at := map[string]int{}
	for rows.Next() {
		var m member
		var attrs []byte
		var svc string
		if err := rows.Scan(&m.EntityID, &m.Kind, &m.Label, &m.Protocol, &attrs, &m.Role, &m.VDCMID, &m.VDCMName, &svc); err != nil {
			h.fail(w, r, "read members", err)
			return
		}
		if i, seen := at[m.EntityID]; seen {
			members[i].ServiceIDs = append(members[i].ServiceIDs, svc)
			if members[i].Role == "receiver" && m.Role != "receiver" {
				members[i].Role = m.Role // it forwards the stream for one of the services: it is on a path
			}
			continue
		}
		_ = json.Unmarshal(attrs, &m.Attrs)
		m.Endpoint = netendpoint.View(m.Kind, m.Protocol, m.Attrs)
		m.ServiceIDs = []string{svc}
		at[m.EntityID] = len(members)
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		h.fail(w, r, "read members", err)
		return
	}
	resp := map[string]any{"service": s, "members": members, "deviceTags": s.DeviceTags, "requestedId": requested}
	if forwardedFrom != nil {
		resp["forwardedFrom"] = forwardedFrom
	}
	// A retired service that nothing took over still opens by its id (its alarms, incidents and history stay readable),
	// but it is not a live service: its health is the UNKNOWN it was reset to and its path is the last one it had.
	// retiredAt says so, so that a page does not show it as a service that has just lost contact.
	var retiredAt *time.Time
	if err := h.Pool.QueryRow(r.Context(), `SELECT retired_at FROM service WHERE id = $1::uuid`, gid).Scan(&retiredAt); err == nil && retiredAt != nil {
		resp["retiredAt"] = retiredAt.UTC()
		// The live service that holds at least half of its members is what replaced it (a row the monitor built and the
		// correlation merged away a moment later): a page offers it, so an old link or a recent-pages entry has a way on.
		var sid, sname string
		if err := h.Pool.QueryRow(r.Context(), `SELECT s.id::text, s.name FROM service s
			JOIN service_member m ON m.service_id = s.id
			JOIN service_member o ON o.entity_id = m.entity_id AND o.service_id = $1::uuid
			WHERE s.retired_at IS NULL AND s.id <> $1::uuid
			GROUP BY s.id, s.name, s.created_at
			HAVING count(*) * 2 >= (SELECT count(*) FROM service_member WHERE service_id = $1::uuid)
			ORDER BY count(*) DESC, s.created_at LIMIT 1`, gid).Scan(&sid, &sname); err == nil {
			resp["successor"] = map[string]string{"id": sid, "name": sname}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// serviceIssues answers GET /services/{id}/issues with the open alarms of every member of the merged service.
func (h *Handlers) serviceIssues(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var exists bool
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	if err := h.Pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM service WHERE id = $1::uuid)`, id).Scan(&exists); err != nil || !exists {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	mm, err := servicegroup.Load(r.Context(), h.Pool)
	if err != nil {
		h.fail(w, r, "group services", err)
		return
	}
	items, err := h.queryAlarms(r.Context(), `a.state IN ('open','flapping','clearing') AND `+alarmInServicesSQL("$1"),
		[]any{mm.Members(id)}, 500, 0)
	if err != nil {
		h.fail(w, r, "read issues", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// ---- alarms -----------------------------------------------------------------

const alarmCols = `
SELECT a.id::text, a.origin, a.name, a.severity, a.vdcm_severity, a.category, a.state, a.impact, a.role, a.subject, a.detail,
  a.opened_at, a.cleared_at, a.clear_inferred, a.flap_count,
  coalesce(a.incident_id::text,''), coalesce(a.root_alarm_id::text,''), a.ack_by, a.ack_at, a.ack_comment, coalesce(i.ack_stale, false),
  a.state_since, a.suppressed, a.cond_active,
  v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
  coalesce(e.id::text,''), coalesce(e.kind,''), coalesce(nullif(e.name,''), e.sw_ref, ''), coalesce(e.protocol,''),
  v.tags, e.attrs->'netEndpoint'
`

const alarmJoins = `
JOIN vdcm v ON v.id=a.vdcm_id LEFT JOIN entity e ON e.id=a.entity_id LEFT JOIN incident i ON i.id=a.incident_id`

const alarmSQL = alarmCols + `
FROM alarm a` + alarmJoins

func scanAlarm(row pgx.Row) (alarmBody, error) {
	var a alarmBody
	var detail []byte
	var ackBy, ackComment *string
	var ackAt *time.Time
	var ackStale bool
	var devTags []string
	var net []byte
	err := row.Scan(&a.ID, &a.Origin, &a.Name, &a.Severity, &a.VDCMSeverity, &a.Category, &a.State, &a.Impact, &a.Role, &a.SubjectText, &detail,
		&a.OpenedAt, &a.ClearedAt, &a.ClearInferred, &a.FlapCount,
		&a.IncidentID, &a.RootCauseID, &ackBy, &ackAt, &ackComment, &ackStale, &a.StateSince, &a.Suppressed, &a.Raised,
		&a.Subject.VDCMID, &a.Subject.VDCMName, &a.Subject.EntityID, &a.Subject.Kind, &a.Subject.Label, &a.Subject.Protocol,
		&devTags, &net)
	a.Subject.Endpoint = netendpoint.FromJSON(a.Subject.Kind, a.Subject.Protocol, net)
	a.Detail = detail
	a.DeviceTags = devicetag.Union(devTags)
	a.PIDs = pidsOf(a.SubjectText, detail)
	a.DurationSeconds = durationSeconds(a.OpenedAt, a.ClearedAt)
	if ackBy != nil && ackAt != nil {
		a.Ack = &ackInfo{By: *ackBy, At: *ackAt, Comment: deref(ackComment), Stale: ackStale}
	}
	if a.Subject.EntityID == "" {
		a.Subject.Label = a.Subject.VDCMName // a node-level alarm belongs to the device itself
	}
	return a, err
}

func (h *Handlers) queryAlarms(ctx context.Context, where string, args []any, limit, off int) ([]alarmBody, error) {
	// The page is cut from the alarm table first and joined to its vDCM, entity and incident afterwards: the joins
	// before the sort made a list of the cleared alarms (millions) read all of them. Every caller's condition looks at
	// the alarm only (alias a, or subqueries of their own).
	order := ` ORDER BY ` + severityRankSQL + `, a.opened_at DESC, a.id`
	rows, err := h.Pool.Query(ctx, alarmCols+` FROM (SELECT * FROM alarm a WHERE `+where+order+` LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(off)+`) a`+alarmJoins+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []alarmBody{}
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// alarmFilter turns the filter parameters of GET /alarms into a WHERE clause over alarm a. The bulk acknowledge
// of everything that matches reads the filter the same way.
func alarmFilter(q url.Values, sel *devicetag.Selection) (where string, args []any, problem string) {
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
	// "open" is what counts: open, flapping and clearing (held for the clear
	// soak). Soaking alarms are not confirmed yet and have their own filter;
	// "cleared" leaves out the occurrences that ended inside their raise soak
	// (suppressed=true lists those). A state can also be named exactly.
	switch st := q.Get("state"); st {
	case "", "open":
		filter = append(filter, "a.state IN ('open','flapping','clearing')")
	case "cleared":
		filter = append(filter, "a.state = 'cleared'")
		if q.Get("suppressed") != "true" {
			filter = append(filter, "NOT a.suppressed")
		}
	case "soaking", "flapping", "clearing":
		add("a.state = ?", st)
	case "all":
	default:
		return "", nil, "state must be open, soaking, flapping, clearing, cleared or all"
	}
	if q.Get("suppressed") == "true" && q.Get("state") != "cleared" {
		filter = append(filter, "a.suppressed")
	}
	if v := q.Get("incidentId"); v != "" {
		addID("a.incident_id = ?::uuid", v)
	}
	if v := q["role"]; len(v) > 0 {
		add("a.role = ANY(?)", v)
	}
	if v := q["impact"]; len(v) > 0 {
		add("a.impact = ANY(?)", v)
	}
	switch q.Get("acknowledged") {
	case "true":
		filter = append(filter, "a.ack_at IS NOT NULL")
	case "false":
		filter = append(filter, "a.ack_at IS NULL")
	}
	if v := q["severity"]; len(v) > 0 {
		add("a.severity = ANY(?)", v)
	}
	if v := q["category"]; len(v) > 0 {
		add("a.category = ANY(?)", v)
	}
	if v := q.Get("vdcmId"); v != "" {
		addID("a.vdcm_id = ?::uuid", v)
	}
	if v := q.Get("entityId"); v != "" {
		addID("a.entity_id = ?::uuid", v)
	}
	if v := q.Get("name"); v != "" {
		add("a.name ILIKE '%'||?||'%'", v)
	}
	if v := q["serviceId"]; len(v) > 0 {
		// The handler has already widened a service id to every member of its merged service (expandServiceIDs).
		addIDs(alarmInServicesSQL("?"), v)
	}
	if sel.On() {
		add("a.vdcm_id = ANY(?::uuid[])", sel.DeviceIDs)
	}
	switch q.Get("bound") {
	case "true":
		filter = append(filter, "a.entity_id IS NOT NULL")
	case "false":
		filter = append(filter, "a.entity_id IS NULL")
	}
	// from / to: the alarm was open at any time in the range (listfilter.go).
	if problem := timeRangeFilter(q, "a.opened_at", "a.cleared_at", add); problem != "" {
		return "", nil, problem
	}
	terms, names, mode, problem := filterParts(q)
	if problem != "" {
		return "", nil, problem
	}
	textFilter(mode, terms, alarmTermSQL, alarmTermPatternSQL, add)
	for _, n := range names { // "Service Loss" in quotes: exactly that alarm name
		add("lower(a.name) = lower(?::text)", n)
	}
	where = strings.Join(filter, " AND ")
	if where == "" {
		where = "true"
	}
	return where, args, ""
}

func (h *Handlers) alarms(w http.ResponseWriter, r *http.Request) {
	r, cancel := withFilterTimeout(r)
	defer cancel()
	sel, ok := h.selection(w, r, r.URL.Query())
	if !ok {
		return
	}
	where, args, problem := alarmFilter(h.expandServiceIDs(r.Context(), r.URL.Query()), sel)
	if problem != "" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, problem)
		return
	}
	var total int
	if err := h.Pool.QueryRow(r.Context(), `SELECT count(*) FROM alarm a WHERE `+where, args...).Scan(&total); err != nil {
		h.fail(w, r, "count alarms", err)
		return
	}
	limit, off := limitOf(r, 100, 500), offsetOf(r)
	items, err := h.queryAlarms(r.Context(), where, args, limit, off)
	if err != nil {
		h.fail(w, r, "list alarms", err)
		return
	}
	h.attachServices(r.Context(), items)
	h.attachTracking(r.Context(), items, false)
	resp := map[string]any{"items": items, "total": total}
	if off+len(items) < total {
		resp["nextCursor"] = strconv.Itoa(off + len(items))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// attachServices fills in the services each alarm affects, with one query for
// the whole page. A failure leaves the lists empty: the alarms are still useful.
func (h *Handlers) attachServices(ctx context.Context, items []alarmBody) {
	ids := make([]string, 0, len(items))
	at := map[string]int{}
	for i, a := range items {
		ids = append(ids, a.ID)
		at[a.ID] = i
	}
	if len(ids) == 0 {
		return
	}
	rows, err := h.Pool.Query(ctx, alarmServicesSQL, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var aid string
		var s serviceRef
		if rows.Scan(&aid, &s.ID, &s.Name, &s.Health) == nil {
			items[at[aid]].Services = append(items[at[aid]].Services, s)
		}
	}
}

func (h *Handlers) alarm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	a, err := scanAlarm(h.Pool.QueryRow(r.Context(), alarmSQL+` WHERE a.id = $1::uuid`, id))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	one := []alarmBody{a}
	h.attachTracking(r.Context(), one, true)
	a = one[0]
	svc, err := h.Pool.Query(r.Context(), alarmServicesSQL, []string{id})
	if err == nil {
		defer svc.Close()
		for svc.Next() {
			var s serviceRef
			var aid string
			if svc.Scan(&aid, &s.ID, &s.Name, &s.Health) == nil {
				a.Services = append(a.Services, s)
			}
		}
	}
	type event struct {
		At      time.Time       `json:"at"`
		Kind    string          `json:"kind"`
		Source  string          `json:"source"`
		Payload json.RawMessage `json:"payload"`
	}
	events := []event{}
	rows, err := h.Pool.Query(r.Context(), `SELECT at, kind, source, payload FROM alarm_event WHERE alarm_id = $1::uuid ORDER BY at, id`, id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var e event
			var p []byte
			if rows.Scan(&e.At, &e.Kind, &e.Source, &p) == nil {
				e.Payload = p
				events = append(events, e)
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"alarm": a, "events": events, "comments": h.commentsOf(r.Context(), `c.alarm_id = $1::uuid`, id), "deviceTags": a.DeviceTags})
}

// ---- entities ---------------------------------------------------------------

func (h *Handlers) entities(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var args = []any{id}
	where := "e.vdcm_id = $1::uuid AND e.removed_at IS NULL"
	if !httpx.IsUUID(id) {
		args, where = nil, "false AND e.removed_at IS NULL" // no such device: an empty list, as before
	}
	if k := r.URL.Query().Get("kind"); k != "" {
		args = append(args, k)
		where += " AND e.kind = $" + strconv.Itoa(len(args))
	}
	rows, err := h.Pool.Query(r.Context(), `SELECT e.id::text, e.kind, e.native_id, e.sw_ref, e.name, e.protocol, e.attrs, e.first_seen
		FROM entity e WHERE `+where+` ORDER BY e.kind, e.name, e.native_id LIMIT 5000`, args...)
	if err != nil {
		h.fail(w, r, "list entities", err)
		return
	}
	defer rows.Close()
	type ent struct {
		ID        string         `json:"id"`
		Kind      string         `json:"kind"`
		NativeID  string         `json:"nativeId"`
		SwRef     string         `json:"swRef,omitempty"`
		Name      string         `json:"name,omitempty"`
		Protocol  string         `json:"protocol,omitempty"`
		Attrs     map[string]any `json:"attrs,omitempty"`
		FirstSeen time.Time      `json:"firstSeen"`
	}
	items := []ent{}
	for rows.Next() {
		var e ent
		var attrs []byte
		if err := rows.Scan(&e.ID, &e.Kind, &e.NativeID, &e.SwRef, &e.Name, &e.Protocol, &attrs, &e.FirstSeen); err != nil {
			h.fail(w, r, "read entities", err)
			return
		}
		_ = json.Unmarshal(attrs, &e.Attrs)
		items = append(items, e)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// ---- overview ---------------------------------------------------------------

func (h *Handlers) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := h.Clock.Now()
	resp := map[string]any{"generatedAt": now}
	// With a device tag filter every number and list below is about the devices that carry the tags
	// (docs/API_SPEC.md, "Device tags"): services that have such a device, those devices, alarms on them,
	// activity of them.
	sel, ok := h.selection(w, r, r.URL.Query())
	if !ok {
		return
	}
	var tagArgs []any // the one parameter ($1) of the filtered queries: the devices
	vdcmOnly, alarmTag, alarmTagA, eventTag := "", "", "", ""
	if sel.On() {
		tagArgs = []any{sel.DeviceIDs}
		vdcmOnly = " AND id = ANY($1::uuid[])"
		alarmTag = " AND vdcm_id = ANY($1::uuid[])"
		alarmTagA = " AND a.vdcm_id = ANY($1::uuid[])"
		eventTag = " AND e.vdcm_id = ANY($1::uuid[])"
	}

	// The services are the merged services (merged.go): a decoder and a gateway of one input are one entry here, as in
	// the list the numbers lead to. With a device tag filter a group counts when any of its members has such a device.
	mm, err := servicegroup.Load(ctx, h.Pool)
	if err != nil {
		h.fail(w, r, "group services", err)
		return
	}
	spec := &unitSpec{}
	if sel.On() {
		spec.any(serviceOnDevicesSQL("s", "?"), sel.DeviceIDs)
	}
	counts := map[string]int{"total": 0, "ALARM": 0, "WARNING": 0, "OK": 0, "UNKNOWN": 0, "MAINTENANCE": 0}
	cteSQL, cteArgs := spec.cte(mm)
	rows, err := h.Pool.Query(ctx, cteSQL+` SELECT u.ho, count(*) FROM u GROUP BY u.ho`, cteArgs...)
	if err != nil {
		h.fail(w, r, "count services", err)
		return
	}
	for rows.Next() {
		var rank, n int
		if rows.Scan(&rank, &n) == nil && rank >= 0 && rank < len(healthByRank) {
			counts[healthByRank[rank]] = n
			counts["total"] += n
		}
	}
	rows.Close()
	resp["services"] = counts

	var vt, vup, vdown, vwarn int
	_ = h.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE rest_state='up'),
		count(*) FILTER (WHERE rest_state NOT IN ('up','unknown')), count(*) FILTER (WHERE health='WARNING')
		FROM vdcm WHERE removed_at IS NULL AND enabled`+vdcmOnly, tagArgs...).Scan(&vt, &vup, &vdown, &vwarn)
	resp["vdcms"] = map[string]int{"total": vt, "up": vup, "down": vdown, "degraded": vwarn}

	var open int
	var flapping, soaking int
	_ = h.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state IN ('open','flapping','clearing')), count(*) FILTER (WHERE state = 'flapping'),
		count(*) FILTER (WHERE state = 'soaking') FROM alarm WHERE state IN ('open','flapping','clearing','soaking')`+alarmTag, tagArgs...).Scan(&open, &flapping, &soaking)
	resp["alarms"] = map[string]int{"open": open, "flapping": flapping, "soaking": soaking}

	unhealthy := []serviceSummary{}
	uspec := &unitSpec{}
	if sel.On() {
		uspec.any(serviceOnDevicesSQL("s", "?"), sel.DeviceIDs)
	}
	uspec.states([]string{"ALARM", "WARNING", "UNKNOWN"})
	ucte, uargs := uspec.cte(mm)
	gids, err := h.queryStrings(ctx, ucte+` SELECT u.gid::text FROM u ORDER BY u.ho, u.since, u.nk, u.gid LIMIT 50`, uargs...)
	if err != nil {
		h.fail(w, r, "list unhealthy services", err)
		return
	}
	if units, err := h.unitSummaries(ctx, mm, gids, false); err != nil {
		h.fail(w, r, "read unhealthy services", err)
		return
	} else {
		for _, g := range gids {
			if u, ok := units[g]; ok {
				unhealthy = append(unhealthy, u)
			}
		}
	}
	unhealthyBody := map[string]any{"items": unhealthy, "total": counts["ALARM"] + counts["WARNING"] + counts["UNKNOWN"]}
	// The same services grouped by the incident that explains them (overviewgroups.go).
	h.addGroups(ctx, unhealthyBody, sel, mm)
	resp["unhealthy"] = unhealthyBody

	type act struct {
		At     time.Time `json:"at"`
		Kind   string    `json:"kind"`
		Text   string    `json:"text"`
		VDCMID string    `json:"vdcmId,omitempty"`
		// VDCMName is the device that produced the entry, as the vDCM list names it.
		VDCMName string `json:"vdcmName,omitempty"`
		// AlarmID and PIDs are set on the alarm entries: the alarm the line is about and the PIDs it concerns.
		AlarmID string   `json:"alarmId,omitempty"`
		PIDs    []string `json:"pids,omitempty"`
	}
	activity := []act{}
	// Each alarm line says in its kind what it is (alarm.raised, alarm.cleared, alarm.flapping) and in its
	// text which alarm, on what, with its PID and, for a clear, how long the alarm lasted (activityText).
	arows, err := h.Pool.Query(ctx, `
		(SELECT ev.at, 'alarm.' || CASE ev.kind WHEN 'flap_start' THEN 'flapping' ELSE ev.kind END,
		        a.vdcm_id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
		        a.id::text, a.name, coalesce(nullif(a.subject,''), v.mgmt_host), a.detail->'measureDetail', ev.kind,
		        coalesce(ev.payload->>'transitions',''), a.opened_at, a.cleared_at, ''::text
		   FROM alarm_event ev JOIN alarm a ON a.id=ev.alarm_id JOIN vdcm v ON v.id=a.vdcm_id
		   -- One 'raised' when an alarm opens (not when it starts soaking), one
		   -- 'flapping' when it starts to toggle, one 'cleared' at the end: the
		   -- cycles in between are in the alarm's own history, not the feed.
		   WHERE ev.kind IN ('raised','cleared','flap_start') AND ev.at > now() - interval '2 days'`+alarmTagA+` ORDER BY ev.at DESC LIMIT 20)
		UNION ALL
		(SELECT e.at, 'config_change', e.vdcm_id::text,
		        coalesce((SELECT coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host) FROM vdcm v WHERE v.id = e.vdcm_id), ''),
		        ''::text, ''::text, ''::text, NULL::jsonb, ''::text, ''::text, NULL::timestamptz, NULL::timestamptz,
		        coalesce(e.payload->>'change','changed') || ' ' || coalesce(e.payload->>'kind','') || ' ' || coalesce(e.payload->>'name','')
		   FROM event e WHERE e.kind = 'config_change' AND e.at > now() - interval '2 days'`+eventTag+` ORDER BY e.at DESC LIMIT 10)
		ORDER BY 1 DESC LIMIT 20`, tagArgs...)
	if err == nil {
		for arows.Next() {
			var a act
			var name, where, evKind, transitions, text string
			var measure []byte
			var opened, cleared *time.Time
			if arows.Scan(&a.At, &a.Kind, &a.VDCMID, &a.VDCMName, &a.AlarmID, &name, &where, &measure, &evKind, &transitions, &opened, &cleared, &text) != nil {
				continue
			}
			if a.AlarmID != "" {
				a.PIDs = pidsFromMeasure(where, measure)
				a.Text = activityText(name, where, a.PIDs, evKind, transitions, opened, cleared)
			} else {
				a.Text = text
			}
			activity = append(activity, a)
		}
		arows.Close()
	}
	resp["activity"] = activity
	httpx.WriteJSON(w, http.StatusOK, resp)
}
