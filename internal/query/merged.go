package query

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
)

// The merged service (internal/servicegroup): services that read the same input service are one entry. Every list
// row and every page below is a merged service; a service that shares its input with nobody is a merged service of
// one. The row speaks for all its members: the worst health, the union of functions and devices, the sum of alarms,
// and a breakdown that says which member is the problem.

// maxBriefMembers caps the members a list row carries; memberCount is the real number.
const maxBriefMembers = 20

// memberBrief is one member service of a merged service, as the breakdown shows it.
type memberBrief struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Functions  []string `json:"functions"`
	Health     string   `json:"health"`
	AlarmCount int      `json:"alarmCount"`
	// Devices are the names of the devices the member runs on.
	Devices []string `json:"devices"`
}

// functionOrder is the order functions are listed in for a merged service, so that "GW PC DEC" does not depend on
// which member came first.
var functionOrder = []string{"passthrough", "protocol_conversion", "descrambling", "decode", "transcode", "encode", "abr", "hls", "dash", "cmaf"}

func functionRank(f string) int {
	if i := slices.Index(functionOrder, f); i >= 0 {
		return i
	}
	return len(functionOrder)
}

// nameKey is how names are compared: without regard to case and surrounding white space.
func nameKey(s string) string { return servicegroup.NameKey(s) }

// unitName applies the name rule (servicegroup.PickName) to the summaries of the members.
func unitName(members []serviceSummary) (name string, others []string) {
	named := make([]servicegroup.Named, 0, len(members))
	for _, m := range members {
		named = append(named, servicegroup.Named{ID: m.ID, Name: m.Name, Main: m.holdsGroups})
	}
	return servicegroup.PickName(named)
}

// worseIssue says whether issue a should speak for the group instead of b: the more severe one, then the older.
func worseIssue(a, b *issue) bool {
	if b == nil {
		return a != nil
	}
	if a == nil {
		return false
	}
	if x, y := sevRank(a.Severity), sevRank(b.Severity); x != y {
		return x < y
	}
	return a.Since.Before(b.Since)
}

// foldUnit builds the row of a merged service from the summaries of its live members. gid is the group id; the
// rules are in docs/UI_DESIGN.md ("Merged service"). members must not be empty.
func foldUnit(gid string, members []serviceSummary) serviceSummary {
	ms := slices.Clone(members)
	// Wherever a member speaks for the group among equals (the identity, the channel ID, the order of the notes), the one that comes
	// first by what the devices say speaks: its name, its devices, its functions. A service id is made by the installation and orders
	// the same members differently in two installations that watch the same devices (an internal note that is not part of this repository).
	sort.SliceStable(ms, func(i, j int) bool {
		if a, b := memberKey(ms[i]), memberKey(ms[j]); a != b {
			return a < b
		}
		return ms[i].ID < ms[j].ID
	})
	name, others := unitName(ms)
	u := serviceSummary{ID: gid, Name: name, Health: ms[0].Health, HealthSince: ms[0].HealthSince,
		Functions: []string{}, VDCMs: []vdcmTag{}, Tags: []string{}, Names: others, MemberCount: len(ms),
		HealthCounts: map[string]int{}, Members: []memberBrief{}, Relations: []serviceRelation{}}
	var fnSet, tagSet []string
	var deviceTagLists [][]string
	var protections []*path.ProtectionView
	seenDev := map[string]bool{}
	for _, m := range ms {
		if healthRank(m.Health) < healthRank(u.Health) {
			u.Health = m.Health
		}
		u.HealthCounts[m.Health]++
		u.Protected = u.Protected || m.Protected
		protections = append(protections, m.Redundancy)
		u.AlarmCount += m.AlarmCount
		if worseIssue(m.WorstIssue, u.WorstIssue) {
			u.WorstIssue = m.WorstIssue
		}
		for _, f := range m.Functions {
			if !slices.Contains(fnSet, f) {
				fnSet = append(fnSet, f)
			}
		}
		tagSet = append(tagSet, m.Tags...)
		deviceTagLists = append(deviceTagLists, m.DeviceTags)
		for _, v := range m.VDCMs {
			if !seenDev[v.ID] {
				seenDev[v.ID] = true
				u.VDCMs = append(u.VDCMs, v)
			}
		}
		for _, n := range m.Notes {
			if !slices.Contains(u.Notes, n) {
				u.Notes = append(u.Notes, n)
			}
		}
	}
	u.ChannelID = unitChannelID(ms)
	u.Redundancy = path.MergeProtection(protections)
	// The least reliable member speaks for the group (the first by name, devices and functions among equals).
	for _, m := range ms {
		if m.Identity != nil && (u.Identity == nil || m.Identity.Confidence < u.Identity.Confidence) {
			id := *m.Identity
			if len(ms) > 1 {
				id.Service = m.Name
			}
			u.Identity = &id
		}
	}
	// The group has been in its worst state since the earliest of the members that are in it.
	have := false
	for _, m := range ms {
		if m.Health == u.Health && (!have || m.HealthSince.Before(u.HealthSince)) {
			u.HealthSince, have = m.HealthSince, true
		}
	}
	sort.SliceStable(fnSet, func(i, j int) bool {
		if a, b := functionRank(fnSet[i]), functionRank(fnSet[j]); a != b {
			return a < b
		}
		return fnSet[i] < fnSet[j]
	})
	u.Functions = append(u.Functions, fnSet...)
	u.Tags = devicetag.Union(tagSet)
	u.DeviceTags = devicetag.Union(deviceTagLists...)
	sort.Slice(u.VDCMs, func(i, j int) bool {
		if a, b := strings.ToLower(u.VDCMs[i].Name), strings.ToLower(u.VDCMs[j].Name); a != b {
			return a < b
		}
		return u.VDCMs[i].ID < u.VDCMs[j].ID
	})
	if len(ms) > 1 {
		briefs := make([]memberBrief, 0, len(ms))
		for _, m := range ms {
			devs := make([]string, 0, len(m.VDCMs))
			for _, v := range m.VDCMs {
				devs = append(devs, v.Name)
			}
			sort.Strings(devs)
			briefs = append(briefs, memberBrief{ID: m.ID, Name: m.Name, Functions: m.Functions, Health: m.Health, AlarmCount: m.AlarmCount, Devices: devs})
		}
		sort.SliceStable(briefs, func(i, j int) bool {
			if a, b := healthRank(briefs[i].Health), healthRank(briefs[j].Health); a != b {
				return a < b
			}
			if a, b := strings.ToLower(briefs[i].Name), strings.ToLower(briefs[j].Name); a != b {
				return a < b
			}
			return briefs[i].ID < briefs[j].ID
		})
		if len(briefs) > maxBriefMembers {
			briefs = briefs[:maxBriefMembers]
			u.MembersTruncated = true
		}
		u.Members = briefs
	}
	return u
}

