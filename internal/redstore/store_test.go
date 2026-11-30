package redstore

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
)

func bp(b bool) *bool { return &b }
func ip(i int) *int   { return &i }

var t0 = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func ref(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }

// labIDs maps the refs of a small device to entity uuids.
func labIDs() map[vdcm.Ref]string {
	return map[vdcm.Ref]string{
		ref(vdcm.KindSource, "src-a"):                   "aaaaaaaa-0000-0000-0000-000000000001",
		ref(vdcm.KindSource, "src-b"):                   "aaaaaaaa-0000-0000-0000-000000000002",
		ref(vdcm.KindProcessingService, "proc-1"):       "aaaaaaaa-0000-0000-0000-000000000003",
		ref(vdcm.KindInputService, "in-good"):           "aaaaaaaa-0000-0000-0000-000000000004",
		ref(vdcm.KindInputService, "in-jackpot"):        "aaaaaaaa-0000-0000-0000-000000000005",
		ref(vdcm.KindOutputService, "out-1"):            "aaaaaaaa-0000-0000-0000-000000000006",
		ref(vdcm.KindProcessingService, "proc-main-of"): "aaaaaaaa-0000-0000-0000-000000000007",
	}
}

func labGroups() []vdcm.Group {
	return []vdcm.Group{
		{ // input_ts, as the lab golden: main active, backup 1 standby
			Owner: ref(vdcm.KindSource, "src-a"), Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
			Policy: redgroup.Policy{Mode: "Floating", Activation: "Always", DelayMainToBackupS: ip(0), DelayBackupToMainS: ip(10)},
			Legs: []vdcm.GroupLeg{
				{Entity: ref(vdcm.KindSource, "src-a"), RawID: "src-a", Role: redgroup.RoleMain, Index: 0, Parent: -1, AlternateID: -1, Active: bp(true)},
				{Entity: ref(vdcm.KindSource, "src-b"), RawID: "src-b", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1, Active: bp(false)},
			},
		},
		{ // svc_alternate with a virtual alternate
			Owner: ref(vdcm.KindProcessingService, "proc-1"), Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect,
			Policy: redgroup.Policy{Mode: "NonRevertive"},
			Legs: []vdcm.GroupLeg{
				{Entity: ref(vdcm.KindInputService, "in-good"), RawID: "in-good", Role: redgroup.RoleMain, Parent: -1, AlternateID: 0, Name: "main", Active: bp(true), State: "Active"},
				{Entity: ref(vdcm.KindInputService, "in-jackpot"), RawID: "in-jackpot", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1, Active: bp(false), State: "Inactive"},
				{RawID: "00000000-0000-0000-0000-000000000000", Role: redgroup.RoleVirtual, Index: 1, Parent: -1, AlternateID: 7, Name: "virtual"},
			},
		},
	}
}

func TestFromInventoryConvertsGroups(t *testing.T) {
	out, skipped := FromInventory("v1", labGroups(), labIDs(), t0)
	if skipped != 0 || len(out) != 2 {
		t.Fatalf("skipped %d, groups %d", skipped, len(out))
	}
	ids := labIDs()
	ts := out[0]
	if want := redgroup.GroupID(ids[ref(vdcm.KindSource, "src-a")], redgroup.LevelInputTS); ts.ID != want {
		t.Fatalf("id %q, want %q (output is ordered by id)", ts.ID, want)
	}
	if ts.VDCMID != "v1" || ts.OwnerEntityID != ids[ref(vdcm.KindSource, "src-a")] || !ts.ObservedAt.Equal(t0) {
		t.Fatalf("%+v", ts)
	}
	if ts.Policy.Mode != "Floating" || *ts.Policy.DelayBackupToMainS != 10 {
		t.Fatalf("policy %+v", ts.Policy)
	}
	if ts.Legs[0].Parent != nil || ts.Legs[0].AlternateID != nil {
		t.Fatalf("a root has no parent and -1 is no alternate id: %+v", ts.Legs[0])
	}
	if ts.Legs[1].Parent == nil || *ts.Legs[1].Parent != 0 || ts.Legs[1].EntityID != ids[ref(vdcm.KindSource, "src-b")] ||
		ts.Legs[1].Active == nil || *ts.Legs[1].Active || ts.Legs[1].Index != 1 {
		t.Fatalf("%+v", ts.Legs[1])
	}
	sa := out[1]
	if len(sa.Legs) != 3 || sa.Legs[0].AlternateID == nil || *sa.Legs[0].AlternateID != 0 || sa.Legs[0].State != "Active" {
		t.Fatalf("%+v", sa.Legs)
	}
	v := sa.Legs[2]
	if v.Role != redgroup.RoleVirtual || v.EntityID != "" || v.AlternateID == nil || *v.AlternateID != 7 || v.Parent != nil {
		t.Fatalf("a virtual leg has no entity: %+v", v)
	}
	// the conversion copies: changing the result leaves the input alone
	*ts.Policy.DelayBackupToMainS = 99
	if *labGroups()[0].Policy.DelayBackupToMainS != 10 {
		t.Fatal("shared pointer")
	}
}

