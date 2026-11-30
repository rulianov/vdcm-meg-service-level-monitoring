//go:build integration

package correlation_test

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/path"
)

// The whole pipeline for the loopback the owner turned on in the lab service "Eunet" (an internal note that is not part of this repository):
// fixture eunet_cs_loopback is eunet_cs_chain with a second input on dev-02 (xCoder-03) that takes its own output 232.100.1.1:50000 back
// and transcodes it to 232.101.1.1:50000. On a fresh scratch database, in both redundancy models: no link into that input, the chain keeps
// its five stages and four links, the input starts a service of its own, both paths name the loopback, and a further round writes nothing.
func TestEunetLoopbackWholePipeline(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			p := newPipeline(t, "eunet_cs_loopback", model, nil, nil)
			p.settle()
			loopIn, chainOut := p.l.Entity["dev-02/source/011"], p.l.Entity["dev-02/output_ts/005"]
			if loopIn == "" || chainOut == "" {
				t.Fatal("the fixture lacks the loopback")
			}
			if n := p.count(`SELECT count(*) FROM link WHERE to_entity::text = $1`, loopIn); n != 0 {
				t.Fatalf("%d links into the input that takes the device's own output back", n)
			}

			chain := p.pathOf("dev-01", "dev-02", "dev-03", "dev-04", "dev-06")
			var order []string
			for _, s := range chain.Stages {
				var names []string
				for _, h := range s.Hops {
					names = append(names, h.VDCM.ID)
				}
				order = append(order, strings.Join(names, "+"))
			}
			want := []string{p.l.VDCM["dev-06"], p.l.VDCM["dev-02"], p.l.VDCM["dev-01"], p.l.VDCM["dev-03"], p.l.VDCM["dev-04"]}
			if strings.Join(order, "|") != strings.Join(want, "|") {
				t.Fatalf("stages %v, want %v", order, want)
			}
			x := 0
			for _, e := range chain.Edges {
				if strings.HasPrefix(e.ID, "x:") {
					x++
				}
			}
			if x != 4 || len(chain.Diagnostics) != 0 || len(chain.Unresolved) != 0 {
				t.Fatalf("links %d diagnostics %+v unresolved %+v", x, chain.Diagnostics, chain.Unresolved)
			}
			if n := p.count(`SELECT count(*) FROM service_member WHERE service_id::text = $1 AND entity_id::text = $2`, chain.ServiceID, loopIn); n != 0 {
				t.Fatal("the loopback input joined the chain's service")
			}

			var loopSvc string
			if err := p.pool.QueryRow(p.ctx, `SELECT m.service_id::text FROM service_member m JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
				WHERE m.entity_id::text = $1`, loopIn).Scan(&loopSvc); err != nil {
				t.Fatalf("the loopback input is in no service: %v", err)
			}
			if len(chain.Loopbacks) != 1 {
				t.Fatalf("loopbacks of the chain %+v, want one", chain.Loopbacks)
			}
			lb := chain.Loopbacks[0]
			if lb.Side != path.LoopbackOutput || lb.Output.EntityID != chainOut || lb.Input.EntityID != loopIn || lb.Address != "232.100.1.1:50000" ||
				len(lb.Services) != 1 || lb.Services[0].ID != loopSvc {
				t.Errorf("loopback of the chain %+v", lb)
			}

			loop, err := p.ps.Get(p.ctx, loopSvc, path.Selector{})
			if err != nil {
				t.Fatal(err)
			}
			if len(loop.Stages) != 1 || len(loop.Stages[0].Hops) != 1 || loop.Stages[0].Hops[0].VDCM.ID != p.l.VDCM["dev-02"] {
				t.Fatalf("the loopback service is not one stage on dev-02: %+v", loop.Stages)
			}
			if len(loop.Loopbacks) != 1 || loop.Loopbacks[0].Side != path.LoopbackInput || len(loop.Loopbacks[0].Services) != 1 ||
				loop.Loopbacks[0].Services[0].ID != chain.ServiceID {
				t.Errorf("loopback of the loopback service %+v", loop.Loopbacks)
			}

			// A further round writes nothing: no new link, no new service, no new path version.
			links, services := p.count(`SELECT count(*) FROM link`), p.count(`SELECT count(*) FROM service`)
			p.settle()
			if chain2 := p.pathOf("dev-01", "dev-02", "dev-03", "dev-04", "dev-06"); chain2.Version != chain.Version || chain2.ServiceID != chain.ServiceID {
				t.Errorf("the chain moved from %s v%d to %s v%d on a further round", chain.ServiceID, chain.Version, chain2.ServiceID, chain2.Version)
			}
			if loop2, err := p.ps.Get(p.ctx, loopSvc, path.Selector{}); err != nil || loop2.Version != loop.Version {
				t.Errorf("the loopback service moved from v%d on a further round (%v)", loop.Version, err)
			}
			if l2, s2 := p.count(`SELECT count(*) FROM link`), p.count(`SELECT count(*) FROM service`); l2 != links || s2 != services {
				t.Errorf("a further round wrote links %d -> %d, services %d -> %d", links, l2, services, s2)
			}
		})
	}
}
