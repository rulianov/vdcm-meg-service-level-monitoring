package metrics

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/scrape"
)

// The CPU rows of the catalogue (host.cpu_util, cpu_busy, cpu_active, cpu_cores, load_cores) are tested against the
// real exposition of the lab hosts (reference/captures/*/metrics-9103.prom: 32 to 88 logical CPUs, the modes idle,
// iowait, irq, nice, softirq, steal, system and user) AS THE STORE HOLDS IT. The scrape reducer sums
// node_cpu_seconds_total over cpu before anything is written (internal/scrape/reduce.go), so the stored series are one
// per mode with no cpu label, plus the monitor's own gauge vdcm_host_cpu_count. The captures are therefore run through
// scrape.Parse and scrape.Reduce first; an expression that counts cpu labels (the first version of cpu_cores did, and
// read 1 on every device) finds nothing to count here and fails.
//
// No store is at hand in a unit test, so a small evaluator stands in for it. It understands exactly the shapes these
// rows produce (sum by (...) (rate(...)), max by (...) (max_over_time(...)), the quotient of two sums and a constant
// factor), reads the matchers out of the expression the catalogue built, and applies them to two scrapes of a host: the
// stored counters as captured, and the same counters 30 s later with increments that this test makes up from a known
// busy share per CPU. The expected values are computed from that busy share and from the capture's own list of CPUs
// (read from the raw file by a separate parser), never from the expression. What the evaluator cannot say is what a real
// store does with a counter reset or a gap: that is rate() and the window of the expression, pinned by the golden
// strings of TestExpressions.

type cpuSample struct {
	name   string
	labels map[string]string
	t1, t2 float64 // value at the first and at the second scrape
}

var promLine = regexp.MustCompile(`^node_cpu_seconds_total\{cpu="(\d+)",mode="(\w+)"\}\s+(\S+)$`)

// rawCPUs reads the CPU numbers of a capture with its own line parser (no share with the scrape package).
func rawCPUs(t *testing.T, path string) []int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("no capture: %v", err)
	}
	seen := map[int]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		if m := promLine.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			seen[n] = true
		}
	}
	var cpus []int
	for n := range seen {
		cpus = append(cpus, n)
	}
	sort.Ints(cpus)
	return cpus
}

// storedCPU returns what the store would hold of a capture: Parse, then Reduce, keeping the CPU series.
func storedCPU(t *testing.T, path string) []scrape.Sample {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("no capture: %v", err)
	}
	fams, _, err := scrape.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	var out []scrape.Sample
	for _, s := range scrape.Reduce(&scrape.Snapshot{Source: scrape.SourceHost, Families: fams}, "v-1") {
		if s.Name == "node_cpu_seconds_total" || s.Name == scrape.FamilyCPUCount {
			out = append(out, s)
		}
	}
	return out
}

// busyShare is the made-up truth of the second scrape: the share of the 30 s that CPU number i was not idle.
func busyShare(i int) float64 { return 0.05 + 0.9*float64(i%10)/9 }

// modeSplit is how a CPU's busy time divides over the modes. iowait is busy for Grafana (100 - idle); steal, irq and nice stay at zero.
var modeSplit = map[string]float64{"user": 0.6, "system": 0.25, "iowait": 0.1, "softirq": 0.05}

const scrapeGap = 30.0

// twoScrapes makes the second scrape of the stored series: each mode's counter grows by what all the CPUs together did
// in it (the sum of the CPUs' busy shares), the CPU count gauge stays.
func twoScrapes(stored []scrape.Sample, cpus []int) []cpuSample {
	var busy, idle float64
	for _, c := range cpus {
		busy += busyShare(c) * scrapeGap
		idle += (1 - busyShare(c)) * scrapeGap
	}
	var out []cpuSample
	for _, s := range stored {
		inc := 0.0
		if s.Name == "node_cpu_seconds_total" {
			if s.Labels["mode"] == "idle" {
				inc = idle
			} else {
				inc = busy * modeSplit[s.Labels["mode"]]
			}
		}
		out = append(out, cpuSample{name: s.Name, labels: s.Labels, t1: s.Value, t2: s.Value + inc})
	}
	return out
}

var (
	reSumRate   = regexp.MustCompile(`^sum by \(([^)]*)\) \(rate\((\w+)\{([^}]*)\}\[(\d+)s\]\)\)$`)
	reMaxOver   = regexp.MustCompile(`^max by \(([^)]*)\) \(max_over_time\((\w+)\{([^}]*)\}\[(\d+)s\]\)\)$`)
	reQuotient  = regexp.MustCompile(`^(sum by \([^)]*\) \(rate\(\w+\{[^}]*\}\[\d+s\]\)\)) / \((sum by \([^)]*\) \(rate\(\w+\{[^}]*\}\[\d+s\]\)\)) > 0\)$`)
	reScaled    = regexp.MustCompile(`^\((.*)\) \* ([0-9.e+-]+)$`)
	reMatcherOp = regexp.MustCompile(`^(\w+)(=|!=)"(.*)"$`)
)