func TestFromInventorySkips(t *testing.T) {
	ids := labIDs()
	g := labGroups()
	// owner unknown
	unknownOwner := g[0]
	unknownOwner.Owner = ref(vdcm.KindSource, "nope")
	// a leg other than merge/url and virtual without an id
	unknownLeg := g[0]
	unknownLeg.Legs = append([]vdcm.GroupLeg(nil), g[0].Legs...)
	unknownLeg.Legs[1].Entity = ref(vdcm.KindSource, "nope")
	// zero entity on a non-virtual leg (the fast loop's shape)
	zeroLeg := g[1]
	zeroLeg.Legs = append([]vdcm.GroupLeg(nil), g[1].Legs...)
	zeroLeg.Legs[0].Entity = vdcm.Ref{}
	// a second group for the same owner and level
	dup := g[0]
	// invalid level, invalid selection, no legs
	badLevel := g[0]
	badLevel.Level = redgroup.LevelDevice
	badSel := g[0]
	badSel.Selection = "x"
	noLegs := g[0]
	noLegs.Legs = nil
	out, skipped := FromInventory("v1", []vdcm.Group{unknownOwner, unknownLeg, zeroLeg, g[0], dup, badLevel, badSel, noLegs}, ids, t0)
	if len(out) != 1 || skipped != 7 {
		t.Fatalf("groups %d skipped %d", len(out), skipped)
	}
}

