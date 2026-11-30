package rebuild

import (
	"errors"
	"strings"
	"testing"

	"vdcm-monitor/internal/correlation"
)

func TestConfirmWith(t *testing.T) {
	if got := confirmWith(ServicesPlan{}); got != "rebuild" {
		t.Fatalf("no change: %q", got)
	}
	sp := ServicesPlan{Changed: []ServiceChange{{ID: "a"}}, Created: []NewService{{Name: "n"}}, Retired: []RetiredRef{{ID: "b"}, {ID: "c"}}}
	if got := confirmWith(sp); got != "rebuild and change 4 services" {
		t.Fatalf("four changes: %q", got)
	}
}

func TestDigestCoversOptionsAndServiceChangesOnly(t *testing.T) {
	sp := ServicesPlan{Changed: []ServiceChange{{ID: "a", Added: 1, Devices: []string{"d1"}}}, Retired: []RetiredRef{{ID: "b", ForwardTo: &ServiceRef{ID: "a", Name: "A"}}}}
	base := digest(Options{Regroup: true}, sp)
	if base != digest(Options{Regroup: true}, sp) {
		t.Fatal("not stable")
	}
	// The order of the lists does not matter.
	swapped := sp
	swapped.Changed = append([]ServiceChange{}, sp.Changed...)
	swapped.Retired = append([]RetiredRef{}, sp.Retired...)
	if digest(Options{Regroup: true}, swapped) != base {
		t.Fatal("order matters")
	}
	for name, other := range map[string]string{
		"options":    digest(Options{Regroup: false}, sp),
		"rediscover": digest(Options{Regroup: true, Rediscover: true}, sp),
		"members":    digest(Options{Regroup: true}, ServicesPlan{Changed: []ServiceChange{{ID: "a", Added: 2, Devices: []string{"d1"}}}, Retired: sp.Retired}),
		"forward":    digest(Options{Regroup: true}, ServicesPlan{Changed: sp.Changed, Retired: []RetiredRef{{ID: "b"}}}),
		"created":    digest(Options{Regroup: true}, ServicesPlan{Changed: sp.Changed, Retired: sp.Retired, Created: []NewService{{Name: "x", Members: 3}}}),
	} {
		if other == base {
			t.Errorf("a change of %s keeps the digest", name)
		}
	}
}

func snapWith(services ...correlation.ExistingService) correlation.Snapshot {
	return correlation.Snapshot{
		Devices:  []correlation.Device{{ID: "v1", Name: "east"}, {ID: "v2", Name: "west"}},
		Entities: []correlation.Entity{{ID: "e1", VDCMID: "v1"}, {ID: "e2", VDCMID: "v1"}, {ID: "e3", VDCMID: "v2"}, {ID: "e4", VDCMID: "v2"}},
		Services: services,
	}
}

func TestDiffServices(t *testing.T) {
	snap := snapWith(
		correlation.ExistingService{ID: "s1", Name: "One", Members: map[string]string{"e1": "input", "e2": "output", "e3": "receiver"}},
		correlation.ExistingService{ID: "s2", Name: "Two", Members: map[string]string{"e4": "input"}},
		correlation.ExistingService{ID: "s3", Name: "Three", Members: map[string]string{"e4": "output"}},
	)
	after := map[string]stored{
		"s1":  {name: "One", members: map[string]string{"e1": "input", "e2": "output"}},                   // loses e3
		"s2":  {name: "Two bis", members: map[string]string{"e4": "input"}},                               // renamed
		"s3":  {name: "Three", retired: true, forwardTo: "tmp", members: map[string]string{}},             // retired into a new one
		"tmp": {name: "Three", anchor: "v2:x", members: map[string]string{"e3": "input", "e4": "output"}}, // created by the step
	}
	var sp ServicesPlan
	diffServices(&sp, snap, after, func(kind, key string) string {
		if kind == "created" && key == "v2:x" {
			return CauseHistory
		}
		return CausePending
	})
	if sp.Live != 3 || sp.After != 3 || sp.Unchanged != 0 {
		t.Fatalf("counts %+v", sp)
	}
	if len(sp.Changed) != 2 || sp.Changed[0].ID != "s1" || sp.Changed[0].Removed != 1 || sp.Changed[0].Added != 0 ||
		strings.Join(sp.Changed[0].Devices, ",") != "east" {
		t.Fatalf("changed %+v", sp.Changed)
	}
	if sp.Changed[1].ID != "s2" || sp.Changed[1].NewName != "Two bis" || sp.Changed[1].Added+sp.Changed[1].Removed != 0 {
		t.Fatalf("renamed %+v", sp.Changed[1])
	}
	if len(sp.Retired) != 1 || sp.Retired[0].ID != "s3" || sp.Retired[0].ForwardTo == nil || sp.Retired[0].ForwardTo.ID != "" || sp.Retired[0].ForwardTo.Name != "Three" {
		t.Fatalf("retired %+v", sp.Retired)
	}
	if len(sp.Created) != 1 {
		t.Fatalf("created %+v", sp.Created)
	}
	c := sp.Created[0]
	if c.Members != 2 || strings.Join(c.Devices, ",") != "west" || c.Cause != CauseHistory || len(c.From) != 3 {
		t.Fatalf("created %+v", c)
	}
	if c.From[0].Name != "One" || c.From[1].Name != "Three" || c.From[2].Name != "Two" {
		t.Fatalf("from %+v", c.From)
	}
}

func TestCausesWithoutRegroupArePending(t *testing.T) {
	f := causes(correlation.Snapshot{}, false)
	for _, k := range []string{"changed", "retired", "created"} {
		if f(k, "x") != CausePending {
			t.Fatalf("%s: %s", k, f(k, "x"))
		}
	}
}

func TestShortErrAndSkipped(t *testing.T) {
	long := errors.New(strings.Repeat("x", 400) + "\nsecond line")
	if got := shortErr(long); len(got) > 304 || strings.Contains(got, "\n") {
		t.Fatalf("%q", got)
	}
	var sk skipped
	if !errors.As(error(skipped("why")), &sk) || string(sk) != "why" {
		t.Fatal("skipped is not recognised")
	}
}
