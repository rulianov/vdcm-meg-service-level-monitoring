package correlation

import (
	"context"
	"fmt"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/mask"
)

// These tests check the scope of alarm masks (internal/mask) against the real
// output of the correlation: the links and cross-device services the engine
// computes from inventories built with the helpers of the other tests.

// maskGraph turns a correlation result into the graph a mask scope is expanded on.
func maskGraph(out Output) mask.MemGraph {
	g := mask.MemGraph{Services: map[string][]string{}}
	for _, l := range out.Links {
		if l.Status == StatusAuto || l.Status == StatusPinned {
			g.Links = append(g.Links, [2]string{l.From, l.To})
		}
	}
	for i, x := range out.Services.Services {
		for id := range x.Members {
			g.Services[fmt.Sprintf("svc%d", i)] = append(g.Services[fmt.Sprintf("svc%d", i)], id)
		}
	}
	return g
}

func pidErrorAlarm() vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "PID Error", TypeID: 9, Board: 1, Port: 65532, TSRef: 10, Sub1: 65535, Sub2: 65535,
		Detail: map[string][]string{"PID": {"4001"}}}
}

func sourceRule(entity string) mask.Rule {
	return mask.Rule{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeSource, EntityID: entity}, Enabled: true}
}

func maskedAt(t *testing.T, c *mask.Compiled, e *Entity) bool {
	t.Helper()
	return c.Matches(mask.FromRaw(e.VDCMID, e.ID, pidErrorAlarm()))
}

func TestMaskSourceScopeFollowsTheChainAcrossDevices(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1").device("P", "10.0.2.1").device("Z", "10.0.9.1")
	g := s.chain("G", "news", 1, nil, []Key{udpOut("233.31.1.11", 50000, "10.0.0.1")})
	x := s.chain("X", "news hd", 1, []Key{udpIn("233.31.1.11", 50000, "")}, []Key{peerKey("srt", DirOut, "10.0.2.1", 7001, "caller")})
	p := s.chain("P", "news packaged", 1, []Key{peerKey("srt", DirIn, "10.0.2.1", 7001, "listener")}, nil)
	z := s.chain("Z", "other", 1, nil, []Key{udpOut("233.9.9.9", 9000, "10.0.9.1")})
	out := s.run()

	c, err := mask.Compile(context.Background(), maskGraph(out), sourceRule(g.src.ID))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		e    *Entity
		want bool
	}{
		{"the source itself", g.src, true},
		{"its input service", g.isvc, true},
		{"the next device's source", x.src, true},
		{"the next device's output service", x.osvc, true},
		{"the last device's input service (two hops away)", p.isvc, true},
		{"the last device's source", p.src, true},
		{"an unrelated device", z.src, false},
		{"an unrelated device's output", z.osvc, false},
	}
	for _, tt := range cases {
		if got := maskedAt(t, c, tt.e); got != tt.want {
			t.Errorf("%s: masked=%v, want %v", tt.name, got, tt.want)
		}
	}

	// The mask made from the last device's input reaches back to the origin: they are one chain.
	c2, _ := mask.Compile(context.Background(), maskGraph(out), sourceRule(p.src.ID))
	if !maskedAt(t, c2, g.src) || maskedAt(t, c2, z.src) {
		t.Error("a source mask taken at the end of the chain must cover the whole chain and nothing else")
	}
}

func TestMaskVDCMScopeStaysOnItsDevice(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	g := s.chain("G", "a", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	x := s.chain("X", "b", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
	out := s.run()
	c, err := mask.Compile(context.Background(), maskGraph(out),
		mask.Rule{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeVDCM, VDCMID: "X"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if !maskedAt(t, c, x.src) || !maskedAt(t, c, x.isvc) {
		t.Error("a vDCM mask must cover every entity of that vDCM")
	}
	if maskedAt(t, c, g.src) {
		t.Error("a vDCM mask must not follow the correlation to the upstream device")
	}
}

func TestMaskServiceScopeCoversEveryMemberOfTheCrossDeviceService(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1").device("Z", "10.0.9.1")
	g := s.chain("G", "news", 1, nil, []Key{udpOut("233.31.1.11", 50000, "10.0.0.1")})
	x := s.chain("X", "news hd", 1, []Key{udpIn("233.31.1.11", 50000, "")}, nil)
	z := s.chain("Z", "other", 1, nil, []Key{udpOut("233.9.9.9", 9000, "10.0.9.1")})
	out := s.run()
	g2 := maskGraph(out)

	// find the service id (svcN) holding the chain
	var svc string
	for id, members := range g2.Services {
		for _, m := range members {
			if m == g.isvc.ID {
				svc = id
			}
		}
	}
	if svc == "" {
		t.Fatalf("no service holds %s: %v", g.isvc.ID, serviceSummary(out))
	}
	c, err := mask.Compile(context.Background(), g2, mask.Rule{Selector: mask.Selector{Name: "PID Error"},
		Scope: mask.Target{Kind: mask.ScopeService, ServiceID: svc}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*Entity{g.isvc, g.osvc, x.isvc, x.osvc} {
		if !maskedAt(t, c, e) {
			t.Errorf("member %s on %s must be covered", e.Kind, e.VDCMID)
		}
	}
	if maskedAt(t, c, z.isvc) {
		t.Error("a service mask must not cover another service")
	}
}

func TestMaskSourceScopeOnAMultiProgrammeStreamCoversEveryProgramme(t *testing.T) {
	name := func(i int) string { return fmt.Sprintf("prog %d", i+1) }
	sid := func(i int) int { return i + 1 }
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1").device("Z", "10.0.9.1")
	gsrc, _ := s.mpts("G", 4, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, sid, name)
	xsrc, _ := s.mpts("X", 4, []Key{udpIn("233.1.1.1", 5000, "")}, nil, sid, name)
	z := s.chain("Z", "other", 1, nil, []Key{udpOut("233.9.9.9", 9000, "10.0.9.1")})
	out := s.run()
	c, err := mask.Compile(context.Background(), maskGraph(out), sourceRule(gsrc.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !maskedAt(t, c, xsrc) {
		t.Error("the downstream multi-programme source must be covered")
	}
	for _, e := range s.ents {
		if e.VDCMID == "Z" {
			continue
		}
		if e.Kind == vdcm.KindInputService || e.Kind == vdcm.KindOutputService {
			if !maskedAt(t, c, &e) {
				t.Errorf("%s %q on %s is part of the stream's services but not covered", e.Kind, e.Name, e.VDCMID)
			}
		}
	}
	if maskedAt(t, c, z.src) {
		t.Error("an unrelated device was covered")
	}
}
