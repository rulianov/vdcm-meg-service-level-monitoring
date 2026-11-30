package sla

import (
	"testing"
	"time"
)

func hop(stage int, vdcm, leg string, active bool) PathHop {
	return PathHop{Stage: stage, VDCMID: vdcm, VDCMName: "name-" + vdcm, Leg: leg, Active: active}
}

func ver(svc string, n int, at time.Time, hops ...PathHop) PathVersion {
	return PathVersion{ServiceID: svc, Version: n, At: at, Hops: hops}
}

func TestDeriveFailoversFindsActiveLegChanges(t *testing.T) {
	t0 := atDay(0, 1)
	vs := []PathVersion{
		ver("s1", 1, t0, hop(1, "a", "main", true), hop(1, "b", "backup", false), hop(2, "c", "main", true)),
		// the main leg of stage 1 fails over to the backup
		ver("s1", 2, t0.Add(time.Hour), hop(1, "a", "main", false), hop(1, "b", "backup", true), hop(2, "c", "main", true)),
		// nothing relevant changes (a health value, say): not a failover
		ver("s1", 3, t0.Add(2*time.Hour), hop(1, "a", "main", false), hop(1, "b", "backup", true), hop(2, "c", "main", true)),
		// and back
		ver("s1", 4, t0.Add(3*time.Hour), hop(1, "a", "main", true), hop(1, "b", "backup", false), hop(2, "c", "main", true)),
	}
	got := DeriveFailovers(vs)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Kind != KindFailover || got[0].Stage != 1 || got[0].From != "name-a (main)" || got[0].To != "name-b (backup)" || !got[0].At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("%+v", got[0])
	}
	if got[1].Kind != KindSwitchBack || !got[1].At.Equal(t0.Add(3*time.Hour)) {
		t.Fatalf("%+v", got[1])
	}
}

func TestDeriveFailoversIgnoresStagesWithoutAnActiveHopAndUnsortedInput(t *testing.T) {
	t0 := atDay(0, 1)
	vs := []PathVersion{
		ver("s1", 3, t0.Add(2*time.Hour), hop(1, "a", "main", true)),
		ver("s1", 1, t0, hop(1, "a", "main", true)),
		// an unresolved path has no active hop: neither leaving nor entering that state is a failover
		ver("s1", 2, t0.Add(time.Hour), hop(1, "a", "main", false)),
		// another service is compared with its own versions only
		ver("s2", 1, t0, hop(1, "x", "main", true)),
	}
	if got := DeriveFailovers(vs); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestDeriveFailoversPoolSpareTakingOver(t *testing.T) {
	t0 := atDay(0, 1)
	got := DeriveFailovers([]PathVersion{
		ver("s1", 1, t0, hop(1, "a", "pool", true)),
		ver("s1", 2, t0.Add(time.Minute), hop(1, "b", "pool", true)),
	})
	if len(got) != 1 || got[0].Kind != KindFailover {
		t.Fatalf("a spare taking over is a failover: %+v", got)
	}
}

func aaHop(stage int, vdcm, leg string, active bool) PathHop {
	h := hop(stage, vdcm, leg, active)
	h.HAMode = "active_active"
	return h
}

// In an active/active pair both devices carry the service: a partner dropping out, coming back, or the pair being
// switched to the mode is no failover and no switch-back. A stage of another pair in the same service still is.
func TestDeriveFailoversIgnoresActiveActivePairs(t *testing.T) {
	t0 := atDay(0, 1)
	vs := []PathVersion{
		ver("s1", 1, t0, aaHop(1, "a", "main", true), aaHop(1, "b", "backup", true), hop(2, "c", "main", true), hop(2, "d", "backup", false)),
		// the main device drops out: the active hop set changes, but nothing fails over
		ver("s1", 2, t0.Add(time.Hour), aaHop(1, "a", "main", false), aaHop(1, "b", "backup", true), hop(2, "c", "main", true), hop(2, "d", "backup", false)),
		// it comes back
		ver("s1", 3, t0.Add(2*time.Hour), aaHop(1, "a", "main", true), aaHop(1, "b", "backup", true), hop(2, "c", "main", false), hop(2, "d", "backup", true)),
	}
	got := DeriveFailovers(vs)
	if len(got) != 1 || got[0].Stage != 2 || got[0].Kind != KindFailover {
		t.Fatalf("only the active/standby stage 2 fails over: %+v", got)
	}
	// The version in which the operator turns the mode on is no failover either (the old side has no mode).
	got = DeriveFailovers([]PathVersion{
		ver("s2", 1, t0, hop(1, "a", "main", false), hop(1, "b", "backup", true)),
		ver("s2", 2, t0.Add(time.Hour), aaHop(1, "a", "main", true), aaHop(1, "b", "backup", true)),
	})
	if len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	// And the same two versions without the mode are a switch-back.
	got = DeriveFailovers([]PathVersion{
		ver("s2", 1, t0, hop(1, "a", "main", false), hop(1, "b", "backup", true)),
		ver("s2", 2, t0.Add(time.Hour), hop(1, "a", "main", true), hop(1, "b", "backup", false)),
	})
	if len(got) != 1 || got[0].Kind != KindSwitchBack {
		t.Fatalf("%+v", got)
	}
}
