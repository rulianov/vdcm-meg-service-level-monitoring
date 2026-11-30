package correlation

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// an internal note that is not part of this repository. The lab service "Eunet": two gateways play the same TS file to the same group and
// port (233.34.1.7:50000), the transcoder xCoder-03 names the sender of one of them, and three more transcoders are chained behind it
// by multicast, one group per hop, the same port on every hop. Corpus eunet_cs_chain is that slice of the lab (cmd/corrfixture,
// sanitised): dev-01 = xCoder-02, dev-02 = xCoder-03, dev-03 = xCoder-04, dev-04 = xCoder-05, dev-05 = Source, dev-06 = vDCM-Source-01.
// The channel ID "Eunet" is on the TS file inputs of both gateways, on the input of xCoder-02 and on every output of the chain.

// eunetEntity finds the source or output TS of a device by the address that names it (the metric TS label).
func eunetEntity(t testing.TB, snap Snapshot, dev string, kind vdcm.Kind, metricTS string) Entity {
	t.Helper()
	for _, e := range snap.Entities {
		if e.VDCMID == dev && e.Kind == kind && e.attr("metricTS") == metricTS {
			return e
		}
	}
	t.Fatalf("no %s %s on %s", kind, metricTS, dev)
	return Entity{}
}

// linkNamesOf lists "device:address -> device:address" of the links of the output, sorted.
func linkNamesOf(snap Snapshot, out Output, keep func(from, to Entity) bool) []string {
	byID := map[string]Entity{}
	for _, e := range snap.Entities {
		byID[e.ID] = e
	}
	var got []string
	for _, l := range out.Links {
		f, to := byID[l.From], byID[l.To]
		if keep != nil && !keep(f, to) {
			continue
		}
		got = append(got, fmt.Sprintf("%s:%s -> %s:%s (%s %s)", f.VDCMID, f.attr("metricTS"), to.VDCMID, to.attr("metricTS"), l.Rule, l.Status))
	}
	sort.Strings(got)
	return got
}

func eunetRun(t testing.TB, model string) (Snapshot, Output) {
	c := loadCorpus(t.(*testing.T), "eunet_cs_chain")
	snap := typedSnapshot(c, model)
	return snap, Run(snap)
}

// The links of the chain: gateway (the one the transcoder names as sender) -> xCoder-03 -> xCoder-02 -> xCoder-04 -> xCoder-05, and
// nothing else. In particular no output of the chain feeds the TS file input of a gateway: a file has no upstream, and the label
// "Eunet" that rides along the chain is not a wire.
func TestEunetChainLinksAreTheChainAndNothingElse(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			snap, out := eunetRun(t, model)
			inChain := map[string]bool{"232.100.1.1:50000": true, "232.100.1.2:50000": true, "232.100.1.3:50000": true, "232.100.1.4:50000": true, "233.34.1.7:50000": true}
			eunet := func(f, to Entity) bool {
				return inChain[f.attr("metricTS")] || inChain[to.attr("metricTS")] ||
					(to.Kind == vdcm.KindSource && to.Protocol == "TSFILE" && (to.VDCMID == "dev-05" || to.VDCMID == "dev-06") && inChain[f.attr("metricTS")])
			}
			got := linkNamesOf(snap, out, eunet)
			want := []string{
				"dev-01:232.100.1.2:50000 -> dev-03:232.100.1.2:50000 (udp auto)",
				"dev-02:232.100.1.1:50000 -> dev-01:232.100.1.1:50000 (channel_id auto)",
				"dev-03:232.100.1.3:50000 -> dev-04:232.100.1.3:50000 (udp auto)",
				"dev-06:233.34.1.7:50000 -> dev-02:233.34.1.7:50000 (udp auto)",
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("links of the Eunet chain:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
			}
		})
	}
}

// No link may end at an input that cannot be fed from another device (a TS file): checked over the whole corpus, so every TS file of
// both gateways is covered, not only the Eunet one.
func TestNoLinkEndsAtAFileInput(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		snap, out := eunetRun(t, model)
		byID := map[string]Entity{}
		for _, e := range snap.Entities {
			byID[e.ID] = e
		}
		for _, l := range out.Links {
			if to := byID[l.To]; to.Protocol == "TSFILE" {
				f := byID[l.From]
				t.Errorf("model %q: the output %s of %s feeds the TS file input %s of %s (%s)", model, f.attr("metricTS"), f.VDCMID, to.attr("metricTS"), to.VDCMID, l.Rule)
			}
		}
	}
}
