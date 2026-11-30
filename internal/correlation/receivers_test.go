package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// receiver adds, on one device, a source with one input service that feeds no output: the device gets the
// stream and forwards none of it (the lab's "AP Bot" at the MUXes).
func (s *scenario) receiver(dev, name string, sid int, in []Key) (src, isvc *Entity) {
	src = s.add(dev, vdcm.KindSource, "in "+name, nil, in...)
	isvc = s.add(dev, vdcm.KindInputService, name, map[string]any{"serviceId": float64(sid), "serviceSystemName": name, "sourceId": src.NativeID})
	s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
	return src, isvc
}

// receivers lists the members of the service with role "receiver", sorted.
func receiverIDs(x XService) []string {
	var out []string
	for id, role := range x.Members {
		if role == service.RoleReceiver {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func ids(es ...*Entity) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.ID)
	}
	sort.Strings(out)
	return out
}

// labFixture: an upstream service whose output (one multicast group) feeds two devices that only receive it, and
// that is nothing else on them: the shape of "AP Bot" at MUX 01 and MUX 02.
func labFixture() (*scenario, chainIDs, [2]*Entity, [2]*Entity) {
	s := newScenario().device("G", "10.0.0.1").device("M1", "10.0.1.1").device("M2", "10.0.2.1")
	up := s.chain("G", "AP Bot", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")})
	s1, i1 := s.receiver("M1", "AP Bot", 1, []Key{udpIn("233.31.1.1", 50000, "")})
	s2, i2 := s.receiver("M2", "AP Bot", 1, []Key{udpIn("233.31.1.1", 50000, "")})
	return s, up, [2]*Entity{s1, s2}, [2]*Entity{i1, i2}
}

func TestReceiveOnlyInputsJoinTheServiceThatFeedsThem(t *testing.T) {
	s, up, srcs, isvcs := labFixture()
	out := s.run()
	if len(out.Services.Services) != 1 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	x := out.Services.Services[0]
	if want := ids(srcs[0], isvcs[0], srcs[1], isvcs[1]); !reflect.DeepEqual(receiverIDs(x), want) {
		t.Errorf("receivers %v, want %v", receiverIDs(x), want)
	}
	if x.Receivers != 2 || x.ReceiversOmitted != 0 {
		t.Errorf("receivers %d omitted %d", x.Receivers, x.ReceiversOmitted)
	}
	// The live part is the upstream device alone: the service keeps its single-device anchor, stages and devices.
	if !reflect.DeepEqual(x.VDCMs, []string{"G"}) || x.Stages != 1 || x.Anchor != "G:"+up.osvc.NativeID {
		t.Errorf("service changed shape: %+v", x)
	}
	for _, id := range []string{up.src.ID, up.isvc.ID, up.osvc.ID, up.ots.ID} {
		if x.Members[id] == service.RoleReceiver || x.Members[id] == "" {
			t.Errorf("upstream member %s has role %q", id, x.Members[id])
		}
	}
}

func TestReceiversAreDeterministicAndIdempotent(t *testing.T) {
	s, _, _, _ := labFixture()
	first := Run(s.snapshot())
	for seed := int64(1); seed <= 5; seed++ {
		again := Run(rngShuffle(s.snapshot(), seed))
		if !reflect.DeepEqual(first.Services.Services, again.Services.Services) {
			t.Fatalf("seed %d: services differ:\n%+v\n%+v", seed, first.Services.Services, again.Services.Services)
		}
	}
	// A second round over what the first one stored changes nothing.
	var have []ExistingService
	for i, w := range first.Plan.Create {
		have = append(have, ExistingService{ID: fmt.Sprintf("s%d", i), Anchor: w.Anchor, Name: w.Name, NameSource: "derived", Members: w.Members})
	}
	s.have = have
	second := s.run()
	if len(second.Plan.Create) != 0 || len(second.Plan.Retire) != 0 || len(second.Plan.Keep) != 1 {
		t.Fatalf("plan %+v", second.Plan)
	}
	k := second.Plan.Keep[0]
	if !reflect.DeepEqual(k.Existing.Members, k.Want.Members) {
		t.Errorf("a stored service with its receivers is not stable: %v vs %v", k.Existing.Members, k.Want.Members)
	}
}

func TestAmbiguousLinkDoesNotAttachAReceiver(t *testing.T) {
	// Two unrelated devices send the same group: the link is ambiguous (one candidate is provisional, which the
	// merge of step 4 may follow). A receiver is an extra member: it must not hang on a guess.
	s := newScenario().device("G1", "10.0.0.1").device("G2", "10.0.0.2").device("M", "10.0.1.1")
	s.chain("G1", "AP Bot", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")})
	s.chain("G2", "Other", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.2")})
	s.receiver("M", "AP Bot", 1, []Key{udpIn("233.31.1.1", 50000, "")})
	out := s.run()
	amb := 0
	for _, l := range out.Links {
		if l.Status == StatusAmbiguous {
			amb++
		}
	}
	if amb != 2 {
		t.Fatalf("setup: want two ambiguous links, got %v", linkNames(out))
	}
	for _, x := range out.Services.Services {
		if len(receiverIDs(x)) != 0 || x.Receivers != 0 {
			t.Errorf("%v %s got receivers %v through an ambiguous link", x.VDCMs, x.Name, receiverIDs(x))
		}
	}
}

func TestRejectedLinkDoesNotAttachAReceiver(t *testing.T) {
	s, up, srcs, isvcs := labFixture()
	// The operator rejected the link into M2 (a pinned or rejected decision survives every run).
	s.links = []StoredLink{{ID: "1", From: up.ots.ID, To: srcs[1].ID, Status: StatusRejected, DecidedBy: "ann"}}
	out := s.run()
	x := out.Services.Services[0]
	if want := ids(srcs[0], isvcs[0]); !reflect.DeepEqual(receiverIDs(x), want) {
		t.Errorf("receivers %v, want only %v", receiverIDs(x), want)
	}
}

func TestPinnedLinkAttachesAReceiver(t *testing.T) {
	// The keys no longer match, but the operator pinned the link: the receiver stays (as a pinned link stays
	// in step 3).
	s := newScenario().device("G", "10.0.0.1").device("M", "10.0.1.1")
	up := s.chain("G", "AP Bot", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")})
	src, isvc := s.receiver("M", "AP Bot", 1, []Key{udpIn("233.99.9.9", 50000, "")})
	s.links = []StoredLink{{ID: "1", From: up.ots.ID, To: src.ID, Status: StatusPinned, Confidence: 0.9, DecidedBy: "ann"}}
	x := s.run().Services.Services[0]
	if want := ids(src, isvc); !reflect.DeepEqual(receiverIDs(x), want) {
		t.Errorf("receivers %v, want %v", receiverIDs(x), want)
	}
}

func TestReceiverThatGainsAnOutputIsMergedNormally(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("M", "10.0.1.1")
	s.chain("G", "AP Bot", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")})
	src, isvc := s.receiver("M", "AP Bot", 1, []Key{udpIn("233.31.1.1", 50000, "")})
	before := s.run()
	if x := before.Services.Services[0]; len(receiverIDs(x)) != 2 {
		t.Fatalf("setup: %v", x.Members)
	}
	// The input service is now routed to an output service and an output TS.
	ots := s.add("M", vdcm.KindOutputTS, "out", nil, udpOut("233.50.0.1", 5000, "10.0.1.1"))
	osvc := s.add("M", vdcm.KindOutputService, "AP Bot", map[string]any{"sid": float64(1)})
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	s.edge(isvc.ID, osvc.ID, vdcm.EdgeRoutes)
	after := s.run()
	if len(after.Services.Services) != 1 {
		t.Fatalf("services: %v", serviceSummary(after))
	}
	x := after.Services.Services[0]
	if !reflect.DeepEqual(x.VDCMs, []string{"G", "M"}) || x.Stages != 2 || len(receiverIDs(x)) != 0 || x.Receivers != 0 {
		t.Errorf("a receiver with an output is a normal stage: %+v", x)
	}
	if x.Members[src.ID] == service.RoleReceiver || x.Members[isvc.ID] == service.RoleReceiver {
		t.Errorf("roles %q %q", x.Members[src.ID], x.Members[isvc.ID])
	}
	// Reconciled against the stored receivers it is the same service, whose two roles change.
	var have []ExistingService
	for i, w := range before.Plan.Create {
		have = append(have, ExistingService{ID: fmt.Sprintf("s%d", i), Anchor: w.Anchor, Name: w.Name, NameSource: "derived", Members: w.Members})
	}
	s.have = have
	plan := s.run().Plan
	if len(plan.Keep) != 1 || len(plan.Create) != 0 || len(plan.Retire) != 0 {
		t.Fatalf("plan %+v", plan)
	}
}

func TestReceiverIsDroppedWhenTheLinkGoes(t *testing.T) {
	s, _, srcs, _ := labFixture()
	before := s.run()
	// M1 listens on another group now: no link, no receiver. M2 stays.
	for i := range s.ents {
		if s.ents[i].ID == srcs[0].ID {
			s.ents[i].Keys = []Key{udpIn("233.77.7.7", 50000, "")}
		}
	}
	var have []ExistingService
	for i, w := range before.Plan.Create {
		have = append(have, ExistingService{ID: fmt.Sprintf("s%d", i), Anchor: w.Anchor, Name: w.Name, NameSource: "derived", Members: w.Members})
	}
	s.have = have
	out := s.run()
	if len(out.Plan.Keep) != 1 {
		t.Fatalf("plan %+v", out.Plan)
	}
	want := out.Plan.Keep[0].Want
	if got := len(receiverIDs(want)); got != 2 || want.Receivers != 1 {
		t.Errorf("receivers %v (%d)", receiverIDs(want), want.Receivers)
	}
	if _, ok := want.Members[srcs[0].ID]; ok {
		t.Error("the receiver whose link is gone is still a member")
	}
}

func TestReceiverCap(t *testing.T) {
	// One service on G with twenty outputs (a group each), each received by a device of its own. (One group
	// received by twenty devices would be a non-identifying key and make no link at all.)
	s := newScenario().device("G", "10.0.0.1")
	src := s.add("G", vdcm.KindSource, "in", nil)
	isvc := s.add("G", vdcm.KindInputService, "AP Bot", map[string]any{"serviceId": float64(1), "serviceSystemName": "AP Bot", "sourceId": src.NativeID})
	s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
	for i := 0; i < 20; i++ {
		d := fmt.Sprintf("M%02d", i)
		group := fmt.Sprintf("233.31.1.%d", i+1)
		ots := s.add("G", vdcm.KindOutputTS, "out "+group, nil, udpOut(group, 50000, "10.0.0.1"))
		osvc := s.add("G", vdcm.KindOutputService, "AP Bot", map[string]any{"sid": float64(1)})
		s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
		s.edge(isvc.ID, osvc.ID, vdcm.EdgeRoutes)
		s.device(d, fmt.Sprintf("10.0.1.%d", i+1))
		s.receiver(d, "AP Bot", 1, []Key{udpIn(group, 50000, "")})
	}
	x := s.run().Services.Services[0]
	if x.Receivers != DefaultMaxReceivers || x.ReceiversOmitted != 4 {
		t.Errorf("receivers %d omitted %d", x.Receivers, x.ReceiversOmitted)
	}
	if got := len(receiverIDs(x)); got != 2*DefaultMaxReceivers {
		t.Errorf("%d receive-only members, want %d (a source and an input service each)", got, 2*DefaultMaxReceivers)
	}
	// A smaller cap is honoured, and it keeps the same receivers whatever the order of the input.
	snap := s.snapshot()
	snap.Limits = Limits{MaxReceivers: 3}
	a := Run(snap).Services.Services[0]
	b := Run(rngShuffleLimits(snap, 7)).Services.Services[0]
	if a.Receivers != 3 || a.ReceiversOmitted != 17 || !reflect.DeepEqual(a.Members, b.Members) {
		t.Errorf("cap 3: %d omitted %d, stable=%v", a.Receivers, a.ReceiversOmitted, reflect.DeepEqual(a.Members, b.Members))
	}
}

func rngShuffleLimits(snap Snapshot, seed int64) Snapshot {
	out := rngShuffle(snap, seed)
	out.Limits = snap.Limits
	return out
}

func TestSourceWithoutInputServicesIsAReceiverOfAOneServiceStream(t *testing.T) {
	// The lab's MUX 02 SRT callers: the device lists the source but no programme under it.
	s := newScenario().device("G", "10.0.0.1").device("M", "10.0.1.1")
	s.chain("G", "Football", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")})
	src := s.add("M", vdcm.KindSource, "bare", nil, udpIn("233.31.1.1", 50000, ""))
	x := s.run().Services.Services[0]
	if want := ids(src); !reflect.DeepEqual(receiverIDs(x), want) {
		t.Errorf("receivers %v, want %v", receiverIDs(x), want)
	}

	// With two services in the stream the source alone says nothing about which one it gets.
	s2 := newScenario().device("G", "10.0.0.1").device("M", "10.0.1.1")
	s2.mpts("G", 2, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.1")}, func(i int) int { return i + 1 }, func(i int) string { return fmt.Sprintf("p%d", i) })
	s2.add("M", vdcm.KindSource, "bare", nil, udpIn("233.31.1.1", 50000, ""))
	for _, x := range s2.run().Services.Services {
		if len(receiverIDs(x)) != 0 {
			t.Errorf("%s: %v", x.Name, receiverIDs(x))
		}
	}
}

func TestMPTSReceiversAreMatchedPerProgramme(t *testing.T) {
	// G sends three programmes in one TS. M forwards programme 2 only, and receives 1 and 3 without using them.
	s := newScenario().device("G", "10.0.0.1").device("M", "10.0.1.1")
	s.mpts("G", 3, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, func(i int) int { return i + 1 }, func(i int) string { return fmt.Sprintf("prog %d", i+1) })
	src := s.add("M", vdcm.KindSource, "mpts in", nil, udpIn("233.1.1.1", 5000, ""))
	var isv [3]*Entity
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("prog %d", i+1)
		isv[i] = s.add("M", vdcm.KindInputService, name, map[string]any{"serviceId": float64(i + 1), "serviceSystemName": name, "sourceId": src.NativeID})
		s.edge(src.ID, isv[i].ID, vdcm.EdgeContains)
	}
	ots := s.add("M", vdcm.KindOutputTS, "out", nil, udpOut("233.60.0.1", 5000, "10.0.1.1"))
	osvc := s.add("M", vdcm.KindOutputService, "prog 2", map[string]any{"sid": float64(2)})
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	s.edge(isv[1].ID, osvc.ID, vdcm.EdgeRoutes)

	out := s.run()
	if len(out.Services.Services) != 3 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	by := map[string]XService{}
	for _, x := range out.Services.Services {
		by[x.Name] = x
	}
	two := by["prog 2"]
	if !reflect.DeepEqual(two.VDCMs, []string{"G", "M"}) || len(receiverIDs(two)) != 0 {
		t.Errorf("prog 2 is a normal stage: %+v", two)
	}
	for _, i := range []int{0, 2} {
		x := by[fmt.Sprintf("prog %d", i+1)]
		// The programme is received; its input service is the receiver. The source is shared with the service
		// that uses it, and here it is not a member of this one at all except as a receiver.
		if want := ids(src, isv[i]); !reflect.DeepEqual(receiverIDs(x), want) {
			t.Errorf("%s receivers %v, want %v", x.Name, receiverIDs(x), want)
		}
		if !reflect.DeepEqual(x.VDCMs, []string{"G"}) {
			t.Errorf("%s: %v", x.Name, x.VDCMs)
		}
	}
}

func TestNoSelfLoopOrDuplicateMember(t *testing.T) {
	s, _, _, _ := labFixture()
	// A second link to the same receiver from a second leg of the sender's HA group: one member, once.
	s.device("G2", "10.0.0.2").haGroup("g", "G", "G2")
	s.chain("G2", "AP Bot", 1, nil, []Key{udpOut("233.31.1.1", 50000, "10.0.0.2")})
	out := s.run()
	for _, x := range out.Services.Services {
		seen := map[string]bool{}
		for _, seg := range x.Segments {
			if seen[seg] {
				t.Errorf("segment %s twice", seg)
			}
			seen[seg] = true
		}
		for id := range x.Members {
			if e := s.byID(id); e == nil {
				t.Errorf("member %s is no entity", id)
			}
		}
		// Receivers never sit on a device the service runs on (a link joins two devices).
		for _, id := range receiverIDs(x) {
			for _, v := range x.VDCMs {
				if s.byID(id).VDCMID == v {
					t.Errorf("receiver %s is on %s, a device of the service itself", id, v)
				}
			}
		}
	}
}
