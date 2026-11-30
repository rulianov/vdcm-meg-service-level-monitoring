package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/metrics/familygen"
	"vdcm-monitor/internal/scrape"
)

func TestFamiliesParse(t *testing.T) {
	fs := Families()
	if len(fs.List) < 200 {
		t.Fatalf("only %d families", len(fs.List))
	}
	if _, err := ParseFamilies([]byte("families:\n  - {name: x_total, type: counter, dashboards: [a], retention: stored}\n")); err == nil {
		t.Error("a typed family without a source was accepted")
	}
	if _, err := ParseFamilies([]byte("families:\n  - {name: x, type: unknown, dashboards: [a], retention: stored}\n")); err == nil {
		t.Error("an unknown family without a reason was accepted")
	}
	if _, err := ParseFamilies([]byte("families:\n  - {name: x, type: gauge, sources: [svc], dashboards: [a], retention: dropped}\n")); err == nil {
		t.Error("a dropped family without a reason was accepted")
	}
	for _, x := range fs.List {
		if x.Retention == familygen.Dropped && scrape.DropRule(x.Name) == "" {
			t.Errorf("%s: the inventory says dropped, the reducer stores it", x.Name)
		}
		if x.Retention == familygen.Stored && scrape.DropRule(x.Name) != "" {
			t.Errorf("%s: the inventory says stored, the reducer drops it", x.Name)
		}
	}
}

// The committed inventory is what the generator writes from the Grafana dashboards and the captures today.
func TestFamiliesAreCurrent(t *testing.T) {
	b, err := familygen.Generate(familygen.Options{Root: filepath.Join("..", ".."), DropRule: scrape.DropRule})
	if err != nil {
		t.Skipf("no reference data: %v", err)
	}
	if string(b) != string(familiesYAML) {
		t.Fatal("families.yaml is out of date: run go generate ./internal/metrics")
	}
}

// grafanaFamilies reads every family the dashboards chart, on its own (not through the generator).
func grafanaFamilies(t *testing.T) map[string]bool {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "reference", "grafana-dashboards", "*.json"))
	if len(files) == 0 {
		t.Skip("no Grafana reference")
	}
	sel := regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*\{`)
	bare := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	out := map[string]bool{}
	var walk func(ps []gfPanel)
	walk = func(ps []gfPanel) {
		for _, p := range ps {
			walk(p.Panels)
			for _, tg := range p.Targets {
				for _, m := range sel.FindAllStringSubmatch(tg.Expr, -1) {
					out[m[1]] = true
				}
				if e := strings.TrimSpace(tg.Expr); bare.MatchString(e) {
					out[e] = true
				}
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Panels []gfPanel `json:"panels"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		walk(d.Panels)
	}
	return out
}

// Every family a Grafana dashboard charts is accounted for: a built-in catalogue row reads it, or the inventory offers
// it, or the inventory says why a custom metric cannot (not in a capture yet, an alarm family, a type that is not
// supported), or the reducer drops it and the inventory says so. Nothing in the dashboards is silently missing.
func TestEveryGrafanaFamilyIsAccountedFor(t *testing.T) {
	fs, cat := Families(), Default()
	inCat := map[string]bool{}
	for _, m := range cat.Metrics() {
		for _, f := range []string{m.Family, m.Denominator, m.Fallback} {
			if f != "" {
				inCat[f] = true
			}
		}
	}
	graf := grafanaFamilies(t)
	var missing []string
	counts := map[string]int{}
	for n := range graf {
		f, ok := fs.Lookup(n)
		switch {
		case !ok:
			missing = append(missing, n)
		case f.Retention == familygen.Dropped && f.Reason == "":
			t.Errorf("%s: dropped without a reason", n)
		case f.Unavailable == "":
			counts["offered"]++
		case f.Unavailable != "":
			counts["not offered"]++
		}
		if inCat[n] {
			counts["built in"]++
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("Grafana families that are not in the inventory: %v", missing)
	}
	for _, f := range fs.List {
		if !graf[f.Name] {
			t.Errorf("%s is in the inventory but in no dashboard", f.Name)
		}
	}
	if len(graf) < 240 {
		t.Errorf("only %d families found in the dashboards", len(graf))
	}
	t.Logf("%d Grafana families: %v", len(graf), counts)
}

// A family a built-in row reads has, in the inventory, the type the row assumes (a gauge row a gauge, a counter or a
// ratio row counters), and a family the reducer drops is read by no built-in row.
func TestBuiltInRowsAgreeWithTheInventory(t *testing.T) {
	fs := Families()
	// Rows that read a family differently from the type its exporter declares, on purpose: the exporter's TYPE line is
	// wrong for what the value is (an uptime that is a gauge of seconds, a log-line total that grows, process times that
	// are counters in effect). The operators' dashboards read them the way the catalogue does.
	declaredWrong := map[string]bool{
		"srt.uptime": true, "zixi.up_time": true, "host.log_rate": true, "process.cpu_user": true, "process.cpu_system": true,
		"smpte2022.max_frame_interval": true,
	}
	for _, m := range Default().Metrics() {
		for _, name := range []string{m.Family, m.Denominator, m.Fallback} {
			f, ok := fs.Lookup(name)
			if !ok {
				continue // a family no dashboard charts
			}
			switch {
			case declaredWrong[m.Key]:
			case f.Type == "unknown" || f.Type == "untyped" || f.Type == "summary":
			case m.Kind == KindGauge && f.Type != "gauge":
				t.Errorf("%s reads %s as a gauge, the capture says %s", m.Key, name, f.Type)
			case m.Kind != KindGauge && f.Type != "counter":
				t.Errorf("%s reads %s as a counter, the capture says %s", m.Key, name, f.Type)
			}
			if f.Retention == familygen.Dropped {
				t.Errorf("%s reads %s, which the reducer drops", m.Key, name)
			}
		}
	}
}
