//go:build integration

package correlation_test

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/path"
)

// The whole pipeline for the lab service "Eunet" (an internal note that is not part of this repository), on a fresh scratch database: the lab
// fixture eunet_cs_chain is loaded, settled by the Syncers and the correlation engine, and the paths are built by the path store, in both
// redundancy models. Devices of the fixture: dev-01 xCoder-02, dev-02 xCoder-03, dev-03 xCoder-04, dev-04 xCoder-05, dev-05 Source,
// dev-06 vDCM-Source-01.
func TestEunetWholePipeline(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			p := newPipeline(t, "eunet_cs_chain", model, nil, nil)
			p.settle()

			// No output of the chain feeds the TS file of a gateway.
			if n := p.count(`SELECT count(*) FROM link l JOIN entity t ON t.id = l.to_entity WHERE t.protocol = 'TSFILE'`); n != 0 {
				t.Fatalf("%d links end at a TS file input", n)
			}

			st := p.pathOf("dev-01", "dev-02", "dev-03", "dev-04", "dev-06")
			var order []string
			for _, s := range st.Stages {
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
			at := map[string]int{}
			for _, s := range st.Stages {
				for _, h := range s.Hops {
					for _, n := range append(append([]path.Node(nil), h.Inputs...), h.Outputs...) {
						at[n.Entity.EntityID] = s.Index
					}
				}
			}
			x := 0
			for _, e := range st.Edges {
				if !strings.HasPrefix(e.ID, "x:") {
					continue
				}
				x++
				if at[e.ToEntity] != at[e.FromEntity]+1 {
					t.Errorf("link %s runs from stage %d to stage %d", e.ID, at[e.FromEntity], at[e.ToEntity])
				}
			}
			if x != 4 {
				t.Errorf("%d links between devices, want 4", x)
			}
			if len(st.Diagnostics) != 0 {
				t.Errorf("path check found %+v", st.Diagnostics)
			}
			for _, u := range st.Unresolved {
				t.Errorf("unresolved marker %+v", u)
			}

			// The second gateway plays the same group to nobody: it is not part of this service.
			for _, s := range st.Stages {
				for _, h := range s.Hops {
					if h.VDCM.ID == p.l.VDCM["dev-05"] {
						t.Errorf("the gateway that plays to nobody is on the path of the chain")
					}
				}
			}

			// A further round writes nothing: the picture is stable, no new path version.
			p.settle()
			st2 := p.pathOf("dev-01", "dev-02", "dev-03", "dev-04", "dev-06")
			if st2.Version != st.Version {
				t.Errorf("path version moved from %d to %d on a further round", st.Version, st2.Version)
			}
		})
	}
}
