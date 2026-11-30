package metrics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/tsdb"
)

func testCustom() *Custom {
	return NewCustom(Default(), DefaultPanels(), Families(), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

// Rows that are valid on the inventory as generated today.
func cmGauge() CustomMetric {
	return CustomMetric{ID: "dvb_cn", Title: "DVB-S2 C/N", Family: "vdcm_dvbs2_cn_gauge", Kind: "gauge", Unit: "dB", Scope: "device",
		Labels: []string{"PortName"}, Chart: "line", Section: "custom", Tier: "key"}
}
func cmEvents() CustomMetric {
	return CustomMetric{ID: "dpi_events", Title: "DPI events", Family: "vdcm_dpi_counter_total", Kind: "counter", Mode: "events", Unit: "DPI events",
		Scope: "device", Labels: []string{"Channel"}, Chart: "events", Section: "custom", Tier: "more"}
}
func cmDejitter() CustomMetric { // a family the built-in catalogue reads in part (four fixed types)
	return CustomMetric{ID: "dejitter_avgerr", Title: "Average packet error", Family: "vdcm_dejitter_stats", Kind: "gauge", Unit: "ppm", Scale: 0.001,
		Scope: "input_ts", Match: map[string]string{"type": "avgerr"}, Chart: "line", Section: "dejitter", Tier: "more"}
}

func TestCustomBuildsValidRows(t *testing.T) {
	e := newCustomEnv(Default(), DefaultPanels(), Families())
	for _, c := range []CustomMetric{cmGauge(), cmEvents(), cmDejitter(), {
		ID: "disk_merge", Title: "Disk merges", Family: "node_disk_reads_merged_total", Kind: "ratio", Denominator: "node_disk_reads_completed_total",
		Unit: "ratio", Scope: "device", Labels: []string{"device"}, Chart: "line", Section: "host-disk", Tier: "more",
	}, {
		ID: "disk_read", Title: "Disk read", Family: "node_disk_read_bytes_total", Kind: "counter", Unit: "bytes/s", Scope: "device",
		Labels: []string{"device"}, Chart: "line", Section: "host-disk", Tier: "key",
	}, {
		ID: "tc_status", Title: "Transcode status", Family: "vdcm_tc_svc_status_gauge", Kind: "gauge", Scope: "processing_service",
		Labels: []string{"type"}, Chart: "state", Section: "custom", Tier: "key",
	}} {
		m, p, err := e.build(c, 3)
		if err != nil {
			t.Errorf("%s: %v", c.ID, err)
			continue
		}
		if m.Key != "custom."+c.ID || !m.Custom || m.Group != CustomGroup || p.ID != "custom-"+strings.ReplaceAll(c.ID, "_", "-") || !p.Custom || p.Parts[0] != m.Key {
			t.Errorf("%s: %+v %+v", c.ID, m, p)
		}
	}
	// The defaults the row implies: the section "Custom" of its scope, key tier.
	_, p, _ := e.build(cmGauge(), 0)
	if p.Section != "custom-device" || p.Tier != TierKey || p.Order != 1000 {
		t.Errorf("%+v", p)
	}
	// A gauge on the host endpoint sources from host; a family exported by both needs the source said.
	hm, _, err := e.build(CustomMetric{ID: "rss", Title: "RSS", Family: "process_resident_memory_bytes", Kind: "gauge", Unit: "kB", Source: "host", Scope: "device", Chart: "line", Section: "custom", Tier: "more"}, 0)
	if err != nil || hm.Source != "host" {
		t.Errorf("%v %+v", err, hm)
	}
}

func TestCustomRefusesWhatIsWrong(t *testing.T) {
	e := newCustomEnv(Default(), DefaultPanels(), Families())
	with := func(f func(*CustomMetric)) CustomMetric { c := cmGauge(); f(&c); return c }
	cases := []struct {
		name  string
		c     CustomMetric
		field string
		want  string
	}{
		{"id with capital", with(func(c *CustomMetric) { c.ID = "Bad" }), "id", "lower-case"},
		{"id with a dot", with(func(c *CustomMetric) { c.ID = "a.b" }), "id", "lower-case"},
		{"long id", with(func(c *CustomMetric) { c.ID = strings.Repeat("a", 41) }), "id", "at most"},
		{"no title", with(func(c *CustomMetric) { c.Title = " " }), "title", "title"},
		{"unknown family", with(func(c *CustomMetric) { c.Family = "no_such_family" }), "family", "not in the inventory"},
		{"type unknown", with(func(c *CustomMetric) { c.Family = "download_bytes_sum" }), "family", "type is not known"},
		{"alarm family", with(func(c *CustomMetric) { c.Family = "alarms_active_gauge" }), "family", "alarms"},
		{"summary family", with(func(c *CustomMetric) { c.Family = "vdcm_diagnose_time_sum" }), "family", "not supported"},
		{"built in", with(func(c *CustomMetric) { c.Family = "vdcm_srt_rtt_gauge"; c.Scope = "input_ts" }), "family", "already built in"},
		{"same as built in", func() CustomMetric { c := cmDejitter(); c.Match = map[string]string{"type": "beta"}; return c }(), "family", "already built in as input.dejitter_beta"},
		{"kind against type", with(func(c *CustomMetric) { c.Kind = "counter"; c.Unit = "x/s" }), "kind", "gauge"},
		{"gauge with a mode", with(func(c *CustomMetric) { c.Mode = "events" }), "mode", "only a counter"},
		{"bad mode", func() CustomMetric { c := cmEvents(); c.Mode = "total"; return c }(), "mode", "rate or events"},
		{"ratio without denominator", func() CustomMetric { c := cmEvents(); c.Kind = "ratio"; c.Mode = ""; c.Chart = "line"; return c }(), "denominator", "denominator"},
		{"denominator a gauge", func() CustomMetric {
			c := cmEvents()
			c.Kind, c.Mode, c.Chart, c.Denominator, c.Unit = "ratio", "", "line", "vdcm_dpi_stats", "ratio"
			return c
		}(), "denominator", "counter"},
		{"denominator on a gauge", with(func(c *CustomMetric) { c.Denominator = "vdcm_dpi_counter_total" }), "denominator", "only a ratio"},
		{"scope the labels do not allow", with(func(c *CustomMetric) { c.Scope = "input_ts" }), "scope", "can be asked of: Device"},
		{"unknown scope", with(func(c *CustomMetric) { c.Scope = "everywhere" }), "scope", "unknown scope"},
		{"label of another family", with(func(c *CustomMetric) { c.Labels = []string{"Channel"} }), "labels", "not a label"},
		{"device label", with(func(c *CustomMetric) { c.Labels = []string{"host_id"} }), "labels", "not a label"},
		{"label twice", with(func(c *CustomMetric) { c.Labels = []string{"PortName", "PortName"} }), "labels", "twice"},
		{"match on a label that is not there", with(func(c *CustomMetric) { c.Match = map[string]string{"nope": "x"} }), "match", "not a label"},
		{"empty match value", with(func(c *CustomMetric) { c.Match = map[string]string{"PortName": ""} }), "match", "1 to 200"},
		{"scale without unit", with(func(c *CustomMetric) { c.Unit = ""; c.Scale = 2 }), "scale", "unit"},
		{"negative scale", with(func(c *CustomMetric) { c.Scale = -1 }), "scale", "positive"},
		{"agg on a gauge", with(func(c *CustomMetric) { c.Agg = "median" }), "agg", "agg"},
		{"events chart for a gauge", with(func(c *CustomMetric) { c.Chart = "events" }), "chart", "events metric"},
		{"line chart for events", func() CustomMetric { c := cmEvents(); c.Chart = "line"; return c }(), "chart", "events metric"},
		{"unknown chart", with(func(c *CustomMetric) { c.Chart = "pie" }), "chart", "line, events or state"},
		{"unknown section", with(func(c *CustomMetric) { c.Section = "nowhere" }), "section", "no such section"},
		{"section of another scope", with(func(c *CustomMetric) { c.Section = "host-disk"; c.Scope = "device"; c.Section = "srt-in" }), "section", "scope"},
		{"custom section of another scope", with(func(c *CustomMetric) { c.Section = "custom-input-ts" }), "section", "another scope"},
		{"a section whose blocks the scope does not cover", func() CustomMetric { c := cmDejitter(); c.Section = "rtmp"; return c }(), "section", "does not apply"},
		{"a dropped family on the wrong endpoint", with(func(c *CustomMetric) { c.Source = "host" }), "source", "exported by"},
		{"both endpoints, none named", CustomMetric{ID: "rss", Title: "RSS", Family: "process_resident_memory_bytes", Kind: "gauge", Unit: "kB", Scope: "device", Chart: "line", Section: "custom", Tier: "more"}, "source", "say which"},
		{"bad tier", with(func(c *CustomMetric) { c.Tier = "top" }), "section", "tier"},
	}
	for _, c := range cases {
		_, _, err := e.build(c.c, 0)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if err.Field != c.field || !strings.Contains(err.Message, c.want) {
			t.Errorf("%s: field %q message %q, want field %q containing %q", c.name, err.Field, err.Message, c.field, c.want)
		}
	}
	// Too many labels and matches.
	c := cmDejitter()
	c.Match = map[string]string{"type": "a", "board": "b", "port": "c", "x1": "d", "x2": "e", "x3": "f"}
	if _, _, err := e.build(c, 0); err == nil || err.Field != "match" {
		t.Errorf("six matches: %v", err)
	}
	g := cmGauge()
	g.Labels = []string{"PortName", "Frequency", "a", "b", "c", "d", "e"}
	if _, _, err := e.build(g, 0); err == nil || err.Field != "labels" {
		t.Errorf("seven labels: %v", err)
	}
}

func TestCustomSettingLimitsAndDuplicates(t *testing.T) {
	e := newCustomEnv(Default(), DefaultPanels(), Families())
	dup := CustomSetting{Metrics: []CustomMetric{cmGauge(), cmGauge()}}
	if errs := e.validate(dup); len(errs) != 1 || errs[0].Index != 1 || errs[0].Field != "id" {
		t.Errorf("%+v", errs)
	}
	var many []CustomMetric
	for i := 0; i <= MaxCustomMetrics; i++ {
		c := cmGauge()
		c.ID = fmt.Sprintf("m%d", i)
		many = append(many, c)
	}
	if errs := e.validate(CustomSetting{Metrics: many}); len(errs) != 1 || errs[0].Field != "metrics" {
		t.Errorf("%+v", errs)
	}
	if errs := e.validate(CustomSetting{Metrics: many[:MaxCustomMetrics]}); len(errs) != 0 {
		t.Errorf("%d metrics: %+v", MaxCustomMetrics, errs)
	}
	if errs := e.validate(CustomSetting{Version: 7}); len(errs) != 1 || errs[0].Field != "version" {
		t.Errorf("%+v", errs)
	}
	if errs := e.validate(CustomSetting{DefaultHidden: []string{"ok-id", "bad id!"}}); len(errs) != 1 || errs[0].Field != "defaultHidden" {
		t.Errorf("%+v", errs)
	}
}

func TestCustomApplyBuildsTheEffectiveCatalogue(t *testing.T) {
	base, basePanels := Default(), DefaultPanels()
	baseKeys, basePanelCount := len(base.Keys()), len(basePanels.Panels)
	c := testCustom()
	if c.Catalogue() != c.env.base || c.Panels() != c.env.panel {
		t.Fatal("with no setting the effective catalogue is the built-in one itself")
	}
	bad := cmGauge()
	bad.ID, bad.Family = "broken", "no_such_family"
	skipped := c.Apply(CustomSetting{Metrics: []CustomMetric{cmGauge(), bad, cmEvents(), cmDejitter()}, DefaultHidden: []string{"srt-rtt", "srt-rtt", "overview:svc-bitrate"}})
	if len(skipped) != 1 || skipped[0].ID != "broken" || skipped[0].Index != 1 {
		t.Fatalf("%+v", skipped)
	}
	cat, ps := c.Catalogue(), c.Panels()
	if len(cat.Keys()) != baseKeys+3 || len(ps.Panels) != basePanelCount+3 {
		t.Fatalf("%d keys, %d panels", len(cat.Keys()), len(ps.Panels))
	}
	// The built-in objects are untouched.
	if len(base.Keys()) != baseKeys || len(basePanels.Panels) != basePanelCount {
		t.Fatal("the built-in catalogue or panels were changed")
	}
	for _, k := range []string{"custom.dvb_cn", "custom.dpi_events", "custom.dejitter_avgerr"} {
		if _, ok := cat.Lookup(k); !ok {
			t.Errorf("%s is not in the effective catalogue", k)
		}
		if _, ok := base.Lookup(k); ok {
			t.Errorf("%s leaked into the built-in catalogue", k)
		}
	}
	// A panel in an existing section comes last in it; the sections Custom exist; every built-in panel is still there.
	secPanels := ps.SectionPanels("dejitter")
	if last := secPanels[len(secPanels)-1]; last.ID != "custom-dejitter-avgerr" {
		t.Errorf("last panel of dejitter is %s", last.ID)
	}
	if _, ok := ps.Section("custom-device"); !ok {
		t.Error("no section Custom for devices")
	}
	for _, p := range basePanels.Panels {
		if q, ok := ps.Panel(p.ID); !ok || q.Section != p.Section {
			t.Errorf("built-in panel %s lost", p.ID)
		}
	}
	// Share panels still point at their events panels after the copy.
	if q, _ := ps.Panel("ts-cc-errors"); len(q.Shares) == 0 {
		t.Error("the share panels of ts-cc-errors are gone")
	}
	if got := c.DefaultHidden(); !slices.Equal(got, []string{"srt-rtt", "overview:svc-bitrate"}) {
		t.Errorf("default hidden %v", got)
	}
	if !c.UsesFamily("vdcm_dpi_counter_total") || c.UsesFamily("vdcm_srt_rtt_gauge") {
		t.Errorf("families %v", c.Families())
	}
	// Removing them all takes the catalogue back.
	c.Apply(CustomSetting{})
	if len(c.Catalogue().Keys()) != baseKeys || len(c.Families()) != 0 || len(c.DefaultHidden()) != 0 {
		t.Error("an empty setting does not give back the built-in catalogue")
	}
	var none *Custom
	if none.UsesFamily("x") || none.KeepFamily("x") || len(none.DefaultHidden()) != 0 {
		t.Error("a nil Custom is no custom metrics")
	}
}

// A stored row that no longer validates is skipped; the others keep working.
func TestCustomStoredRowThatIsStaleIsSkipped(t *testing.T) {
	var logs bytes.Buffer
	c := NewCustom(Default(), DefaultPanels(), Families(), slog.New(slog.NewTextHandler(&logs, nil)))
	stale := cmGauge()
	stale.Section = "a-section-that-was-removed"
	skipped := c.Apply(CustomSetting{Metrics: []CustomMetric{stale, cmEvents()}})
	if len(skipped) != 1 || !strings.Contains(logs.String(), "custom metric skipped") || !strings.Contains(logs.String(), "dvb_cn") {
		t.Fatalf("%+v %q", skipped, logs.String())
	}
	if _, ok := c.Catalogue().Lookup("custom.dpi_events"); !ok {
		t.Error("the valid row was lost with the stale one")
	}
}

func TestCustomKeepsTheDroppedFamiliesItReads(t *testing.T) {
	c := testCustom()
	row := CustomMetric{ID: "perf", Title: "Performance", Family: "vdcm_performance_total", Kind: "counter", Mode: "events", Unit: "calls",
		Scope: "device", Labels: []string{"type"}, Chart: "events", Section: "custom", Tier: "more"}
	if c.KeepFamily("vdcm_performance_total") {
		t.Fatal("kept before any metric reads it")
	}
	if sk := c.Apply(CustomSetting{Metrics: []CustomMetric{row}}); len(sk) != 0 {
		t.Fatal(sk)
	}
	if !c.KeepFamily("vdcm_performance_total") || c.KeepFamily("vdcm_license_count") {
		t.Error("only the family a custom metric reads is kept")
	}
	c.Apply(CustomSetting{})
	if c.KeepFamily("vdcm_performance_total") {
		t.Error("kept after the metric was removed")
	}
}

func TestPreviewExprIsScopedAndEscaped(t *testing.T) {
	e := newCustomEnv(Default(), DefaultPanels(), Families())
	c := cmDejitter()
	c.Match = map[string]string{"type": `a"b`}
	c.Labels = []string{"board"}
	m, _, err := e.build(c, 0)
	if err != nil {
		t.Fatal(err)
	}
	q := m.PreviewExpr()
	for _, want := range []string{`vdcm_dejitter_stats{source="svc",TS!="",type="a\"b"}`, `count by (vdcm_id,TS)`, `count by (vdcm_id,TS,board)`} {
		if !strings.Contains(q, want) {
			t.Errorf("%s: missing %s", q, want)
		}
	}
	d, _, _ := e.build(cmGauge(), 0)
	if q := d.PreviewExpr(); !strings.Contains(q, "count by (vdcm_id,PortName)") || strings.Contains(q, "TS") {
		t.Error(q)
	}
}

// ---- served through the query service ----------------------------------------------------------------------

func TestCustomMetricIsServedThroughTheNormalCatalogue(t *testing.T) {
	s, st := catalogueFixture(t)
	s.Custom = testCustom()
	s.Custom.Apply(CustomSetting{Metrics: []CustomMetric{cmDejitter(), cmGauge()}})
	st.rng = func(q string) ([]tsdb.Series, error) {
		if strings.Contains(q, "vdcm_dejitter_stats") {
			return []tsdb.Series{ser(map[string]string{"TS": "233.1.1.1:5000"}, 4000, 5000)}, nil
		}
		return nil, nil
	}
	c, err := s.ServiceCatalogue(context.Background(), svc1)
	if err != nil {
		t.Fatal(err)
	}
	var hop *Hop
	for i := range c.Hops {
		if c.Hops[i].Entity.ID == entSrc1 {
			hop = &c.Hops[i]
		}
	}
	if hop == nil || !slices.Contains(hop.PanelIDs, "custom-dejitter-avgerr") || slices.Contains(hop.PanelIDs, "custom-dvb-cn") {
		t.Fatalf("panels of the input TS: %v", hop)
	}
	var found *Entry
	for i := range hop.Metrics {
		if hop.Metrics[i].Key == "custom.dejitter_avgerr" {
			found = &hop.Metrics[i]
		}
	}
	if found == nil || !found.Custom || found.Unit != "ppm" || found.Available == nil {
		t.Fatalf("%+v", found)
	}
	// Panel definitions carry the Custom flag; the device catalogue lists the device-level custom metric.
	flagged := false
	for _, p := range c.Panels {
		flagged = flagged || p.ID == "custom-dejitter-avgerr" && p.Custom
	}
	if !flagged {
		t.Error("the panel is not flagged custom")
	}
	// A query for the custom metric builds the expression from the row: scoped to the device and to the block.
	resp, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"custom.dejitter_avgerr"}})
	if err != nil || len(resp.Series) != 1 {
		t.Fatalf("%v %+v", err, resp)
	}
	if got := resp.Series[0]; got.Unit != "ppm" || got.Kind != "gauge" || got.Points[0].V != 4000 {
		t.Errorf("%+v", got)
	}
	q := st.calls[len(st.calls)-1].q
	for _, want := range []string{`vdcm_id="` + vdcmA + `"`, `source="svc"`, `type="avgerr"`, `TS=~`, `* 0.001`} {
		if !strings.Contains(q, want) {
			t.Errorf("%s: missing %s", q, want)
		}
	}
	v, err := s.VDCMCatalogue(context.Background(), vdcmA)
	if err != nil {
		t.Fatal(err)
	}
	var onDevice bool
	for _, g := range v.Groups {
		for _, m := range g.Metrics {
			onDevice = onDevice || m.Key == "custom.dvb_cn" && m.Custom
		}
	}
	if !onDevice {
		t.Error("the device catalogue lacks the device-level custom metric")
	}
	// The same service without the runtime serves exactly the built-in catalogue.
	plain, _ := catalogueFixture(t)
	pc, _ := plain.ServiceCatalogue(context.Background(), svc1)
	for _, p := range pc.Panels {
		if p.Custom {
			t.Error("a custom panel without custom metrics")
		}
	}
	if _, err := plain.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"custom.dejitter_avgerr"}}); err == nil {
		t.Error("an unknown custom key was accepted")
	}
}

