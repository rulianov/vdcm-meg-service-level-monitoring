// Package timeline builds the merged history of a service: health changes,
// alarms, incidents, failovers, configuration changes, acknowledgements,
// notifications and maintenance windows (docs/API_SPEC.md §3.3 /timeline,
// docs/UI_DESIGN.md §4.3, task M3-08).
//
// Every source is read for the requested range, mapped to one Item shape,
// merged by time and then filtered and paged in memory. A service has some
// thousands of items per month at most, so this is simpler and more correct
// than paging each source separately.
package timeline

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarmtimeline"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/sla"
)

// Kinds of timeline items (the `kind` filter of the API).
const (
	KindState        = "state"
	KindIncident     = "incident"
	KindAlarm        = "alarm"
	KindFailover     = "failover"
	KindConfigChange = "config_change"
	KindMaintenance  = "maintenance"
	KindNotification = "notification"
	KindAck          = "ack"
)

// AllKinds lists the kinds in display order.
var AllKinds = []string{KindState, KindIncident, KindAlarm, KindFailover, KindConfigChange, KindMaintenance, KindNotification, KindAck}

// Item is one entry of the timeline.
type Item struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	// Sub refines Kind: alarm raised, cleared, severity_changed, flap;
	// incident opened, resolved; state service or vdcm (vdcm_up, vdcm_down for
	// recorded events); failover or switch_back; maintenance started, ended.
	Sub        string     `json:"sub,omitempty"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail,omitempty"`
	Severity   string     `json:"severity,omitempty"`
	State      string     `json:"state,omitempty"`
	FromState  string     `json:"fromState,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
	EntityID   string     `json:"entityId,omitempty"`
	Entity     string     `json:"entity,omitempty"`
	VDCMID     string     `json:"vdcmId,omitempty"`
	VDCMName   string     `json:"vdcmName,omitempty"`
	AlarmID    string     `json:"alarmId,omitempty"`
	IncidentID string     `json:"incidentId,omitempty"`
	Actor      string     `json:"actor,omitempty"`
	// Source is where the item came from: state_interval, alarm_event,
	// incident, path (derived failover), event, maintenance_window.
	Source string `json:"source"`
	// ServiceID and Service name the member service a service-level item (a health change) belongs to, when the
	// timeline is that of a merged service; absent otherwise.
	ServiceID string `json:"serviceId,omitempty"`
	Service   string `json:"service,omitempty"`
}

// Band is a stretch of time in one category, for the health band chart.
type Band struct {
	Cat  string    `json:"state"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Query is what the caller asks for.
type Query struct {
	From, To time.Time
	Kinds    []string
	// Severities keeps alarm and incident items of these severities only;
	// items without a severity are kept unless OnlySeverity is set.
	Severities []string
	EntityID   string
	Text       string
	// Oldest first when true (the default is newest first).
	Ascending bool
	Limit     int
	Offset    int
}

// Result is the answer.
type Result struct {
	From, To time.Time
	Items    []Item
	Total    int
	// Bands: the service's health over the range, with unmonitored time and
	// maintenance marked, for the band chart.
	Bands []Band
	// CollectingSince: when the history of the service starts; nil when
	// nothing has been recorded.
	CollectingSince *time.Time
	// Notes say what could not be included.
	Notes []string
}

// Builder reads the sources.
type Builder struct {
	Pool  *pgxpool.Pool
	Store *sla.Store
	// Maint is optional; without it maintenance windows are left out.
	Maint *maintenance.Store
	Clock clock.Clock
	// Groups, if set, makes the timeline the one of the whole merged service (internal/servicegroup): the items of
	// every member service together, and a health band that is the worst of the members at each moment.
	Groups servicegroup.Grouper
}

// ErrNotFound is returned for an unknown service.
var ErrNotFound = fmt.Errorf("no such service")

const perSourceLimit = 20000

func (b *Builder) now() time.Time {
	if b.Clock != nil {
		return b.Clock.Now()
	}
	return time.Now()
}

