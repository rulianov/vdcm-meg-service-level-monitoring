package query

import (
	"reflect"
	"testing"
	"time"

	"vdcm-monitor/internal/servicegroup"
)

func sum(id, name, health string, since time.Time, fns ...string) serviceSummary {
	return serviceSummary{ID: id, Name: name, Health: health, HealthSince: since, Functions: fns, VDCMs: []vdcmTag{}, Tags: []string{}, DeviceTags: []string{}}
}

func TestFoldUnitWorstHealthUnionsAndBreakdown(t *testing.T) {
	t0 := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	a := sum("b", "Halcyon", "OK", t0, "protocol_conversion", "decode")
	a.AlarmCount, a.VDCMs = 0, []vdcmTag{{ID: "v2", Name: "MEG PC"}}
	b := sum("a", "Halcyon", "ALARM", t0.Add(time.Hour), "passthrough", "protocol_conversion")
	b.AlarmCount, b.Protected = 2, true
	b.VDCMs = []vdcmTag{{ID: "v1", Name: "Gridcast GW"}}
	b.WorstIssue = &issue{AlarmID: "x", Severity: "major", Since: t0}
	c := sum("c", "Halcyon", "ALARM", t0.Add(30*time.Minute), "decode")
	c.AlarmCount = 1
	c.VDCMs = []vdcmTag{{ID: "v1", Name: "Gridcast GW"}}
	c.WorstIssue = &issue{AlarmID: "y", Severity: "critical", Since: t0.Add(time.Hour)}

	u := foldUnit("a", []serviceSummary{a, b, c})
	if u.ID != "a" || u.Name != "Halcyon" || u.Health != "ALARM" || u.MemberCount != 3 || u.AlarmCount != 3 || !u.Protected {
		t.Fatalf("%+v", u)
	}
	if !u.HealthSince.Equal(t0.Add(30 * time.Minute)) {
		t.Errorf("since is the earliest of the members at the worst health: %v", u.HealthSince)
	}
	if !reflect.DeepEqual(u.Functions, []string{"passthrough", "protocol_conversion", "decode"}) {
		t.Errorf("functions: %v", u.Functions)
	}
	if u.WorstIssue == nil || u.WorstIssue.AlarmID != "y" {
		t.Errorf("the most severe issue speaks for the group: %+v", u.WorstIssue)
	}
	if len(u.VDCMs) != 2 || u.VDCMs[0].Name != "Gridcast GW" || u.VDCMs[1].Name != "MEG PC" {
		t.Errorf("devices are a union by name: %+v", u.VDCMs)
	}
	if u.HealthCounts["ALARM"] != 2 || u.HealthCounts["OK"] != 1 {
		t.Errorf("health counts %v", u.HealthCounts)
	}
	if got := []string{u.Members[0].ID, u.Members[1].ID, u.Members[2].ID}; !reflect.DeepEqual(got, []string{"a", "c", "b"}) {
		t.Errorf("members worst first, then name, then id: %v", got)
	}
	if u.Names == nil || len(u.Names) != 0 {
		t.Errorf("same names: Names must be [] and not null, got %#v", u.Names)
	}
}

func TestFoldUnitOfOneIsTheService(t *testing.T) {
	s := sum("only", "Solo", "OK", time.Now(), "passthrough")
	u := foldUnit("only", []serviceSummary{s})
	if u.MemberCount != 1 || len(u.Members) != 0 || u.Members == nil || u.Name != "Solo" || u.Health != "OK" {
		t.Fatalf("%+v", u)
	}
}

func TestFoldUnitCapsTheBreakdown(t *testing.T) {
	var ms []serviceSummary
	for i := 0; i < maxBriefMembers+5; i++ {
		ms = append(ms, sum(string(rune('a'+i%26))+string(rune('a'+i/26)), "n", "OK", time.Now()))
	}
	u := foldUnit("a", ms)
	if u.MemberCount != maxBriefMembers+5 || len(u.Members) != maxBriefMembers || !u.MembersTruncated {
		t.Fatalf("count %d listed %d truncated %v", u.MemberCount, len(u.Members), u.MembersTruncated)
	}
}

func TestUnitNameRule(t *testing.T) {
	n := func(id, name string) serviceSummary { return serviceSummary{ID: id, Name: name} }
	for _, c := range []struct {
		in     []serviceSummary
		name   string
		others []string
	}{
		{[]serviceSummary{n("1", "A"), n("2", "A")}, "A", []string{}},
		{[]serviceSummary{n("1", "A"), n("2", " a ")}, "A", []string{}},               // equal without regard to case and space
		{[]serviceSummary{n("1", "B"), n("2", "A")}, "A", []string{"B"}},              // tie: the smaller name
		{[]serviceSummary{n("1", "B"), n("2", "A"), n("3", "B")}, "B", []string{"A"}}, // the most frequent
		{[]serviceSummary{n("2", "Hall"), n("1", "hall")}, "Hall", []string{}},        // spelling: the smallest in byte order, whatever the ids
		{[]serviceSummary{n("1", "Hall"), n("2", "hall")}, "Hall", []string{}},
		{[]serviceSummary{n("1", "hall"), n("2", "Hall"), n("3", "hall")}, "hall", []string{}}, // the spelling most members use
	} {
		name, others := unitName(c.in)
		if name != c.name || !reflect.DeepEqual(others, c.others) {
			t.Errorf("%+v: %q %v, want %q %v", c.in, name, others, c.name, c.others)
		}
	}
}

