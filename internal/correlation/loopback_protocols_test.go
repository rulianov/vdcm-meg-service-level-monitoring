package correlation

import (
	"sort"
	"strings"
	"testing"
)

// an internal note that is not part of this repository section 9. Corpus loopback_protocols is synthetic: dev-01 takes five of its own outputs
// back (SRT caller and listener, RIST, TS over HTTP, HLS from its own packager), and five look-alikes are no loopback. The correlation makes
// no link of any same-device pair; the only links are the two look-alikes that another device really feeds.
func TestLoopbackProtocolsCorpusLinksOnlyAcrossDevices(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			snap := typedSnapshot(loadCorpus(t, "loopback_protocols"), model)
			out := Run(snap)
			byID := map[string]Entity{}
			for _, e := range snap.Entities {
				byID[e.ID] = e
			}
			var got []string
			for _, l := range out.Links {
				f, to := byID[l.From], byID[l.To]
				if f.VDCMID == to.VDCMID {
					t.Errorf("a link joins two entities of %s: %s -> %s", f.VDCMID, l.From, l.To)
				}
				got = append(got, l.From+" -> "+l.To+" "+l.Rule)
			}
			sort.Strings(got)
			want := "dev-02/output_ts/001 -> dev-01/source/014 srt,dev-02/output_ts/002 -> dev-01/source/018 http_ts"
			if strings.Join(got, ",") != want {
				t.Fatalf("links %v, want %s", got, want)
			}
		})
	}
}