// A removed custom chart: its key is unknown to a query (400, not a crash), and the panel is gone from the catalogue.
func TestRemovedCustomChartIsGone(t *testing.T) {
	s, _ := catalogueFixture(t)
	s.Custom = testCustom()
	s.Custom.Apply(CustomSetting{Metrics: []CustomMetric{cmDejitter()}})
	s.Custom.Apply(CustomSetting{})
	c, err := s.ServiceCatalogue(context.Background(), svc1)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Panels {
		if p.Custom {
			t.Errorf("%s is still offered", p.ID)
		}
	}
	_, err = s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"custom.dejitter_avgerr"}})
	var re *RequestError
	if err == nil || !asRequestError(err, &re) || !strings.Contains(re.Detail, "unknown metric") {
		t.Errorf("%v", err)
	}
}

func asRequestError(err error, out **RequestError) bool {
	re, ok := err.(*RequestError)
	if ok {
		*out = re
	}
	return ok
}

// ---- the HTTP API ---------------------------------------------------------------------------------------------

type memPersist struct {
	mu   sync.Mutex
	val  CustomSetting
	meta CustomMeta
}

func (m *memPersist) Get(context.Context) (CustomSetting, CustomMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return normalise(m.val), m.meta, nil
}
func (m *memPersist) Put(_ context.Context, ifMatch string, next CustomSetting, by string) (CustomSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	before := normalise(m.val)
	if ifMatch != "" && CustomETag(before) != ifMatch {
		return before, ErrCustomPrecondition
	}
	m.val, m.meta = normalise(next), CustomMeta{UpdatedBy: by}
	return before, nil
}

