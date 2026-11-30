package alarm

import (
	"reflect"
	"testing"
)

func TestETR290TypeIDs(t *testing.T) {
	// The lists of the brief (TASK.md §6): P1 Sync Byte, TS loss, CC, PAT, PMT, PID; P2 Transport, PTS, CAT; P3 Unreferenced PID.
	// Priorities 2 and 3 also hold the other alarms the classification files under them.
	has := func(p int, ids ...int) {
		t.Helper()
		got := ETR290TypeIDs(p)
		set := map[int]bool{}
		for _, id := range got {
			set[id] = true
		}
		for _, id := range ids {
			if !set[id] {
				t.Errorf("P%d lacks %d: %v", p, id, got)
			}
		}
	}
	if got, want := ETR290TypeIDs(1), []int{2, 3, 9, 34, 35, 55}; !reflect.DeepEqual(got, want) {
		t.Errorf("P1 = %v, want %v", got, want)
	}
	has(2, 929, 933, 934)
	has(3, 32)
	if len(ETR290TypeIDs(4)) != 0 {
		t.Error("there is no P4")
	}
}

func TestETR290Priority(t *testing.T) {
	for _, c := range []struct {
		category string
		typeID   int
		want     int
	}{
		{"loss", 55, 1}, // TS Loss is the ETR 290 sync loss although it is filed as loss
		{"loss", 7, 0},  // other losses are not ETR 290
		{"etr290_p2", 999999, 2},
		{"other", 32, 3},
		{"av", 558, 0},
		{"other", 12345, 0},
	} {
		got, ok := ETR290Priority(c.category, c.typeID)
		if got != c.want || ok != (c.want != 0) {
			t.Errorf("ETR290Priority(%q, %d) = %d, %v", c.category, c.typeID, got, ok)
		}
	}
}
