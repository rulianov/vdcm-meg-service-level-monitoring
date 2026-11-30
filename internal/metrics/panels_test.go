package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/tsdb"
)

func TestPanelsContract(t *testing.T) {
	cat, ps := Default(), DefaultPanels()
	if len(ps.Sections) < 25 || len(ps.Panels) < 150 {
		t.Fatalf("%d sections, %d panels", len(ps.Sections), len(ps.Panels))
	}
	// Every part exists and every catalogue metric is in a panel or listed as unlisted (ParsePanels checks it; here it is counted).
	drawn := map[string]bool{}
	for _, p := range ps.Panels {
		for _, k := range p.Parts {
			if _, ok := cat.Lookup(k); !ok {
				t.Errorf("panel %s: part %s is not in the catalogue", p.ID, k)
			}
			drawn[k] = true
		}
	}
	for _, u := range ps.Unlisted {
		if drawn[u.Metric] {
			t.Errorf("%s is unlisted and drawn", u.Metric)
		}
		drawn[u.Metric] = true
	}
	for _, m := range cat.Metrics() {
		if !drawn[m.Key] {
			t.Errorf("%s is in no panel and not unlisted", m.Key)
		}
	}
	// The kind of a panel's parts follows its view, a chart never mixes units (except a declared overlay, which has
	// its own axis and unit), an events panel names its unit.
	for _, p := range ps.Panels {
		sec, _ := ps.Section(p.Section)
		overlays := map[string]Overlay{}
		for _, o := range p.Overlays {
			overlays[o.Part] = o
		}
		for _, k := range p.Parts {
			m, _ := cat.Lookup(k)
			switch p.View {
			case ViewEvents, ViewShare:
				if !m.Events() {
					t.Errorf("%s: %s is not events", p.ID, k)
				}
			case ViewLine, ViewState, ViewBar:
				if m.Events() {
					t.Errorf("%s: %s is events", p.ID, k)
				}
				if o, ok := overlays[k]; ok {
					if m.Unit != o.Unit || o.Unit == p.Unit || o.Axis != "right" || o.AxisLabel == "" {
						t.Errorf("%s: overlay %s is declared with unit %q, axis %q, label %q; the catalogue has %q", p.ID, k, o.Unit, o.Axis, o.AxisLabel, m.Unit)
					}
				} else if m.Unit != p.Unit {
					t.Errorf("%s: unit %q, part %s has %q (declare it under overlays or fix the unit)", p.ID, p.Unit, k, m.Unit)
				}
			}
			if sec.Scope != m.Scope() {
				t.Errorf("%s: scope", p.ID)
			}
			for _, kind := range sec.Kinds {
				if !m.AppliesTo(kind) {
					t.Errorf("%s: %s does not apply to %s", p.ID, k, kind)
				}
			}
		}
		if p.View == ViewEvents && (p.Min == nil || *p.Min != 0) {
			t.Errorf("%s: events panels start at 0 (dots only for steps with events, no floor)", p.ID)
		}
	}
	// Panels of a section whose protocol is a transport carry a direction that matches the metric's series (zixi: receiver/feeder).
	for _, s := range ps.Sections {
		if s.Scope == "entity" && len(ps.SectionPanels(s.ID)) == 0 {
			t.Errorf("section %s has no panels", s.ID)
		}
	}
}