type auditEntry struct {
	action, target string
	before, after  any
}

type auditGuard struct {
	fakeGuard
	entries []auditEntry
}

func (g *auditGuard) Audit(_ context.Context, _ *auth.Principal, action, target string, before, after any) {
	g.entries = append(g.entries, auditEntry{action, target, before, after})
}

func customAPI(t *testing.T, previewSeries int) (*http.ServeMux, *memPersist, *Custom, *auditGuard, *Service) {
	t.Helper()
	svc, st := catalogueFixture(t)
	st.instant = func(q string) ([]tsdb.Sample, error) {
		if strings.HasPrefix(q, "max(count by") {
			return []tsdb.Sample{{Labels: map[string]string{}, Point: tsdb.Point{V: float64(previewSeries)}}}, nil
		}
		return nil, nil
	}
	rt := testCustom()
	svc.Custom = rt
	ps := &memPersist{}
	g := &auditGuard{}
	mux := http.NewServeMux()
	(&CustomHandlers{Auth: g, Store: ps, Runtime: rt, Service: svc}).Register(mux)
	(&Handlers{Service: svc, Auth: g}).Register(mux)
	return mux, ps, rt, g, svc
}

func TestCustomAPIRolesAndRoundTrip(t *testing.T) {
	mux, ps, rt, g, _ := customAPI(t, 3)
	body := func(c ...CustomMetric) string { b, _ := json.Marshal(map[string]any{"metrics": c}); return string(b) }

	// Viewers have no access; engineers read; only an administrator writes.
	if code := do(t, mux, "GET", "/api/v1/settings/metrics", "", "viewer", nil); code != 403 {
		t.Errorf("viewer GET: %d", code)
	}
	if code := do(t, mux, "GET", "/api/v1/settings/metrics", "", "", nil); code != 401 {
		t.Errorf("anonymous GET: %d", code)
	}
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", body(cmGauge()), "engineer", nil); code != 403 {
		t.Errorf("engineer PUT: %d", code)
	}
	if code := do(t, mux, "POST", "/api/v1/settings/metrics/preview", string(mustJSON(cmGauge())), "engineer", nil); code != 403 {
		t.Errorf("engineer preview: %d", code)
	}
	var got struct {
		Metrics       []CustomMetric `json:"metrics"`
		DefaultHidden []string       `json:"defaultHidden"`
		Skipped       []CustomError  `json:"skipped"`
		ETag          string         `json:"etag"`
		Limits        CustomLimits   `json:"limits"`
	}
	if code := do(t, mux, "GET", "/api/v1/settings/metrics", "", "engineer", &got); code != 200 || len(got.Metrics) != 0 || got.DefaultHidden == nil || got.Limits.Metrics != 50 {
		t.Fatalf("%d %+v", code, got)
	}
	if len(g.entries) != 0 {
		t.Fatal("a read was audited")
	}

	// A write: stored, applied, audited with before and after.
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", body(cmGauge(), cmEvents()), "admin", &got); code != 200 || len(got.Metrics) != 2 {
		t.Fatalf("%d %+v", code, got)
	}
	if _, ok := rt.Catalogue().Lookup("custom.dvb_cn"); !ok || len(ps.val.Metrics) != 2 {
		t.Error("not applied or not stored")
	}
	if len(g.entries) != 1 || g.entries[0].action != "settings.metrics.update" || g.entries[0].target != "app_setting:metrics" {
		t.Fatalf("%+v", g.entries)
	}
	if b := g.entries[0].before.(CustomSetting); len(b.Metrics) != 0 {
		t.Errorf("before %+v", b)
	}
	if a := g.entries[0].after.(CustomSetting); len(a.Metrics) != 2 {
		t.Errorf("after %+v", a)
	}

	// The default-hidden block is saved on its own and leaves the metrics alone.
	hidden := `{"defaultHidden":["srt-in-rtt","overview:svc-bitrate"]}`
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", hidden, "admin", &got); code != 200 || len(got.Metrics) != 2 || len(got.DefaultHidden) != 2 {
		t.Fatalf("%d %+v", code, got)
	}
	// And the catalogue answer, which every signed-in user reads, carries the list.
	var cat struct {
		DefaultHidden []string `json:"defaultHidden"`
	}
	if code := do(t, mux, "GET", "/api/v1/metrics/catalogue", "", "viewer", &cat); code != 200 || !slices.Equal(cat.DefaultHidden, []string{"srt-in-rtt", "overview:svc-bitrate"}) {
		t.Fatalf("%d %+v", code, cat)
	}
	// Removing a metric keeps the default list; removing the list keeps the metrics.
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", body(cmEvents()), "admin", &got); code != 200 || len(got.Metrics) != 1 || len(got.DefaultHidden) != 2 {
		t.Fatalf("%d %+v", code, got)
	}
	if _, ok := rt.Catalogue().Lookup("custom.dvb_cn"); ok {
		t.Error("a removed metric is still in the catalogue")
	}
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", `{"defaultHidden":[]}`, "admin", &got); code != 200 || len(got.Metrics) != 1 || len(got.DefaultHidden) != 0 {
		t.Fatalf("%d %+v", code, got)
	}
	if len(g.entries) != 4 {
		t.Errorf("%d audit entries", len(g.entries))
	}
}

