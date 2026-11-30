package path

import (
	"reflect"
	"testing"

	"vdcm-monitor/internal/appsettings"
)

func TestProtectionLabPair(t *testing.T) {
	cases := []struct {
		name                          string
		g                             Graph
		failover, anyBackup, wantInfo bool
	}{
		{"main carries on its backup input, hot standby on main", labPair(true, true, true), true, true, true},
		{"main back on its main input, hot standby on its backup input", labPair(true, true, false), false, true, true},
		{"real failover: main out, backup leg carries", labPair(false, true, true), true, true, true},
		{"main leg alone on its main input", labPair(true, false, false), false, false, false},
		{"main leg alone on its backup input", labPair(true, false, true), true, true, true},
		{"nothing active", labPair(false, false, false), false, false, false},
	}
	for _, c := range cases {
		if got := Protected(c.g, appsettings.ProtectionFailover); got != c.failover {
			t.Errorf("%s: failover=%v, want %v", c.name, got, c.failover)
		}
		if got := Protected(c.g, ""); got != c.failover {
			t.Errorf("%s: the empty mode is the default (failover), got %v", c.name, got)
		}
		if got := Protected(c.g, appsettings.ProtectionAnyBackup); got != c.anyBackup {
			t.Errorf("%s: any_backup=%v, want %v", c.name, got, c.anyBackup)
		}
		if Protected(c.g, appsettings.ProtectionOff) {
			t.Errorf("%s: off never protects", c.name)
		}
	}
}

func TestProtectionReasonsNameTheCarryingHops(t *testing.T) {
	// Failover, main on its backup input: only MUX 01's backup input, not the hot standby.
	got := ProtectionReasons(labPair(true, true, true), appsettings.ProtectionFailover)
	if want := []ProtectionReason{{Kind: ReasonBackupInput, Stage: 0, Hop: 0, Input: 1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// Real failover: the backup-leg hop, and its inputs only if one is the backup input.
	got = ProtectionReasons(labPair(false, true, true), appsettings.ProtectionFailover)
	if want := []ProtectionReason{{Kind: ReasonBackupLeg, Stage: 0, Hop: 1, Input: -1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// any_backup lists every hop the old rule named.
	got = ProtectionReasons(labPair(true, true, true), appsettings.ProtectionAnyBackup)
	if want := []ProtectionReason{
		{Kind: ReasonBackupInput, Stage: 0, Hop: 0, Input: 1},
		{Kind: ReasonBackupLeg, Stage: 0, Hop: 1, Input: -1},
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestProtectionIsPerStage(t *testing.T) {
	// Stage 1 runs on its main hop with a hot standby; stage 2 has failed over to its backup hop. The hot
	// standby of stage 1 must not hide or cause anything: the second stage alone protects the service.
	g := Graph{Stages: []Stage{
		labPair(true, true, false).Stages[0],
		labPair(false, true, true).Stages[0],
	}}
	got := ProtectionReasons(g, appsettings.ProtectionFailover)
	if want := []ProtectionReason{{Kind: ReasonBackupLeg, Stage: 1, Hop: 1, Input: -1}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestProtectedJSONPathOffIsEmpty(t *testing.T) {
	if ProtectedJSONPath(appsettings.ProtectionOff) != "" {
		t.Fatal("mode off needs no query")
	}
	if ProtectedJSONPath("") != ProtectedJSONPath(appsettings.ProtectionFailover) || ProtectedJSONPath("nonsense") != ProtectedJSONPath(appsettings.ProtectionFailover) {
		t.Fatal("an unknown mode is the default")
	}
	if ProtectedJSONPath(appsettings.ProtectionAnyBackup) == ProtectedJSONPath(appsettings.ProtectionFailover) {
		t.Fatal("the modes have different rules")
	}
}

// SkipInputs: the groups decide whether a backup input is in use; only a hop on the backup leg of its stage counts.
func TestProtectionSkipInputs(t *testing.T) {
	skip := ProtectionOpts{SkipInputs: true}
	modes := []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup, appsettings.ProtectionOff}
	for _, mode := range modes {
		for _, g := range []Graph{labPair(true, true, true), labPair(true, false, true), labPair(false, true, true), labPair(false, true, false), aaGraph(labPair(true, true, true))} {
			full := ProtectionReasons(g, mode)
			if zero := ProtectionReasonsOpts(g, mode, ProtectionOpts{}); !reflect.DeepEqual(zero, full) {
				t.Fatalf("the zero options are ProtectionReasons: %+v vs %+v", zero, full)
			}
			var want []ProtectionReason
			for _, r := range full {
				if r.Kind == ReasonBackupLeg {
					want = append(want, r)
				}
			}
			if got := ProtectionReasonsOpts(g, mode, skip); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: SkipInputs gave %+v, want the backup-leg reasons %+v", mode, got, want)
			}
		}
	}
	// A backup input in use no longer protects; a failover to the backup leg still does.
	if got := ProtectionReasonsOpts(labPair(true, false, true), appsettings.ProtectionFailover, skip); len(got) != 0 {
		t.Errorf("a backup input is the groups' business: %+v", got)
	}
	if got := ProtectionReasonsOpts(labPair(false, true, false), appsettings.ProtectionFailover, skip); len(got) != 1 || got[0].Kind != ReasonBackupLeg {
		t.Errorf("a failover to the backup leg counts: %+v", got)
	}
}

func TestProtectedJSONPathOpts(t *testing.T) {
	skip := ProtectionOpts{SkipInputs: true}
	if ProtectedJSONPathOpts(appsettings.ProtectionOff, skip) != "" {
		t.Fatal("mode off needs no query")
	}
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if ProtectedJSONPathOpts(mode, ProtectionOpts{}) != ProtectedJSONPath(mode) {
			t.Errorf("%s: the zero options are the old path", mode)
		}
		if ProtectedJSONPathOpts(mode, skip) == ProtectedJSONPath(mode) {
			t.Errorf("%s: SkipInputs is another rule", mode)
		}
	}
}
