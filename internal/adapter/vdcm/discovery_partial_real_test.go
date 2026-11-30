package vdcm

import (
	"strings"
	"testing"
)

// TestRealCapturesDegradedVerdict pins, for every recorded device, what discovery reports and what the discovery_partial alarm
// is derived from (Inventory.Degraded / Faults, an internal note that is not part of this repository). Only 192.0.2.101 has a
// fault: LinearTranscodeServices answers 500, a device error that the BulkAlternates fallback covers only in part (no sw_ref,
// codec, profiles or backup policy of the processing services, and no redundancy groups). The DecodeServices 403 that every
// guest account gets is a warning and never a fault. A change that hides the 500, or raises on the 403, breaks this test.
func TestRealCapturesDegradedVerdict(t *testing.T) {
	cases := []struct {
		ip             string
		warnings       int
		faultPaths     []string // one fault per path, in order
		groupsComplete bool
	}{
		{"192.0.2.101", 2, []string{"/api/v2/LinearTranscodeServices"}, false},
		{"192.0.2.103", 1, nil, true},
		{"203.0.113.104", 1, nil, true},
		{"203.0.113.103", 1, nil, true},
		{"192.0.2.100", 0, nil, true},
	}
	for _, c := range cases {
		t.Run(c.ip, func(t *testing.T) {
			inv, _ := readInventory(t, c.ip)
			if len(inv.Warnings) != c.warnings {
				t.Errorf("%d warnings, want %d: %q", len(inv.Warnings), c.warnings, inv.Warnings)
			}
			if inv.Degraded() != (len(c.faultPaths) > 0) || len(inv.Faults) != len(c.faultPaths) {
				t.Fatalf("degraded=%v faults=%q, want paths %v", inv.Degraded(), inv.Faults, c.faultPaths)
			}
			for i, p := range c.faultPaths {
				if !strings.Contains(inv.Faults[i], p) || !strings.Contains(inv.Faults[i], "HTTP 500") {
					t.Errorf("fault %d is %q, want %s with HTTP 500", i, inv.Faults[i], p)
				}
			}
			for _, f := range inv.Faults {
				if strings.Contains(f, "DecodeServices") {
					t.Errorf("a 403 is a fault: %q", f)
				}
			}
			if inv.GroupsComplete != c.groupsComplete {
				t.Errorf("GroupsComplete=%v, want %v", inv.GroupsComplete, c.groupsComplete)
			}
		})
	}
}
