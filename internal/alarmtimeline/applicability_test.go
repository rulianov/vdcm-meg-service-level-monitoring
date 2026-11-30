package alarmtimeline

import (
	"context"
	"strings"
	"testing"
)

func fact(id, kind, label string, origin, upstream string) EntityFact {
	return EntityFact{ID: id, Kind: kind, Label: label, VDCMID: "a", VDCMName: "vdcm-a", Origin: origin, UpstreamKind: upstream}
}

func TestOriginOf(t *testing.T) {
	for _, c := range []struct {
		name string
		f    EntityFact
		want string
	}{
		{"processing service", fact("1", "processing_service", "novax", "", ""), OriginProcessed},
		{"profile", fact("1", "profile", "1080p", "", ""), OriginProcessed},
		{"an explicit origin on a processing service cannot make it pass-through", fact("1", "processing_service", "x", "passthrough", ""), OriginProcessed},
		{"output from an input service", fact("1", "output_service", "o", "", "input"), OriginPassThrough},
		{"output from processing", fact("1", "output_service", "o", "", "processed"), OriginProcessed},
		{"origin wins over upstreamKind", fact("1", "output_service", "o", "passthrough", "processed"), OriginPassThrough},
		{"origin spelled pass_through", fact("1", "output_service", "o", "pass_through", ""), OriginPassThrough},
		{"origin spelled Pass-Through", fact("1", "output_service", "o", " Pass-Through ", ""), OriginPassThrough},
		{"origin processed", fact("1", "output_service", "o", "processed", "input"), OriginProcessed},
		{"unknown origin value falls back to the upstream", fact("1", "output_service", "o", "mixed", "input"), OriginPassThrough},
		{"virtual upstream is not classified", fact("1", "output_service", "o", "", "virtual"), ""},
		{"descrambled upstream is not classified", fact("1", "output_service", "o", "", "descrambled"), ""},
		{"unknown upstream is not classified", fact("1", "output_service", "o", "", "unknown"), ""},
		{"loop-through output", fact("1", "output_ltts", "lt", "", ""), OriginPassThrough},
		{"a source is not a block", fact("1", "source", "s", "", ""), ""},
		{"an input service is not a block", fact("1", "input_service", "i", "", ""), ""},
		{"origin on a source is honoured", fact("1", "source", "s", "passthrough", ""), OriginPassThrough},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := OriginOf(c.f); got != c.want {
				t.Fatalf("OriginOf = %q, want %q", got, c.want)
			}
		})
	}
}

func ptsOf(t *testing.T, kind ScopeKind, facts []EntityFact) Applicability {
	t.Helper()
	all := Applicabilities(kind, facts)
	if len(all) != 1 || all[0].AlarmID != 800 {
		t.Fatalf("applicabilities = %+v", all)
	}
	return all[0]
}

