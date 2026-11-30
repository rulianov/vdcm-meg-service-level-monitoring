//go:build integration

package notify

import "testing"

// The alarm facts read from the database carry the entity's real network endpoint, and the entity name is untouched.
func TestPGAlarmFactsCarryTheNetworkEndpoint(t *testing.T) {
	r := newPGRig(t)
	a := r.alarm("SRT input link lost", "major")
	read := func() AlarmFacts {
		t.Helper()
		evs, err := r.pg.EventsAfter(r.ctx, 0, r.clk.Now().Add(-1e9*3600), 1000)
		r.must(err)
		for _, e := range evs {
			if e.Alarm.ID == a {
				return e.Alarm
			}
		}
		t.Fatal("the alarm has no event")
		return AlarmFacts{}
	}
	// The rig's entity is an output service: no endpoint, whatever its attributes say.
	r.exec(`UPDATE entity SET protocol='SRT', attrs='{"netEndpoint":{"mode":"caller","host":"203.0.113.12","port":5000}}' WHERE id=$1::uuid`, r.entity)
	if f := read(); f.EntityNet != "" || f.EntityName != "Out 1" {
		t.Fatalf("an output service: %+v", f)
	}
	r.exec(`UPDATE entity SET kind='output_ts' WHERE id=$1::uuid`, r.entity)
	f := read()
	if f.EntityNet != "→ 203.0.113.12:5000" || f.EntityName != "Out 1" || f.Where() != "nt-vdcm-"+r.tag+" › Out 1 (net → 203.0.113.12:5000)" {
		t.Fatalf("an SRT caller output: %+v where %q", f, f.Where())
	}
	r.exec(`UPDATE entity SET protocol='UDP' WHERE id=$1::uuid`, r.entity)
	if f := read(); f.EntityNet != "" {
		t.Fatalf("UDP: %+v", f)
	}
}
