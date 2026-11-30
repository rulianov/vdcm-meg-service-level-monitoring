//go:build integration

package rebuild

import (
	"fmt"
	"testing"
)

// In the legacy model, after dev-03 renames its programmes, a service across devices keeps the anchor of dev-03's part while that part
// is a service of its own: two live services on one anchor. The Syncer used to keep one stored service per anchor, the one whose
// generated ID sorts last, so in some installations it gave dev-03's component to the service across devices, retired dev-03's own
// service, and the engine split it off again under a new ID, every round (an internal note that is not part of this repository). The
// Syncer now picks among the services of one anchor by content: every installation, in either discovery order and with or without an
// operator name, settles and then creates nothing.
func TestLegacySyncerAndEngineDoNotFightOverOneAnchor(t *testing.T) {
	orders := [][]string{{"dev-03", "dev-01", "dev-02"}, {"dev-01", "dev-02", "dev-03"}}
	for oi, ord := range orders {
		for _, opName := range []bool{false, true} {
			for i := 0; i < 8; i++ {
				salt := fmt.Sprintf("probe-%d", i) // probe-6 (plain) and probe-7 (operator name) fought before the fix in the first order
				t.Run(fmt.Sprintf("order%d/op=%v/%s", oi, opName, salt), func(t *testing.T) {
					in := newInstall(t, "legacy", salt, false, ord)
					in.settle()
					in.rename()
					in.settle()
					in.settle()
					if opName {
						in.exec(`UPDATE service SET name = 'Operator name', name_source = 'operator' WHERE id = (SELECT id FROM service WHERE retired_at IS NULL ORDER BY name, id LIMIT 1)`)
					}
					before := in.count(`SELECT count(*) FROM service`)
					for round := 0; round < 4; round++ {
						for _, d := range in.order {
							if _, err := in.syn.Sync(in.ctx, in.l.VDCM[d]); err != nil {
								t.Fatal(err)
							}
						}
						if _, err := in.eng.RunOnce(in.ctx, true); err != nil {
							t.Fatal(err)
						}
					}
					if n := in.count(`SELECT count(*) FROM service`) - before; n != 0 {
						t.Fatalf("%d services created in 4 rounds of a settled installation: the Syncer and the engine fight", n)
					}
				})
			}
		}
	}
}
