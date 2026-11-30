//go:build integration

package correlation

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// P5: the identity basis and confidence are stored on the service (docs/DESIGN_PROGRAMME_LEVEL.md section 8). The first run after the
// migration writes them without an event and without a path version; a further run, also after a restart, writes nothing.
func TestIdentityIsStoredOnceAndWithoutEvents(t *testing.T) {
	r := newRig(t)
	r.device("A", "10.8.0.1")
	r.device("B", "10.8.0.2")
	ae, ad := pass("News", 1, uk(vdcm.DirIn, r.group(1), ""), uk(vdcm.DirOut, r.group(2), "10.8.0.1"))
	be, bd := pass("News", 1, uk(vdcm.DirIn, r.group(2), "10.8.0.1"), uk(vdcm.DirOut, r.group(3), "10.8.0.2"))
	r.apply("A", ae, ad)
	r.apply("B", be, bd)
	r.run()
	live := func() int {
		return r.count(`SELECT count(*) FROM service s WHERE s.retired_at IS NULL AND s.id IN
			(SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`, []string{r.ids["A"], r.ids["B"]})
	}
	mine := func(q string) int {
		return r.count(q, []string{r.ids["A"], r.ids["B"]})
	}
	n := live()
	if n == 0 {
		t.Fatal("no services")
	}
	stored := func() int {
		return mine(`SELECT count(*) FROM service s WHERE s.retired_at IS NULL AND s.identity_basis IS NOT NULL AND s.identity_confidence IS NOT NULL AND s.identity_reason IS NOT NULL AND s.id IN
			(SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`)
	}
	if stored() != n {
		t.Fatalf("a created service carries its identity: %d of %d", stored(), n)
	}

	// The state of a database that was just migrated: the columns exist and are NULL.
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET identity_basis=NULL, identity_confidence=NULL, identity_reason=NULL WHERE retired_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	events := func() int { return r.count(`SELECT count(*) FROM event`) }
	paths := func() int { return r.count(`SELECT count(*) FROM service_path`) }
	evBefore, pathBefore := events(), paths()
	res := r.run()
	if res.IdentityWritten < n {
		t.Fatalf("the first run after the migration writes the identity of every service: %d written, %d live (%+v)", res.IdentityWritten, n, res)
	}
	if res.Changed() || res.Events != 0 || events() != evBefore || paths() != pathBefore {
		t.Fatalf("the identity is bookkeeping: no change, no event, no path version: %+v events %d->%d paths %d->%d", res, evBefore, events(), pathBefore, paths())
	}
	if stored() != n {
		t.Fatalf("after the run: %d of %d", stored(), n)
	}
	var basis, reason string
	var conf float32
	if err := r.pool.QueryRow(r.ctx, `SELECT identity_basis, identity_confidence, identity_reason FROM service s WHERE s.retired_at IS NULL AND s.name='News' AND s.id IN
		(SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1)) LIMIT 1`, []string{r.ids["A"], r.ids["B"]}).Scan(&basis, &conf, &reason); err != nil {
		t.Fatal(err)
	}
	if basis != BasisName || conf < 0.5 || reason == "" {
		t.Errorf("stored identity: %q %v %q", basis, conf, reason)
	}

	// A second run, and a run of a new engine (a restart), write nothing.
	for i, e := range []*Engine{r.eng, {Pool: r.pool, Clock: r.clk}} {
		r.eng = e
		again := r.run()
		if again.IdentityWritten != 0 || again.Changed() || events() != evBefore {
			t.Errorf("run %d writes again: %+v", i, again)
		}
	}

	// Both devices rename the service to a generic name: the identity changes and is written once.
	for _, es := range [][]vdcm.Entity{ae, be} {
		for i := range es {
			if es[i].Kind == vdcm.KindOutputService || es[i].Kind == vdcm.KindInputService {
				es[i].Name = "Program 7"
				es[i].Attrs["serviceSystemName"] = "Program 7"
			}
		}
	}
	r.apply("A", ae, ad)
	r.apply("B", be, bd)
	r.run()
	if got := mine(`SELECT count(*) FROM service s WHERE s.retired_at IS NULL AND s.identity_basis IN ('generic_name','anchor') AND s.id IN
		(SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`); got == 0 {
		t.Errorf("a generic name is stored as a generic identity")
	}
	if again := r.run(); again.IdentityWritten != 0 {
		t.Errorf("written again: %+v", again)
	}
}
