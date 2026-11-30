//go:build integration

package correlation

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/service"
)

// The operator's service tags (service.tags) survive everything the monitor does to the rows: the tests below prove
// it for a rediscovery with the same inventory, a backup switch (the device renames the output service), a merge by
// the engine, a split, and the engine's own plan (apply) for a merge, a split and a replacement.

func (r *rig) setTags(id string, tags ...string) {
	r.t.Helper()
	r.exec(`UPDATE service SET tags = $2::text[] WHERE id = $1::uuid`, id, append([]string{}, tags...))
}

func (r *rig) tagsOf(id string) (tags []string) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, `SELECT tags FROM service WHERE id = $1::uuid`, id).Scan(&tags); err != nil {
		r.t.Fatal(err)
	}
	return tags
}

func (r *rig) carried(ids ...string) int {
	return r.count(`SELECT count(*) FROM audit_log WHERE action = 'service.tags_carried' AND target = ANY($1::text[])`, ids)
}

// A rediscovery with the same inventory, the switch to the backup TS (the output service is renamed to the programme
// on air, which used to make the Syncer split and the engine merge the rows) and the return write no tag: both
// services keep the operator's tags, and nothing is carried because no row was replaced.
func TestTagsSurviveRediscoveryAndTheBackupSwitch(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "FIESTA")
	r.cycle(src, xc)
	r.cycle(src, xc)
	fiesta, jeo := r.holder("src", "OF"), r.holder("src", "OJ")
	if fiesta == "" || jeo == "" || fiesta == jeo {
		t.Fatalf("services %v", r.liveServices())
	}
	r.setTags(fiesta, "FIESTA", "Sports")
	r.setTags(jeo, "News")
	check := func(when string) {
		t.Helper()
		if got := r.tagsOf(fiesta); !slices.Equal(got, []string{"FIESTA", "Sports"}) {
			t.Fatalf("%s: FIESTA's tags %v", when, got)
		}
		if got := r.tagsOf(jeo); !slices.Equal(got, []string{"News"}) {
			t.Fatalf("%s: Jackpot's tags %v", when, got)
		}
		if r.holder("src", "OF") != fiesta || r.holder("src", "OJ") != jeo {
			t.Fatalf("%s: the rows changed: %v", when, r.liveServices())
		}
		if n := r.carried(fiesta, jeo); n != 0 {
			t.Fatalf("%s: %d tag carries for rows that stayed", when, n)
		}
	}
	for i := 0; i < 2; i++ {
		r.cycle(src, xc)
		check(fmt.Sprintf("rediscovery %d", i))
	}
	src, xc = fiestaLab(r, "Jackpot") // the switch
	for i := 0; i < 4; i++ {
		r.cycle(src, xc)
		check(fmt.Sprintf("cycle %d after the switch", i))
	}
	src, xc = fiestaLab(r, "FIESTA") // and back
	for i := 0; i < 2; i++ {
		r.cycle(src, xc)
		check(fmt.Sprintf("cycle %d after the return", i))
	}
}

// The engine merges the rows the Syncers wrote for the devices of one service: the row that stays receives the union
// of the tags of the rows merged into it (its own first, no repeats without regard to case), the retired rows keep
// theirs, and the next run changes nothing.
func TestTagsMergeWhenTheEngineJoinsTaggedServices(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "FIESTA")
	r.applyInv("src", src) // one row per device service, the engine has not joined them yet
	r.applyInv("xc", xc)
	a, b := r.holder("src", "OF"), r.holder("xc", "OS")
	if a == "" || b == "" || a == b {
		t.Fatalf("before the run: services %v", r.liveServices())
	}
	r.setTags(a, "FIESTA", "sports")
	r.setTags(b, "xcoder", "SPORTS", "Edge")
	before := map[string][]string{a: r.tagsOf(a), b: r.tagsOf(b)}
	r.run()

	var keeper, retired string
	rows, err := r.pool.Query(r.ctx, `SELECT id::text, forwarded_to::text FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NOT NULL AND forwarded_to IS NOT NULL`, []string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		_ = rows.Scan(&retired, &keeper)
	}
	rows.Close()
	if retired == "" || keeper == "" || (keeper != a && keeper != b) {
		t.Fatalf("the engine did not merge the two rows (retired %q into %q)\n%s", retired, keeper, r.trace())
	}
	want := devicetag.Merge(before[keeper], before[retired])
	if got := r.tagsOf(keeper); !slices.Equal(got, want) || len(got) != 4 {
		t.Errorf("the surviving service has %v, want %v", got, want)
	}
	if got := r.tagsOf(retired); !slices.Equal(got, before[retired]) {
		t.Errorf("the retired row keeps its tags: has %v, had %v", got, before[retired])
	}
	if n := r.carried(keeper); n != 1 {
		t.Errorf("tag carry audit entries for the survivor: %d, want 1", n)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("a second run wrote: %+v", res)
	}
	if got := r.tagsOf(keeper); !slices.Equal(got, want) {
		t.Errorf("tags after the second run: %v", got)
	}
}