// group is one result series of the evaluator: its label values by the by-clause and its number.
type group struct {
	labels map[string]string
	value  float64
}

func matches(l map[string]string, matchers string) bool {
	for _, part := range strings.Split(matchers, ",") {
		m := reMatcherOp.FindStringSubmatch(part)
		if m == nil {
			panic("matcher " + part)
		}
		if (l[m[1]] == m[3]) != (m[2] == "=") {
			return false
		}
	}
	return true
}

func byKey(l map[string]string, by string) (string, map[string]string) {
	out := map[string]string{}
	var key []string
	if by != "" {
		for _, name := range strings.Split(by, ",") {
			out[name] = l[name]
			key = append(key, l[name])
		}
	}
	return strings.Join(key, "\x00"), out
}

// evalExpr evaluates the expression of a CPU row over the two scrapes. A selector that matches nothing gives no result.
func evalExpr(expr string, samples []cpuSample) []group {
	if m := reScaled.FindStringSubmatch(expr); m != nil {
		f, _ := strconv.ParseFloat(m[2], 64)
		gs := evalExpr(m[1], samples)
		for i := range gs {
			gs[i].value *= f
		}
		return gs
	}
	if m := reQuotient.FindStringSubmatch(expr); m != nil {
		num, den := evalExpr(m[1], samples), evalExpr(m[2], samples)
		var out []group
		for _, n := range num {
			for _, d := range den {
				if d.value > 0 && fmt.Sprint(n.labels) == fmt.Sprint(d.labels) {
					out = append(out, group{n.labels, n.value / d.value})
				}
			}
		}
		return out
	}
	gauge := false
	m := reSumRate.FindStringSubmatch(expr)
	if m == nil {
		m, gauge = reMaxOver.FindStringSubmatch(expr), true
	}
	if m == nil {
		panic("the evaluator does not know " + expr)
	}
	by, fam, matchers := m[1], m[2], m[3]
	acc := map[string]*group{}
	var order []string
	for _, s := range samples {
		if s.name != fam || !matches(s.labels, matchers) {
			continue
		}
		k, l := byKey(s.labels, by)
		g := acc[k]
		if g == nil {
			g = &group{labels: l, value: math.Inf(-1)}
			if !gauge {
				g.value = 0
			}
			acc[k] = g
			order = append(order, k)
		}
		if gauge {
			g.value = math.Max(g.value, s.t2)
		} else {
			g.value += (s.t2 - s.t1) / scrapeGap // an ideal rate: no extrapolation, no counter reset
		}
	}
	var out []group
	for _, k := range order {
		out = append(out, *acc[k])
	}
	return out
}

func cpuExpr(t *testing.T, key string) string {
	t.Helper()
	return metric(t, key).Expr("v-1", nil, 30*time.Second, false)
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9*math.Max(1, math.Abs(b)) }

func TestCPURowsAgainstTheLabCaptures(t *testing.T) {
	files, _ := filepath.Glob("../../reference/captures/*/metrics-9103.prom")
	if len(files) == 0 {
		t.Skip("no captures")
	}
	for _, f := range files {
		host := filepath.Base(filepath.Dir(f))
		t.Run(host, func(t *testing.T) {
			cpus := rawCPUs(t, f)
			if len(cpus) == 0 {
				t.Skip("no CPU counters in the capture")
			}
			stored := storedCPU(t, f)
			// The stored shape: one series per mode and no cpu label, one count gauge.
			for _, s := range stored {
				if _, has := s.Labels["cpu"]; has {
					t.Fatalf("the store holds a cpu label: %v", s.Labels)
				}
			}
			samples := twoScrapes(stored, cpus)
			// The expected values come from the made-up busy shares and from the capture's list of CPUs.
			var busy float64
			byMode := map[string]float64{}
			for _, c := range cpus {
				busy += busyShare(c)
				for mode, share := range modeSplit {
					byMode[mode] += busyShare(c) * share
				}
			}
			cores := float64(len(cpus))
			one := func(key string) float64 {
				t.Helper()
				gs := evalExpr(cpuExpr(t, key), samples)
				if len(gs) != 1 {
					t.Fatalf("%s: %d series, want 1: %v", key, len(gs), gs)
				}
				return gs[0].value
			}
			if got := one("host.cpu_busy"); !near(got, busy) {
				t.Errorf("cores in use = %v, want %v", got, busy)
			}
			if got := one("host.cpu_cores"); got != cores || got <= 1 {
				t.Errorf("cores = %v, the capture has %v CPUs", got, cores)
			}
			if got := one("host.load_cores"); got != cores {
				t.Errorf("load reference cores = %v, want %v", got, cores)
			}
			if got, want := one("host.cpu_util"), 100*busy/cores; !near(got, want) {
				t.Errorf("CPU load = %v %%, want %v %%", got, want)
			}
			// The split by mode: one series per busy mode, none for idle, and they add up to the cores in use.
			active := evalExpr(cpuExpr(t, "host.cpu_active"), samples)
			sum := 0.0
			for _, g := range active {
				mode := g.labels["mode"]
				if mode == "idle" {
					t.Error("idle is in the busy split")
				}
				if want := byMode[mode]; !near(g.value, want) {
					t.Errorf("mode %s = %v cores, want %v", mode, g.value, want)
				}
				sum += g.value
			}
			if !near(sum, busy) {
				t.Errorf("the modes add up to %v cores, the total is %v", sum, busy)
			}
			if len(active) != 7 {
				t.Errorf("%d busy modes, the device exports 7 besides idle", len(active))
			}
			if busy > cores {
				t.Errorf("made-up data is wrong: %v of %v", busy, cores)
			}
		})
	}
}

