package metrics

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"vdcm-monitor/internal/tsdb"
)

func TestTransportOf(t *testing.T) {
	for _, c := range []struct {
		kind, proto, want string
	}{
		{"source", "SRT", TransportSRT},
		{"source", "UDP", TransportUDP},
		{"source", "RTP", TransportUDP},
		{"source", "HTTP", TransportABR2TS}, // the lab's ABR2TS inputs
		{"output_ts", "HTTP", TransportHTTP},
		{"source", "ASI", TransportASI},
		{"source", "TSFILE", TransportTSFile},
		{"source", "ST 2110", TransportSMPTE211},
		{"source", "SMPTE-ST2022-6", TransportSMPTE22},
		{"output_ltts", "RIST", TransportRIST},
		{"output_ts", "ZIXI", TransportZixi},
		{"source", "RTMP", TransportRTMP},
		{"source", "", ""},
		{"source", "SomethingNew", ""},
	} {
		if got := TransportOf(Entity{Kind: c.kind, Protocol: c.proto}); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.kind, c.proto, got, c.want)
		}
	}
}

// Every section that names a protocol of a transport requires exactly it, the FEC section needs a transport that can
// carry RTP/FEC, and generic sections (TS, de-jitter, outputs, status) require nothing.
func TestSectionRequirements(t *testing.T) {
	ps := DefaultPanels()
	want := map[string][]string{
		"fec": {TransportUDP}, "srt-in": {TransportSRT}, "srt-out": {TransportSRT}, "rist-in": {TransportRIST}, "rist-out": {TransportRIST},
		"zixi-receiver": {TransportZixi}, "zixi-feeder": {TransportZixi}, "rtmp": {TransportRTMP},
		"abr2ts-input": {TransportABR2TS}, "abr2ts-conversion": {TransportABR2TS}, "abr2ts-corrected": {TransportABR2TS}, "abr2ts-metrics": {TransportABR2TS},
	}
	for _, s := range ps.Sections {
		for _, r := range s.Requires {
			if !transportTags[r] {
				t.Errorf("section %s: %q is not a transport", s.ID, r)
			}
		}
		if w, ok := want[s.ID]; ok && !slices.Equal(s.Requires, w) {
			t.Errorf("section %s requires %v, want %v", s.ID, s.Requires, w)
		}
		if strings.HasPrefix(s.ID, "smpte2022") && !slices.Equal(s.Requires, []string{TransportSMPTE22}) {
			t.Errorf("section %s requires %v", s.ID, s.Requires)
		}
		if strings.HasPrefix(s.ID, "smpte2110") && !slices.Equal(s.Requires, []string{TransportSMPTE211}) {
			t.Errorf("section %s requires %v", s.ID, s.Requires)
		}
		if s.Scope == "vdcm" && len(s.Requires) > 0 {
			t.Errorf("vDCM section %s requires %v", s.ID, s.Requires)
		}
	}
	for _, generic := range []string{"ts-cc", "dejitter", "svc-in", "ts-out", "svc-out", "processing", "packager", "status-ts", "status-svc"} {
		s, ok := ps.Section(generic)
		if !ok {
			t.Fatalf("no section %s", generic)
		}
		if len(s.Requires) != 0 {
			t.Errorf("%s is generic but requires %v", generic, s.Requires)
		}
	}
}

func TestPanelsRejectUnknownTransport(t *testing.T) {
	cat, err := Parse([]byte(`groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: rtt, family: f_rtt, kind: gauge, unit: ms}
`))
	if err != nil {
		t.Fatal(err)
	}
	set := func(sec string) string {
		return "sections:\n  " + sec + "\npanels:\n  - {id: a, section: s1, title: A, parts: [g.rtt], view: line, unit: ms, tier: key, order: 10}\n"
	}
	if _, err := ParsePanels([]byte(set(`- {id: s1, title: S, protocol: srt, direction: in, scope: entity, kinds: [source], requires: [srt], order: 10}`)), cat); err != nil {
		t.Fatalf("a known transport: %v", err)
	}
	if _, err := ParsePanels([]byte(set(`- {id: s1, title: S, protocol: srt, direction: in, scope: entity, kinds: [source], requires: [carrier-pigeon], order: 10}`)), cat); err == nil || !strings.Contains(err.Error(), "unknown transport") {
		t.Errorf("unknown transport: %v", err)
	}
	if _, err := ParsePanels([]byte(`sections:
  - {id: s1, title: S, protocol: host, scope: vdcm, requires: [srt], order: 10}
panels:
  - {id: a, section: s1, title: A, parts: [g.rtt], view: line, unit: ms, tier: key, order: 10}
`), cat); err == nil {
		t.Error("a vDCM section with requires must be rejected")
	}
}

