package path

import "testing"

func TestAncestorsOf(t *testing.T) {
	g := Graph{Edges: []Edge{
		{FromEntity: "file", ToEntity: "proc"},
		{FromEntity: "proc", ToEntity: "out"},
		{FromEntity: "out", ToEntity: "in"},
		{FromEntity: "in", ToEntity: "blk"},
		{FromEntity: "blk", ToEntity: "o1"},
		{FromEntity: "other", ToEntity: "out2"}, // another branch, not upstream of "in"
		{FromEntity: "in", ToEntity: "o2"},      // downstream of "in"
	}}
	got := AncestorsOf(g, "in")
	for _, id := range []string{"in", "out", "proc", "file"} {
		if !got[id] {
			t.Errorf("%s should be in the chain of in: %v", id, got)
		}
	}
	for _, id := range []string{"blk", "o1", "o2", "other", "out2"} {
		if got[id] {
			t.Errorf("%s is not upstream of in", id)
		}
	}
	if only := AncestorsOf(g, "nobody"); len(only) != 1 || !only["nobody"] {
		t.Errorf("unknown node: %v", only)
	}
	// A cycle ends.
	cyc := Graph{Edges: []Edge{{FromEntity: "a", ToEntity: "b"}, {FromEntity: "b", ToEntity: "a"}}}
	if got := AncestorsOf(cyc, "a"); len(got) != 2 {
		t.Errorf("cycle: %v", got)
	}
}
