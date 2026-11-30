//go:build integration

package correlation_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/path"
)

// an internal note that is not part of this repository section 9, through the whole pipeline on a fresh scratch database, both models: fixture
// loopback_protocols (synthetic). The loader finds exactly the five loopbacks of dev-01 (SRT caller input to its own listener, SRT caller
// output to its own listener input, RIST, TS over HTTP, HLS from its own packager), names each on both pictures with the address both ends
// meet on, and finds none of the look-alikes: an address no device owns (a NAT), the same port on another device's address, a caller to
// the unspecified address, a URL another device publishes to as well, an address two devices share. No stream ID is in any path.
func TestLoopbackProtocolsWholePipeline(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			p := newPipeline(t, "loopback_protocols", model, nil, nil)
			p.settle()
			ids := p.liveIDs()
			if _, err := p.ps.Refresh(p.ctx, ids); err != nil {
				t.Fatal(err)
			}
			name := map[string]string{} // database id -> corpus id
			for c, id := range p.l.Entity {
				name[id] = c
			}
			seen := map[string]string{} // "output > input side" -> address
			versions := map[string]int{}
			for _, id := range ids {
				st, err := p.ps.Get(p.ctx, id, path.Selector{})
				if err != nil {
					continue
				}
				versions[id] = st.Version
				raw, err := json.Marshal(st)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), "sid-secret") {
					t.Fatalf("the path of %s holds a stream ID", id)
				}
				for _, lb := range st.Loopbacks {
					seen[name[lb.Output.EntityID]+" > "+name[lb.Input.EntityID]+" "+lb.Side] = lb.Address
				}
			}
			var got []string
			for k, a := range seen {
				got = append(got, k+" "+a)
			}
			sort.Strings(got)
			want := []string{
				"dev-01/output_ts/001 > dev-01/source/002 input SRT 10.200.210.1:34003",
				"dev-01/output_ts/001 > dev-01/source/002 output SRT 10.200.210.1:34003",
				"dev-01/output_ts/003 > dev-01/source/004 input SRT 10.200.210.2:34010",
				"dev-01/output_ts/003 > dev-01/source/004 output SRT 10.200.210.2:34010",
				"dev-01/output_ts/005 > dev-01/source/006 input RIST 10.200.210.1:5000",
				"dev-01/output_ts/005 > dev-01/source/006 output RIST 10.200.210.1:5000",
				"dev-01/output_ts/007 > dev-01/source/008 input TS over HTTP http://origin.example.net/live/news24.stsp",
				"dev-01/output_ts/007 > dev-01/source/008 output TS over HTTP http://origin.example.net/live/news24.stsp",
				"dev-01/packager/001 > dev-01/source/010 input HTTP https://cdn.example.net/hls/news24",
				"dev-01/packager/001 > dev-01/source/010 output HTTP https://cdn.example.net/hls/news24",
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("loopbacks on the pictures:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
			}

			// A further round writes no new path version.
			p.settle()
			if _, err := p.ps.Refresh(p.ctx, ids); err != nil {
				t.Fatal(err)
			}
			for id, v := range versions {
				if st, err := p.ps.Get(p.ctx, id, path.Selector{}); err == nil && st.Version != v {
					t.Errorf("the path of %s moved from v%d to v%d", id, v, st.Version)
				}
			}
		})
	}
}
