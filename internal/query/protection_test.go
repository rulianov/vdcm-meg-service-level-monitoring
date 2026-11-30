package query

import (
	"fmt"
	"reflect"
	"testing"

	"vdcm-monitor/internal/appsettings"
)

// labGraph is the shape of the lab's service "HD MPEG4 02": MUX 01 (main leg) and MUX 02 (backup leg, hot
// standby) keep their inputs opposite on purpose. mainActive/backupActive say which leg is active; muxInBackup
// says whether MUX 01 is on its backup input (MUX 02 then uses its main input, and vice versa).
func labGraph(mainActive, backupActive, mux01OnBackup bool) string {
	return fmt.Sprintf(`{"stages":[{"hops":[
	  {"leg":"main","active":%t,"vdcm":{"name":"MUX 01"},"inputs":[
	    {"role":"main","active":%t,"entity":{"label":"IN 233.32.1.8:50000"}},
	    {"role":"backup","active":%t,"entity":{"label":"IN 233.33.1.2:50000"}}]},
	  {"leg":"backup","active":%t,"vdcm":{"name":"MUX 02"},"inputs":[
	    {"role":"main","active":%t,"entity":{"label":"IN 233.32.1.8:50000"}},
	    {"role":"backup","active":%t,"entity":{"label":"IN 233.33.1.2:50000"}}]}]}]}`,
		mainActive, mainActive && !mux01OnBackup, mainActive && mux01OnBackup,
		backupActive, backupActive && mux01OnBackup, backupActive && !mux01OnBackup)
}

func TestNotesOfGraphFailoverNamesTheCarryingBackup(t *testing.T) {
	// Main leg carries, but on its backup input: that is the protection in use. The hot standby is not mentioned.
	want := []string{"MUX 01 takes its backup input IN 233.33.1.2:50000"}
	if got := notesOfGraph([]byte(labGraph(true, true, true)), appsettings.ProtectionFailover); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// The main leg is back on its main input; the hot standby now sits on its backup input, by design: nothing to explain.
	if got := notesOfGraph([]byte(labGraph(true, true, false)), appsettings.ProtectionFailover); len(got) != 0 {
		t.Fatalf("a hot standby explains nothing, got %q", got)
	}
	// A real failover: the main hop is out, the backup leg carries.
	want = []string{"MUX 02 is the backup leg and it is active"}
	if got := notesOfGraph([]byte(labGraph(false, true, true)), appsettings.ProtectionFailover); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNotesOfGraphAnyBackupIsTheStrictRule(t *testing.T) {
	want := []string{"MUX 01 takes its backup input IN 233.33.1.2:50000", "MUX 02 is the backup leg and it is active"}
	if got := notesOfGraph([]byte(labGraph(true, true, true)), appsettings.ProtectionAnyBackup); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	want = []string{"MUX 02 is the backup leg and it is active", "MUX 02 takes its backup input IN 233.33.1.2:50000"}
	if got := notesOfGraph([]byte(labGraph(true, true, false)), appsettings.ProtectionAnyBackup); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNotesOfGraphOffAndBroken(t *testing.T) {
	if got := notesOfGraph([]byte(labGraph(false, true, true)), appsettings.ProtectionOff); len(got) != 0 {
		t.Fatalf("mode off protects nothing, got %q", got)
	}
	if got := notesOfGraph([]byte(`{"stages":[{"hops":[{"leg":"main","active":true,"vdcm":{"name":"A"},"inputs":[{"role":"main","active":true,"entity":{"label":"x"}}]}]}]}`), appsettings.ProtectionFailover); len(got) != 0 {
		t.Fatalf("a service on its main path has nothing to explain: %q", got)
	}
	if notesOfGraph([]byte(`not json`), appsettings.ProtectionFailover) != nil {
		t.Fatal("a broken graph explains nothing")
	}
}

// An active/active pair has no "backup leg is active" explanation, in any mode; its backup inputs are still named.
func TestNotesOfGraphActiveActiveHasNoBackupLegNote(t *testing.T) {
	aa := func(g string) []byte {
		return []byte(`{"stages":[{"haGroup":{"id":"g","name":"p","type":"pair","mode":"active_active"},` + g[len(`{"stages":[{`):])
	}
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		// The pair that showed "Pylon DGW 02 is the backup leg and it is active": main out, backup carrying.
		if got := notesOfGraph(aa(labGraph(false, true, false)), mode); len(got) != 1 || got[0] != "MUX 02 takes its backup input IN 233.33.1.2:50000" {
			t.Fatalf("%s: got %q", mode, got)
		}
		if got := notesOfGraph(aa(labGraph(false, true, true)), mode); len(got) != 0 {
			t.Fatalf("%s: both legs on their own inputs explain nothing, got %q", mode, got)
		}
	}
	// The same graph without the mode keeps the backup leg note.
	if got := notesOfGraph([]byte(labGraph(false, true, true)), appsettings.ProtectionFailover); len(got) != 1 || got[0] != "MUX 02 is the backup leg and it is active" {
		t.Fatalf("got %q", got)
	}
}