// Build returns one page of the timeline of the service, or of the merged service the id belongs to: the items of
// every member, each once (an alarm on the shared input is one item), and a health band that is the worst member
// health at each moment.
func (b *Builder) Build(ctx context.Context, serviceID string, q Query) (Result, error) {
	var res Result
	ids := []string{serviceID}
	if b.Groups != nil {
		ids = b.Groups.Members(ctx, serviceID)
	}
	var subs []sla.Subject
	for _, id := range ids {
		sub, ok, err := b.Store.Subject(ctx, sla.KindService, id)
		if err != nil {
			return res, err
		}
		if ok {
			subs = append(subs, sub)
		}
	}
	if len(subs) == 0 {
		return res, ErrNotFound
	}
	merged := len(subs) > 1
	res.From, res.To = q.From, q.To
	w := sla.Span{From: q.From, To: q.To}
	var items []Item
	seen := map[string]bool{}
	note := func(n string) {
		if !seen["note:"+n] {
			seen["note:"+n] = true
			res.Notes = append(res.Notes, n)
		}
	}

	for _, sub := range subs {
		add := func(more []Item, err error, what string) {
			if err != nil {
				note(what + " could not be read")
				return
			}
			for _, it := range more {
				if seen[it.ID] {
					continue // the same alarm or device event reached through two members
				}
				seen[it.ID] = true
				if merged && it.Kind == KindState && it.Sub == "service" {
					it.ServiceID, it.Service = sub.ID, sub.Name
				}
				items = append(items, it)
			}
		}
		more, err := b.states(ctx, sub, w)
		add(more, err, "health history")
		more, err = b.alarms(ctx, sub.ID, w)
		add(more, err, "alarm history")
		more, err = b.incidents(ctx, sub.ID, w)
		add(more, err, "incidents")
		more, err = b.events(ctx, sub, w)
		add(more, err, "events")
		more, err = b.failovers(ctx, sub, w)
		add(more, err, "failovers")
		if b.Maint != nil {
			more, err = b.maintenance(ctx, sub, w)
			add(more, err, "maintenance windows")
		} else {
			note("maintenance windows are not included")
		}
	}

	res.Items, res.Total = Select(items, q)
	if err := b.bands(ctx, subs, w, &res); err != nil {
		res.Notes = append(res.Notes, "the health band could not be built")
	}
	return res, nil
}

// Select filters, orders and pages the items. Total is the number after
// filtering and before paging.
func Select(items []Item, q Query) ([]Item, int) {
	kinds := toSet(q.Kinds)
	sevs := toSet(q.Severities)
	text := strings.ToLower(strings.TrimSpace(q.Text))
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if len(kinds) > 0 && !kinds[it.Kind] {
			continue
		}
		if len(sevs) > 0 && !sevs[it.Severity] {
			continue
		}
		if q.EntityID != "" && it.EntityID != q.EntityID {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(it.Title+" "+it.Detail+" "+it.Entity+" "+it.VDCMName+" "+it.Actor), text) {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			if q.Ascending {
				return out[i].At.Before(out[j].At)
			}
			return out[i].At.After(out[j].At)
		}
		return out[i].ID < out[j].ID
	})
	total := len(out)
	if q.Offset >= total {
		return []Item{}, total
	}
	out = out[q.Offset:]
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, total
}

func toSet(in []string) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	m := make(map[string]bool, len(in))
	for _, s := range in {
		m[s] = true
	}
	return m
}