func TestApplicabilityOfPTSDiscontinuity(t *testing.T) {
	src := fact("s", "source", "Feed", "", "")
	in := fact("i", "input_service", "Feed 1", "", "")
	proc := fact("p", "processing_service", "novax ABR", "", "")
	prof := fact("f", "profile", "1080p", "", "")
	outProc := fact("o1", "output_service", "novax HLS", "", "processed")
	outPass := fact("o2", "output_service", "novax direct", "", "input")

	t.Run("pass-through only", func(t *testing.T) {
		a := ptsOf(t, ScopeService, []EntityFact{src, in, outPass})
		if a.Applies != AppliesNone || a.Priority != "p2" || a.Rule != "processed_only" {
			t.Fatalf("%+v", a)
		}
		want := "PTS Discontinuity applies to transcoded services only: this service is pass-through, so none is expected."
		if a.Reason != want {
			t.Fatalf("reason = %q", a.Reason)
		}
		if len(a.Blocks) != 1 || a.Blocks[0].Origin != OriginPassThrough || a.Blocks[0].Label != "novax direct" {
			t.Fatalf("blocks = %+v", a.Blocks)
		}
	})
	t.Run("transcoded only", func(t *testing.T) {
		a := ptsOf(t, ScopeService, []EntityFact{src, in, proc, prof, outProc})
		if a.Applies != AppliesYes || a.Reason != "PTS Discontinuity applies to this service: it is transcoded in block novax ABR." {
			t.Fatalf("%+v", a)
		}
		// The processing service is the block that is named; the profile and the output are not listed as blocks.
		if len(a.Blocks) != 1 || a.Blocks[0].Kind != "processing_service" {
			t.Fatalf("blocks = %+v", a.Blocks)
		}
	})
	t.Run("mixed service like novax", func(t *testing.T) {
		a := ptsOf(t, ScopeService, []EntityFact{src, in, proc, prof, outProc, outPass})
		if a.Applies != AppliesPartial {
			t.Fatalf("%+v", a)
		}
		for _, part := range []string{"block novax ABR", "Pass-through output novax direct", "says nothing about it"} {
			if !strings.Contains(a.Reason, part) {
				t.Errorf("reason %q lacks %q", a.Reason, part)
			}
		}
		if len(a.Blocks) != 2 || a.Blocks[0].Origin != OriginProcessed || a.Blocks[1].Origin != OriginPassThrough {
			t.Fatalf("blocks = %+v", a.Blocks)
		}
	})
	t.Run("a stable origin flag on outputs is honoured", func(t *testing.T) {
		o := fact("o3", "output_service", "flagged", "passthrough", "processed")
		a := ptsOf(t, ScopeService, []EntityFact{proc, outProc, o})
		if a.Applies != AppliesPartial || a.Blocks[len(a.Blocks)-1].Label != "flagged" {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("loop-through service", func(t *testing.T) {
		a := ptsOf(t, ScopeService, []EntityFact{src, in, fact("lt", "output_ltts", "TS out", "", "")})
		if a.Applies != AppliesNone {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("no processing and no classifiable output", func(t *testing.T) {
		a := ptsOf(t, ScopeService, []EntityFact{src, in, fact("o", "output_service", "o", "", "virtual")})
		if a.Applies != AppliesNone || !strings.Contains(a.Reason, "no processing block") || len(a.Blocks) != 0 {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("a service without members", func(t *testing.T) {
		a := ptsOf(t, ScopeService, nil)
		if a.Applies != AppliesUnknown || !strings.Contains(a.Reason, "proves nothing") {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("a vDCM gets a neutral note and no blocks", func(t *testing.T) {
		a := ptsOf(t, ScopeVDCM, []EntityFact{proc})
		if a.Applies != AppliesUnknown || len(a.Blocks) != 0 || !strings.Contains(a.Reason, "every service of the device") {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("many blocks are named in short and bounded", func(t *testing.T) {
		var facts []EntityFact
		for i := 0; i < 30; i++ {
			facts = append(facts, fact(string(rune('a'+i%26))+string(rune('A'+i/26)), "processing_service", "proc "+string(rune('a'+i%26))+string(rune('A'+i/26)), "", ""))
		}
		a := ptsOf(t, ScopeService, facts)
		if a.Applies != AppliesYes || !strings.Contains(a.Reason, "and 27 more") || len(a.Blocks) != MaxBlocks {
			t.Fatalf("%+v (%d blocks)", a.Reason, len(a.Blocks))
		}
	})
	t.Run("the same name twice is named once", func(t *testing.T) {
		p2 := fact("p2", "processing_service", "novax ABR", "", "")
		a := ptsOf(t, ScopeService, []EntityFact{proc, p2})
		if !strings.Contains(a.Reason, "in block novax ABR.") {
			t.Fatalf("%q", a.Reason)
		}
	})
}

func TestTimelineCarriesApplicabilityAndPIDs(t *testing.T) {
	svc, st := newFixture()
	st.facts = map[string][]EntityFact{"svc-1": {fact("i", "input_service", "Feed", "", ""), fact("o", "output_service", "Out", "", "input")}}
	st.alarms[0].PIDs = []string{"481"}
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60)})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Applicability) != 1 || resp.Applicability[0].Applies != AppliesNone {
		t.Fatalf("applicability = %+v", resp.Applicability)
	}
	// PTS Discontinuity has a chip in P2 although it never occurred, flagged as not required.
	var found bool
	for _, g := range resp.ETR290 {
		for _, a := range g.Alarms {
			if a.AlarmID == 800 {
				found = true
				if g.Key != "p2" || a.Required {
					t.Fatalf("800: group %s, %+v", g.Key, a)
				}
			} else if !a.Required {
				t.Fatalf("%+v should be required", a)
			}
		}
	}
	if !found {
		t.Fatal("PTS Discontinuity is not in the catalogue")
	}
	// A vDCM timeline carries the neutral note and asks the store for no entities.
	st.factsErr = context.DeadlineExceeded
	resp, err = svc.Timeline(context.Background(), Request{Kind: ScopeVDCM, ID: "a", From: at(0), To: at(60)})
	if err != nil || len(resp.Applicability) != 1 || resp.Applicability[0].Applies != AppliesUnknown {
		t.Fatalf("vdcm: %v %+v", err, resp.Applicability)
	}
	if _, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60)}); err == nil {
		t.Fatal("a failing entity read must fail the request")
	}
}