func TestCustomAPIValidation(t *testing.T) {
	mux, ps, rt, g, _ := customAPI(t, 3)
	bad := cmGauge()
	bad.Family = "alarms_active_gauge"
	b, _ := json.Marshal(map[string]any{"metrics": []CustomMetric{cmEvents(), bad}})
	var prob struct {
		Errors []struct{ Field, Message string } `json:"errors"`
	}
	if code := doProblem(t, mux, "PUT", "/api/v1/settings/metrics", string(b), "admin", &prob); code != 422 || len(prob.Errors) != 1 || prob.Errors[0].Field != "metrics[1].family" {
		t.Fatalf("%d %+v", code, prob)
	}
	if len(ps.val.Metrics) != 0 || len(rt.Catalogue().Keys()) != len(Default().Keys()) || len(g.entries) != 0 {
		t.Error("a refused save changed something")
	}
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", `{"metrics":[],"surprise":1}`, "admin", nil); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if code := doProblem(t, mux, "PUT", "/api/v1/settings/metrics", `{"defaultHidden":["a b"]}`, "admin", &prob); code != 422 || prob.Errors[0].Field != "defaultHidden" {
		t.Errorf("bad hidden id: %d %+v", code, prob)
	}
	// If-Match: a stale tag is refused.
	req := httptest.NewRequest("PUT", "/api/v1/settings/metrics", strings.NewReader(`{"metrics":[]}`))
	req.Header.Set("X-Test-Role", "admin")
	req.Header.Set("If-Match", `"stale"`)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 412 {
		t.Errorf("stale If-Match: %d", rec.Code)
	}
}

