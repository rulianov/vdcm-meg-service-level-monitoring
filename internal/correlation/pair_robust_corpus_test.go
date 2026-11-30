package correlation

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/hostid"
)

// typedSnapshot gives every corpus device its HA group as a database types it: two devices make a pair, more a pool. The corpus
// files that predate the name twin carry no type.
func typedSnapshot(c Corpus, models ...string) Snapshot {
	snap := c.Snapshot()
	count := map[string]int{}
	for _, d := range snap.Devices {
		if d.HAGroup != "" {
			count[d.HAGroup]++
		}
	}
	devs := append([]Device(nil), snap.Devices...)
	for i, d := range devs {
		if d.HAGroup == "" || d.HAType != "" {
			continue
		}
		devs[i].HAType = "pair"
		if count[d.HAGroup] > 2 {
			devs[i].HAType = "pool"
		}
	}
	snap.Devices = devs
	if len(models) > 0 {
		snap.Model = models[0]
	}
	return snap
}

// labelOnly reports whether no evidence of the link is a protocol key.
func labelOnlyLink(l Link) bool {
	for _, e := range l.Explanation.Evidence {
		if protocolKey(e.Rule) {
			return false
		}
	}
	return len(l.Explanation.Evidence) > 0
}

// The invariant of docs/DESIGN_PATH_PAIR_ROBUST.md section 9, over every corpus in both models: no link joins two devices of one
// HA group by a label, no two devices are linked both ways, and every link is explained by evidence.
func TestInvariantsHoldOnEveryCorpus(t *testing.T) {
	for _, name := range corpusNames(t) {
		for _, model := range []string{"", "groups"} {
			t.Run(name+"/"+model, func(t *testing.T) {
				snap := typedSnapshot(loadCorpus(t, name), model)
				out := Run(snap)
				CheckOutput(t, snap, out)
			})
		}
	}
}

// CheckOutput asserts the invariants of a run (also used by the property tests).
func CheckOutput(t *testing.T, snap Snapshot, out Output) {
	t.Helper()
	grp := map[string]string{}
	for _, d := range snap.Devices {
		grp[d.ID] = d.HAGroup
	}
	dev := map[string]string{}
	for _, e := range snap.Entities {
		dev[e.ID] = e.VDCMID
	}
	between := map[[2]string]bool{}
	for _, l := range out.Links {
		f, to := dev[l.From], dev[l.To]
		if f == to {
			t.Errorf("link on one device: %s -> %s", l.From, l.To)
		}
		if len(l.Explanation.Evidence) == 0 && l.Status != StatusPinned {
			t.Errorf("link without evidence: %s -> %s", l.From, l.To)
		}
		if grp[f] != "" && grp[f] == grp[to] {
			if labelOnlyLink(l) && l.Status != StatusPinned {
				t.Errorf("a label links two devices of one HA group: %s -> %s %v", l.From, l.To, l.Explanation.Evidence)
			}
			between[[2]string{f, to}] = true
		}
	}
	for k := range between {
		if between[[2]string{k[1], k[0]}] {
			t.Errorf("devices of one HA group wired both ways: %v", k)
		}
	}
	// Every service of a pair: the two devices of a pair that are in one service and are not wired together are twins in it.
	for _, x := range out.Services.Services {
		if x.Stages < 1 {
			t.Errorf("service %q has %d stages", x.Name, x.Stages)
		}
	}
}

func TestOwnerCaseOfTheLab(t *testing.T) {
	// The exact case: dev-01 is the feeding device, dev-02 and dev-03 the pair (east, west), dev-04 a transcoder.
	for _, model := range []string{"", "groups"} {
		snap := typedSnapshot(loadCorpus(t, "pair_oci_fqdn"), model)
		out := Run(snap)
		dev := map[string]string{}
		kind := map[string]string{}
		name := map[string]string{}
		for _, e := range snap.Entities {
			dev[e.ID], kind[e.ID], name[e.ID] = e.VDCMID, string(e.Kind), e.Name
		}
		var feeds []string
		for _, l := range out.Links {
			if dev[l.From] == "dev-02" && dev[l.To] == "dev-03" || dev[l.From] == "dev-03" && dev[l.To] == "dev-02" {
				t.Fatalf("model %q: a link between the two devices of the pair: %v", model, l)
			}
			if dev[l.To] == "dev-02" || dev[l.To] == "dev-03" {
				feeds = append(feeds, fmt.Sprintf("%s:%s -> %s", dev[l.From], name[l.From], dev[l.To]))
				if l.Rule != "srt" || !strings.HasPrefix(l.Explanation.Evidence[0].Via, "registered dev-0") {
					t.Errorf("the feed of the pair is an SRT caller by the registered name: %+v", l)
				}
			}
		}
		sort.Strings(feeds)
		want := []string{"dev-01:SRT :26015 -> dev-03", "dev-01:SRT :26016 -> dev-02"}
		if fmt.Sprint(feeds) != fmt.Sprint(want) {
			t.Fatalf("model %q: feeds of the pair %v, want %v", model, feeds, want)
		}
		// One service holds the feeding device and both devices of the pair, the pair twinned in one stage.
		var found bool
		for _, x := range out.Services.Services {
			has := map[string]bool{}
			for _, v := range x.VDCMs {
				has[v] = true
			}
			if has["dev-02"] && has["dev-03"] {
				found = true
				if !has["dev-01"] || x.Twins < 1 || x.Stages != 2 {
					t.Errorf("model %q: service %q devices %v twins %d stages %d", model, x.Name, x.VDCMs, x.Twins, x.Stages)
				}
			}
		}
		if !found {
			t.Fatalf("model %q: no service holds the pair", model)
		}
	}
}

