//go:build load

package load

import (
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/scrape"
)

// TestScrapeCost measures what one scrape of each reference capture costs the collector (parse, reduce to the kept
// series, extract the facts the engine reads) and how many samples it adds to the time-series store, and scales it to
// the S-LOAD fleet. It reads reference/captures only.
func TestScrapeCost(t *testing.T) {
	devices := []string{"192.0.2.103", "203.0.113.104", "192.0.2.101", "203.0.113.103", "192.0.2.100"}
	type row struct {
		ip, port             string
		src                  scrape.Source
		bytes, series, kept  int
		parse, reduce, facts time.Duration
	}
	var rows []row
	for _, ip := range devices {
		for _, p := range []struct {
			port string
			src  scrape.Source
		}{{"9123", scrape.SourceService}, {"9103", scrape.SourceHost}} {
			b, err := os.ReadFile("../../reference/captures/" + ip + "/metrics-" + p.port + ".prom")
			if err != nil {
				t.Skipf("capture not available: %v", err)
			}
			const reps = 20
			var r row
			r.ip, r.port, r.src, r.bytes = ip, p.port, p.src, len(b)
			var snap *scrape.Snapshot
			for i := 0; i < reps; i++ {
				t0 := time.Now()
				fams, _, err := scrape.Parse(b)
				if err != nil {
					t.Fatal(err)
				}
				r.parse += time.Since(t0)
				snap = &scrape.Snapshot{Source: p.src, Families: fams, Bytes: len(b), ScrapedAt: time.Now()}
				t1 := time.Now()
				kept := scrape.Reduce(snap, "00000000-0000-0000-0000-000000000001")
				r.reduce += time.Since(t1)
				r.kept = len(kept)
				t2 := time.Now()
				_ = scrape.Extract(snap)
				r.facts += time.Since(t2)
			}
			for _, f := range snap.Families {
				r.series += len(f.Samples)
			}
			r.parse, r.reduce, r.facts = r.parse/reps, r.reduce/reps, r.facts/reps
			rows = append(rows, r)
			t.Logf("%-14s :%s  %6.0f KB  %5d series  %5d kept   parse %-8v reduce %-8v extract %-8v", ip, p.port, float64(r.bytes)/1024, r.series, r.kept,
				r.parse.Round(10*time.Microsecond), r.reduce.Round(10*time.Microsecond), r.facts.Round(10*time.Microsecond))
		}
	}
	var svcKept, hostKept int
	var svcCPU, hostCPU time.Duration
	for _, r := range rows {
		c := r.parse + r.reduce + r.facts
		if r.src == scrape.SourceService {
			svcKept, svcCPU = svcKept+r.kept, svcCPU+c
		} else {
			hostKept, hostCPU = hostKept+r.kept, hostCPU+c
		}
	}
	n := len(devices)
	t.Logf("mean of the %d captures: service %d kept series, %v cpu per scrape; host %d kept series, %v cpu per scrape", n, svcKept/n,
		(svcCPU / time.Duration(n)).Round(10*time.Microsecond), hostKept/n, (hostCPU / time.Duration(n)).Round(10*time.Microsecond))
	t.Logf("scrape intervals: service %v, host %v", scrape.ServiceInterval, scrape.HostInterval)
}
