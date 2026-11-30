//go:build integration

package service

import (
	"reflect"
	"sort"
	"testing"
)

// relRig builds a small inventory by hand: entities, edges, services with members, and redundancy groups.
type relRig struct {
	t    *rig
	ents map[string]string // short name -> entity id
	svcs map[string]string // short name -> service id
}

func (r *relRig) exec(q string, args ...any) {
	r.t.t.Helper()
	if _, err := r.t.pool.Exec(r.t.ctx, q, args...); err != nil {
		r.t.t.Fatalf("%s: %v", q, err)
	}
}

func (r *relRig) entity(short, kind string) {
	var id string
	if err := r.t.pool.QueryRow(r.t.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$3) RETURNING id::text`, r.t.id, kind, "rel-"+short).Scan(&id); err != nil {
		r.t.t.Fatal(err)
	}
	r.ents[short] = id
}

func (r *relRig) edge(from, to, kind string, attrs string, active any) {
	r.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, attrs, active) VALUES ($1::uuid,$2::uuid,$3,$4::jsonb,$5)`, r.ents[from], r.ents[to], kind, attrs, active)
}

func (r *relRig) service(short string) {
	var id string
	if err := r.t.pool.QueryRow(r.t.ctx, `INSERT INTO service (name, health, anchor_key) VALUES ($1,'OK',$2) RETURNING id::text`, short, r.t.id+":rel-"+short).Scan(&id); err != nil {
		r.t.t.Fatal(err)
	}
	r.svcs[short] = id
}

// members replaces the members of a service.
func (r *relRig) members(svc string, roles map[string]string) {
	r.exec(`DELETE FROM service_member WHERE service_id=$1::uuid`, r.svcs[svc])
	for e, role := range roles {
		r.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, r.svcs[svc], r.ents[e], role)
	}
}

func (r *relRig) group(owner, level string, legs ...[4]any) { // legs: entity, role, idx, active
	id := r.ents[owner] + ":" + level
	r.exec(`INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection) VALUES ($1,$2::uuid,$3::uuid,$4,'select')`, id, r.t.id, r.ents[owner], level)
	for pos, l := range legs {
		r.exec(`INSERT INTO redundancy_leg (group_id, pos, entity_id, role, idx, active) VALUES ($1,$2,$3::uuid,$4,$5,$6)`,
			id, pos, r.ents[l[0].(string)], l[1], l[2], l[3])
	}
}

func (r *relRig) rows() []string {
	rels, err := LoadBackupRelations(r.t.ctx, r.t.pool, mapValues(r.svcs)...)
	if err != nil {
		r.t.t.Fatal(err)
	}
	inv := map[string]string{}
	for k, v := range r.svcs {
		inv[v] = k
	}
	ent := map[string]string{}
	for k, v := range r.ents {
		ent[v] = k
	}
	var out []string
	for _, x := range rels {
		a := "n"
		if x.Active {
			a = "A"
		}
		out = append(out, inv[x.MainID]+">"+inv[x.BackupID]+" "+x.Kind+" "+x.LegRole+" "+a+" via "+ent[x.BackupEntity]+" idx"+string(rune('0'+x.Index))+" group="+func() string {
			if x.GroupID == "" {
				return "-"
			}
			return "yes"
		}())
	}
	sort.Strings(out)
	return out
}

func mapValues(m map[string]string) []string {
	var v []string
	for _, x := range m {
		v = append(v, x)
	}
	return v
}

