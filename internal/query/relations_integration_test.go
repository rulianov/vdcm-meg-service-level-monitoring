//go:build integration

package query

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

type relJSON struct {
	Kind       string
	ServiceID  string
	Name       string
	Health     string
	AlarmCount int
	WorstIssue *struct{ Name, Severity, Category string }
	Active     bool
	Index      int
	Via        struct{ EntityID, VDCMID, VDCMName, Label string }
}

type relItem struct {
	ID   string
	Name string
	Raw  json.RawMessage `json:"relations"`
	// Relations is Raw decoded; the helpers below fill it.
	Relations []relJSON `json:"-"`
}

func (r *relItem) decode(t *testing.T) {
	t.Helper()
	if string(r.Raw) == "null" || len(r.Raw) == 0 {
		t.Fatalf("relations of %s must be an array: %s", r.Name, r.Raw)
	}
	if err := json.Unmarshal(r.Raw, &r.Relations); err != nil {
		t.Fatal(err)
	}
}

type relList struct {
	Items      []relItem
	Total      int
	NextCursor string
}

func (k *mergeKit) relList(query string) relList {
	k.t.Helper()
	var l relList
	if code := k.e.get("/api/v1/services?vdcmId="+k.e.id+query, &l); code != 200 {
		k.t.Fatalf("list %s: %d", query, code)
	}
	for i := range l.Items {
		l.Items[i].decode(k.t)
	}
	return l
}

func (l relList) item(id string) *relItem {
	for i := range l.Items {
		if l.Items[i].ID == id {
			return &l.Items[i]
		}
	}
	return nil
}

// relations reads the relations of one service from the detail.
func (k *mergeKit) relations(id string) []relJSON {
	k.t.Helper()
	var d struct{ Service relItem }
	if code := k.e.get("/api/v1/services/"+id, &d); code != 200 {
		k.t.Fatalf("detail %s: %d", id, code)
	}
	d.Service.decode(k.t)
	return d.Service.Relations
}

// backupEdge writes the ts_backup edge of a device: the main source m to the backup source b, with the backup index.
func (k *mergeKit) backupEdge(m, b string, index int, active bool) {
	k.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',$3,jsonb_build_object('index',$4::int))`,
		m, b, active, index)
}

// alarmOf opens an alarm of the given severity on an entity of a service.
func (k *mergeKit) alarmOf(entity, name, severity string, opened time.Time) {
	k.t.Helper()
	id := k.e.insertAlarm(name, name, "{}", opened, time.Time{}, entity)
	k.exec(`UPDATE alarm SET severity=$2, category='quality' WHERE id=$1::uuid`, id, severity)
}

// programme creates a service that reads a programme and holds a source: as a main (role source) or as the
// receiver of a backup input, the way the syncer writes the two roles.
func (k *mergeKit) programme(name, health string, srcRole string) (svc, src string) {
	src = k.entity("source", "IN "+name+" "+k.e.tag)
	in := k.entity("input_service", name+" "+k.e.tag)
	svc = k.service(name+" "+k.e.tag, health, nil, map[string]string{src: srcRole, in: "input"})
	return svc, src
}

