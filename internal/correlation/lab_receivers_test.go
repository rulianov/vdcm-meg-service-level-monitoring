package correlation

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/service"
)

// The lab captures replayed through the adapter: which inputs are receivers, and what happens to the services.
func TestLabReceivers(t *testing.T) {
	snap, _ := snapshotOf(loadLab(t))
	out := Run(snap)
	byID := map[string]Entity{}
	for _, e := range snap.Entities {
		byID[e.ID] = e
	}
	want := map[string][]string{}
	var lines []string
	for _, x := range out.Services.Services {
		var recv []string
		for id, role := range x.Members {
			if role != service.RoleReceiver {
				continue
			}
			e := byID[id]
			recv = append(recv, fmt.Sprintf("%s %s %q", e.VDCMID, e.Kind, e.Name))
			for _, v := range x.VDCMs {
				if v == e.VDCMID {
					t.Errorf("%s: receiver %s sits on %s, a device of the service itself", x.Name, id, v)
				}
			}
		}
		if len(recv) == 0 {
			continue
		}
		sort.Strings(recv)
		want[x.Name] = append(want[x.Name], recv...)
		lines = append(lines, fmt.Sprintf("%s %v: %d receiving sources, %v", x.Name, x.VDCMs, x.Receivers, recv))
	}
	sort.Strings(lines)
	t.Log("\n" + strings.Join(lines, "\n"))

	// The second lab case: the xCoder-02 (192.0.2.100) receives 233.30.1.1, .3 and .4 from the first gateway and
	// forwards none of it. Each of the three programmes gets that device's source and its input service.
	for _, name := range []string{"Election", "FIESTA", "Jackpot"} {
		var got []string
		for _, r := range want[name] {
			if strings.HasPrefix(r, "192.0.2.100 ") {
				got = append(got, r)
			}
		}
		if len(got) != 2 {
			t.Errorf("%s: receivers on 192.0.2.100: %v", name, got)
		}
	}
	// The programmes of 233.31.x that the second gateway sends are not receive-only anywhere here: they have outputs.
	if _, ok := want["AP-Bot"]; ok {
		t.Errorf("AP-Bot is forwarded in these captures, so it has no receiver: %v", want["AP-Bot"])
	}
	// Nothing is lost: every service still has its devices, and every member is a real entity once.
	for _, x := range out.Services.Services {
		if x.Stages < 1 || len(x.VDCMs) == 0 {
			t.Errorf("%s: %+v", x.Name, x)
		}
		for id := range x.Members {
			if _, ok := byID[id]; !ok {
				t.Errorf("%s: member %s is no entity", x.Name, id)
			}
		}
	}
	// And the order of the input does not matter.
	for seed := int64(1); seed <= 3; seed++ {
		again := Run(rngShuffle(snap, seed))
		if fmt.Sprint(summarise(again)) != fmt.Sprint(summarise(out)) {
			t.Fatalf("seed %d: results differ", seed)
		}
		for i, x := range out.Services.Services {
			if fmt.Sprint(x.Members) != fmt.Sprint(again.Services.Services[i].Members) {
				t.Fatalf("seed %d: members of %s differ", seed, x.Name)
			}
		}
	}
}
