package correlation

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// The golden test runs the correlation over the five captured lab devices
// (reference/captures). It skips when the captures are absent.
//
// Facts it pins (docs/OPEN_QUESTIONS.md V-22): the gateways 192.0.2.103 and
// 203.0.113.104 emit the same multicast groups on different data networks
// (203.0.113.109 and 198.51.100.102). The sources of the transcoder
// 192.0.2.101 and of the decoder 192.0.2.100 name 203.0.113.109 as sender; those
// of the packager 203.0.113.103 name 198.51.100.102. The group address alone
// is ambiguous; the sender address resolves it.

// linksByPair summarises links as "from ip -> to ip" -> input group list.
func linksByPair(snap Snapshot, out Output) map[string][]string {
	ent := map[string]Entity{}
	for _, e := range snap.Entities {
		ent[e.ID] = e
	}
	m := map[string][]string{}
	for _, l := range out.Links {
		f, to := ent[l.From], ent[l.To]
		k := f.VDCMID + " -> " + to.VDCMID
		m[k] = append(m[k], strings.TrimSuffix(to.attr("metricTS"), ""))
	}
	for k := range m {
		sort.Strings(m[k])
	}
	return m
}

func TestLabLinks(t *testing.T) {
	devs := loadLab(t)
	snap, names := snapshotOf(devs)
	out := Run(snap)

	got := linksByPair(snap, out)
	want := map[string][]string{
		"192.0.2.103 -> 192.0.2.101":     {"233.31.1.11:50000", "233.36.1.1:50000"},
		"192.0.2.103 -> 192.0.2.100":     {"233.30.1.1:50000", "233.30.1.2:50000", "233.30.1.3:50000", "233.30.1.4:50000"},
		"203.0.113.104 -> 203.0.113.103": {"233.30.1.1:50000", "233.30.1.3:50000", "233.30.1.4:50000", "233.30.1.5:50000", "233.31.1.1:50000"},
	}
	for pair, groups := range want {
		if fmt.Sprint(got[pair]) != fmt.Sprint(groups) {
			t.Errorf("%s: got %v, want %v", pair, got[pair], groups)
		}
	}
	for pair := range got {
		if _, ok := want[pair]; !ok {
			t.Errorf("unexpected links %s: %v", pair, got[pair])
		}
	}
	// The ambiguity is real: the transcoder's group is also emitted by the
	// other gateway, which must not be linked in either direction.
	for _, bad := range []string{"203.0.113.104 -> 192.0.2.101", "203.0.113.104 -> 192.0.2.100", "192.0.2.103 -> 203.0.113.103"} {
		if len(got[bad]) != 0 {
			t.Errorf("%s must not be linked: %v", bad, got[bad])
		}
	}

	for _, l := range out.Links {
		if l.Status != StatusAuto || l.Confidence < 0.95 || l.Rule != "udp" {
			t.Errorf("%s -> %s: %s %.2f %s", names[l.From], names[l.To], l.Status, l.Confidence, l.Rule)
		}
		if s := l.Explanation.Sender; s == nil || s.State != "output" {
			t.Errorf("%s: sender evidence %+v", names[l.To], s)
		}
		if l.Explanation.Resolution != "single" {
			t.Errorf("resolution %q", l.Explanation.Resolution)
		}
	}
	if len(out.NonIdentifying) != 0 || len(out.Derived) != 0 {
		t.Errorf("default rules: non-identifying %v, derived %v", out.NonIdentifying, len(out.Derived))
	}
	for _, l := range out.Links {
		t.Logf("%s -> %s  %s %.2f (%s)", names[l.From], names[l.To], l.Status, l.Confidence, l.Rule)
	}
}

