package correlation

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// an internal note that is not part of this repository. Corpus eunet_cs_loopback is eunet_cs_chain with the loopback the owner turned on
// on xCoder-03 (dev-02) on 2026-11-23: a second input takes the device's own output 232.100.1.1:50000 back (it names dev-02 as the sender)
// and transcodes it to 232.101.1.1:50000, which nobody receives.

func eunetLoopbackRun(t *testing.T, model string) (Snapshot, Output) {
	snap := typedSnapshot(loadCorpus(t, "eunet_cs_loopback"), model)
	return snap, Run(snap)
}

// The correlation makes no link of a loopback: the input that takes the device's own output back is fed by nothing else, it is classed
// "loopback", and it starts a service of its own on dev-02. The chain keeps exactly its four links and its members.
func TestEunetLoopbackMakesNoLinkAndKeepsTheChain(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			snap, out := eunetLoopbackRun(t, model)
			loopIn := eunetEntity(t, snap, "dev-02", vdcm.KindSource, "232.100.1.1:50000")
			for _, l := range out.Links {
				if l.To == loopIn.ID {
					t.Fatalf("a link feeds the loopback input: %+v", l)
				}
			}
			if c := Classify(snap, out)[loopIn.ID]; c != ClassLoopback {
				t.Errorf("class of the loopback input %q, want %q", c, ClassLoopback)
			}
			inChain := map[string]bool{"232.100.1.1:50000": true, "232.100.1.2:50000": true, "232.100.1.3:50000": true, "232.100.1.4:50000": true, "233.34.1.7:50000": true}
			got := linkNamesOf(snap, out, func(f, to Entity) bool { return inChain[f.attr("metricTS")] || inChain[to.attr("metricTS")] })
			// The rule of the second link moves from channel_id to udp: the loopback adds four holders of the channel ID, which is then held by
			// more entities than a key may be (DefaultMaxEndpoints) and stops counting as evidence. The link rests on its multicast address.
			want := []string{
				"dev-01:232.100.1.2:50000 -> dev-03:232.100.1.2:50000 (udp auto)",
				"dev-02:232.100.1.1:50000 -> dev-01:232.100.1.1:50000 (udp auto)",
				"dev-03:232.100.1.3:50000 -> dev-04:232.100.1.3:50000 (udp auto)",
				"dev-06:233.34.1.7:50000 -> dev-02:233.34.1.7:50000 (udp auto)",
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("links of the chain:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
			}

			// The services: the chain's members are those of the corpus without the loopback, and the loopback is one service on dev-02.
			_, plain := eunetRun(t, model)
			chainOf := func(out Output, snap Snapshot) map[string]string {
				x := eunetEntity(t, snap, "dev-06", vdcm.KindOutputTS, "233.34.1.7:50000")
				for _, s := range out.Services.Services {
					if _, ok := s.Members[x.ID]; ok {
						return s.Members
					}
				}
				return nil
			}
			a, b := chainOf(out, snap), chainOf(plain, typedSnapshot(loadCorpus(t, "eunet_cs_chain"), model))
			if len(a) == 0 || len(a) != len(b) {
				t.Fatalf("the chain has %d members, %d without the loopback", len(a), len(b))
			}
			for id, role := range b {
				if a[id] != role {
					t.Errorf("member %s: role %q, %q without the loopback", id, a[id], role)
				}
			}
			holders := 0
			for _, s := range out.Services.Services {
				if _, ok := s.Members[loopIn.ID]; !ok {
					continue
				}
				holders++
				for id := range s.Members {
					if !strings.HasPrefix(id, "dev-02/") || !strings.HasSuffix(id, "/011") {
						t.Errorf("the loopback service holds %s", id)
					}
				}
			}
			if holders != 1 {
				t.Errorf("%d services hold the loopback input, want 1", holders)
			}
		})
	}
}