// The stored lump of the lab (both programmes in one row) is split by the next inventories: the new row of the
// Jackpot chain starts with the tags of the row it was split off, and the cycles that follow change nothing.
func TestTagsGoToTheRowSplitOffTheStoredLump(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "Jackpot")
	r.cycle(src, xc)
	r.cycle(src, xc)
	fiesta := r.holder("src", "OF")
	r.exec(`INSERT INTO service_member (service_id, entity_id, role) SELECT $1::uuid, m.entity_id, m.role FROM service_member m JOIN service s ON s.id=m.service_id
		WHERE s.retired_at IS NULL AND s.id <> $1::uuid AND m.service_id IN (SELECT service_id FROM service_member sm JOIN entity e ON e.id=sm.entity_id WHERE e.vdcm_id::text = ANY($2))
		ON CONFLICT DO NOTHING`, fiesta, []string{r.ids["src"], r.ids["xc"]})
	r.exec(`UPDATE service SET retired_at=now(), forwarded_to=$1::uuid WHERE retired_at IS NULL AND id <> $1::uuid AND id IN (SELECT service_id FROM service_member sm JOIN entity e ON e.id=sm.entity_id WHERE e.vdcm_id::text = ANY($2))`, fiesta, []string{r.ids["src"], r.ids["xc"]})
	r.setTags(fiesta, "Premium", "lab")
	if got := r.liveServices(); len(got) != 1 {
		t.Fatalf("the lump is not there: %v", got)
	}
	for i := 0; i < 5; i++ {
		r.cycle(src, xc)
	}
	jeo := r.holder("src", "OJ")
	if jeo == "" || jeo == fiesta || len(r.liveServices()) != 2 {
		t.Fatalf("the lump was not split: %v", r.liveServices())
	}
	for name, id := range map[string]string{"FIESTA": fiesta, "Jackpot": jeo} {
		if got := r.tagsOf(id); !slices.Equal(got, []string{"Premium", "lab"}) {
			t.Errorf("%s: tags %v, want [Premium lab]", name, got)
		}
	}
}