func TestCustomAPIRefusesTooManySeries(t *testing.T) {
	mux, ps, _, _, _ := customAPI(t, MaxSeriesPerSubject+1)
	b, _ := json.Marshal(map[string]any{"metrics": []CustomMetric{cmGauge()}})
	var prob struct {
		Errors []struct{ Field, Message string } `json:"errors"`
	}
	if code := doProblem(t, mux, "PUT", "/api/v1/settings/metrics", string(b), "admin", &prob); code != 422 || len(prob.Errors) != 1 || prob.Errors[0].Field != "metrics[0].labels" || !strings.Contains(prob.Errors[0].Message, "201 series") {
		t.Fatalf("%d %+v", code, prob)
	}
	if len(ps.val.Metrics) != 0 {
		t.Error("stored")
	}
	var pv previewAnswer
	if code := do(t, mux, "POST", "/api/v1/settings/metrics/preview", string(mustJSON(cmGauge())), "admin", &pv); code != 200 || pv.OK || pv.Series != 201 || pv.Limit != 200 || !pv.Known {
		t.Errorf("%d %+v", code, pv)
	}
	// Within the limit it saves; an unchanged row is not asked about again.
	mux2, ps2, _, _, _ := customAPI(t, MaxSeriesPerSubject)
	if code := do(t, mux2, "PUT", "/api/v1/settings/metrics", string(b), "admin", nil); code != 200 || len(ps2.val.Metrics) != 1 {
		t.Errorf("%d", code)
	}
}