// memberKey orders the members of a merged service by what the devices say: the name, the devices it runs on, its functions.
func memberKey(m serviceSummary) string {
	devs := make([]string, 0, len(m.VDCMs))
	for _, v := range m.VDCMs {
		devs = append(devs, strings.ToLower(v.Name))
	}
	sort.Strings(devs)
	fns := slices.Clone(m.Functions)
	sort.Strings(fns)
	return nameKey(m.Name) + "\x00" + strings.Join(devs, ",") + "\x00" + strings.Join(fns, ",") + "\x00" + m.Name
}

// unitChannelID is the channel ID of a merged service: the one most members carry, the smallest in byte order among equals (the
// rule of the list query, unitSpec.cte), "" when none has one.
func unitChannelID(ms []serviceSummary) string {
	count := map[string]int{}
	for _, m := range ms {
		if c := strings.TrimSpace(m.ChannelID); c != "" {
			count[c]++
		}
	}
	best := ""
	for c, n := range count {
		if best == "" || n > count[best] || (n == count[best] && c < best) {
			best = c
		}
	}
	return best
}

// unitSummaries reads the member summaries of the given groups and folds each group into one row. A group id that
// names no live service is left out of the result. With keepRetired a service that is retired (and therefore alone)
// is still returned: opening an old link to a retired service keeps working.
func (h *Handlers) unitSummaries(ctx context.Context, mm *servicegroup.Groups, gids []string, keepRetired bool) (map[string]serviceSummary, error) {
	out := map[string]serviceSummary{}
	if len(gids) == 0 {
		return out, nil
	}
	var ids []string
	for _, g := range gids {
		ids = append(ids, mm.Members(g)...)
	}
	where := `s.id = ANY($1::uuid[])`
	if !keepRetired {
		where += ` AND s.retired_at IS NULL`
	}
	rows, err := h.Pool.Query(ctx, summarySQL+` WHERE `+where, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []serviceSummary
	for rows.Next() {
		s, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	h.withNotes(ctx, list)
	h.withProtection(ctx, list)
	by := map[string][]serviceSummary{}
	for _, s := range list {
		g := mm.GroupOf(s.ID)
		by[g] = append(by[g], s)
	}
	for g, ms := range by {
		out[g] = foldUnit(g, ms)
	}
	return out, nil
}

// ---- the query side ---------------------------------------------------------------

// unitSpec collects the conditions of a list of merged services. A condition on a service ("conds", over alias s)
// holds for a group when it holds for any member: a group matches a search when any member's name does, and a
// device filter when any member runs there. The state filter looks at the worst health of the group. Access scoping
// by device tag is a view filter like the rest ("A tag is a view filter, not an access boundary"), so a group that
// has a member on a selected device is shown in full, as a service on several devices always was.
type unitSpec struct {
	conds  []string
	having []string
	args   []any
}

func (u *unitSpec) arg(v any) string {
	u.args = append(u.args, v)
	return "$" + strconv.Itoa(len(u.args))
}

// any adds a condition on a member service; "?" stands for the value.
func (u *unitSpec) any(cond string, v any) {
	u.conds = append(u.conds, strings.ReplaceAll(cond, "?", u.arg(v)))
}

// anyConst adds a member condition without a value.
func (u *unitSpec) anyConst(cond string) { u.conds = append(u.conds, cond) }

// states keeps the groups whose worst health is one of the states.
func (u *unitSpec) states(st []string) {
	u.having = append(u.having, "(ARRAY['ALARM','WARNING','UNKNOWN','MAINTENANCE','OK'])[min(s.ho)+1] = ANY("+u.arg(st)+")")
}

// cte is the WITH clause that defines u: one row per merged service (gid, ho the worst health rank, nk the name key of
// the group, cid its channel id: the one most members carry, the smallest among equals, as unitChannelID; since, n members) for the groups that match. The grouping itself comes in as two
// arrays (servicegroup.Groups.Pairs); services without a partner are their own group.
func (u *unitSpec) cte(mm *servicegroup.Groups) (sql string, args []any) {
	svcs, grps := mm.Pairs()
	a := u.arg(svcs)
	b := u.arg(grps)
	having := ""
	var hv []string
	for _, c := range u.conds {
		hv = append(hv, "bool_or("+c+")")
	}
	hv = append(hv, u.having...)
	if len(hv) > 0 {
		having = " HAVING " + strings.Join(hv, " AND ")
	}
	sql = `WITH grp AS (SELECT service_id, group_id FROM unnest(` + a + `::uuid[], ` + b + `::uuid[]) AS g(service_id, group_id)),
hold AS (SELECT DISTINCT hm.service_id FROM service_member hm JOIN redundancy_group hg ON hg.owner_entity = hm.entity_id
         WHERE hm.role NOT IN ('` + service.RoleReceiver + `','` + service.RoleLeg + `')),
sv AS (SELECT s.*, coalesce(g.group_id, s.id) AS gid, ` + healthOrderSQL + ` AS ho, (h.service_id IS NOT NULL) AS main
       FROM service s LEFT JOIN grp g ON g.service_id = s.id LEFT JOIN hold h ON h.service_id = s.id WHERE s.retired_at IS NULL),
sh AS (SELECT sv.*, min(sv.ho) OVER (PARTITION BY sv.gid) AS gho FROM sv),
u AS (
  SELECT s.gid, min(s.ho) AS ho,
         coalesce(mode() WITHIN GROUP (ORDER BY lower(btrim(s.name)) COLLATE "C") FILTER (WHERE s.main),
                  mode() WITHIN GROUP (ORDER BY lower(btrim(s.name)) COLLATE "C")) AS nk,
         mode() WITHIN GROUP (ORDER BY btrim(s.channel_id) COLLATE "C") FILTER (WHERE nullif(btrim(s.channel_id), '') IS NOT NULL) AS cid,
         min(s.health_since) FILTER (WHERE s.ho = s.gho) AS since,
         count(*) AS n
  FROM sh s GROUP BY s.gid` + having + `
)`
	return sql, u.args
}

// healthByRank names the health of a rank (the inverse of healthOrderSQL).
var healthByRank = []string{"ALARM", "WARNING", "UNKNOWN", "MAINTENANCE", "OK"}

// channelKeyUnitSQL is channelKeySQL for a merged service: it keys on the group's channel id, else its name.
func channelKeyUnitSQL(groupBy string) string {
	switch groupBy {
	case appsettings.GroupNone:
		return `u.gid::text`
	case appsettings.GroupName:
		return `coalesce(` + normChannelSQL(`u.nk`) + `, u.gid::text)`
	case appsettings.GroupChannelIDOnly:
		return `coalesce(` + normChannelSQL(`u.cid`) + `, u.gid::text)`
	}
	return `coalesce(` + normChannelSQL(`coalesce(u.cid, u.nk)`) + `, u.gid::text)`
}

// unitOrder sorts merged services the way the list is ordered: worst first, then by name, then by id.
func unitOrder(us []serviceSummary) {
	sort.SliceStable(us, func(i, j int) bool {
		a, b := us[i], us[j]
		if x, y := healthRank(a.Health), healthRank(b.Health); x != y {
			return x < y
		}
		if x, y := nameKey(a.Name), nameKey(b.Name); x != y {
			return x < y
		}
		return a.ID < b.ID
	})
}

// expandServiceIDs returns the parameters with every serviceId widened to all the live members of its merged service:
// a filter "by service" means the merged service the user sees. Values that are not ids are kept, so the filters
// still match nothing for them. The alarms and incidents themselves stay per member service.
func (h *Handlers) expandServiceIDs(ctx context.Context, q url.Values) url.Values {
	ids := q["serviceId"]
	if len(ids) == 0 {
		return q
	}
	mm, err := servicegroup.Load(ctx, h.Pool)
	if err != nil {
		return q // the filter is still right for the member that was named
	}
	out := url.Values{}
	for k, v := range q {
		out[k] = v
	}
	var all []string
	for _, id := range ids {
		if !httpx.IsUUID(id) {
			all = append(all, id)
			continue
		}
		for _, m := range mm.Members(id) {
			if !slices.Contains(all, m) {
				all = append(all, m)
			}
		}
	}
	out["serviceId"] = all
	return out
}
