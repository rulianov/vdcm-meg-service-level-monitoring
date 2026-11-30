package correlation

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

func xs(anchor string, members ...string) XService {
	m := map[string]string{}
	for _, id := range members {
		m[id] = "r"
	}
	return XService{Anchor: anchor, Name: anchor, Members: m, Segments: []string{anchor}}
}

func ex(id, anchor string, age int, members ...string) ExistingService {
	m := map[string]string{}
	for _, id := range members {
		m[id] = "r"
	}
	return ExistingService{ID: id, Anchor: anchor, Name: anchor, NameSource: "derived", CreatedAt: time.Date(2026, 1, 1+age, 0, 0, 0, 0, time.UTC), Members: m}
}

func keptIDs(p ServicePlan) map[string]string { // anchor -> existing id
	out := map[string]string{}
	for _, k := range p.Keep {
		out[k.Want.Anchor] = k.Existing.ID
	}
	return out
}

func retired(p ServicePlan) map[string]string {
	out := map[string]string{}
	for _, r := range p.Retire {
		out[r.ID] = r.ForwardTo
	}
	return out
}

func TestReconcile(t *testing.T) {
	t.Run("unchanged members keep the service", func(t *testing.T) {
		p := Reconcile([]XService{xs("a", "1", "2")}, []ExistingService{ex("S1", "a", 0, "1", "2")})
		if !reflect.DeepEqual(keptIDs(p), map[string]string{"a": "S1"}) || len(p.Create)+len(p.Retire)+len(p.Events) != 0 {
			t.Errorf("%+v", p)
		}
	})
	t.Run("a downstream device added later extends the existing service (COR-19)", func(t *testing.T) {
		p := Reconcile([]XService{xs("xd:a", "1", "2", "3", "4")}, []ExistingService{ex("S1", "a", 0, "1", "2")})
		if keptIDs(p)["xd:a"] != "S1" || len(p.Create) != 0 {
			t.Errorf("%+v", p)
		}
	})
	t.Run("a merge keeps the older service and forwards the other", func(t *testing.T) {
		p := Reconcile([]XService{xs("xd:a", "1", "2", "3", "4")},
			[]ExistingService{ex("NEW", "b", 5, "3", "4"), ex("OLD", "a", 1, "1", "2")})
		if keptIDs(p)["xd:a"] != "OLD" || retired(p)["NEW"] != "OLD" {
			t.Errorf("%+v", p)
		}
		var onBoth []string
		for _, e := range p.Events {
			if e.Change == "merged" {
				onBoth = append(onBoth, e.ServiceID)
			}
		}
		sort.Strings(onBoth)
		if !reflect.DeepEqual(onBoth, []string{"NEW", "OLD"}) {
			t.Errorf("merge events on %v", onBoth)
		}
	})
	t.Run("a split gives the larger part the ID and logs both services", func(t *testing.T) {
		p := Reconcile([]XService{xs("a", "1", "2", "3"), xs("b", "4", "5")},
			[]ExistingService{ex("S1", "a", 0, "1", "2", "3", "4", "5")})
		if keptIDs(p)["a"] != "S1" || len(p.Create) != 1 || p.Create[0].Anchor != "b" {
			t.Fatalf("%+v", p)
		}
		var splits []string
		for _, e := range p.Events {
			if e.Change == "split" {
				splits = append(splits, e.ServiceID)
			}
		}
		sort.Strings(splits)
		if !reflect.DeepEqual(splits, []string{"S1", "new:b"}) {
			t.Errorf("split events on %v", splits)
		}
	})
	t.Run("a service whose members are gone is retired without forward", func(t *testing.T) {
		p := Reconcile(nil, []ExistingService{ex("S1", "a", 0, "1")})
		if r, ok := retired(p)["S1"]; !ok || r != "" {
			t.Errorf("%+v", p)
		}
	})
	t.Run("same anchor takes over when every member was replaced", func(t *testing.T) {
		p := Reconcile([]XService{xs("a", "9")}, []ExistingService{ex("S1", "a", 0, "1")})
		if keptIDs(p)["a"] != "S1" {
			t.Errorf("%+v", p)
		}
	})
	t.Run("a new service is created", func(t *testing.T) {
		p := Reconcile([]XService{xs("a", "1")}, nil)
		if len(p.Create) != 1 {
			t.Errorf("%+v", p)
		}
	})
	t.Run("identical creation time falls back to the ID", func(t *testing.T) {
		p := Reconcile([]XService{xs("m", "1", "2")}, []ExistingService{ex("B", "x", 0, "1"), ex("A", "y", 0, "2")})
		if keptIDs(p)["m"] != "A" || retired(p)["B"] != "A" {
			t.Errorf("%+v", p)
		}
	})
}
