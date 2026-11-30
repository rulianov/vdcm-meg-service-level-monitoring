package main

import (
	"bytes"
	"strings"
	"testing"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/service"
)

// The decisions of the report need no database: a retire without a forward and a create without a clear reason stop the
// switch, a forward and a split with a named origin do not.
func TestProblems(t *testing.T) {
	r := &Report{Services: []ServiceReport{
		{ID: "11111111-0000", Name: "Kept", Change: ChangeKeep},
		{ID: "22222222-0000", Name: "Moved", Change: ChangeForward, ForwardTo: "Kept #11111111"},
		{Name: "Split", Change: ChangeCreate, Reason: &Reason{Kind: "split", Text: "split off Kept", Clear: true}},
	}}
	r.summarise(3)
	r.problems()
	if !r.OK() {
		t.Fatalf("a forward and a clear split stop the switch: %v", r.Problems)
	}
	r.Services = append(r.Services,
		ServiceReport{ID: "33333333-0000", Name: "Lost", Change: ChangeRetire, MembersBefore: 4},
		ServiceReport{Name: "Mystery", Change: ChangeCreate, MembersAfter: 2, Reason: &Reason{Kind: "new", Text: "no member of it is in a stored service"}},
		ServiceReport{ID: "44444444-0000", Name: "Broken", Change: ChangeSame, Path: PathReport{Err: "boom"}})
	r.Summary = Summary{}
	r.Problems = nil
	r.summarise(5)
	r.problems()
	if r.OK() || len(r.Problems) != 3 {
		t.Fatalf("want three problems, got %v", r.Problems)
	}
	for i, want := range []string{"retired without a forward: Lost #33333333", "created without a clear reason: Mystery", "could not be built: boom"} {
		if !strings.Contains(r.Problems[i], want) {
			t.Errorf("problem %d: %q does not contain %q", i, r.Problems[i], want)
		}
	}
	if r.Summary.RetireNoForward != 1 || r.Summary.CreateNoReason != 1 || r.Summary.Forward != 1 || r.Summary.Retire != 2 || r.Summary.PathsErr != 1 {
		t.Errorf("summary %+v", r.Summary)
	}
	var buf bytes.Buffer
	WriteText(&buf, r)
	out := buf.String()
	for _, want := range []string{"RESULT: NOT OK, 3 problem(s)", "RETIRED WITHOUT A FORWARD", "NO CLEAR REASON", "forwarded to: Kept #11111111"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
}

// reasonFor names the stored service a created one was split off, and says "not clear" when there is none.
func TestReasonFor(t *testing.T) {
	stored := map[string]correlation.ExistingService{
		"s1": {ID: "s1", Name: "The Gold Plaza", Members: map[string]string{"o1": service.RoleOutput, "o2": service.RoleOutput, "i1": service.RoleInput}},
	}
	holder := map[string][]string{"o1": {"s1"}, "o2": {"s1"}, "i1": {"s1"}}
	name := func(id string) string { return stored[id].Name + " #" + id }
	edges := []correlation.Edge{{From: "j1", To: "p1", Kind: "backup"}}
	ent := map[string]correlation.Entity{}
	w := correlation.XService{Anchor: "v:a", Members: map[string]string{"o1": service.RoleOutput, "j1": service.RoleInput}}
	r := reasonFor(w, stored, holder, edges, ent, nil, name)
	if !r.Clear || r.Kind != "split" || r.origin != "s1" || !strings.Contains(r.Text, "The Gold Plaza #s1") {
		t.Errorf("split: %+v", r)
	}
	w = correlation.XService{Anchor: "v:ltts:L:p", Members: map[string]string{"o2": service.RoleOutputTS}}
	if r := reasonFor(w, stored, holder, nil, ent, nil, name); r.Kind != "loopthrough_split" || !r.Clear {
		t.Errorf("loop-through: %+v", r)
	}
	w = correlation.XService{Anchor: "v:x", Members: map[string]string{"zz": service.RoleOutput}}
	if r := reasonFor(w, stored, holder, nil, ent, nil, name); r.Clear || r.Kind != "new" {
		t.Errorf("new: %+v", r)
	}
}

func TestDiffLines(t *testing.T) {
	got := diffLines([]string{"a", "b", "c"}, []string{"b", "c", "d"})
	if len(got) != 2 || got[0] != "- a" || got[1] != "+ d" {
		t.Errorf("%v", got)
	}
	if got := diffLines([]string{"a"}, []string{"a"}); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestRunNeedsADSN(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb, func(string) string { return "" }); code != 2 || !strings.Contains(errb.String(), "-dsn") {
		t.Errorf("exit %d: %s", code, errb.String())
	}
}