// No relation: the same-name case (a backup of the same programme is part of the main's own path) and every plain
// service answer an empty array, never null, in the list and in the detail.
func TestRelationsAreEmptyWithoutABackupService(t *testing.T) {
	k := newKit(t)
	l := k.relList("")
	if l.Total != 6 {
		t.Fatalf("the standard fixture has six services: %d", l.Total)
	}
	for _, it := range l.Items {
		if string(it.Raw) != "[]" {
			t.Fatalf("%s: relations %s, want []", it.Name, it.Raw)
		}
	}
	// A ts_backup edge whose two inputs are held by one service (the same programme) is no relation.
	main, m := k.programme("Same", "OK", "source")
	b := k.entity("source", "BK Same "+k.e.tag)
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'source')`, main, b)
	k.backupEdge(m, b, 1, false)
	if r := k.relations(main); len(r) != 0 {
		t.Fatalf("same programme: %+v", r)
	}
	if string(k.relList("&q="+k.e.tag).item(main).Raw) != "[]" {
		t.Fatalf("list item of the same-name case")
	}
}

// The FIESTA and Jackpot shape: the main service takes the other programme as the backup of its input. Each side sees the
// relation from its own point of view, with the health, the alarms and the worst issue of the service on the far side.
func TestRelationsFIESTAAndJackpot(t *testing.T) {
	k := newKit(t)
	tag := k.e.tag
	fiesta, m := k.programme("FIESTA", "OK", "source")
	jeo, b := k.programme("Jackpot", "WARNING", "receiver")
	out := k.entity("output_service", "Jackpot out "+tag)
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'output')`, jeo, out)
	k.backupEdge(m, b, 1, true)
	now := time.Now()
	k.alarmOf(out, "Newer critical "+tag, "critical", now.Add(-time.Minute))
	k.alarmOf(out, "Older critical "+tag, "critical", now.Add(-time.Hour))
	k.alarmOf(b, "Minor "+tag, "minor", now.Add(-2*time.Hour))
	// An alarm of FIESTA's own does not count for the backup side.
	k.alarmOf(m, "FIESTA own "+tag, "major", now.Add(-time.Hour))

	r := k.relations(fiesta)
	if len(r) != 1 {
		t.Fatalf("FIESTA: %+v", r)
	}
	x := r[0]
	if x.Kind != "backed_up_by" || x.ServiceID != jeo || x.Name != "Jackpot "+tag || x.Health != "WARNING" || x.AlarmCount != 3 || !x.Active || x.Index != 1 {
		t.Fatalf("FIESTA is backed up by Jackpot: %+v", x)
	}
	if x.WorstIssue == nil || x.WorstIssue.Name != "Older critical "+tag || x.WorstIssue.Severity != "critical" || x.WorstIssue.Category != "quality" {
		t.Fatalf("worst issue: the most severe, then the oldest: %+v", x.WorstIssue)
	}
	if x.Via.EntityID != b || x.Via.VDCMID != k.e.id || x.Via.VDCMName != "q-"+tag || x.Via.Label != "IN Jackpot "+tag {
		t.Fatalf("via: %+v", x.Via)
	}

	r = k.relations(jeo)
	if len(r) != 1 {
		t.Fatalf("Jackpot: %+v", r)
	}
	y := r[0]
	if y.Kind != "backup_of" || y.ServiceID != fiesta || y.Name != "FIESTA "+tag || y.Health != "OK" || y.AlarmCount != 1 || !y.Active || y.Via.EntityID != b {
		t.Fatalf("Jackpot is the backup of FIESTA: %+v", y)
	}
	if y.WorstIssue == nil || y.WorstIssue.Name != "FIESTA own "+tag || y.WorstIssue.Severity != "major" {
		t.Fatalf("worst issue of FIESTA: %+v", y.WorstIssue)
	}

	// The list carries the same, and both stay rows of their own.
	l := k.relList("&q=" + tag)
	if l.Total != 2 {
		t.Fatalf("two services, two rows: %d", l.Total)
	}
	if f := l.item(fiesta); f == nil || len(f.Relations) != 1 || f.Relations[0].Kind != "backed_up_by" || f.Relations[0].ServiceID != jeo {
		t.Fatalf("list item of FIESTA: %+v", f)
	}
	if j := l.item(jeo); j == nil || len(j.Relations) != 1 || j.Relations[0].Kind != "backup_of" || j.Relations[0].ServiceID != fiesta {
		t.Fatalf("list item of Jackpot: %+v", j)
	}
	// The channel grouping carries it on each service.
	var ch struct {
		Items []struct{ Services []relItem }
	}
	if code := k.e.get("/api/v1/services?vdcmId="+k.e.id+"&group=channel&q="+tag, &ch); code != 200 {
		t.Fatalf("channel grouping: %d", code)
	}
	found := 0
	for _, g := range ch.Items {
		for _, s := range g.Services {
			s.decode(t)
			if s.ID == fiesta && len(s.Relations) == 1 || s.ID == jeo && len(s.Relations) == 1 {
				found++
			}
		}
	}
	if found != 2 {
		t.Fatalf("channel grouping: %+v", ch)
	}
	// The relation follows the edge: not active is reported as such.
	k.exec(`UPDATE entity_edge SET active=false WHERE from_entity=$1::uuid`, m)
	if r = k.relations(fiesta); len(r) != 1 || r[0].Active {
		t.Fatalf("standby: %+v", r)
	}
}

