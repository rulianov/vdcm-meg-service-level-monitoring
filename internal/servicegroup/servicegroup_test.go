package servicegroup

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/service"
)

func TestBuildLinksTransitively(t *testing.T) {
	// a and b share input 1; b and c share input 2: one group of three, id = smallest.
	g := Build([][]string{{"b", "a"}, {"c", "b"}, {"x", "y"}})
	for _, id := range []string{"a", "b", "c"} {
		if g.GroupOf(id) != "a" {
			t.Fatalf("%s is in group %q, want a", id, g.GroupOf(id))
		}
		if got := g.Members(id); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
			t.Fatalf("members of %s: %v", id, got)
		}
	}
	if g.GroupOf("y") != "x" || !reflect.DeepEqual(g.Members("y"), []string{"x", "y"}) {
		t.Fatalf("second group: %q %v", g.GroupOf("y"), g.Members("y"))
	}
}

func TestBuildSingleAndUnknownStandAlone(t *testing.T) {
	g := Build([][]string{{"only"}, {}})
	if g.GroupOf("only") != "only" || !reflect.DeepEqual(g.Members("only"), []string{"only"}) {
		t.Fatalf("a set of one links nothing: %q %v", g.GroupOf("only"), g.Members("only"))
	}
	if g.GroupOf("zzz") != "zzz" || !reflect.DeepEqual(g.Members("zzz"), []string{"zzz"}) {
		t.Fatal("an unknown or retired id is its own group")
	}
	if len(g.Merged()) != 0 {
		t.Fatalf("no group: %v", g.Merged())
	}
}

func TestBuildMergesTwoGroupsThatLaterJoin(t *testing.T) {
	g := Build([][]string{{"d", "e"}, {"a", "b"}, {"e", "a"}})
	if got := g.Members("d"); !reflect.DeepEqual(got, []string{"a", "b", "d", "e"}) {
		t.Fatalf("%v", got)
	}
	if g.GroupOf("e") != "a" {
		t.Fatalf("%q", g.GroupOf("e"))
	}
}

func TestPairsAreParallelAndNeverNil(t *testing.T) {
	s, gr := Empty().Pairs()
	if s == nil || gr == nil || len(s) != 0 {
		t.Fatal("empty pairs must be empty arrays, not nil")
	}
	s, gr = Build([][]string{{"b", "a"}}).Pairs()
	if !reflect.DeepEqual(s, []string{"a", "b"}) || !reflect.DeepEqual(gr, []string{"a", "a"}) {
		t.Fatalf("%v %v", s, gr)
	}
}

func TestNilResolverTreatsEveryServiceAsAlone(t *testing.T) {
	var r *Resolver
	if got := r.Members(context.Background(), "q"); !reflect.DeepEqual(got, []string{"q"}) {
		t.Fatalf("%v", got)
	}
	if r.Canonical(context.Background(), "q") != "q" {
		t.Fatal("canonical")
	}
}

func TestMembersReturnsACopy(t *testing.T) {
	g := Build([][]string{{"a", "b"}})
	m := g.Members("a")
	m[0] = "zzz"
	if g.Members("a")[0] != "a" {
		t.Fatal("Members must not expose the internal slice")
	}
}

func TestPickName(t *testing.T) {
	n := func(id, name string) Named { return Named{ID: id, Name: name} }
	name, others := PickName([]Named{n("2", "B"), n("1", "A"), n("3", "B")})
	if name != "B" || !reflect.DeepEqual(others, []string{"A"}) {
		t.Fatalf("%q %v", name, others)
	}
	name, others = PickName([]Named{n("1", "x")})
	if name != "x" || others == nil || len(others) != 0 {
		t.Fatalf("%q %#v", name, others)
	}
}

