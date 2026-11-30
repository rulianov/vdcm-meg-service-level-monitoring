package correlation

import "testing"

func anchorFixture() ([]*segment, []int, map[int]int) {
	// order is sorted by stage, then key, as buildXService builds it.
	segs := []*segment{{key: "v1:a"}, {key: "v2:m"}, {key: "v3:p"}, {key: "v3:q"}}
	return segs, []int{0, 1, 2, 3}, map[int]int{0: 0, 1: 1, 2: 2, 3: 2}
}

func TestAnchorOf(t *testing.T) {
	segs, order, stage := anchorFixture()
	for _, tc := range []struct{ model, want string }{
		{"", "xd:v1:a"},
		{"legacy", "xd:v1:a"},
		{"shadow", "xd:v1:a"},
		{"unknown", "xd:v1:a"},
		{"groups", "xd:v3:p"}, // the first segment, by key, of the last stage
	} {
		if got := anchorOfModel(segs, order, stage, tc.model); got != tc.want {
			t.Errorf("model %q: %s, want %s", tc.model, got, tc.want)
		}
	}
	if got := anchorOf(segs, order, stage); got != "xd:v1:a" {
		t.Errorf("anchorOf without a model must be the legacy formula, got %s", got)
	}
	if got, want := legacyAnchorOf(segs, order), "xd:v1:a"; got != want {
		t.Errorf("legacyAnchorOf %s", got)
	}
}

// The groups anchor does not move when a segment joins before the last stage, which the legacy one does.
func TestGroupsAnchorStableWhenInputsJoin(t *testing.T) {
	segs := []*segment{{key: "v0:early"}, {key: "v1:a"}, {key: "v2:out"}}
	before := anchorOfModel(segs, []int{1, 2}, map[int]int{1: 0, 2: 1}, "groups")
	after := anchorOfModel(segs, []int{0, 1, 2}, map[int]int{0: 0, 1: 1, 2: 2}, "groups")
	if before != after || before != "xd:v2:out" {
		t.Errorf("groups anchor moved: %s -> %s", before, after)
	}
	if anchorOfModel(segs, []int{1, 2}, map[int]int{1: 0, 2: 1}, "") == anchorOfModel(segs, []int{0, 1, 2}, map[int]int{0: 0, 1: 1, 2: 2}, "") {
		t.Errorf("the legacy anchor is expected to move with the first segment")
	}
}

// A single segment in the last stage and a one-segment order still give an anchor.
func TestGroupsAnchorSingleSegment(t *testing.T) {
	segs := []*segment{{key: "v1:only"}}
	if got := anchorOfModel(segs, []int{0}, map[int]int{0: 0}, "groups"); got != "xd:v1:only" {
		t.Errorf("%s", got)
	}
}
