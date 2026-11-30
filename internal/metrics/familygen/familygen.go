// Package familygen builds the family inventory (internal/metrics/families.yaml) from the data the project holds
// today: the Grafana dashboards in reference/grafana-dashboards (which families operators chart, and how) and the
// two captures of a device's endpoints (reference/vdcm-app-metrics-9103: the host endpoint, reference/service-metrics-9123.html:
// the application endpoint), which say what type a family is and which labels it carries. It only reads those files.
//
// The inventory serves nothing by itself. The admin page offers its families when a custom metric is defined, and
// internal/metrics checks a custom metric against it (the family exists, its type is known, the labels belong to it).
// A family that is in a dashboard but not in a capture has no known type: it is listed as not available yet.
//
// Regenerate with `go generate ./internal/metrics` (tools/metric-inventory); a test regenerates and compares.
package familygen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Family is one row of families.yaml.
type Family struct {
	Name string `yaml:"name"`
	// Type is the Prometheus type in the capture: gauge or counter (the two a custom metric can use), summary,
	// histogram or untyped (listed, not supported), unknown (not in a capture).
	Type string `yaml:"type"`
	// Sources are the endpoints that export it: svc (application, scraped every 15 s) and/or host (30 s).
	Sources []string `yaml:"sources,omitempty"`
	// Labels are the label names its series carry in the captures, and those the dashboards select or name for it.
	Labels []string `yaml:"labels,omitempty"`
	// Unit is the Grafana unit of the panels that draw it, as Grafana names it (bps, percent, s ...).
	Unit string `yaml:"unit,omitempty"`
	// Draw (counters) is how the dashboards draw it: events (the per-step delta) or rate.
	Draw       string   `yaml:"draw,omitempty"`
	Dashboards []string `yaml:"dashboards"`
	// Retention says what the scrape reducer does with it: stored, or dropped (Reason names the drop-list entry).
	Retention string `yaml:"retention"`
	Reason    string `yaml:"reason,omitempty"`
	// Join is the suggested way a series is tied to a block: ts, ts_service, usertag, group or vdcm.
	Join string `yaml:"join,omitempty"`
	// Unavailable says why a custom metric cannot use the family (empty: it can).
	Unavailable string `yaml:"unavailable,omitempty"`
}

// Retention values.
const (
	Stored  = "stored"
	Dropped = "dropped"
)

// Options say where the data is and how the scrape reducer treats a name.
type Options struct {
	// Root is the project root (the folder that holds reference/).
	Root string
	// DropRule returns the drop-list entry a family name matches, or "" when the reducer stores it.
	DropRule func(name string) string
}

var alarmFamilies = map[string]bool{"alarms_active_gauge": true, "alarm_history_total": true}

var (
	selectorRE = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*\{([^}]*)\}`)
	matcherRE  = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*(?:=~|!~|!=|=)\s*"`)
	legendRE   = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
	bareRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type gfPanel struct {
	Type        string    `json:"type"`
	Panels      []gfPanel `json:"panels"`
	FieldConfig struct {
		Defaults struct {
			Unit string `json:"unit"`
		} `json:"defaults"`
	} `json:"fieldConfig"`
	Targets []struct {
		Expr   string `json:"expr"`
		Legend string `json:"legendFormat"`
	} `json:"targets"`
}

type usage struct {
	dashboards map[string]bool
	units      map[string]int
	labels     map[string]bool // label names the dashboards' selectors and legends name for it
	delta      bool
	rate       bool
}

// Generate returns the content of families.yaml.
func Generate(o Options) ([]byte, error) {
	use, err := readDashboards(filepath.Join(o.Root, "reference", "grafana-dashboards"))
	if err != nil {
		return nil, err
	}
	caps := map[string]*capture{}
	for _, c := range []struct{ file, src string }{
		{"vdcm-app-metrics-9103", "host"},
		{"service-metrics-9123.html", "svc"},
	} {
		b, err := os.ReadFile(filepath.Join(o.Root, "reference", c.file))
		if err != nil {
			return nil, err
		}
		readCapture(b, c.src, caps)
	}

	names := make([]string, 0, len(use))
	for n := range use {
		names = append(names, n)
	}
	sort.Strings(names)
	var rows []Family
	for _, n := range names {
		u := use[n]
		f := Family{Name: n, Dashboards: sortedKeys(u.dashboards), Retention: Stored}
		if rule := o.DropRule(n); rule != "" {
			f.Retention, f.Reason = Dropped, "matches the drop list entry "+rule
		}
		f.Unit = commonUnit(u.units)
		c := caps[n]
		f.Type = typeOf(n, caps)
		labels := map[string]bool{}
		for l := range u.labels {
			labels[l] = true
		}
		if c != nil {
			f.Sources = sortedKeys(c.sources)
			for l := range c.labels {
				labels[l] = true
			}
		}
		f.Labels = sortedKeys(labels)
		if f.Type == "counter" {
			switch {
			case u.delta && !u.rate:
				f.Draw = "events"
			case u.rate && !u.delta:
				f.Draw = "rate"
			}
		}
		if len(f.Labels) > 0 {
			f.Join = suggestJoin(f.Labels)
		}
		f.Unavailable = unavailable(f)
		rows = append(rows, f)
	}
	return render(rows), nil
}