// The main service of the redundancy groups names the merged service, however the other members vote; the other names are
// still listed.
func TestPickNamePrefersTheMainOfTheGroups(t *testing.T) {
	ms := []Named{{ID: "1", Name: "Wickmart"}, {ID: "2", Name: "Wickmart"}, {ID: "3", Name: "HD MPEG4 02", Main: true}}
	name, others := PickName(ms)
	if name != "HD MPEG4 02" || !reflect.DeepEqual(others, []string{"Wickmart"}) {
		t.Fatalf("%q %v", name, others)
	}
	// Two mains: the frequency rule among them; a backup service that holds no group does not vote.
	ms = []Named{{ID: "1", Name: "A", Main: true}, {ID: "2", Name: "B", Main: true}, {ID: "3", Name: "B", Main: true}, {ID: "4", Name: "A"}, {ID: "5", Name: "A"}, {ID: "6", Name: "A"}}
	if name, _ = PickName(ms); name != "B" {
		t.Fatalf("%q", name)
	}
	// No main at all: the rule of before.
	if name, _ = PickName([]Named{{ID: "1", Name: "A"}, {ID: "2", Name: "B"}, {ID: "3", Name: "B"}}); name != "B" {
		t.Fatalf("%q", name)
	}
	// Every member is a main: nothing is left out.
	if name, others = PickName([]Named{{ID: "1", Name: "x", Main: true}, {ID: "2", Name: "y", Main: true}}); name != "x" || !reflect.DeepEqual(others, []string{"y"}) {
		t.Fatalf("%q %v", name, others)
	}
}

func TestExpandWidensToTheWholeGroup(t *testing.T) {
	g := Build([][]string{{"a", "b"}, {"c", "d"}})
	for name, tc := range map[string]struct{ in, want []string }{
		"a member stands for the group":     {[]string{"b"}, []string{"a", "b"}},
		"two ids of one group: no repeat":   {[]string{"b", "a"}, []string{"a", "b"}},
		"two groups, in order of first use": {[]string{"d", "a"}, []string{"c", "d", "a", "b"}},
		"a service outside every group":     {[]string{"zz"}, []string{"zz"}},
		"mixed":                             {[]string{"zz", "a"}, []string{"zz", "a", "b"}},
		"nothing":                           {nil, []string{}},
	} {
		if got := g.Expand(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	// A nil Groups expands nothing, and never returns nil.
	var none *Groups
	if got := none.Expand([]string{"a"}); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("nil groups: %v", got)
	}
	if got := none.Expand(nil); got == nil {
		t.Error("Expand must not return nil: it would be JSON null")
	}
}

func TestCoversFollowsTheCurrentGroup(t *testing.T) {
	g := Build([][]string{{"a", "b"}})
	if !g.Covers([]string{"a"}, "b") || !g.Covers([]string{"b"}, "a") || !g.Covers([]string{"a"}, "a") {
		t.Error("a listed service covers the members of its group, and itself")
	}
	if g.Covers([]string{"a"}, "x") {
		t.Error("a service outside the group is not covered")
	}
	// b left the group (split): a's list no longer reaches it, b is covered only when listed itself.
	after := Build(nil)
	if after.Covers([]string{"a"}, "b") {
		t.Error("a member that left the group is no longer covered")
	}
	if !after.Covers([]string{"b"}, "b") {
		t.Error("an id stands for itself when it has no group (also a retired one)")
	}
	var none *Groups
	if !none.Covers([]string{"a"}, "a") || none.Covers([]string{"a"}, "b") {
		t.Error("nil groups: every service alone")
	}
}

// A leg is a standby input of another service's redundancy group (the lab: xCoder 01's input "Soccer" is a leg of The Good
// Place and the carried input of Soccer). It must not link the two into one merged service: Soccer would be named by the
// name rule ("Soccer" sorts before "The Gold Plaza") instead of The Gold Plaza, and its problems would count against the main.
func TestOnlyCarryingMembersLink(t *testing.T) {
	for _, role := range []string{service.RoleReceiver, service.RoleLeg} {
		if !strings.Contains(LinkingMemberSQL, "'"+role+"'") || !strings.Contains(LinkingMemberSQL, "NOT IN") {
			t.Errorf("LinkingMemberSQL must leave the %q members out: %s", role, LinkingMemberSQL)
		}
	}
	for _, role := range []string{"input", "source", "processing", "output"} {
		if strings.Contains(LinkingMemberSQL, "'"+role+"'") {
			t.Errorf("a %q member carries the input and must link: %s", role, LinkingMemberSQL)
		}
	}
	if !strings.Contains(edgesSQL, LinkingMemberSQL) {
		t.Error("the query that finds the shared input services must use LinkingMemberSQL")
	}
}
