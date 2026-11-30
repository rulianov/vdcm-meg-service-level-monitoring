package alarm

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateCatalogueGolden = flag.Bool("update-catalogue-golden", false, "rewrite testdata/catalogue_v1_v2.golden")

const catalogueGolden = "testdata/catalogue_v1_v2.golden"

func svcWord(b bool) string {
	if b {
		return "SVC"
	}
	return "no"
}

// The classification of every (app, id) pair of the lab catalogue with v1 and v2 side by side, for the owner to
// review. Each alarm is classified as the device raises it: the app, id, name and the most severe severity the lab
// devices report. A row marked "*" differs between v1 and v2. Regenerate it with
//
//	go test ./internal/alarm -run TestCatalogueV2GoldenDiff -update-catalogue-golden
func TestCatalogueV2GoldenDiff(t *testing.T) {
	var b strings.Builder
	var changed, total, svcV1, svcV2, newSvc int
	var lines []string
	for _, p := range labCatalogue(t) {
		a := p.raw()
		v1 := classifyV1(a)
		v2, src := classifyV2(a)
		mark := " "
		if v1 != v2 {
			mark = "*"
			changed++
		}
		total++
		if v1.ServiceAffecting {
			svcV1++
		}
		if v2.ServiceAffecting {
			svcV2++
			if !v1.ServiceAffecting {
				newSvc++
			}
		}
		lines = append(lines, fmt.Sprintf("%s %-6s %5d  %-62s %-11s nb %d/%d | v1 %-10s %-8s %-3s | v2 %-10s %-8s %-3s  %s",
			mark, p.App, p.ID, truncate(p.Name, 62), p.Severity, p.NB, p.Devices,
			v1.Category, v1.Severity, svcWord(v1.ServiceAffecting), v2.Category, v2.Severity, svcWord(v2.ServiceAffecting), src))
	}
	fmt.Fprintf(&b, "# Catalogue v1 and v2, every (app, id) pair of reference/captures (docs/REDUNDANCY_DELTAS.md 4.1).\n")
	fmt.Fprintf(&b, "# Each alarm is classified as the device raises it (its most severe lab severity). '*' marks a difference.\n")
	fmt.Fprintf(&b, "# nb a/b: devices with the alarm enabled and northbound, of the devices that list it.\n")
	fmt.Fprintf(&b, "# %d pairs, %d differ; service-affecting: v1 %d, v2 %d (%d newly).\n", total, changed, svcV1, svcV2, newSvc)
	fmt.Fprintf(&b, "# columns: mark app id name lab-severity nb | v1 category severity svc | v2 category severity svc source\n")
	for _, l := range lines {
		b.WriteString(strings.TrimRight(l, " ") + "\n")
	}
	got := b.String()

	path := filepath.FromSlash(catalogueGolden)
	if *updateCatalogueGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-catalogue-golden)", err)
	}
	if string(want) != got {
		wl, gl := strings.Split(string(want), "\n"), strings.Split(got, "\n")
		for i := 0; i < len(wl) && i < len(gl); i++ {
			if wl[i] != gl[i] {
				t.Fatalf("golden differs at line %d (run with -update-catalogue-golden after reading the diff):\nwant %s\ngot  %s", i+1, wl[i], gl[i])
			}
		}
		t.Fatalf("golden differs in length: want %d lines, got %d", len(wl), len(gl))
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "~"
}
