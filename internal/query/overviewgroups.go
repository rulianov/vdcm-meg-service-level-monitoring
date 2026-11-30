package query

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/servicegroup"
)

// Root-cause grouping of the unhealthy services on the Overview
// (docs/UI_DESIGN.md §4.1, docs/API_SPEC.md §3.2): services that an open
// incident affects collapse into one row, so that one upstream failure does not
// fill the screen. The flat unhealthy.items list is unchanged; unhealthy.groups
// is the grouped form of the same services.

const (
	// overviewGroupLimit is the number of groups (rows) the overview returns.
	overviewGroupLimit = 50
	// overviewMemberLimit caps the other services listed in one group. The
	// rest are counted in others and listed by GET /incidents/{id}/services.
	overviewMemberLimit = 50
)

// overviewGroup is one row of the grouped list: the worst service of the group,
// how many other unhealthy services share its incident, and those services.
type overviewGroup struct {
	// Incident is the open incident the services share; null for a service no
	// incident explains (a protected service, for example).
	Incident *incidentBody `json:"incident"`
	// Lead is the worst service of the group.
	Lead serviceSummary `json:"lead"`
	// Others counts the unhealthy services of the group besides the lead; it is
	// the length of Members unless MembersTruncated.
	Others           int              `json:"others"`
	Members          []serviceSummary `json:"members"`
	MembersTruncated bool             `json:"membersTruncated,omitempty"`
}

// unhealthyRow is what the grouping needs to know about one unhealthy service.
type unhealthyRow struct {
	ID, Name, Health string
	Since            time.Time
	// Incident is the incident the service is grouped under, "" for none.
	Incident string
	// IncidentSev and IncidentAcked describe that incident.
	IncidentSev   string
	IncidentAcked bool
	// AlarmSev is the severity of the service's worst open alarm, "" for none.
	AlarmSev   string
	AlarmAcked bool
}

// groupDraft is a group before its rows are read.
type groupDraft struct {
	Incident string
	Members  []unhealthyRow // worst first; the first is the lead
}