// One backup for two mains: one backup_of entry per main on the backup, one backed_up_by on each main.
func TestRelationsSharedBackup(t *testing.T) {
	k := newKit(t)
	tag := k.e.tag
	one, m1 := k.programme("Main One", "OK", "source")
	two, m2 := k.programme("Main Two", "ALARM", "source")
	bk, b := k.programme("Shared Backup", "OK", "receiver")
	k.backupEdge(m1, b, 1, false)
	k.backupEdge(m2, b, 1, true)

	r := k.relations(bk)
	if len(r) != 2 || r[0].Kind != "backup_of" || r[1].Kind != "backup_of" {
		t.Fatalf("backup: %+v", r)
	}
	// Same index: ordered by name.
	if r[0].ServiceID != one || r[1].ServiceID != two || r[0].Active || !r[1].Active || r[1].Health != "ALARM" {
		t.Fatalf("backup of both mains, by name: %+v", r)
	}
	for _, c := range []struct {
		id     string
		active bool
	}{{one, false}, {two, true}} {
		r := k.relations(c.id)
		if len(r) != 1 || r[0].Kind != "backed_up_by" || r[0].ServiceID != bk || r[0].Active != c.active {
			t.Fatalf("main %s: %+v", c.id, r)
		}
	}
	if l := k.relList("&q=" + tag); l.Total != 3 {
		t.Fatalf("three rows: %d", l.Total)
	}
}

// Two backups of one main are listed in the order of their index, not of their names.
func TestRelationsTwoBackupsOrderedByIndex(t *testing.T) {
	k := newKit(t)
	main, m := k.programme("Main", "OK", "source")
	zulu, bz := k.programme("Zulu", "OK", "receiver")
	alpha, ba := k.programme("Alpha", "OK", "receiver")
	k.backupEdge(m, bz, 1, false)
	k.backupEdge(m, ba, 2, true)

	r := k.relations(main)
	if len(r) != 2 || r[0].ServiceID != zulu || r[0].Index != 1 || r[1].ServiceID != alpha || r[1].Index != 2 || !r[1].Active || r[0].Active {
		t.Fatalf("by index: %+v", r)
	}
	if got := k.relList("&q=" + k.e.tag).item(main); got == nil || len(got.Relations) != 2 || got.Relations[0].ServiceID != zulu {
		t.Fatalf("list: %+v", got)
	}
	// Each backup sees only its own relation.
	if r := k.relations(alpha); len(r) != 1 || r[0].Kind != "backup_of" || r[0].Index != 2 || r[0].ServiceID != main {
		t.Fatalf("alpha: %+v", r)
	}
}

// A retired backup (or main) is no relation, and a removed backup input is none either.
func TestRelationsIgnoreRetiredServices(t *testing.T) {
	k := newKit(t)
	main, m := k.programme("Main", "OK", "source")
	bk, b := k.programme("Backup", "OK", "receiver")
	k.backupEdge(m, b, 1, false)
	if r := k.relations(main); len(r) != 1 {
		t.Fatalf("before: %+v", r)
	}
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, bk)
	if r := k.relations(main); len(r) != 0 {
		t.Fatalf("retired backup: %+v", r)
	}
	if got := k.relList("&q=" + k.e.tag).item(main); got == nil || string(got.Raw) != "[]" {
		t.Fatalf("list after retiring the backup: %+v", got)
	}
	// The retired service still opens by its old link, with no relation.
	if r := k.relations(bk); len(r) != 0 {
		t.Fatalf("the retired backup itself: %+v", r)
	}
	k.exec(`UPDATE service SET retired_at=NULL WHERE id=$1::uuid`, bk)
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, main)
	if r := k.relations(bk); len(r) != 0 {
		t.Fatalf("retired main: %+v", r)
	}
	k.exec(`UPDATE service SET retired_at=NULL WHERE id=$1::uuid`, main)
	k.exec(`UPDATE entity SET removed_at=now() WHERE id=$1::uuid`, b)
	if r := k.relations(main); len(r) != 0 {
		t.Fatalf("removed backup input: %+v", r)
	}
}