func TestLabGroupAddressAloneIsAmbiguous(t *testing.T) {
	// Remove the sender address from the inputs: every input that the sender
	// resolved has two candidates, one on each gateway.
	snap, _ := snapshotOf(loadLab(t))
	withSender := Run(snap)
	resolved := map[string]bool{}
	for _, l := range withSender.Links {
		resolved[l.To] = true
	}
	for i := range snap.Entities {
		for j := range snap.Entities[i].Keys {
			delete(snap.Entities[i].Keys[j].Attrs, "sender")
		}
	}
	out := Run(snap)
	cands := map[string]map[string]bool{}
	for _, l := range out.Links {
		if l.Status != StatusAmbiguous {
			continue
		}
		if cands[l.To] == nil {
			cands[l.To] = map[string]bool{}
		}
		cands[l.To][strings.SplitN(l.From, "/", 2)[0]] = true
	}
	// 11 inputs were resolved; the 233.31.1.1 input of the second gateway is a
	// loopback that the sender made visible and that is not counted here.
	n := 0
	for to := range resolved {
		if c := cands[to]; len(c) == 2 && c["192.0.2.103"] && c["203.0.113.104"] {
			n++
		}
	}
	if n != len(resolved) {
		t.Errorf("%d of %d inputs are ambiguous without the sender (both gateways)", n, len(resolved))
	}
}

func TestLabServicesSpanDevices(t *testing.T) {
	snap, _ := snapshotOf(loadLab(t))
	out := Run(snap)
	cross := map[string]XService{}
	for _, x := range out.Services.Services {
		if len(x.VDCMs) > 1 {
			cross[x.Name] = x
		}
	}
	for name, vdcms := range map[string]string{
		"ULTRA Champions League": "[192.0.2.101 192.0.2.103]",
		"ESPORT":                 "[192.0.2.100 192.0.2.103]",
		"AP-Bot":                 "[203.0.113.103 203.0.113.104]",
		"WXYZ NET50":             "[203.0.113.103 203.0.113.104]",
	} {
		x, ok := cross[name]
		if !ok {
			t.Errorf("no cross-device service %q; have %v", name, serviceSummary(out))
			continue
		}
		if fmt.Sprint(x.VDCMs) != vdcms || x.Stages != 2 {
			t.Errorf("%s: %v stages %d, want %s stages 2", name, x.VDCMs, x.Stages, vdcms)
		}
	}
	for _, x := range cross {
		set := strings.Join(x.VDCMs, ",")
		if strings.Contains(set, "203.0.113.104") && strings.Contains(set, "192.0.2.103") {
			t.Errorf("service %q joins the two gateways: %v", x.Name, x.VDCMs)
		}
	}
	// The order of the input does not matter.
	want := summarise(out)
	for seed := int64(1); seed <= 3; seed++ {
		r := rngShuffle(snap, seed)
		if got := summarise(Run(r)); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("seed %d: results differ", seed)
		}
	}
}

func TestLabHASuggestion(t *testing.T) {
	devs := loadLab(t)
	snap, _ := snapshotOf(devs)
	ha := make([]HADevice, len(snap.Devices))
	for i, d := range snap.Devices {
		ha[i] = HADevice{Device: d, Reachable: true}
	}
	outs := OutputKeys(snap.Entities, NewRuleSet(nil))
	find := func(got []HASuggestion) *HASuggestion {
		for i, s := range got {
			if len(s.Members) == 2 && s.Members[0].VDCMID == "192.0.2.103" && s.Members[1].VDCMID == "203.0.113.104" {
				return &got[i]
			}
		}
		return nil
	}
	// The owner's case: the two gateways send the same 35 multicast groups, but they are in different places and
	// belong to two setups that use the same sources. No device report and no declared role says they are a pair, so
	// the shared outputs alone must not produce a suggestion.
	if found := find(Suggest(ha, outs)); found != nil {
		t.Fatalf("suggestion for two devices that only share outputs: %+v", *found)
	}
	// With a declared role the shared outputs are the supporting evidence: the first gateway has 39 output TSs: 35
	// multicast groups, all of which the second emits as well, and 4 SRT listeners that hold its own address.
	for i := range ha {
		switch ha[i].ID {
		case "192.0.2.103":
			ha[i].Role = "main"
		case "203.0.113.104":
			ha[i].Role = "backup"
		}
	}
	found := find(Suggest(ha, outs))
	if found == nil {
		t.Fatal("no suggestion for the two declared gateways")
	}
	if found.SharedOutputs != 35 || found.OfOutputs != 35 {
		t.Errorf("shared %d of %d, want 35 of 35 multicast groups", found.SharedOutputs, found.OfOutputs)
	}
	t.Logf("suggestion: %+v", *found)
}
