// Package reports serves the availability, top-offender and failover reports
// and the per-service availability (docs/API_SPEC.md §3.3 /availability and
// §3.11, docs/UI_DESIGN.md §4.10, tasks M5-06 and M6-10). The arithmetic is in
// internal/sla; this package groups, filters and presents.
package reports

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/sla"
)

// Group-by values of the availability report.
const (
	ByService = "service"
	ByTag     = "tag"
	ByHAGroup = "haGroup"
	ByVDCM    = "vdcm"
	// ByDeviceTag groups the services by the tags of their devices. A device is counted in the row of every one of
	// its tags, so a service whose devices carry several tags is in several rows (and once in the totals: the rows
	// can add up to more than the total). A service with a device that has no tag is also in the row "Untagged".
	ByDeviceTag = "deviceTag"
	// UntaggedKey is the key of the Untagged row (the same word as the deviceTag filter uses). The key of a tag row
	// is the tag in lower case, "tag:none" for a tag that is itself spelled none.
	UntaggedKey = "none"
)

// Incident is one of the worst incidents of a row.
type Incident struct {
	ID              string     `json:"id"`
	Title           string     `json:"title"`
	Severity        string     `json:"severity"`
	OpenedAt        time.Time  `json:"openedAt"`
	ResolvedAt      *time.Time `json:"resolvedAt,omitempty"`
	DurationSeconds int64      `json:"durationSeconds"`
}

// Row is one line of the availability report.
type Row struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	ServiceID string `json:"serviceId,omitempty"`
	VDCMID    string `json:"vdcmId,omitempty"`
	// VDCMs names the devices on a service's path, so that services that share a name are told apart.
	VDCMs []string `json:"vdcms,omitempty"`
	// Count is the number of services (or 1 for a service or vDCM) behind the row.
	Count int `json:"count"`
	// Availability is a fraction 0..1; null when nothing was monitored. A
	// subject without history never shows 100 %.
	Availability     *float64   `json:"availability"`
	HasData          bool       `json:"hasData"`
	CollectingSince  *time.Time `json:"collectingSince"`
	PeriodSeconds    int64      `json:"periodSeconds"`
	MonitoredSeconds int64      `json:"monitoredSeconds"`
	Coverage         float64    `json:"coverage"`

	OKSeconds          int64 `json:"okSeconds"`
	WarningSeconds     int64 `json:"warningSeconds"`
	AlarmSeconds       int64 `json:"alarmSeconds"`
	UnknownSeconds     int64 `json:"unknownSeconds"`
	MaintenanceSeconds int64 `json:"maintenanceSeconds"`
	UnmonitoredSeconds int64 `json:"unmonitoredSeconds"`

	Outages        int        `json:"outages"`
	OutageSeconds  int64      `json:"outageSeconds"`
	LongestOutage  int64      `json:"longestOutageSeconds"`
	Restored       int        `json:"restored"`
	MTTRSeconds    *float64   `json:"mttrSeconds"`
	Failovers      int        `json:"failovers"`
	IncidentCount  int        `json:"incidents"`
	WorstIncidents []Incident `json:"worstIncidents"`
	// ErroredSeconds is not computed (it needs the metric store); always null.
	ErroredSeconds *int64 `json:"erroredSeconds"`
}

// rowOf turns figures into a row.
func rowOf(key, name string, count int, f sla.Figures, p sla.Policy) Row {
	r := Row{Key: key, Name: name, Count: count, HasData: f.HasData(), CollectingSince: f.CollectingSince,
		PeriodSeconds: f.PeriodSeconds, MonitoredSeconds: f.Monitored(),
		OKSeconds: f.OK, WarningSeconds: f.Warning, AlarmSeconds: f.Alarm, UnknownSeconds: f.Unknown,
		MaintenanceSeconds: f.Maintenance, UnmonitoredSeconds: f.Unmonitored,
		Outages: f.Outages, OutageSeconds: f.Alarm, LongestOutage: f.Longest, Restored: f.Restored, Failovers: f.Failovers,
		WorstIncidents: []Incident{}}
	if a, ok := f.Availability(p); ok {
		r.Availability = &a
	}
	if m, ok := f.MTTR(); ok {
		r.MTTRSeconds = &m
	}
	if f.PeriodSeconds > 0 {
		r.Coverage = float64(f.Monitored()) / float64(f.PeriodSeconds)
		if r.Coverage > 1 {
			r.Coverage = 1
		}
	}
	return r
}

// Filter narrows the subjects of a report.
type Filter struct {
	Tag, VDCMID, HAGroupID, ServiceID, Text string
	// DeviceTag, when active, keeps the subjects that have a device among the devices it selects (a service on
	// devices with different selected tags matches either).
	DeviceTag *devicetag.Selection
}