func TestFoldUnhealthyRowsKeepsTheWorstMemberAndTheEarliestSince(t *testing.T) {
	t0 := time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)
	mm := servicegroup.Build([][]string{{"a", "b"}})
	rows := []unhealthyRow{
		{ID: "b", Name: "B", Health: "WARNING", Since: t0},
		{ID: "c", Name: "C", Health: "ALARM", Since: t0},
		{ID: "a", Name: "A", Health: "ALARM", Since: t0.Add(time.Hour), Incident: "inc"},
	}
	got := foldUnhealthyRows(rows, mm)
	if len(got) != 2 {
		t.Fatalf("a and b are one: %+v", got)
	}
	if got[0].ID != "a" || got[0].Health != "ALARM" || got[0].Incident != "inc" {
		t.Fatalf("the group takes its worst member's row under the group id: %+v", got[0])
	}
	if got[1].ID != "c" {
		t.Fatalf("%+v", got[1])
	}
}

func TestUnitSpecBuildsGroupLevelConditions(t *testing.T) {
	sp := &unitSpec{}
	sp.states([]string{"ALARM"})
	sp.any("s.name ILIKE '%'||?||'%' OR s.id::text = ?", "x")
	sql, args := sp.cte(servicegroup.Build([][]string{{"a", "b"}}))
	if len(args) != 4 { // states, q (one value for both uses), service ids, group ids
		t.Fatalf("args: %v", args)
	}
	for _, want := range []string{"bool_or(s.name ILIKE '%'||$2||'%' OR s.id::text = $2)", "[min(s.ho)+1] = ANY($1)", "unnest($3::uuid[], $4::uuid[])", "COLLATE \"C\""} {
		if !contains(sql, want) {
			t.Errorf("missing %q in\n%s", want, sql)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// an internal note that is not part of this repository: the lab and the k3s install named different members in the identity line of
// ESPORT 1080 SDR N ("55 % (ESPORT 1080 SDR S)" and "(ESPORT 1080 SDR N)"): all three members have the same confidence and the first by id
// spoke. The row of a merged service is a function of what the devices say: any ids, in any order, give the same row.
func TestFoldUnitDoesNotDependOnIDs(t *testing.T) {
	t0 := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	east, west := vdcmTag{ID: "east", Name: "vdcm-gw-tc-pkg-us-east", Tags: []string{"oci"}}, vdcmTag{ID: "west", Name: "vdcm-gw-tc-pkg-us-west", Tags: []string{"oci"}}
	member := func(name, channel, health string, devs ...vdcmTag) serviceSummary {
		s := sum("", name, health, t0, "transcode")
		s.ChannelID, s.VDCMs, s.Notes = channel, devs, []string{name + " note"}
		s.Identity = &serviceIdentity{Basis: "channel_id", Confidence: 0.55, Reason: "the channel ID " + channel + " is set on a whole transport stream"}
		return s
	}
	base := []serviceSummary{
		member("ESPORT 1080 SDR N", "ESPORT Delta", "WARNING", west),
		member("ESPORT 1080 SDR S", "ESPORT Delta", "WARNING", east),
		member("ESPORT 720 SDR S", "ESPORT Delta 720", "OK", east, west),
	}
	installs := [][]string{
		{"e67a5deb", "14cfa603", "7f6b42e5"}, // lab: N, S, 720
		{"1e841a45", "90a74970", "eb64840d"}, // k3s
		{"3", "2", "1"}, {"1", "3", "2"},
	}
	var want serviceSummary
	for i, ids := range installs {
		ms := make([]serviceSummary, len(base))
		for k := range base {
			ms[k] = base[k]
			ms[k].ID = ids[k]
		}
		if i%2 == 1 {
			ms[0], ms[2] = ms[2], ms[0]
		}
		gid := ids[0]
		for _, id := range ids {
			gid = min(gid, id)
		}
		u := foldUnit(gid, ms)
		u.ID = ""
		for k := range u.Members {
			u.Members[k].ID = ""
		}
		if i == 0 {
			want = u
			if u.Identity == nil || u.Identity.Service != "ESPORT 1080 SDR N" || u.ChannelID != "ESPORT Delta" || u.Name != "ESPORT 1080 SDR N" {
				t.Fatalf("identity %+v, channel %q, name %q", u.Identity, u.ChannelID, u.Name)
			}
			continue
		}
		if !reflect.DeepEqual(u, want) {
			t.Errorf("install %d (ids %v) folds another row:\n%+v\nwant\n%+v", i, ids, u, want)
		}
	}
}

func TestUnitChannelIDIsTheCommonest(t *testing.T) {
	c := func(ids ...string) []serviceSummary {
		var out []serviceSummary
		for i, id := range ids {
			out = append(out, serviceSummary{ID: string(rune('z' - i)), ChannelID: id})
		}
		return out
	}
	for _, x := range []struct {
		in   []serviceSummary
		want string
	}{
		{c("B", "A", "B"), "B"},
		{c("B", "A"), "A"},
		{c("", " A "), "A"},
		{c("", ""), ""},
	} {
		if got := unitChannelID(x.in); got != x.want {
			t.Errorf("%+v: %q, want %q", x.in, got, x.want)
		}
	}
}