func TestPanelOrderIsStableAndTotal(t *testing.T) {
	a, b := DefaultPanels(), DefaultPanels()
	ja, _ := json.Marshal(a.Panels)
	jb, _ := json.Marshal(b.Panels)
	if string(ja) != string(jb) {
		t.Fatal("two parses differ")
	}
	lastSec, lastPanel, lastSecOrder := "", 0, 0
	for _, s := range a.Sections {
		if s.Order <= lastSecOrder {
			t.Errorf("section %s: order %d does not follow %d", s.ID, s.Order, lastSecOrder)
		}
		lastSecOrder = s.Order
	}
	for _, p := range a.Panels {
		if p.Section == lastSec && p.Order <= lastPanel {
			t.Errorf("panel %s: order %d does not follow %d in %s", p.ID, p.Order, lastPanel, p.Section)
		}
		if p.Section != lastSec {
			if lastSec != "" {
				prev, _ := a.Section(lastSec)
				cur, _ := a.Section(p.Section)
				if cur.Order < prev.Order {
					t.Errorf("section %s comes after %s but orders before it", p.Section, lastSec)
				}
			}
			lastSec = p.Section
		}
		lastPanel = p.Order
	}
	// The order of the YAML file does not matter: shuffling it gives the same result (a section's panels are
	// ordered by `order`, ties are refused).
	var ids []string
	for _, p := range a.Panels {
		ids = append(ids, p.ID)
	}
	if !sort.SliceIsSorted(a.Panels, func(i, j int) bool {
		si, sj := mustSec(a, a.Panels[i].Section), mustSec(a, a.Panels[j].Section)
		if si.Order != sj.Order {
			return si.Order < sj.Order
		}
		return a.Panels[i].Order < a.Panels[j].Order
	}) {
		t.Fatalf("panels not in order: %v", ids)
	}
}

func mustSec(ps *PanelSet, id string) *Section {
	s, ok := ps.Section(id)
	if !ok {
		panic(id)
	}
	return s
}