// The lab devices differ in size; the core count is the number of CPUs of the capture each time, as stored.
func TestCPUCoreCountsDifferBetweenCaptures(t *testing.T) {
	files, _ := filepath.Glob("../../reference/captures/*/metrics-9103.prom")
	sizes := map[int]bool{}
	for _, f := range files {
		cpus := rawCPUs(t, f)
		if len(cpus) == 0 {
			continue
		}
		g := evalExpr(cpuExpr(t, "host.cpu_cores"), twoScrapes(storedCPU(t, f), cpus))
		if len(g) != 1 || int(g[0].value) != len(cpus) {
			t.Errorf("%s: %v for %d CPUs", f, g, len(cpus))
		}
		sizes[len(cpus)] = true
	}
	if len(files) > 1 && len(sizes) < 2 {
		t.Errorf("the lab captures should have different core counts, got %v", sizes)
	}
}

// Data written before the count gauge existed has no vdcm_host_cpu_count series: the core count is then unknown (no
// result), never 1, while the load, the busy cores and the split still work. This is also what a device with no host
// series at all gives: nothing.
func TestCPURowsWithoutTheCountGaugeAndWithoutData(t *testing.T) {
	f := "../../reference/captures/192.0.2.103/metrics-9103.prom"
	cpus := rawCPUs(t, f)
	var old []scrape.Sample
	for _, s := range storedCPU(t, f) {
		if s.Name != scrape.FamilyCPUCount {
			old = append(old, s)
		}
	}
	samples := twoScrapes(old, cpus)
	for _, key := range []string{"host.cpu_cores", "host.load_cores"} {
		if got := evalExpr(cpuExpr(t, key), samples); len(got) != 0 {
			t.Errorf("%s without the gauge: %v, want no series (unknown), not a count", key, got)
		}
	}
	if got := evalExpr(cpuExpr(t, "host.cpu_util"), samples); len(got) != 1 || got[0].value <= 0 || got[0].value > 100 {
		t.Errorf("CPU load without the gauge: %v", got)
	}
	for _, key := range []string{"host.cpu_util", "host.cpu_busy", "host.cpu_active", "host.cpu_cores", "host.load_cores"} {
		if got := evalExpr(cpuExpr(t, key), nil); len(got) != 0 {
			t.Errorf("%s: %v without any series", key, got)
		}
	}
}

// The first version counted cpu labels in the store; the stored series have none. This pins that the reducer is what
// carries the count: a capture's stored shape has exactly one count gauge, equal to the number of cpu labels.
func TestReducerStoresTheCPUCountOncePerHost(t *testing.T) {
	files, _ := filepath.Glob("../../reference/captures/*/metrics-9103.prom")
	for _, f := range files {
		cpus := rawCPUs(t, f)
		var counts []float64
		for _, s := range storedCPU(t, f) {
			if s.Name == scrape.FamilyCPUCount {
				counts = append(counts, s.Value)
				if len(s.Labels) != 2 || s.Labels["vdcm_id"] != "v-1" || s.Labels["source"] != "host" {
					t.Errorf("%s: count labels %v", f, s.Labels)
				}
			}
		}
		if len(cpus) > 0 && (len(counts) != 1 || int(counts[0]) != len(cpus)) {
			t.Errorf("%s: stored counts %v for %d CPUs", f, counts, len(cpus))
		}
	}
}
