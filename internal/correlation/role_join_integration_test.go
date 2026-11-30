//go:build integration

package correlation_test

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/correlation"
)

// The lab service "Syncast Sport" (an internal note that is not part of this repository): on one Pylon gateway the backup TS of the
// loop-through ("234.1.3.1:50000 (Data2)", a ts_backup of the Data1 TS) also carries a programme of its own to the HTTP output of the same
// service. The loop-through component makes it a leg, the HTTP component its source. The correlation engine joined the two roles with
// "a carry role beats a leg" (source), the Syncer with the plain smaller string (leg), so each rewrote the other's role in every round
// (one member update and one members_changed event per cycle in the lab). Fixture pylon_backup_source holds the four Pylon devices of
// the lab: dev-01 and dev-02 the gateways, dev-03 and dev-04 the transcoders.

// roleFingerprint is every live service with its members and their roles, by labels that do not depend on database ids.
func (p *pipeline) roleFingerprint() string {
	p.t.Helper()
	rows, err := p.pool.Query(p.ctx, `SELECT s.name, s.channel_id, s.name_source, array_to_string(s.functions, ','),
			coalesce(string_agg(v.name || ':' || e.kind || ':' || e.native_id || '=' || m.role, ' ' ORDER BY v.name, e.kind, e.native_id), '')
		FROM service s LEFT JOIN service_member m ON m.service_id = s.id LEFT JOIN entity e ON e.id = m.entity_id LEFT JOIN vdcm v ON v.id = e.vdcm_id
		WHERE s.retired_at IS NULL GROUP BY s.id ORDER BY 5, 1`)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name, ch, ns, fn, members string
		if err := rows.Scan(&name, &ch, &ns, &fn, &members); err != nil {
			p.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%q ch=%q ns=%s fn=%s: %s", name, ch, ns, fn, members))
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// roleOf is the role of the entity named name on the corpus device dev in the live service that holds it ("" when none, "!" when several hold it).
func (p *pipeline) roleOf(dev, name string) string {
	p.t.Helper()
	rows, err := p.pool.Query(p.ctx, `SELECT m.role FROM service_member m JOIN service s ON s.id = m.service_id JOIN entity e ON e.id = m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text = $1 AND e.name = $2`, p.l.VDCM[dev], name)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	var roles []string
	for rows.Next() {
		var r string
		_ = rows.Scan(&r)
		roles = append(roles, r)
	}
	switch len(roles) {
	case 0:
		return ""
	case 1:
		return roles[0]
	}
	return "!" + strings.Join(roles, ",")
}

func (p *pipeline) events() int {
	return p.count(`SELECT count(*) FROM event`)
}

// shuffled permutes the order of the devices, entities, keys and edges of the corpus (the order the inventory is read in).
func shuffled(seed int64) func(*correlation.Corpus) {
	return func(c *correlation.Corpus) {
		if seed == 0 {
			return
		}
		r := rand.New(rand.NewSource(seed))
		r.Shuffle(len(c.Devices), func(i, j int) { c.Devices[i], c.Devices[j] = c.Devices[j], c.Devices[i] })
		r.Shuffle(len(c.Entities), func(i, j int) { c.Entities[i], c.Entities[j] = c.Entities[j], c.Entities[i] })
		r.Shuffle(len(c.Edges), func(i, j int) { c.Edges[i], c.Edges[j] = c.Edges[j], c.Edges[i] })
		for k := range c.Entities {
			ks := c.Entities[k].Keys
			r.Shuffle(len(ks), func(i, j int) { ks[i], ks[j] = ks[j], ks[i] })
		}
	}
}

// After the first settle, the Syncers and the engine are at a fixed point: no further round, in any order of the devices and with the
// engine or the Syncers first, writes a service, a member, a role or an event; and the fixed point does not depend on the order the
// inventory was read in. Before the fix every engine run turned the backup TS of dev-01 into "source" and the Syncer of dev-01 turned it
// back into "leg".
func TestSyncerAndEngineAgreeOnTheRoleOfACarryingBackupTS(t *testing.T) {
	const backupTS = "234.1.3.1:50000 (Data2)"
	for _, model := range []string{"groups", ""} {
		var first string
		for _, seed := range []int64{0, 1, 2, 3} {
			t.Run(fmt.Sprintf("model=%s/seed=%d", model, seed), func(t *testing.T) {
				p := newPipeline(t, "pylon_backup_source", model, shuffled(seed), nil)
				p.settle()
				p.sync()
				want := p.roleFingerprint()
				if model == "groups" {
					// The backup TS carries a programme of its own to an output of the service: a carry role beats a leg.
					if r := p.roleOf("dev-01", backupTS); r != "source" {
						t.Fatalf("role of the carrying backup TS on dev-01: %q, want source", r)
					}
					// On dev-02 the same backup TS carries nothing of its own: it stays a leg.
					if r := p.roleOf("dev-02", backupTS); r != "leg" {
						t.Fatalf("role of the backup TS on dev-02: %q, want leg", r)
					}
				} else if r := p.roleOf("dev-01", backupTS); r != "source" {
					t.Fatalf("legacy model: role of the backup TS on dev-01: %q, want source", r)
				}
				ev := p.events()
				r := rand.New(rand.NewSource(seed + 100))
				for round := 1; round <= 4; round++ {
					ids := p.vdcmIDs()
					r.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
					engine := func() {
						res, err := p.eng.RunOnce(p.ctx, true)
						if err != nil {
							t.Fatal(err)
						}
						if res.Changed() {
							t.Errorf("round %d: the engine wrote %+v", round, res)
						}
						if got := p.roleFingerprint(); got != want {
							t.Fatalf("round %d: the engine moved the fixed point:\n%s", round, diffLines(want, got))
						}
					}
					syncers := func() {
						for _, v := range ids {
							res, err := p.syn.Sync(p.ctx, v)
							if err != nil {
								t.Fatal(err)
							}
							if res.Changed() {
								t.Errorf("round %d: the Syncer of %s wrote %+v", round, v, res)
							}
						}
						if got := p.roleFingerprint(); got != want {
							t.Fatalf("round %d: the Syncers moved the fixed point:\n%s", round, diffLines(want, got))
						}
					}
					if round%2 == 1 {
						engine()
						syncers()
					} else {
						syncers()
						engine()
					}
				}
				if n := p.events(); n != ev {
					t.Errorf("%d events written by rounds that change nothing", n-ev)
				}
				if first == "" {
					first = want
				} else if want != first {
					t.Errorf("the fixed point depends on the order of the inventory:\n%s", diffLines(first, want))
				}
			})
		}
	}
}

// diffLines lists the lines only in a (-) or only in b (+).
func diffLines(a, b string) string {
	in := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, l := range strings.Split(s, "\n") {
			m[l] = true
		}
		return m
	}
	ia, ib := in(a), in(b)
	var out []string
	for l := range ia {
		if !ib[l] {
			out = append(out, "- "+l)
		}
	}
	for l := range ib {
		if !ia[l] {
			out = append(out, "+ "+l)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}