// apply, the engine's writer, driven with a plan by hand: a service that absorbs another gets the union of the
// tags, a service created out of members of another (a split, or the replacement of a row retired without a forward)
// starts with the tags of those rows, a service that only shares a transport stream with another gets nothing, and a
// row retired without a forward does not hand its tags to the service that stays.
func TestApplyCarriesTagsForMergeSplitAndReplacement(t *testing.T) {
	r := newRig(t)
	r.device("d", "172.18.1.1")
	tx, err := r.pool.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(r.ctx) //nolint:errcheck // never committed
	n := 0
	ent := func(kind string) string {
		n++
		var id string
		if err := tx.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`,
			r.ids["d"], kind, fmt.Sprintf("tag%d", n), fmt.Sprintf("%s %d", kind, n)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := time.Now()
	row := func(name string, age time.Duration, tags []string, members map[string]string) ExistingService {
		var id string
		if err := tx.QueryRow(r.ctx, `INSERT INTO service (name, anchor_key, tags, created_at) VALUES ($1,$2,$3::text[], now() - $4::interval) RETURNING id::text`,
			name, fmt.Sprintf("%s:tg%d", r.ids["d"], n+1), append([]string{}, tags...), fmt.Sprintf("%d seconds", int(age.Seconds()))).Scan(&id); err != nil {
			t.Fatal(err)
		}
		n++
		for e, role := range members {
			if _, err := tx.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, e, role); err != nil {
				t.Fatal(err)
			}
		}
		return ExistingService{ID: id, Anchor: fmt.Sprintf("%s:tg%d", r.ids["d"], n), Name: name, NameSource: "derived", Members: members, CreatedAt: now.Add(-age)}
	}
	read := func(id string) (tags []string) {
		if err := tx.QueryRow(r.ctx, `SELECT tags FROM service WHERE id = $1::uuid`, id).Scan(&tags); err != nil {
			t.Fatal(err)
		}
		return tags
	}
	live := func(id string) bool {
		var l bool
		_ = tx.QueryRow(r.ctx, `SELECT retired_at IS NULL FROM service WHERE id = $1::uuid`, id).Scan(&l)
		return l
	}

	// The merge: keeper absorbs gone (retired with a forward).
	kIn, gIn := ent("input_service"), ent("input_service")
	keeper := row("keeper", 3*time.Hour, []string{"Main", "x"}, map[string]string{kIn: service.RoleInput})
	gone := row("gone", time.Hour, []string{"X", "from-gone"}, map[string]string{gIn: service.RoleInput})

	// The split: parent keeps one half, the other half (an input service and an output) becomes a new service.
	pa, pb, po := ent("input_service"), ent("input_service"), ent("output_service")
	ts := ent("source") // a transport stream both share: it proves nothing
	parent := row("parent", 2*time.Hour, []string{"Premium"}, map[string]string{pa: service.RoleInput, pb: service.RoleInput, po: service.RoleOutput, ts: service.RoleSource})
	// A service that only shares the transport stream.
	oIn := ent("input_service")
	other := row("other", 90*time.Minute, nil, map[string]string{oIn: service.RoleInput, ts: service.RoleSource})
	// The replacement: vetoed is retired without a forward, a new service holds its members.
	vIn := ent("input_service")
	vetoed := row("vetoed", 80*time.Minute, []string{"Vetoed"}, map[string]string{vIn: service.RoleInput})
	// A leg shared with a service of its own proves nothing either.
	legIn := ent("input_service")
	legOwner := row("legowner", 70*time.Minute, []string{"Owner"}, map[string]string{legIn: service.RoleInput})

	want := func(members map[string]string) XService {
		return XService{Anchor: fmt.Sprintf("%s:new%d", r.ids["d"], len(members)+n), Name: "w", Members: members, VDCMs: []string{r.ids["d"]}}
	}
	child := want(map[string]string{pb: service.RoleInput, po: service.RoleOutput, ts: service.RoleSource})
	child.Anchor = r.ids["d"] + ":child"
	sharer := want(map[string]string{ts: service.RoleSource, ent("input_service"): service.RoleInput})
	sharer.Anchor = r.ids["d"] + ":sharer"
	repl := want(map[string]string{vIn: service.RoleInput})
	repl.Anchor = r.ids["d"] + ":repl"
	legUser := want(map[string]string{legIn: service.RoleLeg, ent("input_service"): service.RoleInput})
	legUser.Anchor = r.ids["d"] + ":leguser"

	plan := ServicePlan{
		Keep: []Update{
			{Existing: keeper, Want: want(keeper.Members)},
			{Existing: parent, Want: want(map[string]string{pa: service.RoleInput})},
			{Existing: other, Want: want(other.Members)},
			{Existing: legOwner, Want: want(legOwner.Members)},
		},
		Create: []XService{child, sharer, repl, legUser},
		Retire: []Retirement{{ID: gone.ID, ForwardTo: keeper.ID}, {ID: vetoed.ID}},
	}
	if _, err := apply(r.ctx, tx, Snapshot{}, Output{Plan: plan}, now); err != nil {
		t.Fatal(err)
	}

	if got := read(keeper.ID); !slices.Equal(got, []string{"Main", "x", "from-gone"}) {
		t.Errorf("merge: the keeper has %v, want [Main x from-gone]", got)
	}
	if got := read(gone.ID); !slices.Equal(got, []string{"X", "from-gone"}) || live(gone.ID) {
		t.Errorf("merge: the retired row has %v (live %v), want its own tags and retired", got, live(gone.ID))
	}
	if got := read(parent.ID); !slices.Equal(got, []string{"Premium"}) {
		t.Errorf("split: the parent has %v", got)
	}
	newRow := func(anchor string) (id string) {
		if err := tx.QueryRow(r.ctx, `SELECT id::text FROM service WHERE anchor_key = $1`, anchor).Scan(&id); err != nil {
			t.Fatalf("%s: %v", anchor, err)
		}
		return id
	}
	if got := read(newRow(child.Anchor)); !slices.Equal(got, []string{"Premium"}) {
		t.Errorf("split: the new service has %v, want the parent's [Premium]", got)
	}
	if got := read(newRow(sharer.Anchor)); len(got) != 0 {
		t.Errorf("a new service that shares only a transport stream has %v, want none", got)
	}
	if got := read(newRow(repl.Anchor)); !slices.Equal(got, []string{"Vetoed"}) {
		t.Errorf("replacement: the new service has %v, want the retired row's [Vetoed]", got)
	}
	if got := read(vetoed.ID); !slices.Equal(got, []string{"Vetoed"}) || live(vetoed.ID) {
		t.Errorf("replacement: the retired row has %v", got)
	}
	if got := read(newRow(legUser.Anchor)); len(got) != 0 {
		t.Errorf("a service whose only shared member is a leg has %v, want none", got)
	}
	if got := read(legOwner.ID); !slices.Equal(got, []string{"Owner"}) {
		t.Errorf("the owner of the leg has %v", got)
	}
	if got := read(other.ID); len(got) != 0 {
		t.Errorf("an unrelated service has %v", got)
	}
}