// Without the host identity the feed of the pair is invisible: the caller names a host nobody knows. The pair still is not chained.
func TestOwnerCaseWithoutHostIdentityHasNoFeedAndNoChain(t *testing.T) {
	snap := typedSnapshot(loadCorpus(t, "pair_oci_fqdn"))
	devs := append([]Device(nil), snap.Devices...)
	for i := range devs {
		devs[i].Host, devs[i].Aliases = "", nil
	}
	snap.Devices = devs
	out := Run(snap)
	for _, l := range out.Links {
		if l.Rule == "srt" && strings.Contains(l.Explanation.Evidence[0].Key, "lab.invalid") {
			t.Fatalf("a name nobody registered matched: %+v", l)
		}
	}
	CheckOutput(t, snap, out)
}

// DNS can stand in for the registry: a name that resolves to an address of the pair device links the same way.
func TestOwnerCaseFeedByDNSAlone(t *testing.T) {
	snap := typedSnapshot(loadCorpus(t, "pair_oci_fqdn"))
	devs := append([]Device(nil), snap.Devices...)
	var east, west Device
	for i := range devs {
		switch devs[i].ID {
		case "dev-02":
			east = devs[i]
		case "dev-03":
			west = devs[i]
		}
		devs[i].Host, devs[i].Aliases = "", nil
	}
	snap.Devices = devs
	snap.Hosts = map[string]hostid.Resolution{
		east.Host: {Addrs: east.Addrs, State: hostid.StateOK},
		west.Host: {Addrs: west.Addrs, State: hostid.StateStale},
	}
	out := Run(snap)
	n := 0
	for _, l := range out.Links {
		if strings.HasPrefix(l.Explanation.Evidence[0].Via, "dns dev-0") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d links by dns, want 2: %v", n, linkSet(out))
	}
	CheckOutput(t, snap, out)
}

// ---- properties -------------------------------------------------------------------------------------------------------------

func canonicalOutput(out Output) string {
	var b strings.Builder
	for _, s := range linkNames(out) {
		b.WriteString(s + "\n")
	}
	var svcs []string
	for _, x := range out.Services.Services {
		var m []string
		for id, r := range x.Members {
			m = append(m, id+":"+r)
		}
		sort.Strings(m)
		svcs = append(svcs, fmt.Sprintf("%s|%v|%d|%d|%s", x.Name, x.VDCMs, x.Stages, x.Twins, strings.Join(m, ",")))
	}
	sort.Strings(svcs)
	b.WriteString(strings.Join(svcs, "\n"))
	return b.String()
}

// Shuffling every slice of the snapshot never changes the result, repeated runs agree, in both models.
func TestOwnerCaseIsDeterministic(t *testing.T) {
	for _, name := range []string{"pair_oci_fqdn", "pair_oci_pair_only", "whole_lab", "pylon_backup_source"} {
		for _, model := range []string{"", "groups"} {
			snap := typedSnapshot(loadCorpus(t, name), model)
			want := canonicalOutput(Run(snap))
			for seed := int64(1); seed <= 8; seed++ {
				if got := canonicalOutput(Run(rngShuffle(snap, seed))); got != want {
					t.Fatalf("%s/%s seed %d: the result depends on the order of the snapshot", name, model, seed)
				}
			}
			if canonicalOutput(Run(snap)) != want {
				t.Fatalf("%s/%s: two runs differ", name, model)
			}
		}
	}
}

// A partial inventory: a random part of the entities, keys or whole devices missing. The run never fails, the invariants hold, and
// the result of the same partial inventory is stable under reordering.
func TestPartialInventoriesKeepTheInvariants(t *testing.T) {
	for _, name := range []string{"pair_oci_fqdn", "pylon_backup_source", "whole_lab"} {
		full := typedSnapshot(loadCorpus(t, name))
		for seed := int64(1); seed <= 25; seed++ {
			r := rand.New(rand.NewSource(seed))
			snap := full
			snap.Entities = nil
			for _, e := range full.Entities {
				if r.Intn(100) < 12 { // an entity that discovery did not return
					continue
				}
				e.Keys = append([]Key(nil), e.Keys...)
				if len(e.Keys) > 0 && r.Intn(100) < 10 {
					e.Keys = e.Keys[:r.Intn(len(e.Keys))] // partial keys
				}
				snap.Entities = append(snap.Entities, e)
			}
			snap.Devices = nil
			for _, d := range full.Devices {
				if r.Intn(100) < 10 {
					continue // a device that is gone
				}
				snap.Devices = append(snap.Devices, d)
			}
			for _, model := range []string{"", "groups"} {
				snap.Model = model
				out := Run(snap)
				CheckOutput(t, snap, out)
				if got := canonicalOutput(Run(rngShuffle(snap, seed))); got != canonicalOutput(out) {
					t.Fatalf("%s seed %d model %q: reordering changed a partial inventory", name, seed, model)
				}
			}
		}
	}
}