func TestFromInventoryMergeAndURLLegsPointAtTheOwner(t *testing.T) {
	ids := labIDs()
	owner := ids[ref(vdcm.KindSource, "src-a")]
	g := vdcm.Group{Owner: ref(vdcm.KindSource, "src-a"), Level: redgroup.LevelInputMerge, Selection: redgroup.SelectionMerge,
		Legs: []vdcm.GroupLeg{
			{Entity: ref(vdcm.KindSource, "src-a"), RawID: "src-a", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
			{RawID: "src-a", Sub: "backup_socket", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1},
		}}
	u := vdcm.Group{Owner: ref(vdcm.KindSource, "src-b"), Level: redgroup.LevelInputURL, Selection: redgroup.SelectionSelect,
		Legs: []vdcm.GroupLeg{
			{Entity: ref(vdcm.KindSource, "ghost"), RawID: "u", Sub: "url:main", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
			{RawID: "u", Sub: "url:backup", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1},
		}}
	out, skipped := FromInventory("v1", []vdcm.Group{g, u}, ids, t0)
	if skipped != 0 || len(out) != 2 {
		t.Fatalf("groups %d skipped %d", len(out), skipped)
	}
	for _, sg := range out {
		for _, l := range sg.Legs {
			if l.EntityID == "" {
				t.Fatalf("%s: a socket or url leg needs an entity: %+v", sg.ID, l)
			}
		}
	}
	if out[0].Legs[1].EntityID != owner || out[0].Legs[1].Sub != "backup_socket" {
		t.Fatalf("%+v", out[0].Legs[1])
	}
	if out[1].Legs[0].EntityID != ids[ref(vdcm.KindSource, "src-b")] {
		t.Fatalf("an unknown entity on a url leg falls back to the owner: %+v", out[1].Legs[0])
	}
}

func TestContentHash(t *testing.T) {
	out, _ := FromInventory("v1", labGroups(), labIDs(), t0)
	g := out[0]
	h := ContentHash(g)
	if h == "" || h != ContentHash(g) {
		t.Fatal("not stable")
	}
	// what must NOT change it
	same := func(name string, mut func(*redgroup.Group)) {
		t.Helper()
		c := cloneGroup(g)
		mut(&c)
		if ContentHash(c) != h {
			t.Errorf("%s changed the hash", name)
		}
	}
	same("active", func(c *redgroup.Group) { c.Legs[0].Active = bp(false); c.Legs[1].Active = nil })
	same("state", func(c *redgroup.Group) { c.Legs[0].State = "Inactive" })
	same("programme", func(c *redgroup.Group) { c.Legs[1].Programme = "other" })
	same("observed_at", func(c *redgroup.Group) { c.ObservedAt = t0.Add(time.Hour) })
	same("vdcm id and id text", func(c *redgroup.Group) { c.VDCMID = "other" })
	// what MUST change it
	differs := func(name string, mut func(*redgroup.Group)) {
		t.Helper()
		c := cloneGroup(g)
		mut(&c)
		if ContentHash(c) == h {
			t.Errorf("%s did not change the hash", name)
		}
	}
	differs("leg entity", func(c *redgroup.Group) { c.Legs[1].EntityID = "bbbbbbbb-0000-0000-0000-000000000009" })
	differs("raw id", func(c *redgroup.Group) { c.Legs[1].RawID = "x" })
	differs("sub", func(c *redgroup.Group) { c.Legs[1].Sub = "backup_socket" })
	differs("role", func(c *redgroup.Group) { c.Legs[1].Role = redgroup.RoleAlternate })
	differs("index", func(c *redgroup.Group) { c.Legs[1].Index = 2 })
	differs("parent", func(c *redgroup.Group) { c.Legs[1].Parent = nil })
	differs("alternate id", func(c *redgroup.Group) { c.Legs[1].AlternateID = ip(3) })
	differs("name", func(c *redgroup.Group) { c.Legs[1].Name = "n" })
	differs("policy mode", func(c *redgroup.Group) { c.Policy.Mode = "Revertive" })
	differs("policy delay", func(c *redgroup.Group) { c.Policy.DelayMainToBackupS = ip(5) })
	differs("policy delay unknown", func(c *redgroup.Group) { c.Policy.DelayMainToBackupS = nil })
	differs("selection", func(c *redgroup.Group) { c.Selection = redgroup.SelectionMerge })
	differs("level", func(c *redgroup.Group) { c.Level = redgroup.LevelInputURL })
	differs("owner", func(c *redgroup.Group) { c.OwnerEntityID = "bbbbbbbb-0000-0000-0000-000000000009" })
	differs("a leg more", func(c *redgroup.Group) { c.Legs = append(c.Legs, c.Legs[1]) })
}

func cloneGroup(g redgroup.Group) redgroup.Group {
	c := g
	c.Legs = make([]redgroup.Leg, len(g.Legs))
	for i, l := range g.Legs {
		if l.Active != nil {
			a := *l.Active
			l.Active = &a
		}
		if l.Parent != nil {
			p := *l.Parent
			l.Parent = &p
		}
		if l.AlternateID != nil {
			a := *l.AlternateID
			l.AlternateID = &a
		}
		c.Legs[i] = l
	}
	c.Policy = copyPolicy(g.Policy)
	return c
}

// stored builds the matching state of a stored group from the keys of a device group, as ApplyState's reader does.
func stored(id string, g vdcm.Group) *storedState {
	s := &storedState{id: id, legPos: map[legKey][]int{}}
	for i, k := range stateKeys(g) {
		s.legPos[k] = append(s.legPos[k], i)
		s.legs++
	}
	return s
}

func TestMatchLegsFollowsTheKeyNotThePosition(t *testing.T) {
	g := labGroups()[1]
	s := stored("g", g)
	// same legs in another order: matched by (RawID, class, parent RawID)
	rev := vdcm.Group{Owner: g.Owner, Level: g.Level, Legs: []vdcm.GroupLeg{g.Legs[2], g.Legs[0], g.Legs[1]}}
	// parents are positions: remap them for the reordered slice (main now at 1)
	rev.Legs[2].Parent = 1
	pos, ok := matchLegs(s, rev)
	if !ok {
		t.Fatal("same legs must match")
	}
	if pos[0] != 2 || pos[1] != 0 || pos[2] != 1 {
		t.Fatalf("positions %v", pos)
	}
}

func TestMatchLegsClassMainEqualsAlternate(t *testing.T) {
	g := labGroups()[1]
	s := stored("g", g)
	c := g
	c.Legs = append([]vdcm.GroupLeg(nil), g.Legs...)
	c.Legs[0].Role = redgroup.RoleAlternate // the device's active main changed role name only
	if _, ok := matchLegs(s, c); !ok {
		t.Fatal("main and alternate are one class")
	}
	c.Legs[0].Role = redgroup.RoleMerged
	if _, ok := matchLegs(s, c); ok {
		t.Fatal("merged is another class")
	}
}

func TestMatchLegsDetectsMismatch(t *testing.T) {
	g := labGroups()[1]
	s := stored("g", g)
	mut := func(f func(*vdcm.Group)) bool {
		c := g
		c.Legs = append([]vdcm.GroupLeg(nil), g.Legs...)
		f(&c)
		_, ok := matchLegs(s, c)
		return ok
	}
	for name, f := range map[string]func(*vdcm.Group){
		"a leg removed": func(c *vdcm.Group) { c.Legs = c.Legs[:2] },
		"a leg added": func(c *vdcm.Group) {
			c.Legs = append(c.Legs, vdcm.GroupLeg{RawID: "new", Role: redgroup.RoleBackup, Parent: 0, AlternateID: -1})
		},
		"a leg replaced":     func(c *vdcm.Group) { c.Legs[1].RawID = "other-backup" },
		"another parent":     func(c *vdcm.Group) { c.Legs[1].Parent = -1 },
		"another virtual id": func(c *vdcm.Group) { c.Legs[2].AlternateID = 8 },
		"backup became root": func(c *vdcm.Group) { c.Legs[1].Role = redgroup.RoleAlternate },
	} {
		if mut(f) {
			t.Errorf("%s: must be a mismatch", name)
		}
	}
	if !mut(func(c *vdcm.Group) {}) {
		t.Fatal("identical must match")
	}
	// Flags do not matter to the match.
	if !mut(func(c *vdcm.Group) { c.Legs[0].Active = bp(false); c.Legs[1].Active = nil; c.Legs[0].State = "x" }) {
		t.Fatal("flags are not structure")
	}
	// A zero uuid and an empty RawID are the same virtual leg.
	if !mut(func(c *vdcm.Group) { c.Legs[2].RawID = "" }) {
		t.Fatal("zero uuid equals empty for a virtual leg")
	}
}

func TestMatchLegsTwoVirtualLegsAreDistinguishedByAlternateID(t *testing.T) {
	g := vdcm.Group{Owner: ref(vdcm.KindProcessingService, "p"), Level: redgroup.LevelSvcAlternate, Legs: []vdcm.GroupLeg{
		{RawID: "m", Role: redgroup.RoleMain, Parent: -1, AlternateID: 0},
		{RawID: zeroUUID, Role: redgroup.RoleVirtual, Parent: -1, AlternateID: 1},
		{RawID: zeroUUID, Role: redgroup.RoleVirtual, Parent: -1, AlternateID: 2},
	}}
	s := stored("g", g)
	sw := g
	sw.Legs = []vdcm.GroupLeg{g.Legs[0], g.Legs[2], g.Legs[1]}
	pos, ok := matchLegs(s, sw)
	if !ok || pos[1] != 2 || pos[2] != 1 {
		t.Fatalf("%v %v", pos, ok)
	}
}

func TestMatchLegsDuplicateKeysMatchInOrder(t *testing.T) {
	g := vdcm.Group{Owner: ref(vdcm.KindSource, "s"), Level: redgroup.LevelInputTS, Legs: []vdcm.GroupLeg{
		{RawID: "m", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
		{RawID: "b", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1},
		{RawID: "b", Role: redgroup.RoleBackup, Index: 2, Parent: 0, AlternateID: -1},
	}}
	s := stored("g", g)
	pos, ok := matchLegs(s, g)
	if !ok || pos[1] != 1 || pos[2] != 2 {
		t.Fatalf("%v %v", pos, ok)
	}
	three := g
	three.Legs = append(append([]vdcm.GroupLeg(nil), g.Legs...), vdcm.GroupLeg{RawID: "b", Role: redgroup.RoleBackup, Index: 3, Parent: 0, AlternateID: -1})
	if _, ok := matchLegs(s, three); ok {
		t.Fatal("one backup more than stored is a mismatch")
	}
}

func outAlternateGroup(pol redgroup.Policy) vdcm.Group {
	return vdcm.Group{
		Owner: ref(vdcm.KindOutputService, "out-1"), Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect, Policy: pol,
		Legs: []vdcm.GroupLeg{
			{Entity: ref(vdcm.KindProcessingService, "proc-1"), RawID: "proc-1", Role: redgroup.RoleMain, Parent: -1, AlternateID: 0, Name: "Alt 0", Active: bp(true), State: "Active"},
			{Entity: ref(vdcm.KindInputService, "in-jackpot"), RawID: "in-jackpot", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: 0, Active: bp(false), State: "Inactive"},
		},
	}
}

// The output service's own failover policy is part of the group's content: learning it changes the hash (so the stored row is
// rewritten once), and the same policy hashes the same.
func TestOutAlternatePolicyIsPartOfTheContentHash(t *testing.T) {
	hash := func(p redgroup.Policy) string {
		gs, skipped := FromInventory("v1", []vdcm.Group{outAlternateGroup(p)}, labIDs(), t0)
		if skipped != 0 || len(gs) != 1 {
			t.Fatalf("skipped %d, groups %d", skipped, len(gs))
		}
		return ContentHash(gs[0])
	}
	none := hash(redgroup.Policy{})
	rev := hash(redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: ip(3), DelayBackupToMainS: ip(45)})
	if none == rev || rev != hash(redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: ip(3), DelayBackupToMainS: ip(45)}) {
		t.Errorf("hashes: none %s, revertive %s", none, rev)
	}
	if rev == hash(redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: ip(3), DelayBackupToMainS: ip(46)}) {
		t.Error("a delay is not part of the hash")
	}
}
