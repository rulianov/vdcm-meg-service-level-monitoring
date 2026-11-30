package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The Grafana dashboards in reference/grafana-dashboards are the presentation the operators know. These tests
// read them and hold the catalogue and the panels to them where they speak: which counters are drawn as the
// per-step delta (events) and which as a rate, and which panel titles exist.

type gfPanel struct {
	Type    string    `json:"type"`
	Title   string    `json:"title"`
	Panels  []gfPanel `json:"panels"`
	Targets []struct {
		Expr string `json:"expr"`
	} `json:"targets"`
}

var gfCache = map[string][]gfPanel{}

func gfDashboard(t *testing.T, name string) []gfPanel {
	t.Helper()
	if ps, ok := gfCache[name]; ok {
		return ps
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "reference", "grafana-dashboards", "vn-linear-"+name+"-consul.json"))
	if err != nil {
		t.Skipf("no Grafana reference: %v", err)
	}
	var d struct {
		Panels []gfPanel `json:"panels"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	var flat func(ps []gfPanel) []gfPanel
	flat = func(ps []gfPanel) []gfPanel {
		var out []gfPanel
		for _, p := range ps {
			if p.Type == "row" {
				out = append(out, flat(p.Panels)...)
				continue
			}
			out = append(out, p)
		}
		return out
	}
	gfCache[name] = flat(d.Panels)
	return gfCache[name]
}

var (
	gfSelector = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*\{([^}]*)\}`)
	gfType     = regexp.MustCompile(`\btype\s*=\s*"([^"]+)"`)
	gfTitleFix = regexp.MustCompile(`\s*(for )?\$instance|\s*\(\$format\)|\s*\$TS`)
	gfSpace    = regexp.MustCompile(`\s+`)
)

func gfTitle(s string) string {
	return strings.TrimSpace(gfSpace.ReplaceAllString(gfTitleFix.ReplaceAllString(s, ""), " "))
}

// gfForms returns, per "family|type" key, whether a time-series panel of the dashboards draws it as the per-step
// delta (clamp_min(x - x offset $__interval, 0), or the last_over_time form) and/or as a rate.
func gfForms(t *testing.T, dashboards ...string) (delta, rate map[string]bool) {
	t.Helper()
	delta, rate = map[string]bool{}, map[string]bool{}
	for _, d := range dashboards {
		for _, p := range gfDashboard(t, d) {
			if p.Type != "timeseries" && p.Type != "graph" {
				continue // pies total over the range with increase(): not how a series is drawn
			}
			for _, tg := range p.Targets {
				e := tg.Expr
				isDelta := strings.Contains(e, "clamp_min") && (strings.Contains(e, "offset $__interval") || strings.Contains(e, "last_over_time"))
				isRate := !isDelta && (strings.Contains(e, "rate(") || strings.Contains(e, "deriv("))
				for _, m := range gfSelector.FindAllStringSubmatch(e, -1) {
					key := m[1]
					if ty := gfType.FindStringSubmatch(m[2]); ty != nil {
						key += "|" + ty[1]
					} else {
						key += "|"
					}
					switch {
					case isDelta:
						delta[key] = true
					case isRate:
						rate[key] = true
					}
				}
			}
		}
	}
	return delta, rate
}