// No flapping: a run on the same snapshot after the stored links and services of the first run were fed back gives the same links.
func TestLinksDoNotFlapWhenFedBack(t *testing.T) {
	for _, name := range []string{"pair_oci_fqdn", "whole_lab"} {
		snap := typedSnapshot(loadCorpus(t, name), "groups")
		first := Run(snap)
		snap.Links = nil
		for _, l := range first.Links {
			snap.Links = append(snap.Links, StoredLink{From: l.From, To: l.To, Rule: l.Rule, Confidence: l.Confidence, Status: l.Status, Explanation: l.Explanation})
		}
		second := Run(snap)
		if strings.Join(linkNames(first), "\n") != strings.Join(linkNames(second), "\n") {
			t.Fatalf("%s: the links changed when fed back", name)
		}
	}
}

// docs/DESIGN_PROGRAMME_LEVEL.md: device dev-01 has one input service processed by two processing services that deliver differently named
// output services. The link into the pair joins the pair to the OCI programme only; the other programme (and the transcoder fed by it) stays a
// service of its own, and the input and its source TS belong to both.
func TestSourceFanoutIsTwoProgrammesAndTheLinkJoinsOnlyOne(t *testing.T) {
	for _, name := range []string{"source_soccer_oci", "pair_oci_fqdn"} {
		for _, model := range []string{"", "groups"} {
			t.Run(name+"/"+model, func(t *testing.T) {
				snap := typedSnapshot(loadCorpus(t, name), model)
				out := Run(snap)
				ent := map[string]Entity{}
				for _, e := range snap.Entities {
					ent[e.ID] = e
				}
				var pairSvc, otherSvc *XService
				for i, x := range out.Services.Services {
					has := map[string]bool{}
					for _, v := range x.VDCMs {
						has[v] = true
					}
					if has["dev-02"] && has["dev-03"] {
						pairSvc = &out.Services.Services[i]
					}
				}
				if pairSvc == nil {
					t.Fatal("no service holds the pair")
				}
				procsOf := func(x XService) (ids []string) {
					for id := range x.Members {
						if e := ent[id]; e.VDCMID == "dev-01" && e.Kind == "processing_service" {
							ids = append(ids, id)
						}
					}
					sort.Strings(ids)
					return ids
				}
				pp := procsOf(*pairSvc)
				if len(pp) != 1 {
					t.Fatalf("the service of the pair holds %d processing services of dev-01, want the OCI programme alone: %v", len(pp), pp)
				}
				// The service that holds the other processing service of the same input.
				var shared string
				for _, e := range ent {
					if e.VDCMID == "dev-01" && e.Kind == "input_service" {
						n := 0
						for _, x := range out.Services.Services {
							if _, ok := x.Members[e.ID]; ok {
								n++
							}
						}
						if n >= 2 {
							shared = e.ID
						}
					}
				}
				if shared == "" {
					t.Fatal("no input service is shared by two services")
				}
				for i, x := range out.Services.Services {
					if _, ok := x.Members[shared]; ok && &out.Services.Services[i] != pairSvc {
						otherSvc = &out.Services.Services[i]
					}
				}
				if otherSvc == nil || len(procsOf(*otherSvc)) < 1 {
					t.Fatalf("the other programme is not a service of its own: %+v", otherSvc)
				}
				for _, id := range procsOf(*otherSvc) {
					if id == pp[0] {
						t.Fatal("the OCI processing service is in both services")
					}
				}
				if has := func(x XService) bool { _, a := x.Members[shared]; return a }; !has(*pairSvc) || !has(*otherSvc) {
					t.Fatal("the shared input service belongs to both programmes")
				}
				for _, v := range otherSvc.VDCMs {
					if v == "dev-02" || v == "dev-03" {
						t.Fatalf("the other programme must not hold a device of the pair: %v", otherSvc.VDCMs)
					}
				}
				CheckOutput(t, snap, out)
				// Switched off: one service, as before.
				snap.NoProgrammeSplit = true
				off := Run(snap)
				n := 0
				for _, x := range off.Services.Services {
					if _, ok := x.Members[shared]; ok {
						n++
					}
				}
				if n != 1 {
					t.Fatalf("with the switch off the fan-out is one service, got %d", n)
				}
			})
		}
	}
}