func TestCustomAPIFamilies(t *testing.T) {
	mux, _, _, _, _ := customAPI(t, 1)
	var got struct {
		Families []FamilyEntry `json:"families"`
		Scopes   []struct {
			ID       string       `json:"id"`
			Sections []SectionRef `json:"sections"`
		} `json:"scopes"`
	}
	if code := do(t, mux, "GET", "/api/v1/settings/metrics/families", "", "viewer", nil); code != 403 {
		t.Errorf("viewer: %d", code)
	}
	if code := do(t, mux, "GET", "/api/v1/settings/metrics/families", "", "engineer", &got); code != 200 || len(got.Families) < 200 {
		t.Fatalf("%d", code)
	}
	by := map[string]FamilyEntry{}
	for _, f := range got.Families {
		by[f.Name] = f
	}
	if f := by["vdcm_srt_rtt_gauge"]; f.Selectable || f.Reason != "already built in" || len(f.BuiltIn) == 0 {
		t.Errorf("built in: %+v", f)
	}
	if f := by["vdcm_dejitter_stats"]; !f.Selectable || len(f.BuiltIn) == 0 || !slices.Contains(f.Scopes, "input_ts") {
		t.Errorf("partly built in: %+v", f)
	}
	if f := by["download_bytes_sum"]; f.Selectable || !strings.Contains(f.Reason, "type is not known") {
		t.Errorf("unknown type: %+v", f)
	}
	if f := by["alarm_history_total"]; f.Selectable {
		t.Errorf("alarm family offered: %+v", f)
	}
	if f := by["vdcm_performance_total"]; !f.Selectable || f.Stored {
		t.Errorf("dropped family: %+v", f)
	}
	if f := by["vdcm_dvbs2_cn_gauge"]; !f.Selectable || f.Unit != "dB" || !slices.Equal(f.Labels, []string{"Frequency", "PortName"}) {
		t.Errorf("%+v", f)
	}
	var inTS []SectionRef
	for _, s := range got.Scopes {
		if s.ID == "input_ts" {
			inTS = s.Sections
		}
	}
	ids := map[string]bool{}
	for _, s := range inTS {
		ids[s.ID] = true
	}
	if !ids["dejitter"] || !ids["srt-in"] || ids["srt-out"] || ids["rtmp"] {
		t.Errorf("sections of an input TS: %v", ids)
	}
}

// doProblem is do that decodes the body whatever the status (a problem document).
func doProblem(t *testing.T, mux *http.ServeMux, method, path, body, role string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Test-Role", role)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, rec.Body)
	}
	return rec.Code
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// With no stored row the setting reads as the empty one and the loader applies it once.
func TestCustomLoadAppliesOnlyChanges(t *testing.T) {
	rt := testCustom()
	ps := &memPersist{val: CustomSetting{Metrics: []CustomMetric{cmGauge()}}}
	var tag string
	if err := rt.Load(context.Background(), ps, &tag); err != nil {
		t.Fatal(err)
	}
	first := rt.Catalogue()
	if _, ok := first.Lookup("custom.dvb_cn"); !ok {
		t.Fatal("not loaded")
	}
	_ = rt.Load(context.Background(), ps, &tag)
	if rt.Catalogue() != first {
		t.Error("an unchanged setting was rebuilt")
	}
	ps.val = CustomSetting{}
	_ = rt.Load(context.Background(), ps, &tag)
	if _, ok := rt.Catalogue().Lookup("custom.dvb_cn"); ok {
		t.Error("a change on another process did not arrive")
	}
}