func (b *Builder) states(ctx context.Context, sub sla.Subject, w sla.Span) ([]Item, error) {
	var out []Item
	// The service itself: one item per change, with the state it left.
	rows, err := b.Pool.Query(ctx, `
SELECT i.state, i.from_at, i.to_at, coalesce(i.cause_alarm_id::text,''), coalesce(i.cause_incident_id::text,''), coalesce(a.name,''),
       coalesce(prev.state,'')
FROM state_interval i
LEFT JOIN alarm a ON a.id = i.cause_alarm_id
LEFT JOIN LATERAL (SELECT p.state FROM state_interval p WHERE p.subject_type = i.subject_type AND p.subject_id = i.subject_id AND p.from_at < i.from_at
                   ORDER BY p.from_at DESC LIMIT 1) prev ON true
WHERE i.subject_type='service' AND i.subject_id=$1::uuid AND i.from_at >= $2 AND i.from_at < $3
ORDER BY i.from_at LIMIT `+fmt.Sprint(perSourceLimit), sub.ID, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var to *time.Time
		var cause string
		if err := rows.Scan(&it.State, &it.At, &to, &it.AlarmID, &it.IncidentID, &cause, &it.FromState); err != nil {
			return nil, err
		}
		it.ID = "st:" + sub.ID + ":" + it.At.UTC().Format(time.RFC3339Nano)
		it.Kind, it.Sub, it.Until, it.Source = KindState, "service", to, "state_interval"
		it.Severity = stateSeverity(it.State)
		if it.FromState != "" {
			it.Title = it.FromState + " → " + it.State
		} else {
			it.Title = "Health " + it.State
		}
		if cause != "" {
			it.Detail = cause
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The devices the service runs on: when one became unreachable.
	vids := make([]string, 0, len(sub.VDCMs))
	names := map[string]string{}
	for _, v := range sub.VDCMs {
		vids = append(vids, v.ID)
		names[v.ID] = v.Name
	}
	if len(vids) == 0 {
		return out, nil
	}
	vrows, err := b.Pool.Query(ctx, `SELECT i.subject_id::text, i.state, i.from_at, i.to_at FROM state_interval i
		WHERE i.subject_type='vdcm' AND i.subject_id = ANY($1::uuid[]) AND i.state IN ('ALARM','WARNING','UNKNOWN') AND i.from_at >= $2 AND i.from_at < $3
		ORDER BY i.from_at LIMIT `+fmt.Sprint(perSourceLimit), vids, w.From, w.To)
	if err != nil {
		return out, err
	}
	defer vrows.Close()
	for vrows.Next() {
		var it Item
		var to *time.Time
		if err := vrows.Scan(&it.VDCMID, &it.State, &it.At, &to); err != nil {
			return out, err
		}
		it.VDCMName = names[it.VDCMID]
		it.ID = "vs:" + it.VDCMID + ":" + it.At.UTC().Format(time.RFC3339Nano)
		it.Kind, it.Sub, it.Until, it.Source = KindState, "vdcm", to, "state_interval"
		it.Severity = stateSeverity(it.State)
		it.Title = "Device " + it.VDCMName + " " + it.State
		out = append(out, it)
	}
	return out, vrows.Err()
}

// stateSeverity gives health items a severity so that the severity filter
// reaches them too.
func stateSeverity(state string) string {
	switch state {
	case "ALARM":
		return "major"
	case "WARNING":
		return "warning"
	}
	return ""
}

func (b *Builder) alarms(ctx context.Context, serviceID string, w sla.Span) ([]Item, error) {
	rows, err := b.Pool.Query(ctx, `
SELECT ae.id, ae.at, ae.kind, ae.source, a.id::text, a.name, a.severity, coalesce(a.entity_id::text,''),
       coalesce(nullif(en.name,''), en.sw_ref, ''), v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), ae.payload, a.subject, a.detail->'measureDetail'
FROM alarm_event ae
JOIN alarm a ON a.id = ae.alarm_id
JOIN vdcm v ON v.id = a.vdcm_id
LEFT JOIN entity en ON en.id = a.entity_id
WHERE ae.at >= $2 AND ae.at < $3 AND ae.kind <> 'bound'
  AND (a.entity_id IN (SELECT entity_id FROM service_member WHERE service_id = $1::uuid)
       OR a.id IN (SELECT d.alarm_uuid FROM (`+service.DerivedImpactSQL+`) d WHERE d.service_uuid = $1::uuid))
ORDER BY ae.at LIMIT `+fmt.Sprint(perSourceLimit), serviceID, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		var evID int64
		var src string
		var payload, measure []byte
		var subject string
		if err := rows.Scan(&evID, &it.At, &it.Sub, &src, &it.AlarmID, &it.Title, &it.Severity, &it.EntityID, &it.Entity, &it.VDCMID, &it.VDCMName, &payload, &subject, &measure); err != nil {
			return nil, err
		}
		// A raise and its clear are two items of one alarm: the title says which alarm (and which PID), `sub` says which of the two.
		if pids := alarmtimeline.ExtractPIDs(subject, measure); len(pids) > 0 && !strings.Contains(strings.ToLower(subject), "pid "+strings.ToLower(pids[0])) {
			it.Title += " (PID " + strings.Join(pids, ", ") + ")"
		}
		it.ID = fmt.Sprintf("ae:%d", evID)
		it.Kind, it.Source = KindAlarm, "alarm_event"
		it.Detail = alarmDetail(it.Sub, src, payload)
		out = append(out, it)
	}
	return out, rows.Err()
}

// alarmDetail says how the event was learned and, for a clear, whether the
// time was inferred.
func alarmDetail(kind, source string, payload []byte) string {
	var p map[string]any
	_ = json.Unmarshal(payload, &p)
	parts := []string{"from " + strings.ReplaceAll(source, "_", " ")}
	if v, _ := p["inferred"].(bool); v {
		parts = append(parts, "clear time inferred")
	}
	if s, _ := p["from"].(string); s != "" && kind == "severity_changed" {
		if t, _ := p["to"].(string); t != "" {
			parts = append(parts, s+" → "+t)
		}
	}
	return strings.Join(parts, ", ")
}

func (b *Builder) incidents(ctx context.Context, serviceID string, w sla.Span) ([]Item, error) {
	rows, err := b.Pool.Query(ctx, `
SELECT i.id::text, i.title, i.severity, i.opened_at, i.resolved_at, s.impact, coalesce(i.root_entity_id::text,'')
FROM incident_service s JOIN incident i ON i.id = s.incident_id
WHERE s.service_id = $1::uuid AND ((i.opened_at >= $2 AND i.opened_at < $3) OR (i.resolved_at >= $2 AND i.resolved_at < $3))
ORDER BY i.opened_at LIMIT `+fmt.Sprint(perSourceLimit), serviceID, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var id, title, sev, impact, root string
		var opened time.Time
		var resolved *time.Time
		if err := rows.Scan(&id, &title, &sev, &opened, &resolved, &impact, &root); err != nil {
			return nil, err
		}
		if w.Contains(opened) {
			out = append(out, Item{ID: "io:" + id, At: opened, Kind: KindIncident, Sub: "opened", Title: title, Severity: sev,
				Detail: "impact: " + impact, IncidentID: id, EntityID: root, Until: resolved, Source: "incident"})
		}
		if resolved != nil && w.Contains(*resolved) {
			out = append(out, Item{ID: "ir:" + id, At: *resolved, Kind: KindIncident, Sub: "resolved", Title: title, Severity: sev,
				IncidentID: id, EntityID: root, Source: "incident"})
		}
	}
	return out, rows.Err()
}

// eventKind maps a recorded event kind to a timeline kind.
func eventKind(k string) string {
	switch k {
	case "config_change", "discovery", "correlation_change":
		return KindConfigChange
	case "ack", "comment":
		return KindAck
	case "notification", "silence":
		return KindNotification
	case "vdcm_up", "vdcm_down":
		return KindState
	}
	return k
}

func (b *Builder) events(ctx context.Context, sub sla.Subject, w sla.Span) ([]Item, error) {
	vids := make([]string, 0, len(sub.VDCMs))
	for _, v := range sub.VDCMs {
		vids = append(vids, v.ID)
	}
	rows, err := b.Pool.Query(ctx, `
SELECT e.id::text, e.at, e.kind, coalesce(e.entity_id::text,''), coalesce(nullif(en.name,''), en.sw_ref, ''),
       coalesce(e.vdcm_id::text,''), coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host, ''),
       coalesce(e.incident_id::text,''), e.actor, e.payload
FROM event e
LEFT JOIN entity en ON en.id = e.entity_id
LEFT JOIN vdcm v ON v.id = e.vdcm_id
WHERE e.at >= $2 AND e.at < $3 AND e.kind NOT IN ('failover','switch_back')
  AND (e.service_id = $1::uuid
       OR e.entity_id IN (SELECT entity_id FROM service_member WHERE service_id = $1::uuid)
       OR (e.kind IN ('vdcm_up','vdcm_down') AND e.vdcm_id = ANY($4::uuid[])))
ORDER BY e.at LIMIT `+fmt.Sprint(perSourceLimit), sub.ID, w.From, w.To, vids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var it Item
		var kind string
		var payload []byte
		if err := rows.Scan(&it.ID, &it.At, &kind, &it.EntityID, &it.Entity, &it.VDCMID, &it.VDCMName, &it.IncidentID, &it.Actor, &payload); err != nil {
			return nil, err
		}
		it.ID = "ev:" + it.ID
		it.Kind, it.Sub, it.Source = eventKind(kind), kind, "event"
		it.Title, it.Detail = describeEvent(kind, it.Entity, it.VDCMName, payload)
		out = append(out, it)
	}
	return out, rows.Err()
}

// describeEvent writes a one-line title from the payload conventions of the
// writers (discovery, correlation): change, kind, name.
func describeEvent(kind, entity, vdcm string, payload []byte) (title, detail string) {
	var p map[string]any
	_ = json.Unmarshal(payload, &p)
	str := func(k string) string { s, _ := p[k].(string); return s }
	switch kind {
	case "config_change", "discovery", "correlation_change":
		change := strings.ReplaceAll(str("change"), "_", " ")
		if change == "" {
			change = strings.ReplaceAll(kind, "_", " ")
		}
		what := strings.TrimSpace(strings.ReplaceAll(str("kind"), "_", " ") + " " + firstNonEmpty(str("name"), entity))
		title = strings.TrimSpace(change + " " + what)
		if c, ok := p["changes"]; ok {
			if b, err := json.Marshal(c); err == nil && len(b) < 400 {
				detail = string(b)
			}
		}
	case "vdcm_up", "vdcm_down":
		title = "Device " + vdcm + strings.TrimPrefix(strings.ReplaceAll(kind, "vdcm", ""), "_")
	case "ack":
		title = "Acknowledged"
		detail = str("comment")
	case "comment":
		title, detail = "Comment", str("text")
	case "notification":
		title = "Notification sent"
		detail = firstNonEmpty(str("channel"), str("summary"))
	case "silence":
		title, detail = "Silence set", str("reason")
	default:
		title = strings.ReplaceAll(kind, "_", " ")
	}
	return title, detail
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func (b *Builder) failovers(ctx context.Context, sub sla.Subject, w sla.Span) ([]Item, error) {
	fs, err := b.Store.Failovers(ctx, []string{sub.ID}, w)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(fs))
	for _, f := range fs {
		title := "Failover"
		if f.Kind == sla.KindSwitchBack {
			title = "Switch back"
		}
		it := Item{ID: fmt.Sprintf("fo:%s:%d:%s", f.Kind, f.Stage, f.At.UTC().Format(time.RFC3339Nano)), At: f.At, Kind: KindFailover, Sub: f.Kind,
			Title: title, Source: f.Source, Severity: "warning"}
		if f.From != "" || f.To != "" {
			it.Detail = fmt.Sprintf("stage %d: %s → %s", f.Stage, f.From, f.To)
		}
		out = append(out, it)
	}
	return out, nil
}

func (b *Builder) maintenance(ctx context.Context, sub sla.Subject, w sla.Span) ([]Item, error) {
	wins, err := b.Maint.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, win := range wins {
		if win.Scope.Empty() || !sla.Covers(win.Scope, sla.KindService, sub) {
			continue
		}
		for _, o := range win.Occurrences(w.From.Add(-time.Hour*24*31), w.To) {
			end := o.End
			if w.Contains(o.Start) {
				out = append(out, Item{ID: "ms:" + win.ID + ":" + o.Start.UTC().Format(time.RFC3339), At: o.Start, Kind: KindMaintenance, Sub: "started",
					Title: "Maintenance window", Detail: win.Reason, Until: &end, Actor: win.CreatedBy, Source: "maintenance_window"})
			}
			if w.Contains(o.End) {
				out = append(out, Item{ID: "me:" + win.ID + ":" + o.End.UTC().Format(time.RFC3339), At: o.End, Kind: KindMaintenance, Sub: "ended",
					Title: "Maintenance window ended", Detail: win.Reason, Actor: win.CreatedBy, Source: "maintenance_window"})
			}
		}
	}
	return out, nil
}

// bands classifies the range for the band chart and sets CollectingSince.
func (b *Builder) bands(ctx context.Context, subs []sla.Subject, w sla.Span, res *Result) error {
	end := w.To
	if now := b.now(); now.Before(end) {
		end = now
	}
	origin, ok, err := b.Store.Origin(ctx)
	if err != nil {
		return err
	}
	if !ok {
		res.Notes = append(res.Notes, "no health history has been recorded yet")
		return nil
	}
	ids := make([]string, 0, len(subs))
	for _, sub := range subs {
		ids = append(ids, sub.ID)
	}
	first, err := b.Store.FirstRecorded(ctx, sla.KindService, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if t, ok := first[id]; ok {
			if t.Before(origin) {
				t = origin
			}
			t = t.UTC()
			if res.CollectingSince == nil || t.Before(*res.CollectingSince) {
				res.CollectingSince = &t
			}
		}
	}
	if !end.After(w.From) {
		return nil
	}
	states, err := b.Store.States(ctx, sla.KindService, ids, sla.Span{From: w.From, To: end})
	if err != nil {
		return err
	}
	cov, err := b.Store.Coverage(ctx, sla.Span{From: w.From, To: end})
	if err != nil {
		return err
	}
	var mnt map[string][]sla.Span
	if b.Maint != nil {
		if m, err := (sla.PGMaintenance{Store: b.Maint}).Spans(ctx, sla.KindService, subs, sla.Span{From: w.From, To: end}); err == nil {
			mnt = m
		} else {
			res.Notes = append(res.Notes, "maintenance windows could not be read: the band does not mark planned work")
		}
	}
	var per [][]Band
	for _, sub := range subs {
		var bs []Band
		for _, s := range sla.Classify(sla.Input{Window: sla.Span{From: w.From, To: end}, States: states[sub.ID], Coverage: cov, Maintenance: mnt[sub.ID]}) {
			bs = append(bs, Band{Cat: s.Cat, From: s.From, To: s.To})
		}
		per = append(per, bs)
	}
	res.Bands = WorstBands(per)
	return nil
}

// bandRank orders the categories of a band by how bad they are; the merged band shows the worst member at each moment.
func bandRank(cat string) int {
	switch cat {
	case sla.Alarm:
		return 0
	case sla.Warning:
		return 1
	case sla.Unknown:
		return 2
	case sla.Unmonitored:
		return 3
	case sla.Maintenance:
		return 4
	}
	return 5
}

// WorstBands combines the bands of several services (each a list of consecutive stretches) into one: at every moment
// the category of the worst of them. A single list is returned as it is. Stretches of the same category that meet are
// joined.
func WorstBands(per [][]Band) []Band {
	if len(per) == 1 {
		return per[0]
	}
	cuts := map[time.Time]bool{}
	for _, bs := range per {
		for _, b := range bs {
			cuts[b.From], cuts[b.To] = true, true
		}
	}
	times := make([]time.Time, 0, len(cuts))
	for t := range cuts {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	var out []Band
	for i := 0; i+1 < len(times); i++ {
		from, to := times[i], times[i+1]
		cat, found := "", false
		for _, bs := range per {
			for _, b := range bs {
				if !b.From.After(from) && !b.To.Before(to) {
					if !found || bandRank(b.Cat) < bandRank(cat) {
						cat, found = b.Cat, true
					}
					break
				}
			}
		}
		if !found {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Cat == cat && out[n-1].To.Equal(from) {
			out[n-1].To = to
			continue
		}
		out = append(out, Band{Cat: cat, From: from, To: to})
	}
	return out
}