// A service that originates on an ABR2TS input (HTTP source) offers the ABR2TS sections as relevant and not the RTP/FEC,
// SRT or RIST ones; an SRT input and a UDP input each get their own. The panels stay in panelIds.
func TestServiceCatalogueMarksRelevantPanels(t *testing.T) {
	ents := []Entity{
		{ID: entSrc1, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "HTTP origin", Protocol: "HTTP", MetricTS: ":25000"},
		{ID: entSrc2, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "SRT :25005", Protocol: "SRT", MetricTS: ":25005"},
		{ID: entSvc, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "output_service", Label: "Channel 1", MetricTS: "235.1.1.1:50000", ServiceID: "1"},
		{ID: entOut, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "output_ts", Label: "UDP", Protocol: "UDP", MetricTS: "235.1.1.1:50000"},
		{ID: "eeeeeeee-0000-0000-0000-000000000005", VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "UDP 233.1.1.1:5000", Protocol: "UDP", MetricTS: "233.1.1.1:5000"},
		{ID: "eeeeeeee-0000-0000-0000-000000000006", VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "mystery", MetricTS: ":1"},
	}
	inv := &fakeInv{ents: ents, svcID: svc1}
	st := &fakeStore{instant: func(string) ([]tsdb.Sample, error) { return nil, nil }}
	c, err := newSvc(st, inv).ServiceCatalogue(context.Background(), svc1)
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]Panel{}
	for _, p := range c.Panels {
		defs[p.ID] = p
	}
	secOf := func(ids []string) map[string]bool {
		out := map[string]bool{}
		for _, id := range ids {
			out[defs[id].Section] = true
		}
		return out
	}
	byID := map[string]Hop{}
	for _, h := range c.Hops {
		byID[h.Entity.ID] = h
		for _, id := range h.RelevantPanelIDs {
			if !slices.Contains(h.PanelIDs, id) {
				t.Errorf("hop %s: relevant panel %s is not in panelIds", h.Entity.ID, id)
			}
		}
		if h.RelevantPanelIDs == nil {
			t.Errorf("hop %s: relevantPanelIds must be [] not null", h.Entity.ID)
		}
	}

	abr := byID[entSrc1]
	if abr.Transport != TransportABR2TS {
		t.Fatalf("transport %q", abr.Transport)
	}
	got := secOf(abr.RelevantPanelIDs)
	for _, want := range []string{"abr2ts-input", "abr2ts-conversion", "abr2ts-corrected", "abr2ts-metrics", "ts-cc", "dejitter"} {
		if !got[want] {
			t.Errorf("ABR2TS input: %s should be relevant, have %v", want, got)
		}
	}
	for _, not := range []string{"fec", "srt-in", "rist-in", "zixi-receiver", "rtmp"} {
		if got[not] {
			t.Errorf("ABR2TS input: %s must not be relevant", not)
		}
		if !secOf(abr.PanelIDs)[not] {
			t.Errorf("ABR2TS input: %s stays reachable in panelIds", not)
		}
	}

	srt := secOf(byID[entSrc2].RelevantPanelIDs)
	if !srt["srt-in"] || srt["fec"] || srt["abr2ts-input"] {
		t.Errorf("SRT input: %v", srt)
	}
	udp := secOf(byID["eeeeeeee-0000-0000-0000-000000000005"].RelevantPanelIDs)
	if !udp["fec"] || !udp["ts-cc"] || udp["srt-in"] || udp["abr2ts-input"] {
		t.Errorf("UDP input is the one that can carry RTP/FEC: %v", udp)
	}
	mystery := secOf(byID["eeeeeeee-0000-0000-0000-000000000006"].RelevantPanelIDs)
	if !mystery["ts-cc"] || mystery["fec"] || mystery["srt-in"] || mystery["abr2ts-input"] {
		t.Errorf("an unknown transport gets the generic sections only: %v", mystery)
	}
	out := secOf(byID[entOut].RelevantPanelIDs)
	if !out["ts-out"] || out["srt-out"] || out["rist-out"] {
		t.Errorf("UDP output: %v", out)
	}
	if byID[entSvc].Transport != "" || !secOf(byID[entSvc].RelevantPanelIDs)["svc-out"] {
		t.Errorf("output service: %+v", byID[entSvc])
	}

	// The JSON is additive: transport only when known, relevantPanelIds next to panelIds.
	b, _ := json.Marshal(abr)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["transport"] != "abr2ts" || m["relevantPanelIds"] == nil || m["panelIds"] == nil {
		t.Errorf("%s", b)
	}
	b, _ = json.Marshal(byID[entSvc])
	m = map[string]any{}
	_ = json.Unmarshal(b, &m)
	if _, ok := m["transport"]; ok {
		t.Errorf("an unknown transport is omitted: %s", b)
	}
	// The section definitions carry requires.
	for _, s := range c.Sections {
		if s.ID == "fec" && !slices.Equal(s.Requires, []string{"udp"}) {
			t.Errorf("fec section requires %v", s.Requires)
		}
	}
}
