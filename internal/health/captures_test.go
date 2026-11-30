package health

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"vdcm-monitor/internal/scrape"
)

// capturesDir holds the real scrapes of the five lab vDCMs (reference/captures).
const capturesDir = "../../reference/captures"

// labDevices are the five lab hosts by management address.
var labDevices = []string{"192.0.2.100", "192.0.2.101", "192.0.2.103", "203.0.113.103", "203.0.113.104"}

// referenceHost is the host the task names: bond0 with two active members,
// enp1s0f1 down, 26 process groups.
const referenceHost = "192.0.2.101"

// labSamples reads a real host scrape and reduces it the way the scrape loop
// does before it reaches a sink, or skips the test when the capture is absent.
func labSamples(t testing.TB, ip string) []scrape.Sample {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(capturesDir, ip, "metrics-9103.prom"))
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}
	fams, skipped, err := scrape.Parse(body)
	if err != nil || skipped != 0 {
		t.Fatalf("parse %s: %v (skipped %d)", ip, err, skipped)
	}
	return scrape.Reduce(&scrape.Snapshot{Source: scrape.SourceHost, Families: fams}, "lab-"+ip)
}

// t0 is an arbitrary scrape time; captures carry their own node_time_seconds.
var t0 = time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC)

func labSnapshot(t testing.TB, ip string) Snapshot {
	t.Helper()
	snap, _, ok := BuildHost(labSamples(t, ip), t0, nil)
	if !ok {
		t.Fatalf("%s: no host metrics in the capture", ip)
	}
	return snap
}