// onSelectedDevice reports whether one of the subject's devices is among the devices of the device tag filter.
func (f Filter) onSelectedDevice(s sla.Subject) bool {
	if !f.DeviceTag.On() {
		return true
	}
	for _, v := range s.VDCMs {
		if slices.Contains(f.DeviceTag.DeviceIDs, v.ID) {
			return true
		}
	}
	return false
}

// keepTagRow reports whether the row of a tag (by its key) belongs to a report under the device tag filter: with
// a filter only the selected tags have rows.
func (f Filter) keepTagRow(key string) bool {
	if !f.DeviceTag.On() {
		return true
	}
	for _, t := range f.DeviceTag.Tags {
		if devicetag.Key(t) == key {
			return true
		}
	}
	return false
}

// keepUntaggedRow reports whether the Untagged row belongs to a report under the device tag filter.
func (f Filter) keepUntaggedRow() bool { return !f.DeviceTag.On() || f.DeviceTag.None }

func (f Filter) match(s sla.Subject) bool {
	if f.ServiceID != "" && s.ID != f.ServiceID {
		return false
	}
	if f.Tag != "" {
		found := false
		for _, t := range s.Tags {
			if strings.EqualFold(t, f.Tag) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if f.VDCMID != "" {
		found := false
		for _, v := range s.VDCMs {
			if v.ID == f.VDCMID {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if f.HAGroupID != "" {
		found := false
		for _, g := range s.HAGroupIDs() {
			if g == f.HAGroupID {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if !f.onSelectedDevice(s) {
		return false
	}
	if t := strings.ToLower(strings.TrimSpace(f.Text)); t != "" &&
		!strings.Contains(strings.ToLower(s.Name+" "+s.ChannelID), t) {
		return false
	}
	return true
}

// Reporter builds the reports.
type Reporter struct {
	Calc  *sla.Calculator
	Store *sla.Store
	Pool  *pgxpool.Pool
}

// Availability is the answer of the availability report.
type Availability struct {
	From, To time.Time
	GroupBy  string
	Policy   sla.Policy
	Rows     []Row
	Totals   Row
	Origin   *time.Time
	Notes    []string
}

// subjects loads the subjects a report covers. A filter on one service needs only that service, which is looked up by
// its key; loading every service to throw all but one away took half a second at 10,000 services.
func (r *Reporter) subjects(ctx context.Context, kind string, f Filter) ([]sla.Subject, error) {
	if kind == sla.KindService && f.ServiceID != "" {
		s, ok, err := r.Store.Subject(ctx, kind, f.ServiceID)
		if err != nil || !ok || s.Retired { // Subjects leaves retired services out
			return nil, err
		}
		return []sla.Subject{s}, nil
	}
	return r.Store.Subjects(ctx, kind, false)
}

// Availability computes the report.
func (r *Reporter) Availability(ctx context.Context, period sla.Span, groupBy string, f Filter, p sla.Policy) (Availability, error) {
	out := Availability{From: period.From, To: period.To, GroupBy: groupBy, Policy: p, Rows: []Row{}}
	kind := sla.KindService
	if groupBy == ByVDCM {
		kind = sla.KindVDCM
	}
	subs, err := r.subjects(ctx, kind, f)
	if err != nil {
		return out, err
	}
	kept := subs[:0]
	for _, s := range subs {
		if f.match(s) {
			kept = append(kept, s)
		}
	}
	subs = kept
	figs, meta, err := r.Calc.Compute(ctx, kind, subs, period)
	if err != nil {
		return out, err
	}
	out.Origin = meta.Origin
	if meta.Origin == nil {
		out.Notes = append(out.Notes, "The monitor has not recorded any health history yet.")
	}
	if meta.MaintenanceError != "" {
		out.Notes = append(out.Notes, meta.MaintenanceError)
	}
	out.Notes = append(out.Notes, "Errored seconds are not computed: they need the metric store, which these reports do not read.")

	groups := map[string]*group{}
	var order []string
	join := func(key, name, sid string, s sla.Subject) {
		g := groups[key]
		if g == nil {
			g = &group{key: key, name: name, subjectID: sid}
			groups[key] = g
			order = append(order, key)
		}
		g.members = append(g.members, s.ID)
	}
	var haNames map[string]string
	if groupBy == ByHAGroup {
		if haNames, err = r.Store.HAGroupNames(ctx); err != nil {
			return out, err
		}
	}
	var tagNames map[string]string // tag key -> the spelling shown (the most frequent one)
	if groupBy == ByDeviceTag {
		var pairs []devicetag.Pair
		for _, s := range subs {
			for _, v := range s.VDCMs {
				for _, t := range v.Tags {
					pairs = append(pairs, devicetag.Pair{Device: v.ID, Tag: t})
				}
			}
		}
		tagNames = map[string]string{}
		for _, c := range devicetag.Group(pairs) {
			tagNames[devicetag.Key(c.Tag)] = c.Tag
		}
	}
	multi := 0 // services counted in more than one device tag row
	ungrouped := 0
	for _, s := range subs {
		switch groupBy {
		case ByService, ByVDCM:
			join(s.ID, s.Name, s.ID, s)
		case ByTag:
			if len(s.Tags) == 0 {
				join("", "(no tag)", "", s)
			}
			for _, t := range s.Tags {
				join(t, t, "", s)
			}
		case ByDeviceTag:
			// Every device counts in each of its tags' rows, and in Untagged when it has none; a service is in a
			// row once however many of its devices put it there.
			seen := map[string]bool{}
			for _, v := range s.VDCMs {
				tags := devicetag.Union(v.Tags)
				if len(tags) == 0 {
					if f.keepUntaggedRow() && !seen[UntaggedKey] {
						seen[UntaggedKey] = true
						join(UntaggedKey, devicetag.UntaggedLabel, "", s)
					}
					continue
				}
				for _, t := range tags {
					k := devicetag.Key(t)
					if !f.keepTagRow(k) {
						continue
					}
					if k == UntaggedKey {
						k = "tag:" + k
					}
					if !seen[k] {
						seen[k] = true
						join(k, tagNames[devicetag.Key(t)], "", s)
					}
				}
			}
			if len(seen) > 1 {
				multi++
			}
		case ByHAGroup:
			gs := s.HAGroupIDs()
			if len(gs) == 0 {
				ungrouped++
			}
			for _, g := range gs {
				join(g, haNames[g], "", s)
			}
		}
	}
	if ungrouped > 0 {
		out.Notes = append(out.Notes, plural(ungrouped, "service")+" not in any HA group "+isAre(ungrouped)+" not listed.")
	}
	if multi > 0 {
		out.Notes = append(out.Notes, plural(multi, "service")+" "+map[bool]string{true: "has", false: "have"}[multi == 1]+" devices with more than one tag (or both tagged and untagged devices) and "+
			isAre(multi)+" counted in each of those rows, so the rows can add up to more than the total; the totals count every service once.")
	}

	incidents, err := r.incidentsFor(ctx, kind, keysOf(subs), period)
	if err != nil {
		out.Notes = append(out.Notes, "Incidents could not be read.")
	}
	var all sla.Figures
	subByID := make(map[string]sla.Subject, len(subs))
	for _, s := range subs {
		subByID[s.ID] = s
	}
	for _, key := range order {
		g := groups[key]
		var agg sla.Figures
		for _, id := range g.members {
			agg.Summary.Add(figs[id].Summary)
			agg.Failovers += figs[id].Failovers
			agg.PeriodSeconds = max(agg.PeriodSeconds, figs[id].PeriodSeconds)
			if t := figs[id].CollectingSince; t != nil && (agg.CollectingSince == nil || t.Before(*agg.CollectingSince)) {
				agg.CollectingSince = t
			}
		}
		row := rowOf(g.key, g.name, len(g.members), agg, p)
		if groupBy == ByService {
			row.ServiceID = g.subjectID
			for _, v := range subByID[g.subjectID].VDCMs {
				if v.Name != "" {
					row.VDCMs = append(row.VDCMs, v.Name)
				}
			}
		}
		if groupBy == ByVDCM {
			row.VDCMID = g.subjectID
		}
		row.IncidentCount, row.WorstIncidents = worst(incidents, g.members)
		out.Rows = append(out.Rows, row)
	}
	for _, s := range subs {
		all.Summary.Add(figs[s.ID].Summary)
		all.Failovers += figs[s.ID].Failovers
		all.PeriodSeconds = max(all.PeriodSeconds, figs[s.ID].PeriodSeconds)
		if t := figs[s.ID].CollectingSince; t != nil && (all.CollectingSince == nil || t.Before(*all.CollectingSince)) {
			all.CollectingSince = t
		}
	}
	out.Totals = rowOf("", "All", len(subs), all, p)
	out.Totals.IncidentCount, out.Totals.WorstIncidents = worst(incidents, keysOf(subs))
	sort.SliceStable(out.Rows, func(i, j int) bool { return lessAvail(out.Rows[i], out.Rows[j]) })
	return out, nil
}

type group struct {
	key, name, subjectID string
	members              []string
}

func keysOf(subs []sla.Subject) []string {
	out := make([]string, len(subs))
	for i, s := range subs {
		out[i] = s.ID
	}
	return out
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return strconv.Itoa(n) + " " + w + "s"
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// lessAvail orders worst availability first, rows without a figure last, then by name.
func lessAvail(a, b Row) bool {
	switch {
	case a.Availability != nil && b.Availability != nil && *a.Availability != *b.Availability:
		return *a.Availability < *b.Availability
	case (a.Availability == nil) != (b.Availability == nil):
		return a.Availability != nil
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.Key < b.Key
}

type incidentRow struct {
	Incident
	subjectIDs []string
}

// incidentsFor reads the incidents that overlap the period, with the
// subjects (services, or vDCMs of the root entity) they concern.
func (r *Reporter) incidentsFor(ctx context.Context, kind string, ids []string, period sla.Span) ([]incidentRow, error) {
	var q string
	if kind == sla.KindService {
		q = `SELECT i.id::text, i.title, i.severity, i.opened_at, i.resolved_at, array_agg(DISTINCT s.service_id::text)
			FROM incident i JOIN incident_service s ON s.incident_id = i.id
			WHERE s.service_id = ANY($1::uuid[]) AND i.opened_at < $3 AND coalesce(i.resolved_at, 'infinity') > $2
			GROUP BY i.id`
	} else {
		q = `SELECT i.id::text, i.title, i.severity, i.opened_at, i.resolved_at, array[e.vdcm_id::text]
			FROM incident i JOIN entity e ON e.id = i.root_entity_id
			WHERE e.vdcm_id = ANY($1::uuid[]) AND i.opened_at < $3 AND coalesce(i.resolved_at, 'infinity') > $2`
	}
	rows, err := r.Pool.Query(ctx, q, ids, period.From, period.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	if r.Calc != nil && r.Calc.Clock != nil {
		now = r.Calc.Clock.Now()
	}
	var out []incidentRow
	for rows.Next() {
		var in incidentRow
		if err := rows.Scan(&in.ID, &in.Title, &in.Severity, &in.OpenedAt, &in.ResolvedAt, &in.subjectIDs); err != nil {
			return nil, err
		}
		end := period.To
		if in.ResolvedAt != nil && in.ResolvedAt.Before(end) {
			end = *in.ResolvedAt
		} else if in.ResolvedAt == nil && now.Before(end) {
			end = now
		}
		start := in.OpenedAt
		if start.Before(period.From) {
			start = period.From
		}
		if end.After(start) {
			in.DurationSeconds = int64(end.Sub(start) / time.Second)
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// worst counts the distinct incidents of the members and keeps the three
// longest.
func worst(all []incidentRow, members []string) (int, []Incident) {
	set := map[string]bool{}
	for _, m := range members {
		set[m] = true
	}
	var mine []Incident
	for _, in := range all {
		for _, s := range in.subjectIDs {
			if set[s] {
				mine = append(mine, in.Incident)
				break
			}
		}
	}
	sort.SliceStable(mine, func(i, j int) bool {
		if mine[i].DurationSeconds != mine[j].DurationSeconds {
			return mine[i].DurationSeconds > mine[j].DurationSeconds
		}
		return mine[i].OpenedAt.Before(mine[j].OpenedAt)
	})
	n := len(mine)
	if len(mine) > 3 {
		mine = mine[:3]
	}
	if mine == nil {
		mine = []Incident{}
	}
	return n, mine
}

// Offender is one line of the top-offenders report.
type Offender struct {
	Kind            string   `json:"kind"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Incidents       int      `json:"incidents"`
	Outages         int      `json:"outages"`
	DowntimeSeconds int64    `json:"downtimeSeconds"`
	LongestOutage   int64    `json:"longestOutageSeconds"`
	Availability    *float64 `json:"availability"`
}

// TopOffenders lists the services and vDCMs with the most incidents or the
// most downtime in the period. by is "incidents" or "downtime". Subjects
// without any incident or downtime are not offenders and are left out.
func (r *Reporter) TopOffenders(ctx context.Context, period sla.Span, by string, kinds []string, limit int, f Filter, p sla.Policy) ([]Offender, []string, error) {
	var out []Offender
	var notes []string
	if len(kinds) == 0 {
		kinds = []string{sla.KindService, sla.KindVDCM}
	}
	for _, kind := range kinds {
		subs, err := r.subjects(ctx, kind, f)
		if err != nil {
			return nil, nil, err
		}
		kept := subs[:0]
		for _, s := range subs {
			if f.match(s) {
				kept = append(kept, s)
			}
		}
		subs = kept
		figs, meta, err := r.Calc.Compute(ctx, kind, subs, period)
		if err != nil {
			return nil, nil, err
		}
		if meta.Origin == nil && len(notes) == 0 {
			notes = append(notes, "The monitor has not recorded any health history yet.")
		}
		incidents, err := r.incidentsFor(ctx, kind, keysOf(subs), period)
		if err != nil {
			notes = append(notes, "Incidents could not be read; counts are zero.")
		}
		count := map[string]int{}
		for _, in := range incidents {
			for _, s := range in.subjectIDs {
				count[s]++
			}
		}
		for _, s := range subs {
			fg := figs[s.ID]
			o := Offender{Kind: kind, ID: s.ID, Name: s.Name, Incidents: count[s.ID], Outages: fg.Outages, DowntimeSeconds: fg.Alarm, LongestOutage: fg.Longest}
			if a, ok := fg.Availability(p); ok {
				o.Availability = &a
			}
			if o.Incidents == 0 && o.DowntimeSeconds == 0 {
				continue
			}
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if by == "incidents" {
			if a.Incidents != b.Incidents {
				return a.Incidents > b.Incidents
			}
			if a.DowntimeSeconds != b.DowntimeSeconds {
				return a.DowntimeSeconds > b.DowntimeSeconds
			}
		} else {
			if a.DowntimeSeconds != b.DowntimeSeconds {
				return a.DowntimeSeconds > b.DowntimeSeconds
			}
			if a.Incidents != b.Incidents {
				return a.Incidents > b.Incidents
			}
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []Offender{}
	}
	return out, notes, nil
}

// FailoverService is one line of the failover report.
type FailoverService struct {
	ServiceID   string     `json:"serviceId"`
	Name        string     `json:"name"`
	Failovers   int        `json:"failovers"`
	SwitchBacks int        `json:"switchBacks"`
	Last        *time.Time `json:"last"`
}

// FailoverEvent is one failover or switch-back.
type FailoverEvent struct {
	At        time.Time `json:"at"`
	ServiceID string    `json:"serviceId"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Stage     int       `json:"stage"`
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
	Source    string    `json:"source"`
}

// Failovers lists the failovers and switch-backs of the period per service
// and one by one (newest first, at most eventLimit of them).
func (r *Reporter) Failovers(ctx context.Context, period sla.Span, f Filter, eventLimit int) ([]FailoverService, []FailoverEvent, []string, error) {
	subs, err := r.subjects(ctx, sla.KindService, f)
	if err != nil {
		return nil, nil, nil, err
	}
	names := map[string]string{}
	var ids []string
	for _, s := range subs {
		if f.match(s) {
			names[s.ID] = s.Name
			ids = append(ids, s.ID)
		}
	}
	fs, err := r.Store.Failovers(ctx, ids, period)
	if err != nil {
		return nil, nil, nil, err
	}
	per := map[string]*FailoverService{}
	for _, fo := range fs {
		s := per[fo.ServiceID]
		if s == nil {
			s = &FailoverService{ServiceID: fo.ServiceID, Name: names[fo.ServiceID]}
			per[fo.ServiceID] = s
		}
		if fo.Kind == sla.KindSwitchBack {
			s.SwitchBacks++
		} else {
			s.Failovers++
		}
		at := fo.At
		if s.Last == nil || at.After(*s.Last) {
			s.Last = &at
		}
	}
	svcs := make([]FailoverService, 0, len(per))
	for _, s := range per {
		svcs = append(svcs, *s)
	}
	sort.Slice(svcs, func(i, j int) bool {
		a, b := svcs[i], svcs[j]
		if a.Failovers+a.SwitchBacks != b.Failovers+b.SwitchBacks {
			return a.Failovers+a.SwitchBacks > b.Failovers+b.SwitchBacks
		}
		return a.Name < b.Name
	})
	events := make([]FailoverEvent, 0, len(fs))
	for i := len(fs) - 1; i >= 0; i-- {
		fo := fs[i]
		events = append(events, FailoverEvent{At: fo.At, ServiceID: fo.ServiceID, Name: names[fo.ServiceID], Kind: fo.Kind, Stage: fo.Stage, From: fo.From, To: fo.To, Source: fo.Source})
	}
	if eventLimit > 0 && len(events) > eventLimit {
		events = events[:eventLimit]
	}
	notes := []string{"Failovers are derived from changes of the active leg between stored versions of each service path, plus any failover events that were recorded."}
	return svcs, events, notes, nil
}