func healthRank(h string) int {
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

func sevRank(s string) int {
	switch s {
	case "critical":
		return 0
	case "major":
		return 1
	case "minor":
		return 2
	case "warning":
		return 3
	case "info":
		return 4
	}
	return 5
}

// acked says whether the thing that explains the row has been acknowledged:
// the incident for a grouped service, the worst alarm for a lone one.
func (u unhealthyRow) acked() bool {
	if u.Incident != "" {
		return u.IncidentAcked
	}
	return u.AlarmAcked && u.AlarmSev != ""
}

// worseRow orders services worst first: state, then highest severity of the
// worst alarm, then unacknowledged first, then longest in that state.
func worseRow(a, b unhealthyRow) bool {
	if x, y := healthRank(a.Health), healthRank(b.Health); x != y {
		return x < y
	}
	if x, y := sevRank(a.AlarmSev), sevRank(b.AlarmSev); x != y {
		return x < y
	}
	if a.acked() != b.acked() {
		return !a.acked()
	}
	if !a.Since.Equal(b.Since) {
		return a.Since.Before(b.Since)
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

// severity is the severity a group is ordered by: the incident's when there is
// one (it is the highest effective severity over the services it affects), else
// the severity of the lead's worst alarm.
func (g groupDraft) severity() int {
	lead := g.Members[0]
	if lead.Incident != "" {
		return sevRank(lead.IncidentSev)
	}
	return sevRank(lead.AlarmSev)
}

// groupUnhealthy puts the services that share an incident into one group and
// orders the groups as docs/UI_DESIGN.md §4.1 asks: state of the lead (ALARM,
// WARNING, UNKNOWN), then highest severity, then unacknowledged first, then the
// longest in that state; every tie is broken by name and ID so the order does
// not move between refreshes. Every service is in exactly one group.
func groupUnhealthy(rows []unhealthyRow) []groupDraft {
	byIncident := map[string]*groupDraft{}
	var out []*groupDraft
	for _, r := range rows {
		if r.Incident == "" {
			out = append(out, &groupDraft{Members: []unhealthyRow{r}})
			continue
		}
		g := byIncident[r.Incident]
		if g == nil {
			g = &groupDraft{Incident: r.Incident}
			byIncident[r.Incident] = g
			out = append(out, g)
		}
		g.Members = append(g.Members, r)
	}
	for _, g := range out {
		sort.Slice(g.Members, func(i, j int) bool { return worseRow(g.Members[i], g.Members[j]) })
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		la, lb := a.Members[0], b.Members[0]
		if x, y := healthRank(la.Health), healthRank(lb.Health); x != y {
			return x < y
		}
		if x, y := a.severity(), b.severity(); x != y {
			return x < y
		}
		if la.acked() != lb.acked() {
			return !la.acked()
		}
		// The longest in that state: the earliest start among the members.
		sa, sb := earliest(a.Members), earliest(b.Members)
		if !sa.Equal(sb) {
			return sa.Before(sb)
		}
		if la.Name != lb.Name {
			return la.Name < lb.Name
		}
		return la.ID < lb.ID
	})
	res := make([]groupDraft, len(out))
	for i, g := range out {
		res[i] = *g
	}
	return res
}

func earliest(m []unhealthyRow) time.Time {
	t := m[0].Since
	for _, r := range m[1:] {
		if r.Since.Before(t) {
			t = r.Since
		}
	}
	return t
}

// unhealthyRows reads every unhealthy service with the open incident that
// explains it and the severity of its worst alarm. A service in several
// incidents is grouped under the one that matters most: impact on the service
// itself before impact on its redundancy, then the more severe, then the one
// that affects more services (the root cause), then the older.
func (h *Handlers) unhealthyRows(ctx context.Context, sel *devicetag.Selection) ([]unhealthyRow, error) {
	// With a device tag filter only the services that have a device carrying the tags are grouped.
	tagSQL, tagArgs := "", []any(nil)
	if sel.On() {
		tagSQL, tagArgs = " AND "+serviceOnDevicesSQL("s", "$1"), []any{sel.DeviceIDs}
	}
	// Set-based on purpose. The same answer as one LATERAL subquery per service gives, but the planner has to make no
	// guess about how many incidents are open: with statistics from before a storm it started from the open
	// incidents for each of the unhealthy services and took seconds.
	rows, err := h.Pool.Query(ctx, `
WITH u AS (
  SELECT s.id, s.name, s.health, s.health_since FROM service s
  WHERE s.retired_at IS NULL AND s.health IN ('ALARM','WARNING','UNKNOWN')`+tagSQL+`
), cnt AS (
  SELECT incident_id, count(*) AS n FROM incident_service WHERE until IS NULL GROUP BY 1
), pi AS (
  SELECT DISTINCT ON (x.service_id) x.service_id, i.id::text AS id, i.severity, i.state, i.ack_stale
  FROM u JOIN incident_service x ON x.service_id = u.id AND x.until IS NULL
         JOIN incident i ON i.id = x.incident_id AND i.state <> 'resolved'
         LEFT JOIN cnt ON cnt.incident_id = i.id
  ORDER BY x.service_id, (x.impact = 'service') DESC,
    CASE i.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END,
    coalesce(cnt.n, 0) DESC, i.opened_at, i.id
), wa AS (
  SELECT DISTINCT ON (m.service_id) m.service_id, a.severity, a.ack_at
  FROM u JOIN service_member m ON m.service_id = u.id
         JOIN alarm a ON a.entity_id = m.entity_id AND a.state IN ('open','flapping','clearing')
  ORDER BY m.service_id, `+severityRankSQL+`, a.opened_at
)
SELECT u.id::text, u.name, u.health, u.health_since,
  coalesce(pi.id, ''), coalesce(pi.severity, ''), coalesce(pi.state = 'acknowledged' AND NOT pi.ack_stale, false),
  coalesce(wa.severity, ''), coalesce(wa.ack_at IS NOT NULL, false)
FROM u LEFT JOIN pi ON pi.service_id = u.id LEFT JOIN wa ON wa.service_id = u.id`, tagArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []unhealthyRow
	for rows.Next() {
		var r unhealthyRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Health, &r.Since, &r.Incident, &r.IncidentSev, &r.IncidentAcked, &r.AlarmSev, &r.AlarmAcked); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// addGroups adds the grouped form to the unhealthy part of the overview. A
// failure costs the grouping, not the page: the flat list still answers.
func (h *Handlers) addGroups(ctx context.Context, body map[string]any, sel *devicetag.Selection, mm *servicegroup.Groups) {
	groups, groupTotal, grouped, err := h.unhealthyGroups(ctx, sel, mm)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("grouping the unhealthy services", "error", err.Error())
		}
		return
	}
	body["groups"], body["groupTotal"], body["groupedServices"] = groups, groupTotal, grouped
}

// unhealthyGroups returns the first overviewGroupLimit groups with their rows,
// the number of groups there are in all, and how many services the returned
// groups hold. Services of groups beyond the limit are not in any returned
// group, so total services = grouped + the services of the remaining groups.
func (h *Handlers) unhealthyGroups(ctx context.Context, sel *devicetag.Selection, mm *servicegroup.Groups) (groups []overviewGroup, groupTotal, grouped int, err error) {
	rows, err := h.unhealthyRows(ctx, sel)
	if err != nil {
		return nil, 0, 0, err
	}
	// The members of a merged service are one service here: one row, under the incident of its worst member.
	drafts := groupUnhealthy(foldUnhealthyRows(rows, mm))
	groupTotal = len(drafts)
	if len(drafts) > overviewGroupLimit {
		drafts = drafts[:overviewGroupLimit]
	}
	groups = []overviewGroup{}
	var ids, incs []string
	seenInc := map[string]bool{}
	for _, d := range drafts {
		grouped += len(d.Members)
		for i, m := range d.Members {
			if i <= overviewMemberLimit {
				ids = append(ids, m.ID)
			}
		}
		if d.Incident != "" && !seenInc[d.Incident] {
			seenInc[d.Incident] = true
			incs = append(incs, d.Incident)
		}
	}
	summaries, err := h.summariesByID(ctx, mm, ids)
	if err != nil {
		return nil, 0, 0, err
	}
	incidents, err := h.incidentsByID(ctx, incs)
	if err != nil {
		return nil, 0, 0, err
	}
	for _, d := range drafts {
		lead, ok := summaries[d.Members[0].ID]
		if !ok {
			continue // retired between the two reads
		}
		g := overviewGroup{Lead: lead, Members: []serviceSummary{}, Others: len(d.Members) - 1}
		if inc, ok := incidents[d.Incident]; ok {
			g.Incident = &inc
		}
		for i, m := range d.Members[1:] {
			if i >= overviewMemberLimit {
				g.MembersTruncated = true
				break
			}
			if s, ok := summaries[m.ID]; ok {
				g.Members = append(g.Members, s)
			}
		}
		groups = append(groups, g)
	}
	return groups, groupTotal, grouped, nil
}

// summariesByID reads the summaries (with the notes that explain a protected service) of the merged services with the
// given group ids.
func (h *Handlers) summariesByID(ctx context.Context, mm *servicegroup.Groups, ids []string) (map[string]serviceSummary, error) {
	return h.unitSummaries(ctx, mm, ids, false)
}

// foldUnhealthyRows turns the rows of the unhealthy member services into one row per merged service: the worst
// member's row (its incident, its alarm), with the group id as ID and the time the group has been in that state (the
// earliest of the members that are in it). The order of the first appearance of each group is kept.
func foldUnhealthyRows(rows []unhealthyRow, mm *servicegroup.Groups) []unhealthyRow {
	by := map[string][]unhealthyRow{}
	var order []string
	for _, r := range rows {
		g := mm.GroupOf(r.ID)
		if _, ok := by[g]; !ok {
			order = append(order, g)
		}
		by[g] = append(by[g], r)
	}
	out := make([]unhealthyRow, 0, len(order))
	for _, g := range order {
		rs := by[g]
		worst := rs[0]
		for _, r := range rs[1:] {
			if worseRow(r, worst) {
				worst = r
			}
		}
		for _, r := range rs {
			if r.Health == worst.Health && r.Since.Before(worst.Since) {
				worst.Since = r.Since
			}
		}
		worst.ID = g
		out = append(out, worst)
	}
	return out
}

// incidentsByID reads incidents in the shape of GET /incidents.
func (h *Handlers) incidentsByID(ctx context.Context, ids []string) (map[string]incidentBody, error) {
	out := map[string]incidentBody{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.Pool.Query(ctx, incidentSQL+` WHERE i.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		b, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out[b.ID] = b
	}
	return out, rows.Err()
}