// readDashboards collects, for every family in a panel query, the dashboards that use it, the unit of the panels, and
// whether a time-series panel draws it as the per-step delta or as a rate (as grafana_test.go reads them).
func readDashboards(dir string) (map[string]*usage, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no Grafana dashboards in %s: %v", dir, err)
	}
	sort.Strings(files)
	use := map[string]*usage{}
	at := func(n string) *usage {
		if use[n] == nil {
			use[n] = &usage{dashboards: map[string]bool{}, units: map[string]int{}, labels: map[string]bool{}}
		}
		return use[n]
	}
	var walk func(ps []gfPanel, dash string)
	walk = func(ps []gfPanel, dash string) {
		for _, p := range ps {
			walk(p.Panels, dash)
			for _, t := range p.Targets {
				e := strings.TrimSpace(t.Expr)
				var fams []string
				sel := map[string][]string{} // family -> label names in its selectors
				for _, m := range selectorRE.FindAllStringSubmatch(e, -1) {
					fams = append(fams, m[1])
					for _, l := range matcherRE.FindAllStringSubmatch(m[2], -1) {
						sel[m[1]] = append(sel[m[1]], l[1])
					}
				}
				if len(fams) == 0 && bareRE.MatchString(e) {
					fams = append(fams, e) // a panel whose query is just the family name
				}
				if len(fams) == 1 { // a legend names the labels of the one family the query reads
					for _, l := range legendRE.FindAllStringSubmatch(t.Legend, -1) {
						sel[fams[0]] = append(sel[fams[0]], l[1])
					}
				}
				isDelta := strings.Contains(e, "clamp_min") && (strings.Contains(e, "offset $__interval") || strings.Contains(e, "last_over_time"))
				isRate := !isDelta && (strings.Contains(e, "rate(") || strings.Contains(e, "deriv("))
				for _, n := range fams {
					u := at(n)
					u.dashboards[dash] = true
					for _, l := range sel[n] {
						if !scrapeLabels[l] {
							u.labels[l] = true
						}
					}
					if unit := p.FieldConfig.Defaults.Unit; unit != "" && unit != "none" {
						u.units[unit]++
					}
					if p.Type == "timeseries" || p.Type == "graph" { // pies total over the range: not how a series is drawn
						u.delta = u.delta || isDelta
						u.rate = u.rate || isRate
					}
				}
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var d struct {
			Panels []gfPanel `json:"panels"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		dash := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "vn-linear-"), "-consul.json")
		walk(d.Panels, dash)
	}
	return use, nil
}

// scrapeLabels are labels Prometheus adds to every series; they say nothing about a family.
var scrapeLabels = map[string]bool{"job": true, "instance": true, "__name__": true}

func commonUnit(units map[string]int) string {
	best, n := "", 0
	for u, c := range units {
		if c > n || c == n && u < best {
			best, n = u, c
		}
	}
	return best
}

type capture struct {
	typ     string
	sources map[string]bool
	labels  map[string]bool
}

var (
	sampleRE = regexp.MustCompile(`^([A-Za-z_:][A-Za-z0-9_:]*)(\{(.*)\})?\s`)
	labelRE  = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)="`)
)

// readCapture reads a Prometheus text exposition: the # TYPE lines and the names and label names of the samples.
func readCapture(b []byte, src string, into map[string]*capture) {
	at := func(n string) *capture {
		if into[n] == nil {
			into[n] = &capture{sources: map[string]bool{}, labels: map[string]bool{}}
		}
		return into[n]
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
		case strings.HasPrefix(line, "# TYPE "):
			f := strings.Fields(line)
			if len(f) >= 4 {
				c := at(f[2])
				c.typ = f[3]
				c.sources[src] = true
			}
		case line[0] == '#':
		default:
			m := sampleRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			c := at(m[1])
			c.sources[src] = true
			for _, l := range labelRE.FindAllStringSubmatch(m[3], -1) {
				c.labels[l[1]] = true
			}
		}
	}
}

// typeOf is the capture's type of a family. A name that has samples but no TYPE line, and ends in _sum, _count or
// _bucket after a summary or histogram, is a part of that one.
func typeOf(name string, caps map[string]*capture) string {
	if c := caps[name]; c != nil && c.typ != "" {
		return c.typ
	}
	for _, suf := range []string{"_sum", "_count", "_bucket"} {
		if base, ok := strings.CutSuffix(name, suf); ok {
			if c := caps[base]; c != nil && (c.typ == "summary" || c.typ == "histogram") {
				return c.typ
			}
		}
	}
	return "unknown"
}

// deviceLabels are the labels of a series that identify the device, a TS or a service (the metric catalogue joins on
// them) or the monitor's own: a custom metric never returns them.
var deviceLabels = map[string]bool{
	"host_id": true, "channel_id": true, "TS_filter": true, "TS": true, "service_id": true, "usertag": true, "group_id": true,
}

// DeviceLabel reports whether a label identifies a device, TS or service rather than describing the series.
func DeviceLabel(l string) bool { return deviceLabels[l] }

func suggestJoin(labels []string) string {
	has := map[string]bool{}
	for _, l := range labels {
		has[l] = true
	}
	switch {
	case has["TS"] && has["service_id"]:
		return "ts_service"
	case has["TS"]:
		return "ts"
	case has["usertag"]:
		return "usertag"
	case has["group_id"]:
		return "group"
	}
	return "vdcm"
}

func unavailable(f Family) string {
	switch {
	case alarmFamilies[f.Name]:
		return "alarms have their own pages"
	case f.Type == "unknown":
		return "not in the captures yet, so its type is not known"
	case f.Type != "gauge" && f.Type != "counter":
		return "its type (" + f.Type + ") is not supported"
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var plainRE = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

func scalar(s string) string {
	if plainRE.MatchString(s) && !strings.EqualFold(s, "true") && !strings.EqualFold(s, "false") && !strings.EqualFold(s, "null") {
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return s
		}
	}
	return strconv.Quote(s)
}

func list(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = scalar(x)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func render(rows []Family) []byte {
	var b bytes.Buffer
	b.WriteString(`# The family inventory (internal/metrics/families.go): every family the Grafana dashboards chart, with what the
# captures of a device say about it. GENERATED by tools/metric-inventory (go generate ./internal/metrics) from
# reference/grafana-dashboards, reference/vdcm-app-metrics-9103 and reference/service-metrics-9123.html: do not edit by hand.
#
#   type         gauge | counter (a custom metric can use these), summary | histogram | untyped, or unknown (not in a capture)
#   sources      svc (application endpoint, 15 s) and/or host (30 s)
#   labels       label names the series carry in the captures
#   unit         the Grafana unit of the panels that draw it
#   draw         counters: how the dashboards draw it, events (per-step delta) or rate
#   dashboards   the Grafana dashboards that chart it
#   retention    stored, or dropped by the scrape reducer (internal/scrape/reduce.go); a dropped family is stored again
#                while a custom metric uses it
#   join         suggested: ts, ts_service, usertag, group or vdcm, from the labels
#   unavailable  why a custom metric cannot use it (empty: it can)
families:
`)
	for _, f := range rows {
		parts := []string{"name: " + scalar(f.Name), "type: " + f.Type}
		if len(f.Sources) > 0 {
			parts = append(parts, "sources: "+list(f.Sources))
		}
		if len(f.Labels) > 0 {
			parts = append(parts, "labels: "+list(f.Labels))
		}
		if f.Unit != "" {
			parts = append(parts, "unit: "+scalar(f.Unit))
		}
		if f.Draw != "" {
			parts = append(parts, "draw: "+f.Draw)
		}
		parts = append(parts, "dashboards: "+list(f.Dashboards), "retention: "+f.Retention)
		if f.Reason != "" {
			parts = append(parts, "reason: "+strconv.Quote(f.Reason))
		}
		if f.Join != "" {
			parts = append(parts, "join: "+f.Join)
		}
		if f.Unavailable != "" {
			parts = append(parts, "unavailable: "+strconv.Quote(f.Unavailable))
		}
		b.WriteString("  - {" + strings.Join(parts, ", ") + "}\n")
	}
	return b.Bytes()
}
