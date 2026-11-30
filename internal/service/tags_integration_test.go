//go:build integration

package service

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/devicetag"
)

func (r *rig) setTags(id string, tags ...string) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET tags = $2::text[] WHERE id = $1::uuid`, id, append([]string{}, tags...)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) tagsOf(id string) []string {
	r.t.Helper()
	var tags []string
	if err := r.pool.QueryRow(r.ctx, `SELECT tags FROM service WHERE id = $1::uuid`, id).Scan(&tags); err != nil {
		r.t.Fatal(err)
	}
	return tags
}

func (r *rig) carries(ids ...string) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, `SELECT count(*) FROM audit_log WHERE action = 'service.tags_carried' AND target = ANY($1::text[])`, ids).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func keys(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		out = append(out, devicetag.Key(t))
	}
	slices.Sort(out)
	return out
}

// The operator's tags on a service survive the Syncer: a rediscovery with the same inventory writes nothing, the
// flip to the groups model splits the stored service and the new rows start with its tags, and the re-union of the
// components (back to legacy) merges the split rows into the one that stays, which receives the union of their tags
// while the retired rows keep theirs.
func TestTagsFollowTheSplitAndTheReunion(t *testing.T) {
	r := newRig(t)
	es, ed := goldPlaza(true)
	r.discover(es, ed)
	if res := r.sync(); res.Created != 1 {
		t.Fatalf("legacy: %+v", res)
	}
	gp := r.serviceID("o26007")
	if gp == "" {
		t.Fatalf("services %v", r.services())
	}
	r.setTags(gp, "Premium", "sports")

	// A rediscovery with the same inventory, in every model: nothing is written, the tags stay.
	for _, model := range []func(context.Context) string{nil, func(context.Context) string { return "shadow" }} {
		r.syn.Model = model
		r.discover(es, ed)
		if res := r.sync(); res.Changed() {
			t.Fatalf("rediscovery wrote: %+v", res)
		}
		if got := r.tagsOf(gp); !slices.Equal(got, []string{"Premium", "sports"}) {
			t.Fatalf("tags after a rediscovery: %v", got)
		}
	}

	// The split: Soccer and Jackpot become services of their own and start with the tags of the service they come from.
	r.syn.Model = groupsModel
	if res := r.sync(); res.Created != 2 {
		t.Fatalf("flip: %+v", res)
	}
	soccer, jeo := r.serviceID("oSoccer"), r.serviceID("oJackpot")
	if r.serviceID("o26007") != gp || soccer == "" || jeo == "" {
		t.Fatalf("services %v", r.services())
	}
	for name, id := range map[string]string{"The Gold Plaza": gp, "Soccer": soccer, "Jackpot": jeo} {
		if got := r.tagsOf(id); !slices.Equal(got, []string{"Premium", "sports"}) {
			t.Errorf("%s: tags %v after the split, want [Premium sports]", name, got)
		}
	}
	if n := r.carries(soccer, jeo); n != 2 {
		t.Errorf("audit entries for the two new rows: %d, want 2", n)
	}
	r.discover(es, ed)
	if res := r.sync(); res.Changed() {
		t.Fatalf("rediscovery after the split wrote: %+v", res)
	}

	// The operator edits the two split rows apart; the re-union merges them back into The Gold Plaza.
	r.setTags(soccer, "Soccer", "PREMIUM")
	r.setTags(jeo, "News")
	r.syn.Model = nil
	if res := r.sync(); res.Retired != 2 || res.Created != 0 {
		t.Fatalf("back to legacy: %+v", res)
	}
	got := r.tagsOf(gp)
	if len(got) != 4 || !slices.Equal(got[:2], []string{"Premium", "sports"}) {
		t.Fatalf("the surviving service has %v, want [Premium sports] first and Soccer and News after (PREMIUM is a repeat)", got)
	}
	if want := []string{"news", "premium", "soccer", "sports"}; !slices.Equal(keys(got), want) {
		t.Fatalf("surviving tags %v, want %v", got, want)
	}
	if got := r.tagsOf(soccer); !slices.Equal(got, []string{"Soccer", "PREMIUM"}) {
		t.Errorf("the retired Soccer row keeps its tags, has %v", got)
	}
	if got := r.tagsOf(jeo); !slices.Equal(got, []string{"News"}) {
		t.Errorf("the retired Jackpot row keeps its tags, has %v", got)
	}
	r.discover(es, ed)
	if res := r.sync(); res.Changed() {
		t.Fatalf("rediscovery after the re-union wrote: %+v", res)
	}
	if got := r.tagsOf(gp); len(got) != 4 {
		t.Fatalf("tags after the last rediscovery: %v", got)
	}
}

// A service the Syncer retires because its members went to one kept service (the re-union of the split rows) is
// forwarded to it, and the mask, silence and maintenance window an operator made for it follow, as when the engine
// retires a service. Before, only the tags followed and the rest stayed on the retired row, covering nothing.
func TestSyncerRetirementForwardsMasksSilencesAndWindows(t *testing.T) {
	r := newRig(t)
	es, ed := goldPlaza(true)
	r.discover(es, ed)
	r.sync()
	gp := r.serviceID("o26007")
	r.syn.Model = groupsModel
	if res := r.sync(); res.Created != 2 {
		t.Fatalf("flip: %+v", res)
	}
	soccer := r.serviceID("oSoccer")
	var mask, sil, win string
	for q, dst := range map[string]*string{
		`INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'ts_loss', 'r', 't') RETURNING id::text`:                                                    &mask,
		`INSERT INTO silence (matcher, ends_at, created_by) VALUES (jsonb_build_object('serviceId', $1::text, 'alarmName', 'a'), now() + interval '1 day', 't') RETURNING id::text`:                               &sil,
		`INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text)), now(), now() + interval '1 hour', 't') RETURNING id::text`: &win,
	} {
		if err := r.pool.QueryRow(r.ctx, q, soccer).Scan(dst); err != nil {
			r.t.Fatal(err)
		}
	}

	r.syn.Model = nil // back to legacy: the Syncer retires the split rows into The Gold Plaza
	if res := r.sync(); res.Retired != 2 {
		t.Fatalf("back to legacy: %+v", res)
	}
	var fwd, maskSvc, silSvc, winSvcs string
	if err := r.pool.QueryRow(r.ctx, `SELECT coalesce(forwarded_to::text, '') FROM service WHERE id = $1::uuid`, soccer).Scan(&fwd); err != nil {
		t.Fatal(err)
	}
	if fwd != gp {
		t.Fatalf("the retired Soccer row is forwarded to %q, want The Gold Plaza %s", fwd, gp)
	}
	if err := r.pool.QueryRow(r.ctx, `SELECT service_id::text FROM alarm_mask WHERE id = $1::uuid`, mask).Scan(&maskSvc); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `SELECT matcher->>'serviceId' FROM silence WHERE id = $1::uuid`, sil).Scan(&silSvc); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `SELECT scope->'serviceIds'->>0 FROM maintenance_window WHERE id = $1::uuid`, win).Scan(&winSvcs); err != nil {
		t.Fatal(err)
	}
	if maskSvc != gp || silSvc != gp || winSvcs != gp {
		t.Fatalf("mask on %s, silence on %s, window on %s; all want The Gold Plaza %s", maskSvc, silSvc, winSvcs, gp)
	}
	var audits int
	if err := r.pool.QueryRow(r.ctx, `SELECT count(*) FROM audit_log WHERE action = 'service.forward' AND target = ANY($1::text[])`,
		[]string{"alarm_mask:" + mask, "silence:" + sil, "maintenance_window:" + win}).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 3 {
		t.Errorf("audit entries for the moves: %d, want 3", audits)
	}
	// A rediscovery writes nothing more and moves nothing back.
	r.discover(es, ed)
	if res := r.sync(); res.Changed() {
		t.Fatalf("rediscovery after the re-union wrote: %+v", res)
	}
}

// CarryTags: the target's tags first, then the sources by age; repeats without regard to case dropped (the first
// spelling stays); at most 20 tags; the sources are left alone; nothing is written when nothing changes.
func TestCarryTagsUnionsDedupesAndCaps(t *testing.T) {
	r := newRig(t)
	tx, err := r.pool.Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(r.ctx) //nolint:errcheck // never committed
	mk := func(name string, tags []string, age time.Duration) string {
		var id string
		if err := tx.QueryRow(r.ctx, `INSERT INTO service (name, tags, created_at) VALUES ($1, $2::text[], now() - $3::interval) RETURNING id::text`,
			name, tags, fmt.Sprintf("%d seconds", int(age.Seconds()))).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	var many1, many2 []string
	for i := 0; i < 15; i++ {
		many1 = append(many1, fmt.Sprintf("a%02d", i))
		many2 = append(many2, fmt.Sprintf("b%02d", i))
	}
	target := mk("target", []string{"Keep", "x"}, time.Hour)
	older := mk("older", []string{"X", "from-older"}, 3*time.Hour)
	newer := mk("newer", []string{"from-newer", "KEEP"}, 2*time.Hour)
	now := time.Now()
	changed, err := CarryTags(r.ctx, tx, now, target, []string{newer, older, target})
	if err != nil || !changed {
		t.Fatalf("carry: %v %v", changed, err)
	}
	read := func(id string) (tags []string) {
		if err := tx.QueryRow(r.ctx, `SELECT tags FROM service WHERE id = $1::uuid`, id).Scan(&tags); err != nil {
			t.Fatal(err)
		}
		return tags
	}
	if got := read(target); !slices.Equal(got, []string{"Keep", "x", "from-older", "from-newer"}) {
		t.Errorf("target tags %v: its own first, then the older source, then the newer", got)
	}
	if got := read(older); !slices.Equal(got, []string{"X", "from-older"}) {
		t.Errorf("a source is left alone, has %v", got)
	}
	if changed, err := CarryTags(r.ctx, tx, now, target, []string{older, newer}); err != nil || changed {
		t.Errorf("a second carry changed %v (%v)", changed, err)
	}
	if changed, err := CarryTags(r.ctx, tx, now, target, nil); err != nil || changed {
		t.Errorf("a carry of nothing changed %v (%v)", changed, err)
	}

	big1, big2 := mk("big1", many1, 5*time.Hour), mk("big2", many2, 4*time.Hour)
	if _, err := CarryTags(r.ctx, tx, now, big1, []string{big2}); err != nil {
		t.Fatal(err)
	}
	got := read(big1)
	if len(got) != devicetag.MaxTagsPerDevice || !slices.Equal(got[:15], many1) || !slices.Equal(got[15:], many2[:5]) {
		t.Errorf("30 tags are cut to %d keeping the order: %v", devicetag.MaxTagsPerDevice, got)
	}
}
