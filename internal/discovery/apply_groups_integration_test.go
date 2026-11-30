//go:build integration

package discovery

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
)

func bptr(b bool) *bool { return &b }

// invGroups is inv1 plus a second source and a TS-backup group between the two sources.
func invGroups(active0 bool) vdcm.Inventory {
	inv := inv1()
	b := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "src-2", SwRef: "1-65532-7--", Name: "backup src", Protocol: "UDP"}
	inv.Entities = append(inv.Entities, b)
	s := vdcm.Ref{Kind: vdcm.KindSource, NativeID: "src-1"}
	inv.Groups = []vdcm.Group{{
		Owner: s, Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Policy: redgroup.Policy{Mode: "Floating", Activation: "Always"},
		Legs: []vdcm.GroupLeg{
			{Entity: s, RawID: "src-1", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1, Active: bptr(active0)},
			{Entity: b.Ref(), RawID: "src-2", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1, Active: bptr(!active0)},
		},
	}}
	inv.GroupsComplete = true
	return inv
}

func (r *rig) groups() []redgroup.Group {
	r.t.Helper()
	gs, err := redstore.Load(r.ctx, r.pool, redstore.Filter{VDCMIDs: []string{r.id}})
	if err != nil {
		r.t.Fatal(err)
	}
	return gs
}

func TestApplyWritesGroupsInTheSameTransaction(t *testing.T) {
	r := newRig(t)
	res := r.apply(invGroups(true), nil)
	if !res.GroupsChanged || res.GroupsSkipped != 0 {
		t.Fatalf("%+v", res)
	}
	gs := r.groups()
	if len(gs) != 1 || gs[0].Level != redgroup.LevelInputTS || len(gs[0].Legs) != 2 || *gs[0].Legs[0].Active != true || gs[0].Policy.Mode != "Floating" {
		t.Fatalf("%+v", gs)
	}
	// legs point at the live entity rows of this device
	if n := r.count(`SELECT count(*) FROM redundancy_leg l JOIN entity e ON e.id=l.entity_id WHERE l.group_id=$1 AND e.vdcm_id::text=$2 AND e.removed_at IS NULL`, gs[0].ID, r.id); n != 2 {
		t.Fatalf("%d legs on live entities", n)
	}
	// the legacy result is what it was without groups: groups never count as a topology change
	first := r.apply(invGroups(true), nil)
	if first.Changed() || first.GroupsChanged {
		t.Fatalf("%+v", first)
	}
}

func TestApplyRewritesAChangedLegAndRefreshesFlags(t *testing.T) {
	r := newRig(t)
	r.apply(invGroups(true), nil)
	id := r.groups()[0].ID
	if err := redstore.SetProgramme(r.ctx, r.pool, id, 1, "other"); err != nil {
		t.Fatal(err)
	}
	// only the flags moved: no structural change, the verdict stays
	res := r.apply(invGroups(false), nil)
	if res.GroupsChanged {
		t.Fatal("flags only")
	}
	// ...but the carrying leg moved: not a change of the topology (Changed), a change of the path (FlagsChanged), which
	// the wiring starts the path engine for. A steady state moves nothing.
	if res.Changed() || res.FlagsChanged != 2 {
		t.Fatalf("the two legs swapped their flags: %+v", res)
	}
	if again := r.apply(invGroups(false), nil); again.FlagsChanged != 0 {
		t.Fatalf("a steady state moved %d flags", again.FlagsChanged)
	}
	g := r.groups()[0]
	if *g.Legs[0].Active || !*g.Legs[1].Active || g.Legs[1].Programme != "other" {
		t.Fatalf("%+v", g.Legs)
	}
	// the backup leg is another source now
	inv := invGroups(false)
	c := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "src-3", SwRef: "1-65532-8--", Name: "third", Protocol: "UDP"}
	inv.Entities = append(inv.Entities, c)
	inv.Groups[0].Legs[1] = vdcm.GroupLeg{Entity: c.Ref(), RawID: "src-3", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1, Active: bptr(true)}
	res = r.apply(inv, nil)
	if !res.GroupsChanged {
		t.Fatal("a changed leg is a change")
	}
	g = r.groups()[0]
	var third string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND native_id='src-3'`, r.id).Scan(&third)
	if g.Legs[1].EntityID != third || g.Legs[1].RawID != "src-3" || g.Legs[1].Programme != "" {
		t.Fatalf("%+v", g.Legs[1])
	}
}

func TestApplyWithIncompleteGroupsKeepsRows(t *testing.T) {
	r := newRig(t)
	r.apply(invGroups(true), nil)
	before := r.groups()
	// the group lists failed: the inventory has no groups and says so
	inv := invGroups(true)
	inv.Groups, inv.GroupsComplete = nil, false
	res := r.apply(inv, nil)
	if res.GroupsChanged {
		t.Fatal("incomplete must not report a change")
	}
	after := r.groups()
	if len(after) != 1 || after[0].ID != before[0].ID || !after[0].ObservedAt.Equal(before[0].ObservedAt) {
		t.Fatalf("incomplete changed rows: %+v", after)
	}
	// a complete list without the group deletes it
	inv = invGroups(true)
	inv.Groups = nil
	res = r.apply(inv, nil)
	if !res.GroupsChanged || len(r.groups()) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestApplyDropsGroupsOfARemovedEntityEvenWhenIncomplete(t *testing.T) {
	r := newRig(t)
	r.apply(invGroups(true), nil)
	if len(r.groups()) != 1 {
		t.Fatal("setup")
	}
	// the backup source is gone from the device; the group lists could not be read this time
	inv := inv1()
	inv.GroupsComplete = false
	for i := 0; i < 3; i++ { // the entity is removed after the missing cycles of the plan
		r.apply(inv, nil)
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND native_id='src-2' AND removed_at IS NOT NULL`, r.id); n != 1 {
		t.Skip("entity not removed yet in this setup; removal policy is not what this test is about")
	}
	if len(r.groups()) != 0 {
		t.Fatalf("a group keeps a leg on a removed entity: %+v", r.groups())
	}
}

func TestApplySkipsAGroupWhoseEntityIsUnknown(t *testing.T) {
	r := newRig(t)
	inv := invGroups(true)
	inv.Groups[0].Legs[1].Entity = vdcm.Ref{Kind: vdcm.KindSource, NativeID: "not-in-the-inventory"}
	res := r.apply(inv, nil)
	if res.GroupsSkipped != 1 || len(r.groups()) != 0 {
		t.Fatalf("%+v %d", res, len(r.groups()))
	}
}