func TestPanelsRejectBadSets(t *testing.T) {
	cat, err := Parse([]byte(`groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: bitrate, family: f_bitrate, kind: gauge, unit: bit/s}
      - {key: rtt, family: f_rtt, kind: gauge, unit: ms}
      - {key: lost, family: f_lost, kind: counter, mode: events, unit: lost packets}
      - {key: errs, family: f_errs, kind: counter, mode: events, unit: errors}
      - {key: pkts, family: f_pkts, kind: counter, unit: packets/s}
  - key: h
    join: vdcm
    source: host
    metrics:
      - {key: load, family: f_load, kind: gauge, unit: ""}
`))
	if err != nil {
		t.Fatal(err)
	}
	const head = `sections:
  - {id: s1, title: S1, protocol: srt, direction: in, scope: entity, kinds: [source], order: 10}
  - {id: v1, title: V1, protocol: host, scope: vdcm, order: 20}
panels:
`
	const tail = `
  - {id: l1, section: s1, title: L, parts: [g.rtt, g.bitrate], view: line, unit: ms, tier: key, order: 99}
`
	// A complete valid set the variants break.
	valid := head + `  - {id: a1, section: s1, title: A, parts: [g.bitrate], view: line, unit: bit/s, tier: key, order: 10}
  - {id: a2, section: s1, title: B, parts: [g.rtt], view: line, unit: ms, tier: key, order: 20}
  - {id: a3, section: s1, title: C, parts: [g.lost, g.errs], view: events, unit: packets, min: 0, tier: key, order: 30}
  - {id: a4, section: s1, title: D, parts: [g.lost], view: share, of: a3, by: [entity], unit: lost packets, tier: key, order: 31}
  - {id: a5, section: s1, title: E, parts: [g.pkts], view: line, unit: packets/s, tier: more, order: 40}
  - {id: v1a, section: v1, title: V, parts: [h.load], view: line, unit: "", tier: key, order: 10}
`
	ps, err := ParsePanels([]byte(valid), cat)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := ps.Panel("a3"); !slices.Equal(p.Shares, []string{"a4"}) {
		t.Fatalf("shares of a3: %v", p.Shares)
	}
	_ = tail
	bad := map[string]string{
		"unknown part":              strings.Replace(valid, "[g.rtt]", "[g.nope]", 1),
		"part from the wrong scope": strings.Replace(valid, "[h.load]", "[g.rtt]", 1),
		"vdcm part in a block":      strings.Replace(valid, "parts: [g.bitrate]", "parts: [h.load]", 1),
		"mixed units":               strings.Replace(valid, "parts: [g.rtt]", "parts: [g.rtt, g.bitrate]", 1),
		"events in a line":          strings.Replace(valid, "parts: [g.rtt]", "parts: [g.lost]", 1),
		"line in events":            strings.Replace(valid, "[g.lost, g.errs]", "[g.lost, g.rtt]", 1),
		"events unit is a rate":     strings.Replace(valid, "unit: packets, min", "unit: packets/s, min", 1),
		"same part units not named": strings.Replace(valid, "parts: [g.lost, g.errs], view: events, unit: packets", "parts: [g.lost], view: events, unit: packets", 1),
		"share of a missing panel":  strings.Replace(valid, "of: a3", "of: zz", 1),
		"share of a line":           strings.Replace(valid, "of: a3", "of: a1", 1),
		"share part not drawn":      strings.Replace(valid, "parts: [g.lost], view: share", "parts: [g.errs], view: share", 1),
		"share with two parts":      strings.Replace(valid, "parts: [g.lost], view: share", "parts: [g.lost, g.errs], view: share", 1),
		"unknown view":              strings.Replace(valid, "view: line, unit: bit/s", "view: pie, unit: bit/s", 1),
		"unknown tier":              strings.Replace(valid, "tier: more", "tier: some", 1),
		"duplicate order":           strings.Replace(valid, "order: 20", "order: 10", 1),
		"duplicate id":              strings.Replace(valid, "id: a2", "id: a1", 1),
		"unknown section":           strings.Replace(valid, "section: s1, title: B", "section: nope, title: B", 1),
		"bad id":                    strings.Replace(valid, "id: a2", "id: 'A 2'", 1),
		"draw on events":            strings.Replace(valid, "view: events,", "view: events, draw: points,", 1),
		"no parts":                  strings.Replace(valid, "parts: [g.rtt]", "parts: []", 1),
		"state of a counter":        strings.Replace(valid, "parts: [g.pkts], view: line", "parts: [g.pkts], view: state", 1),
		"unknown field":             strings.Replace(valid, "tier: more,", "tier: more, colour: red,", 1),
		"a metric nowhere":          strings.Replace(valid, "  - {id: a5, section: s1, title: E, parts: [g.pkts], view: line, unit: packets/s, tier: more, order: 40}\n", "", 1),
		"vdcm section with kinds":   strings.Replace(valid, "scope: vdcm, order: 20", "scope: vdcm, kinds: [source], order: 20", 1),
		"block section no kinds":    strings.Replace(valid, "kinds: [source], order: 10", "order: 10", 1),
		"duplicate section order":   strings.Replace(valid, "scope: vdcm, order: 20", "scope: vdcm, order: 10", 1),
	}
	for name, y := range bad {
		if y == valid {
			t.Errorf("%s: the mutation changed nothing", name)
			continue
		}
		if _, err := ParsePanels([]byte(y), cat); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// An unlisted metric needs a reason and must not be drawn.
	withUnlisted := strings.Replace(valid, "  - {id: a5, section: s1, title: E, parts: [g.pkts], view: line, unit: packets/s, tier: more, order: 40}\n", "", 1)
	if _, err := ParsePanels([]byte(withUnlisted+"unlisted:\n  - {metric: g.pkts, reason: counted elsewhere}\n"), cat); err != nil {
		t.Errorf("unlisted with a reason: %v", err)
	}
	if _, err := ParsePanels([]byte(withUnlisted+"unlisted:\n  - {metric: g.pkts, reason: ''}\n"), cat); err == nil {
		t.Error("unlisted without a reason accepted")
	}
	if _, err := ParsePanels([]byte(valid+"unlisted:\n  - {metric: g.pkts, reason: x}\n"), cat); err == nil {
		t.Error("an unlisted metric that is drawn was accepted")
	}
}

func TestPanelPresentationFieldsAreValidated(t *testing.T) {
	cat, err := Parse([]byte(`groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: load, family: f_load, kind: gauge, unit: "%"}
      - {key: delay, family: f_delay, kind: gauge, unit: s}
      - {key: other, family: f_other, kind: gauge, unit: "%"}
      - {key: lost, family: f_lost, kind: counter, mode: events, unit: lost packets}
`))
	if err != nil {
		t.Fatal(err)
	}
	const head = `sections:
  - {id: s1, title: S1, protocol: srt, direction: in, scope: entity, kinds: [source], order: 10}
panels:
`
	const good = `  - {id: a1, section: s1, title: A, description: "What it is", parts: [g.load, g.delay], view: line, draw: points, unit: "%", min: 0, max: 100, thresholds: [{value: 80, colour: red}], axisLabel: Load, overlays: [{part: g.delay, draw: line, axis: right, axisLabel: Delay, unit: s}], tier: key, order: 10}
  - {id: a2, section: s1, title: B, parts: [g.other], view: line, unit: "%", tier: key, order: 20}
  - {id: a3, section: s1, title: C, parts: [g.lost], view: events, unit: lost packets, min: 0, tier: key, order: 30}
`
	ps, err := ParsePanels([]byte(head+good), cat)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := ps.Panel("a1")
	if a.Max == nil || *a.Max != 100 || len(a.Thresholds) != 1 || a.Thresholds[0].Value != 80 || a.Thresholds[0].Colour != "red" ||
		a.Description != "What it is" || a.AxisLabel != "Load" || len(a.Overlays) != 1 || a.Overlays[0].Part != "g.delay" {
		t.Fatalf("%+v", a)
	}
	bad := map[string]string{
		// A unit mix is allowed only as a declared overlay.
		"mixed units without an overlay": strings.Replace(good, "overlays: [{part: g.delay, draw: line, axis: right, axisLabel: Delay, unit: s}], ", "", 1),
		"overlays on different axes":     strings.Replace(good, "overlays: [{part: g.delay, draw: line, axis: right, axisLabel: Delay, unit: s}]", "overlays: [{part: g.delay, draw: line, axis: right, axisLabel: Delay, unit: s}, {part: g.other, draw: points, axis: right, axisLabel: Other, unit: bytes}]", 1),
		"overlay of another part":        strings.Replace(good, "part: g.delay,", "part: g.other,", 1),
		"overlay with a wrong unit":      strings.Replace(good, "axisLabel: Delay, unit: s", "axisLabel: Delay, unit: ms", 1),
		"overlay without a label":        strings.Replace(good, "axisLabel: Delay, ", "", 1),
		"overlay on the left":            strings.Replace(good, "axis: right", "axis: left", 1),
		"overlay in the panel's unit":    strings.Replace(good, "axisLabel: Delay, unit: s", "axisLabel: Delay, unit: '%'", 1),
		"overlay draw bars":              strings.Replace(good, "draw: line, axis", "draw: bars, axis", 1),
		"overlays on events":             strings.Replace(good, "parts: [g.lost], view: events,", "parts: [g.lost, g.delay], view: events, overlays: [{part: g.delay, draw: line, axis: right, axisLabel: D, unit: s}],", 1),
		"thresholds on events":           strings.Replace(good, "view: events,", "view: events, thresholds: [{value: 1, colour: red}],", 1),
		"threshold colour":               strings.Replace(good, "colour: red", "colour: purple", 1),
		"max below min":                  strings.Replace(good, "max: 100", "max: -1", 1),
		"every part an overlay":          strings.Replace(good, "parts: [g.load, g.delay]", "parts: [g.delay]", 1),
		"unknown field":                  strings.Replace(good, "axisLabel: Load,", "axisLabel: Load, yMax: 3,", 1),
	}
	for name, y := range bad {
		if y == good {
			t.Errorf("%s: the mutation changed nothing", name)
			continue
		}
		if _, err := ParsePanels([]byte(head+y), cat); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A stack and a reference line are declared per part and checked: they belong to line panels, name parts of the panel,
// never an overlay or a part twice, and a chart keeps a line that is not a reference.
func TestPanelStackAndReferenceAreValidated(t *testing.T) {
	cat, err := Parse([]byte(`groups:
  - key: g
    join: vdcm
    source: host
    metrics:
      - {key: a, family: f_a, kind: gauge, unit: cores}
      - {key: b, family: f_b, kind: gauge, unit: cores}
      - {key: c, family: f_c, kind: gauge, unit: cores}
      - {key: d, family: f_d, kind: gauge, unit: s}
      - {key: lost, family: f_lost, kind: counter, mode: events, unit: lost packets}
`))
	if err != nil {
		t.Fatal(err)
	}
	const head = `sections:
  - {id: s1, title: S1, protocol: host, scope: vdcm, order: 10}
panels:
`
	const good = `  - {id: p1, section: s1, title: A, parts: [g.a, g.b, g.c], stack: [g.a], reference: [g.c], view: line, unit: cores, tier: key, order: 10}
  - {id: p2, section: s1, title: E, parts: [g.lost], view: events, unit: lost packets, tier: key, order: 20}
  - {id: p3, section: s1, title: D, parts: [g.d], view: line, unit: s, tier: key, order: 30}
`
	ps, err := ParsePanels([]byte(head+good), cat)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := ps.Panel("p1")
	if len(p.Stack) != 1 || p.Stack[0] != "g.a" || len(p.Reference) != 1 || p.Reference[0] != "g.c" {
		t.Fatalf("%+v", p)
	}
	b, _ := json.Marshal(p)
	if !strings.Contains(string(b), `"stack":["g.a"]`) || !strings.Contains(string(b), `"reference":["g.c"]`) {
		t.Errorf("the descriptor is served with stack and reference: %s", b)
	}
	bad := map[string]string{
		"stack of another part": strings.Replace(good, "stack: [g.a]", "stack: [g.d]", 1),
		"reference of another":  strings.Replace(good, "reference: [g.c]", "reference: [g.d]", 1),
		"a part in both":        strings.Replace(good, "reference: [g.c]", "reference: [g.a]", 1),
		"a part stacked twice":  strings.Replace(good, "stack: [g.a]", "stack: [g.a, g.a]", 1),
		"stack on events":       strings.Replace(good, "view: events,", "view: events, stack: [g.lost],", 1),
		"reference on events":   strings.Replace(good, "view: events,", "view: events, reference: [g.lost],", 1),
		"stacked points":        strings.Replace(good, "view: line, unit: cores,", "view: line, draw: points, unit: cores,", 1),
		"only references":       strings.Replace(good, "parts: [g.a, g.b, g.c], stack: [g.a], reference: [g.c]", "parts: [g.a], reference: [g.a]", 1),
		"a stacked overlay":     strings.Replace(good, "id: p3, section: s1, title: D, parts: [g.d], view: line, unit: s,", "id: p3, section: s1, title: D, parts: [g.d, g.a], stack: [g.d], overlays: [{part: g.d, draw: line, axis: right, axisLabel: D, unit: s}], view: line, unit: cores,", 1),
	}
	for name, y := range bad {
		if y == good {
			t.Errorf("%s: the mutation changed nothing", name)
			continue
		}
		if _, err := ParsePanels([]byte(head+y), cat); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The CPU section of a device: the percentage, the cores in use stacked by mode against the core count, the load
// average against the core count. Every part is a catalogue metric of the host group with the unit its chart has.
func TestHostCPUPanels(t *testing.T) {
	ps, cat := DefaultPanels(), Default()
	want := map[string]struct {
		parts     []string
		stack     []string
		reference []string
		unit      string
	}{
		"host-cpu-load":  {[]string{"host.cpu_util"}, nil, nil, "%"},
		"host-cpu-cores": {[]string{"host.cpu_active", "host.cpu_busy", "host.cpu_cores"}, []string{"host.cpu_active"}, []string{"host.cpu_cores"}, "cores"},
		"host-load":      {[]string{"host.load1", "host.load5", "host.load15", "host.load_cores"}, nil, []string{"host.load_cores"}, ""},
	}
	for id, w := range want {
		p, ok := ps.Panel(id)
		if !ok {
			t.Errorf("no panel %s", id)
			continue
		}
		if !slices.Equal(p.Parts, w.parts) || !slices.Equal(p.Stack, w.stack) || !slices.Equal(p.Reference, w.reference) || p.Unit != w.unit || p.View != ViewLine || p.Tier != TierKey || p.Section != "host-cpu" {
			t.Errorf("%s: %+v", id, p)
		}
		for _, k := range p.Parts {
			if m, _ := cat.Lookup(k); m == nil || m.Scope() != "vdcm" {
				t.Errorf("%s: %s is not a device metric", id, k)
			}
		}
	}
	load, _ := ps.Panel("host-cpu-load")
	if load.Min == nil || *load.Min != 0 || load.Max == nil || *load.Max != 100 || len(load.Thresholds) != 1 || load.Thresholds[0].Value != 80 || load.Thresholds[0].Colour != "red" {
		t.Errorf("CPU Load is drawn 0..100 with the Grafana red mark from 80: %+v", load)
	}
	// The percentage panel comes first of the section: it is what an operator reads at a glance.
	if first := ps.SectionPanels("host-cpu")[0]; first.ID != "host-cpu-load" {
		t.Errorf("the first chart of the section is %s", first.ID)
	}
}

// ---- served ------------------------------------------------------------------------------

func catalogueFixture(t *testing.T) (*Service, *fakeStore) {
	t.Helper()
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{instant: func(q string) ([]tsdb.Sample, error) {
		l := func(name string, kv ...string) tsdb.Sample {
			m := map[string]string{"__name__": name}
			for i := 0; i < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return tsdb.Sample{Labels: m}
		}
		switch {
		case strings.Contains(q, "service_id"):
			return []tsdb.Sample{l("vdcm_svc_out_bitrate_gauge", "TS", "235.1.1.1:50000", "service_id", "1")}, nil
		case strings.Contains(q, "by (__name__,TS)"):
			return []tsdb.Sample{l("vdcm_ts_in_bitrate_gauge", "TS", "233.1.1.1:5000"), l("vdcm_srt_rtt_gauge", "TS", ":25005")}, nil
		}
		return []tsdb.Sample{l("node_load1")}, nil
	}}
	return newSvc(st, inv), st
}

func TestServiceCatalogueCarriesPanels(t *testing.T) {
	s, _ := catalogueFixture(t)
	c, err := s.ServiceCatalogue(context.Background(), svc1)
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]Panel{}
	for _, p := range c.Panels {
		defs[p.ID] = p
	}
	secs := map[string]Section{}
	for _, sec := range c.Sections {
		secs[sec.ID] = sec
	}
	if len(c.Panels) == 0 || len(c.Sections) == 0 {
		t.Fatalf("no definitions: %d panels, %d sections", len(c.Panels), len(c.Sections))
	}
	// Definitions are served in section and panel order, once.
	if !sort.SliceIsSorted(c.Sections, func(i, j int) bool { return c.Sections[i].Order < c.Sections[j].Order }) || len(defs) != len(c.Panels) {
		t.Fatal("definitions out of order or repeated")
	}
	byEntity := map[string][]string{}
	for _, h := range c.Hops {
		byEntity[h.Entity.ID] = h.PanelIDs
		avail := map[string]bool{}
		for _, m := range h.Metrics {
			avail[m.Key] = true
		}
		for _, id := range h.PanelIDs {
			p, ok := defs[id]
			if !ok {
				t.Fatalf("hop %s: panel %s has no definition", h.Entity.ID, id)
			}
			if _, ok := secs[p.Section]; !ok {
				t.Fatalf("panel %s: section %s has no definition", id, p.Section)
			}
			if !slices.Contains(secs[p.Section].Kinds, h.Entity.Kind) {
				t.Errorf("hop %s (%s) offered %s of section %s (%v)", h.Entity.ID, h.Entity.Kind, id, p.Section, secs[p.Section].Kinds)
			}
			for _, k := range p.Parts { // a panel offered to a hop draws only metrics of that hop
				if !avail[k] {
					t.Errorf("hop %s: panel %s part %s is not among the hop's metrics", h.Entity.ID, id, k)
				}
			}
		}
	}
	src := byEntity[entSrc2]
	for _, want := range []string{"ts-cc-errors", "srt-in-errors", "srt-in-loss-rate", "rist-in-dropped", "fec-pre-ec"} {
		if !slices.Contains(src, want) {
			t.Errorf("a source offers %s: %v", want, src)
		}
	}
	for _, not := range []string{"srt-out-errors", "ts-out-dropped"} {
		if slices.Contains(src, not) {
			t.Errorf("a source must not offer %s", not)
		}
	}
	if out := byEntity[entOut]; !slices.Contains(out, "srt-out-errors") || !slices.Contains(out, "ts-out-dropped") || slices.Contains(out, "srt-in-errors") {
		t.Errorf("output ts: %v", out)
	}
	if svc := byEntity[entSvc]; !slices.Contains(svc, "svc-out-bitrate") || slices.Contains(svc, "ts-cc-errors") {
		t.Errorf("output service: %v", svc)
	}
	// A hop lists its panels in section order.
	for _, h := range c.Hops {
		last := 0
		for _, id := range h.PanelIDs {
			if o := secs[defs[id].Section].Order; o < last {
				t.Errorf("hop %s: %s is out of section order", h.Entity.ID, id)
			} else {
				last = o
			}
		}
	}
	// A vDCM-scope panel is never offered to a block.
	for _, p := range c.Panels {
		if secs[p.Section].Scope != "entity" {
			t.Errorf("panel %s is of scope %s", p.ID, secs[p.Section].Scope)
		}
	}
}

func TestVDCMCatalogueCarriesPanels(t *testing.T) {
	s, _ := catalogueFixture(t)
	v, err := s.VDCMCatalogue(context.Background(), vdcmA)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Sections) < 6 || len(v.Panels) < 20 {
		t.Fatalf("%d sections, %d panels", len(v.Sections), len(v.Panels))
	}
	have := map[string]bool{}
	for _, g := range v.Groups {
		for _, m := range g.Metrics {
			have[m.Key] = true
		}
	}
	for _, sec := range v.Sections {
		if sec.Scope != "vdcm" {
			t.Errorf("%s: %s", sec.ID, sec.Scope)
		}
	}
	for _, p := range v.Panels {
		for _, k := range p.Parts {
			if !have[k] {
				t.Errorf("panel %s: part %s is not in the vDCM metrics", p.ID, k)
			}
		}
	}
}

func TestPanelJSONShape(t *testing.T) {
	p := DefaultPanels()
	sec, _ := p.Section("srt-in")
	js, _ := json.Marshal(sec)
	var m map[string]any
	_ = json.Unmarshal(js, &m)
	for _, k := range []string{"id", "title", "protocol", "direction", "scope", "kinds", "order", "grafana"} {
		if _, ok := m[k]; !ok {
			t.Errorf("section lacks %s: %s", k, js)
		}
	}
	events, _ := p.Panel("srt-in-errors")
	js, _ = json.Marshal(events)
	m = map[string]any{}
	_ = json.Unmarshal(js, &m)
	for _, k := range []string{"id", "section", "title", "parts", "view", "unit", "min", "tier", "order", "shares"} {
		if _, ok := m[k]; !ok {
			t.Errorf("events panel lacks %s: %s", k, js)
		}
	}
	if m["min"] != float64(0) || m["view"] != "events" || m["tier"] != "key" {
		t.Errorf("%s", js)
	}
	share, _ := p.Panel("srt-in-lost-ts")
	js, _ = json.Marshal(share)
	m = map[string]any{}
	_ = json.Unmarshal(js, &m)
	if m["of"] != "srt-in-errors" || m["view"] != "share" || m["by"] == nil {
		t.Errorf("%s", js)
	}
	if _, ok := m["min"]; ok {
		t.Errorf("a share has no axis: %s", js)
	}
	// The load limiter carries the Grafana presentation: points, 0..100, a red mark at 80, the description, the axis
	// titles and the delay as a line on a right-hand axis.
	lim, _ := p.Panel("processing-limiter")
	js, _ = json.Marshal(lim)
	m = map[string]any{}
	_ = json.Unmarshal(js, &m)
	if m["draw"] != "points" || m["max"] != float64(100) || m["min"] != float64(0) || m["axisLabel"] != "Encoding Load Limiter" ||
		!strings.HasPrefix(m["description"].(string), "Non-normalized throttle") {
		t.Errorf("%s", js)
	}
	if th, _ := m["thresholds"].([]any); len(th) != 1 || th[0].(map[string]any)["value"] != float64(80) || th[0].(map[string]any)["colour"] != "red" {
		t.Errorf("thresholds: %s", js)
	}
	if ov, _ := m["overlays"].([]any); len(ov) != 1 {
		t.Errorf("overlays: %s", js)
	} else if o := ov[0].(map[string]any); o["part"] != "processing.lt_delay" || o["draw"] != "line" || o["axis"] != "right" || o["axisLabel"] != "Delay" || o["unit"] != "s" {
		t.Errorf("overlay: %s", js)
	}
	// Panels without these fields do not carry them (additive descriptor).
	plain, _ := p.Panel("srt-in-errors")
	js, _ = json.Marshal(plain)
	for _, k := range []string{`"max"`, `"thresholds"`, `"description"`, `"axisLabel"`, `"overlays"`} {
		if strings.Contains(string(js), k) {
			t.Errorf("an events panel does not carry %s: %s", k, js)
		}
	}
	auto, _ := p.Panel("zixi-rx-latency")
	js, _ = json.Marshal(auto)
	if strings.Contains(string(js), `"min"`) {
		t.Errorf("an automatic minimum is absent: %s", js)
	}
}

func TestCatalogueEndpointListsSectionsAndPanels(t *testing.T) {
	s, _ := catalogueFixture(t)
	mux := http.NewServeMux()
	(&Handlers{Service: s, Auth: fakeGuard{}}).Register(mux)
	var out struct {
		Groups   []CatalogueGroup `json:"groups"`
		Sections []Section        `json:"sections"`
		Panels   []Panel          `json:"panels"`
	}
	if c := do(t, mux, "GET", "/api/v1/metrics/catalogue", "", "viewer", &out); c != 200 {
		t.Fatalf("%d", c)
	}
	ps := DefaultPanels()
	if len(out.Sections) != len(ps.Sections) || len(out.Panels) != len(ps.Panels) || len(out.Groups) < 10 {
		t.Fatalf("%d sections, %d panels, %d groups", len(out.Sections), len(out.Panels), len(out.Groups))
	}
	// Entries name the labels the series carry.
	var srtLost *Entry
	for _, g := range out.Groups {
		for i := range g.Metrics {
			if g.Metrics[i].Key == "srt.dropped" {
				srtLost = &g.Metrics[i]
			}
		}
	}
	if srtLost == nil || !slices.Contains(srtLost.Labels, "client_ip") || !slices.Contains(srtLost.Labels, "direction") {
		t.Fatalf("%+v", srtLost)
	}
	var sc ServiceCatalogue
	if c := do(t, mux, "GET", "/api/v1/services/"+svc1+"/metrics", "", "viewer", &sc); c != 200 || len(sc.Sections) == 0 || len(sc.Hops[0].PanelIDs) == 0 {
		t.Fatalf("%d %+v", c, sc.Sections)
	}
}

func TestPanelSetOfAnotherCatalogueDropsWhatItCannotDraw(t *testing.T) {
	cat, err := Parse([]byte(`groups:
  - key: input
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: ts_bitrate, family: vdcm_ts_in_bitrate_gauge, kind: gauge, unit: bit/s}
`))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Cat: cat}
	secs, panels := s.PanelCatalogue()
	if len(panels) != 1 || panels[0].ID != "ts-cc-bitrate" || len(secs) != 1 || secs[0].ID != "ts-cc" {
		t.Fatalf("%v %v", secs, panels)
	}
}