// A merged service keeps working: its relations are those of its members, the other service is its own entry (never
// merged into the group), and paging, counting and the order of the list do not change when a relation appears.
func TestRelationsOfAMergedServiceAndPaging(t *testing.T) {
	k := newKit(t)
	tag := k.e.tag
	shared := k.entity("input_service", "Shared "+tag)
	m1 := k.entity("source", "IN A1 "+tag)
	m2 := k.entity("source", "IN A2 "+tag)
	a1 := k.service("Main "+tag, "OK", nil, map[string]string{shared: "input", m1: "source"})
	a2 := k.service("Main "+tag, "WARNING", nil, map[string]string{shared: "input", m2: "source"})
	gid := minID(a1, a2)
	bk, b := k.programme("Backup", "OK", "receiver")
	lone := k.service("Lone "+tag, "OK", nil, map[string]string{k.entity("input_service", "Lone "+tag): "input"})

	before := k.relList("&q=" + tag)
	if before.Total != 3 || before.item(gid) == nil || before.item(gid).Name != "Main "+tag {
		t.Fatalf("a merged service, a backup and a lone service: %+v", before)
	}
	order := func(l relList) []string {
		var ids []string
		for _, it := range l.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}

	// The member with the larger id is the one that is backed up: the entry names it, not the group id.
	main, mm := a2, m2
	if a1 > a2 {
		main, mm = a1, m1
	}
	k.backupEdge(mm, b, 1, false)

	after := k.relList("&q=" + tag)
	if after.Total != before.Total || !slices.Equal(order(after), order(before)) {
		t.Fatalf("a relation changes neither the total nor the order: %v / %v", order(before), order(after))
	}
	g := after.item(gid)
	if g == nil || len(g.Relations) != 1 || g.Relations[0].Kind != "backed_up_by" || g.Relations[0].ServiceID != bk {
		t.Fatalf("the group carries the relation of its member: %+v", g)
	}
	// Either member id opens the same group with the same relation.
	for _, id := range []string{a1, a2} {
		if r := k.relations(id); len(r) != 1 || r[0].ServiceID != bk {
			t.Fatalf("detail by member %s: %+v", id, r)
		}
	}
	// The backup service sees the member that is protected, as its own service.
	r := k.relations(bk)
	if len(r) != 1 || r[0].Kind != "backup_of" || r[0].ServiceID != main {
		t.Fatalf("the backup of the group: %+v (want %s, group %s)", r, main, gid)
	}
	if main == gid {
		t.Logf("the protected member is the group id here; the entry still names a service, not a group")
	}
	if j := after.item(bk); j == nil || len(j.Relations) != 1 {
		t.Fatalf("the backup row: %+v", j)
	}
	if lo := after.item(lone); lo == nil || string(lo.Raw) != "[]" {
		t.Fatalf("an unrelated service: %+v", lo)
	}

	// Paging: one row per page, the relations belong to the rows of their page, the total stays.
	var seen []string
	cursor := ""
	for pages := 0; pages < 6; pages++ {
		p := k.relList("&q=" + tag + "&limit=1&cursor=" + cursor)
		if p.Total != 3 || len(p.Items) != 1 {
			t.Fatalf("page %d: total %d items %d", pages, p.Total, len(p.Items))
		}
		it := p.Items[0]
		seen = append(seen, it.ID)
		wantN := 0
		if it.ID == gid || it.ID == bk {
			wantN = 1
		}
		if len(it.Relations) != wantN {
			t.Fatalf("page %d (%s): relations %+v", pages, it.Name, it.Relations)
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if !slices.Equal(seen, order(before)) {
		t.Fatalf("paged ids %v, list %v", seen, order(before))
	}
	// merge=off: the member services as they are.
	raw := k.relList("&q=" + tag + "&merge=off")
	if raw.Total != 4 {
		t.Fatalf("merge=off: %d", raw.Total)
	}
	if it := raw.item(main); it == nil || len(it.Relations) != 1 || it.Relations[0].ServiceID != bk {
		t.Fatalf("merge=off, the protected member: %+v", it)
	}
	other := a1
	if main == a1 {
		other = a2
	}
	if it := raw.item(other); it == nil || len(it.Relations) != 0 {
		t.Fatalf("merge=off, the other member has none: %+v", it)
	}
}