// The relation SQL in the legacy and the groups membership of the lab's Gold Plaza cluster: the legacy ts_backup row is
// unchanged, the svc and out rows exist only in the groups membership, a standby source held by a service as a carry
// member (the legacy union, the pollution guard) gives no row, a merged leg is always active, and BackupNotes explains
// backup and merged legs only.
func TestBackupRelationSQLLegacyAndGroups(t *testing.T) {
	rg := newRig(t)
	r := &relRig{t: rg, ents: map[string]string{}, svcs: map[string]string{}}
	for _, e := range [][2]string{{"srcA", "source"}, {"srcB", "source"}, {"srcJ", "source"}, {"srcS", "source"}, {"srcM", "source"},
		{"isA", "input_service"}, {"isJ", "input_service"}, {"isS", "input_service"}, {"isM", "input_service"},
		{"proc", "processing_service"}, {"oGP", "output_service"}, {"oSoc", "output_service"}, {"fiestaMain", "source"}} {
		r.entity(e[0], e[1])
	}
	for _, s := range []string{"gp", "nova", "jeo", "soc", "fiesta"} {
		r.service(s)
	}
	r.edge("srcA", "isA", "contains", "{}", nil)
	r.edge("srcJ", "isJ", "contains", "{}", nil)
	r.edge("srcS", "isS", "contains", "{}", nil)
	r.edge("srcM", "isM", "contains", "{}", nil)
	r.edge("srcA", "srcB", "ts_backup", `{"index": 2}`, true) // The Gold Plaza's TS backup (Nova)
	r.edge("fiestaMain", "srcJ", "ts_backup", `{}`, false)    // FIESTA's TS backup is Jackpot's source (shared)
	r.group("srcA", "input_ts", [4]any{"srcA", "main", 0, true}, [4]any{"srcB", "backup", 1, true})
	r.group("proc", "svc_alternate", [4]any{"isA", "main", 0, true}, [4]any{"isJ", "backup", 1, false}, [4]any{"isM", "merged", 2, false})
	r.group("oGP", "out_alternate", [4]any{"proc", "main", 0, true}, [4]any{"isS", "alternate", 1, true})

	// Legacy membership: The Gold Plaza holds every standby source itself (the union), Nova and Jackpot have the
	// standby inputs as receivers, FIESTA holds its main and Jackpot's source.
	r.members("gp", map[string]string{"srcA": "source", "srcB": "source", "isA": "input", "proc": "processing", "oGP": "output",
		"srcJ": "source", "isJ": "input", "srcS": "source", "isS": "input", "srcM": "source", "isM": "input"})
	r.members("nova", map[string]string{"srcB": "receiver"})
	r.members("jeo", map[string]string{"srcJ": "receiver", "isJ": "receiver"})
	r.members("soc", map[string]string{"srcS": "source", "isS": "input", "oSoc": "output"})
	r.members("fiesta", map[string]string{"fiestaMain": "source", "srcJ": "source"})
	legacy := r.rows()
	want := []string{
		"fiesta>jeo ts_backup backup n via srcJ idx1 group=-",
		"gp>nova ts_backup backup A via srcB idx2 group=yes",
	}
	if !reflect.DeepEqual(legacy, want) {
		t.Errorf("legacy membership rows:\n got %v\nwant %v", legacy, want)
	}

	// Groups membership: the standby sources are legs; Jackpot's source is a leg of The Gold Plaza and of FIESTA.
	r.members("gp", map[string]string{"srcA": "source", "srcB": "leg", "isA": "input", "proc": "processing", "oGP": "output",
		"srcJ": "leg", "isJ": "leg", "srcS": "leg", "isS": "leg", "srcM": "leg", "isM": "leg"})
	r.members("fiesta", map[string]string{"fiestaMain": "source", "srcJ": "leg"})
	r.members("nova", map[string]string{"srcB": "receiver"})
	r.members("jeo", map[string]string{"srcJ": "receiver", "isJ": "receiver"})
	r.members("soc", map[string]string{"srcS": "source", "isS": "input", "oSoc": "output"})
	r.members("jeo", map[string]string{"srcJ": "receiver", "isJ": "receiver"})
	got := r.rows()
	want = []string{
		"fiesta>jeo ts_backup backup n via srcJ idx1 group=-",
		"gp>jeo svc_backup backup n via srcJ idx1 group=yes",
		"gp>nova ts_backup backup A via srcB idx2 group=yes",
		"gp>soc out_alternate alternate A via srcS idx1 group=yes",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups membership rows:\n got %v\nwant %v", got, want)
	}

	// A merged leg always carries: give it a service of its own and its row is active whatever the leg says.
	r.service("mrg")
	r.members("mrg", map[string]string{"srcM": "receiver", "isM": "receiver"})
	merged := ""
	for _, row := range r.rows() {
		if len(row) > 6 && row[:6] == "gp>mrg" {
			merged = row
		}
	}
	if merged != "gp>mrg svc_alternate merged A via srcM idx2 group=yes" {
		t.Errorf("merged leg row %q", merged)
	}

	// BackupNotes: for the active relations of role backup or merged only. The out alternate (role alternate) is program
	// switching, not protection, and gives no note; the ts_backup of Nova and the merged leg do.
	r.exec(`UPDATE vdcm SET name='xCoder' WHERE id::text=$1`, rg.id)
	notes, err := BackupNotes(rg.ctx, rg.pool, []string{r.svcs["gp"]})
	if err != nil {
		t.Fatal(err)
	}
	wantNotes := []string{ // by backup index, then name
		"Running on an alternate programme: on air with mrg (xCoder)",
		"Carrying a different programme: on air with nova (xCoder)",
	}
	if !reflect.DeepEqual(notes[r.svcs["gp"]], wantNotes) {
		t.Errorf("notes %v, want %v", notes[r.svcs["gp"]], wantNotes)
	}
	r.exec(`UPDATE redundancy_leg SET active=true WHERE group_id=$1 AND pos=1`, r.ents["proc"]+":svc_alternate")
	notes, _ = BackupNotes(rg.ctx, rg.pool, []string{r.svcs["gp"]})
	if len(notes[r.svcs["gp"]]) != 3 { // the backup service Jackpot is on air now: svc_backup, alternate text
		t.Errorf("notes with the backup service on air: %v", notes[r.svcs["gp"]])
	}

	// An entity removed from the inventory leaves no row.
	r.exec(`UPDATE entity SET removed_at=now() WHERE id::text=$1`, r.ents["isJ"])
	for _, row := range r.rows() {
		if len(row) > 6 && row[:6] == "gp>jeo" {
			t.Errorf("row for a removed leg: %s", row)
		}
	}
	r.exec(`DELETE FROM service WHERE id::text = ANY($1)`, mapValues(r.svcs))
}