func TestEventsModeMatchesGrafana(t *testing.T) {
	delta, rate := gfForms(t, "basic", "srt", "rist", "zixi-receiver", "zixi-feeder", "abr2ts", "packager", "smpte2022", "smpte2110", "ts-over-http")
	if len(delta) < 40 || len(rate) < 5 {
		t.Fatalf("the Grafana scan found only %d delta and %d rate families", len(delta), len(rate))
	}
	// Rows that deliberately differ from Grafana, with the reason.
	notInGrafana := map[string]string{
		"fec.duplicate":         "the dashboards do not draw the counter",
		"input.errored_seconds": "the dashboards do not draw the counter",
		"abr2ts.cc_errors":      "", // drawn as delta, listed to keep the table honest
	}
	delete(notInGrafana, "abr2ts.cc_errors")
	for _, m := range Default().Metrics() {
		if m.Kind == KindRatio || m.Kind == KindGauge {
			continue
		}
		key := m.Family + "|" + m.Match["type"]
		inDelta, inRate := delta[key], rate[key]
		switch {
		case !inDelta && !inRate:
			continue // Grafana does not draw it (or draws it through a pie only)
		case inDelta && inRate:
			t.Errorf("%s: Grafana draws %s both as delta and as rate; decide by hand", m.Key, key)
		case inDelta && !m.Events():
			t.Errorf("%s: Grafana draws %s as the per-step delta, the catalogue serves a rate", m.Key, key)
		case inRate && m.Events():
			t.Errorf("%s: Grafana draws %s as a rate, the catalogue serves events", m.Key, key)
		}
	}
	// And the other way: every family Grafana draws as a delta and the catalogue knows is events.
	byFamily := map[string]*Metric{}
	for _, m := range Default().Metrics() {
		if m.Kind == KindRatio {
			continue // derived from the counter, which has its own row
		}
		byFamily[m.Family+"|"+m.Match["type"]] = m
	}
	var missing []string
	for key := range delta {
		if m, ok := byFamily[key]; ok && m.Kind != KindGauge && !m.Events() {
			missing = append(missing, m.Key)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("drawn as deltas by Grafana but not events here: %v", missing)
	}
}

// Every panel that claims to be a Grafana panel (not extra) has a panel of that title in the dashboards of its section.
func TestPanelTitlesAreGrafanaTitles(t *testing.T) {
	ps := DefaultPanels()
	titles := map[string]map[string]bool{}
	for _, s := range ps.Sections {
		for _, d := range s.Grafana {
			if titles[d] == nil {
				titles[d] = map[string]bool{}
				for _, p := range gfDashboard(t, d) {
					titles[d][gfTitle(p.Title)] = true
				}
			}
		}
	}
	for _, p := range ps.Panels {
		s, _ := ps.Section(p.Section)
		if p.Extra {
			continue
		}
		found := false
		for _, d := range s.Grafana {
			found = found || titles[d][gfTitle(p.Title)]
		}
		if !found {
			t.Errorf("panel %s %q is not marked extra but no panel of that title is in %v", p.ID, p.Title, s.Grafana)
		}
	}
	for _, s := range ps.Sections {
		if len(s.Grafana) == 0 {
			for _, p := range ps.SectionPanels(s.ID) {
				if !p.Extra {
					t.Errorf("section %s is not in Grafana: panel %s must be extra", s.ID, p.ID)
				}
			}
		}
	}
}

// The "X / TS" pies of the dashboards the sections are taken from are all derivable: each has a share panel of the
// same title in the section, drawing a metric of the section's events panel. Pies of other things (alarms) are not metrics.
func TestGrafanaPiesAreShares(t *testing.T) {
	ps, cat := DefaultPanels(), Default()
	ignored := map[string]bool{ // pies in the dashboards of these sections that are not metric shares of a section here
		"Alarms per Type": true, "Alarms per Packager": true,
	}
	for _, s := range ps.Sections {
		have := map[string]bool{}
		for _, p := range ps.SectionPanels(s.ID) {
			if p.View == ViewShare {
				have[gfTitle(p.Title)] = true
			}
		}
		for _, d := range s.Grafana {
			for _, p := range gfDashboard(t, d) {
				if p.Type != "piechart" || ignored[gfTitle(p.Title)] {
					continue
				}
				// Only pies whose family a panel of this section draws belong to it (the basic dashboard holds many sections).
				fam, dir := "", ""
				for _, tg := range p.Targets {
					if m := gfSelector.FindStringSubmatch(tg.Expr); m != nil {
						fam = m[1]
					}
					for tok, d := range map[string]string{`direction=~"input"`: "in", `direction=~"receiver"`: "in", `direction=~"output"`: "out", `direction=~"feeder"`: "out"} {
						if strings.Contains(tg.Expr, tok) {
							dir = d
						}
					}
				}
				if dir != "" && s.Direction != "both" && s.Direction != dir {
					continue // a pie of the other direction's row
				}
				drawn := false
				for _, q := range ps.SectionPanels(s.ID) {
					for _, k := range q.Parts {
						if m, _ := cat.Lookup(k); m != nil && m.Family == fam || m != nil && m.Fallback == fam {
							drawn = true
						}
					}
				}
				if drawn && !have[gfTitle(p.Title)] {
					t.Errorf("section %s: the Grafana pie %q (%s, %s) has no share panel", s.ID, p.Title, d, fam)
				}
			}
		}
	}
}

func TestEveryShareHasAnEventsParent(t *testing.T) {
	ps := DefaultPanels()
	n := 0
	for _, p := range ps.Panels {
		if p.View != ViewShare {
			continue
		}
		n++
		parent, ok := ps.Panel(p.Of)
		if !ok || parent.View != ViewEvents || !slices.Contains(parent.Shares, p.ID) {
			t.Errorf("share %s: parent %q does not list it (%v)", p.ID, p.Of, parent)
		}
	}
	if n < 20 {
		t.Fatalf("only %d share panels", n)
	}
}

// The "Encoding Load Limiter" panels are drawn exactly as the Grafana dashboard does: the same description, the same
// families, points between 0 and 100 percent with a red threshold at 80, and the long-term delay as a line in seconds on
// a right-hand axis "Delay". The dashboard has no separate delay panel; neither has the catalogue.
func TestLoadLimiterPanelsMatchGrafana(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "reference", "grafana-dashboards", "vn-linear-eng-debug-stats-consul.json"))
	if err != nil {
		t.Skipf("no Grafana reference: %v", err)
	}
	type prop struct {
		ID    string          `json:"id"`
		Value json.RawMessage `json:"value"`
	}
	type gp struct {
		Type        string `json:"type"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Panels      []gp   `json:"panels"`
		FieldConfig struct {
			Defaults struct {
				Min    *float64 `json:"min"`
				Max    *float64 `json:"max"`
				Unit   string   `json:"unit"`
				Custom struct {
					DrawStyle string `json:"drawStyle"`
					AxisLabel string `json:"axisLabel"`
				} `json:"custom"`
				Thresholds struct {
					Steps []struct {
						Color string   `json:"color"`
						Value *float64 `json:"value"`
					} `json:"steps"`
				} `json:"thresholds"`
			} `json:"defaults"`
			Overrides []struct {
				Matcher struct {
					Options string `json:"options"`
				} `json:"matcher"`
				Properties []prop `json:"properties"`
			} `json:"overrides"`
		} `json:"fieldConfig"`
		Targets []struct {
			Expr   string `json:"expr"`
			Legend string `json:"legendFormat"`
		} `json:"targets"`
	}
	var d struct {
		Panels []gp `json:"panels"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	var flat func([]gp) []gp
	flat = func(ps []gp) (out []gp) {
		for _, p := range ps {
			out = append(out, p)
			out = append(out, flat(p.Panels)...)
		}
		return out
	}
	byTitle := map[string]gp{}
	for _, p := range flat(d.Panels) {
		byTitle[gfTitle(p.Title)] = p
		if strings.Contains(p.Title, "ltdelay") || gfTitle(p.Title) == "Long-term delay" {
			t.Errorf("Grafana has a panel %q of its own for the delay: add it", p.Title)
		}
	}
	ps, cat := DefaultPanels(), Default()
	for _, c := range []struct{ section, id, title, part string }{
		{"processing", "processing-limiter-normalized", "Encoding Load Limiter Normalized", "processing.normalised_throttle"},
		{"processing", "processing-limiter", "Encoding Load Limiter Non-normalized", "processing.throttle"},
		{"host-codec", "codec-limiter-normalized", "Encoding Load Limiter Normalized", "codec.normalised_throttle"},
		{"host-codec", "codec-limiter", "Encoding Load Limiter Non-normalized", "codec.throttle"},
	} {
		g, ok := byTitle[c.title]
		if !ok {
			t.Fatalf("no Grafana panel %q", c.title)
		}
		p, ok := ps.Panel(c.id)
		if !ok {
			t.Fatalf("no panel %s", c.id)
		}
		if p.Section != c.section || p.Title != c.title || p.Extra {
			t.Errorf("%s: section %s, title %q, extra %v", c.id, p.Section, p.Title, p.Extra)
		}
		if p.Description != g.Description {
			t.Errorf("%s: description\n got %q\nwant %q", c.id, p.Description, g.Description)
		}
		def := g.FieldConfig.Defaults
		if p.Draw != def.Custom.DrawStyle || p.AxisLabel != def.Custom.AxisLabel || p.Unit != "%" || def.Unit != "percent" ||
			p.Min == nil || def.Min == nil || *p.Min != *def.Min || p.Max == nil || def.Max == nil || *p.Max != *def.Max {
			t.Errorf("%s: draw %q axis %q unit %q min %v max %v; Grafana %q %q %q %v %v", c.id, p.Draw, p.AxisLabel, p.Unit, p.Min, p.Max, def.Custom.DrawStyle, def.Custom.AxisLabel, def.Unit, def.Min, def.Max)
		}
		// Thresholds: Grafana's steps above the base step are the panel's.
		var steps []Threshold
		for _, st := range def.Thresholds.Steps {
			if st.Value != nil {
				steps = append(steps, Threshold{Value: *st.Value, Colour: st.Color})
			}
		}
		if !slices.Equal(steps, p.Thresholds) {
			t.Errorf("%s: thresholds %v, Grafana %v", c.id, p.Thresholds, steps)
		}
		// Queries: the first target is the throttle family, the second the delay family, one series per usertag.
		if len(g.Targets) != 2 || len(p.Parts) != 2 {
			t.Fatalf("%s: %d targets, %d parts", c.id, len(g.Targets), len(p.Parts))
		}
		for i, k := range p.Parts {
			m, _ := cat.Lookup(k)
			if !strings.HasPrefix(g.Targets[i].Expr, m.Family+"{") {
				t.Errorf("%s: part %s is %s, Grafana draws %s", c.id, k, m.Family, g.Targets[i].Expr)
			}
			if !strings.Contains(g.Targets[i].Legend, "{{usertag}}") {
				t.Errorf("%s: Grafana legend %q is not per usertag", c.id, g.Targets[i].Legend)
			}
		}
		// The override of the delay series.
		if len(g.FieldConfig.Overrides) != 1 || g.FieldConfig.Overrides[0].Matcher.Options != "/^ltdelay\\ .*/" || len(p.Overlays) != 1 {
			t.Fatalf("%s: overrides %+v, overlays %+v", c.id, g.FieldConfig.Overrides, p.Overlays)
		}
		want := map[string]string{"custom.drawStyle": `"line"`, "unit": `"s"`, "custom.axisPlacement": `"right"`, "custom.axisLabel": `"Delay"`}
		got := map[string]string{}
		for _, pr := range g.FieldConfig.Overrides[0].Properties {
			got[pr.ID] = string(pr.Value)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: Grafana override %s = %s, want %s", c.id, k, got[k], v)
			}
		}
		if _, has := got["min"]; !has || got["min"] != "" {
			t.Errorf("%s: the delay axis has automatic bounds in Grafana, got min %q", c.id, got["min"])
		}
		o := p.Overlays[0]
		if o.Part != p.Parts[1] || o.Draw != "line" || o.Axis != "right" || o.AxisLabel != "Delay" || o.Unit != "s" {
			t.Errorf("%s: overlay %+v", c.id, o)
		}
	}
	// The two panels are neighbours in Grafana's order.
	a, _ := ps.Panel("processing-limiter-normalized")
	b2, _ := ps.Panel("processing-limiter")
	if b2.Order != a.Order+10 {
		t.Errorf("order %d, %d", a.Order, b2.Order)
	}
	if _, ok := ps.Panel("processing-delay"); ok {
		t.Error("Grafana shows the delay only as the overlay: no panel of its own")
	}
}
