package correlation

import "testing"

func TestStickyKeepsAMemberWhenTheNameChanges(t *testing.T) {
	// Name changed after a failover, the SID is the same, the upstream output service is already a member.
	if !sameProgrammeSticky(false, true, true) {
		t.Error("a stored pairing must survive a name change while the SID is equal")
	}
	// A first-time pairing with another name is refused, even with an equal SID.
	if sameProgrammeSticky(false, true, false) {
		t.Error("a new pairing needs the normal match")
	}
	// A member whose SID changed is another programme.
	if sameProgrammeSticky(false, false, true) {
		t.Error("another SID is another programme")
	}
	// Equal names are the same programme in every case.
	for _, member := range []bool{false, true} {
		for _, sid := range []bool{false, true} {
			if !sameProgrammeSticky(true, sid, member) {
				t.Errorf("name match, sid=%v member=%v must be the same programme", sid, member)
			}
		}
	}
}

func TestStickyIsTheNameMatchUnlessAlreadyMember(t *testing.T) {
	// For a pairing that is not a member the sticky rule is the legacy name match, which is what the legacy model uses.
	for _, name := range []bool{false, true} {
		for _, sid := range []bool{false, true} {
			if got := sameProgrammeSticky(name, sid, false); got != name {
				t.Errorf("name=%v sid=%v: %v", name, sid, got)
			}
		}
	}
}

func TestStickyNeverPairsBySIDAlone(t *testing.T) {
	// The Gold Plaza, Nova Tournament and Jackpot all have serviceId 1.
	prog := func(name string) []string { return foldNames(name) }
	owner := struct {
		sid   int
		names []string
	}{1, prog("The Gold Plaza")}
	others := []svcRef{
		{sid: 1, names: prog("Nova Tournament")},
		{sid: 1, names: prog("Jackpot")},
		{sid: 1, names: prog("Soccer")},
	}
	for _, o := range others {
		if sameProgrammeOf(owner.sid, owner.names, o, false) {
			t.Errorf("%v must not pair with The Gold Plaza by SID 1", o.names)
		}
	}
	// The one that is already a member (the upstream service took another name after a failover) stays.
	if !sameProgrammeOf(owner.sid, owner.names, others[0], true) {
		t.Error("a member with an equal SID stays")
	}
	// A member with another SID does not.
	if sameProgrammeOf(owner.sid, owner.names, svcRef{sid: 2, names: prog("Nova Tournament")}, true) {
		t.Error("another SID")
	}
	// An unknown SID keeps nothing.
	if sameProgrammeOf(0, owner.names, svcRef{sid: 0, names: prog("Nova Tournament")}, true) {
		t.Error("SID 0 is no identity")
	}
	// Equal names pair, as before.
	if !sameProgrammeOf(1, prog("the gold plaza"), svcRef{sid: 5, names: prog("The Gold Plaza")}, false) {
		t.Error("equal names")
	}
	// Nameless on both sides: the same SID, as sameProgramme says.
	if !sameProgrammeOf(3, nil, svcRef{sid: 3}, false) || sameProgrammeOf(3, nil, svcRef{sid: 4}, false) {
		t.Error("nameless programmes are told apart by SID")
	}
}

// For a programme that is not a member sameProgrammeOf is sameProgramme: nothing changes for the first pairing.
func TestStickyOfFirstPairingIsSameProgramme(t *testing.T) {
	sids := []int{0, 1, 2}
	names := [][]string{nil, {"a"}, {"b"}, {"a", "b"}}
	for _, sid := range sids {
		for _, ns := range names {
			for _, osid := range sids {
				for _, ons := range names {
					o := svcRef{sid: osid, names: ons}
					if got, want := sameProgrammeOf(sid, ns, o, false), sameProgramme(sid, ns, o); got != want {
						t.Errorf("sid=%d names=%v o=%+v: %v want %v", sid, ns, o, got, want)
					}
				}
			}
		}
	}
}
