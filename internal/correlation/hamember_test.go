package correlation

import (
	"errors"
	"strings"
	"testing"
)

// state builds a membership state: groups g1 (pair "Mux pair"), g2 (pool "Pool") and the devices.
func haState(devs ...HAMemberRef) HAState {
	st := HAState{Groups: map[string]HAGroupRef{
		"g1": {ID: "g1", Name: "Mux pair", Type: HAPair},
		"g2": {ID: "g2", Name: "Pool", Type: HAPool},
	}, Devices: map[string]HAMemberRef{}}
	for _, d := range devs {
		if d.Role == "" {
			d.Role = "standalone"
		}
		if d.Name == "" {
			d.Name = strings.ToUpper(d.ID)
		}
		st.Devices[d.ID] = d
	}
	return st
}

func resolveOne(t *testing.T, st HAState, ch ...MembershipChange) (MembershipResult, error) {
	t.Helper()
	return ResolveMembership(st, ch)
}

func wantAfter(t *testing.T, res MembershipResult, id, group, role string) {
	t.Helper()
	if a, ok := res.After[id]; !ok || a.Group != group || a.Role != role {
		t.Errorf("%s after = %+v (ok %v), want group %q role %q", id, a, ok, group, role)
	}
}

func wantIssue(t *testing.T, err error, contains string) *MembershipError {
	t.Helper()
	var me *MembershipError
	if !errors.As(err, &me) {
		t.Fatalf("want a membership error containing %q, got %v", contains, err)
	}
	if !strings.Contains(me.Error(), contains) {
		t.Fatalf("error %q does not contain %q", me.Error(), contains)
	}
	return me
}

// The nine inconsistent states of the design (section 2.2), one by one, through the one function.
func TestResolveMembershipTheInconsistentStates(t *testing.T) {
	t.Run("P1 a role alone is a declaration with a warning", func(t *testing.T) {
		res, err := resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a", Role: "main"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "", "main")
		if len(res.Warnings["a"]) != 1 || !strings.Contains(res.Warnings["a"][0], "not in an HA group") {
			t.Errorf("warnings %v", res.Warnings)
		}
		// a pool role gets the pool warning
		res, _ = resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a", Role: "spare"})
		if len(res.Warnings["a"]) != 1 || !strings.Contains(res.Warnings["a"][0], "pool") {
			t.Errorf("warnings %v", res.Warnings)
		}
	})

	t.Run("P2 joining a group names the role, a declared role is the default", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "m1", Role: "main"}, HAMemberRef{ID: "m2", Role: "backup"})
		res, err := resolveOne(t, st,
			MembershipChange{VDCMID: "m1", Group: "g1"}, MembershipChange{VDCMID: "m2", Group: "g1"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "m1", "g1", "main")
		wantAfter(t, res, "m2", "g1", "backup")
		if len(res.Warnings) != 0 {
			t.Errorf("warnings %v", res.Warnings)
		}
		// explicit roles win over the declaration; the roles can be swapped in one request
		res, err = resolveOne(t, st,
			MembershipChange{VDCMID: "m1", Group: "g1", Role: "backup"}, MembershipChange{VDCMID: "m2", Group: "g1", Role: "main"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "m1", "g1", "backup")
		wantAfter(t, res, "m2", "g1", "main")
	})

	t.Run("P3 a group without a role is the free slot, not standalone", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "a"}, HAMemberRef{ID: "b"}, HAMemberRef{ID: "c"},
			HAMemberRef{ID: "x", Group: "g1", Role: "main"})
		res, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g1"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "g1", "backup")
		// the pair is full now
		st.Devices["y"] = HAMemberRef{ID: "y", Name: "Y", Group: "g1", Role: "backup"}
		_, err = resolveOne(t, st, MembershipChange{VDCMID: "b", Group: "g1"})
		wantIssue(t, err, "already has a main and a backup")
		// an empty pair gives main; a pool gives member
		res, err = resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a", Group: "g1"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "g1", "main")
		res, err = resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a", Group: "g2"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "g2", "member")
		// standalone with a group is a contradiction
		_, err = resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a", Group: "g1", Role: "standalone"})
		wantIssue(t, err, "standalone cannot have a group")
		// standalone alone means leave the group
		res, err = resolveOne(t, haState(HAMemberRef{ID: "a", Group: "g1", Role: "main"}), MembershipChange{VDCMID: "a", Role: "standalone"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "", "standalone")
		if len(res.Warnings) != 0 {
			t.Errorf("leaving is not a warning: %v", res.Warnings)
		}
	})

	t.Run("P4 the group as a whole must be valid", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "a"}, HAMemberRef{ID: "b"}, HAMemberRef{ID: "c"},
			HAMemberRef{ID: "m", Group: "g1", Role: "main"})
		for name, ch := range map[string]MembershipChange{
			"two mains":           {VDCMID: "a", Group: "g1", Role: "main"},
			"a member in a pair":  {VDCMID: "a", Group: "g1", Role: "member"},
			"a spare in a pair":   {VDCMID: "a", Group: "g1", Role: "spare"},
			"a main in a pool":    {VDCMID: "a", Group: "g2", Role: "main"},
			"a backup in a pool":  {VDCMID: "a", Group: "g2", Role: "backup"},
			"an unknown group":    {VDCMID: "a", Group: "nope", Role: "main"},
			"a bad role":          {VDCMID: "a", Group: "g1", Role: "king"},
			"join and leave":      {VDCMID: "a", Group: "g1", Leave: true},
			"role-only bad words": {VDCMID: "a", Role: "king"},
		} {
			if _, err := resolveOne(t, st, ch); err == nil {
				t.Errorf("%s: accepted", name)
			} else if !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrNoGroup) {
				t.Errorf("%s: %v", name, err)
			}
		}
		// the message names the group and the device, not an id
		_, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g1", Role: "main"})
		me := wantIssue(t, err, `HA group "Mux pair"`)
		if strings.Contains(me.Error(), "member a") || !strings.Contains(me.Error(), "one main and one backup") {
			t.Errorf("message %q", me.Error())
		}
		// a third device in a pair
		st.Devices["y"] = HAMemberRef{ID: "y", Name: "Y", Group: "g1", Role: "backup"}
		_, err = resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g1", Role: "backup"})
		wantIssue(t, err, "at most two members")
		// a role change that makes two mains is refused, and so is leaving to a place that does not fit
		_, err = resolveOne(t, st, MembershipChange{VDCMID: "y", Role: "main"})
		wantIssue(t, err, "one main and one backup")
	})

	t.Run("P5 and P6 leaving leaves a vacancy and nothing else", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "m", Group: "g1", Role: "main"}, HAMemberRef{ID: "b", Group: "g1", Role: "backup"},
			HAMemberRef{ID: "n"})
		res, err := resolveOne(t, st, MembershipChange{VDCMID: "b", Leave: true})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "b", "", "standalone")
		if _, ok := res.After["m"]; ok {
			t.Error("the surviving member is not touched")
		}
		// the replacement takes the free slot in one request: the old one leaves, the new one joins without a role
		res, err = resolveOne(t, st, MembershipChange{VDCMID: "b", Leave: true}, MembershipChange{VDCMID: "n", Group: "g1"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "b", "", "standalone")
		wantAfter(t, res, "n", "g1", "backup")
		// leave with a role is a declaration
		res, err = resolveOne(t, st, MembershipChange{VDCMID: "b", Leave: true, Role: "backup"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "b", "", "backup")
		if len(res.Warnings["b"]) == 0 {
			t.Error("a declaration warns")
		}
	})

	t.Run("P7 pool roles are member and spare", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "a"}, HAMemberRef{ID: "b", Role: "backup"}, HAMemberRef{ID: "c", Role: "spare"})
		res, err := resolveOne(t, st,
			MembershipChange{VDCMID: "a", Group: "g2"}, MembershipChange{VDCMID: "b", Group: "g2"}, MembershipChange{VDCMID: "c", Group: "g2"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "g2", "member")
		wantAfter(t, res, "b", "g2", "spare") // a declared backup is the spare of a pool
		wantAfter(t, res, "c", "g2", "spare")
		// a pool stored by an older release with main/backup stays readable: members that are not touched are not judged
		st = haState(HAMemberRef{ID: "a"}, HAMemberRef{ID: "old1", Group: "g2", Role: "main"}, HAMemberRef{ID: "old2", Group: "g2", Role: "backup"})
		if _, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g2", Role: "member"}); err != nil {
			t.Errorf("legacy members of a pool must not block a new member: %v", err)
		}
	})

	t.Run("a move between groups is refused when asked not to", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "a", Group: "g1", Role: "main"})
		_, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g2", Role: "member", NoMove: true})
		if !errors.Is(err, ErrMemberTaken) {
			t.Fatalf("%v", err)
		}
		// PATCH /vdcms may move: the device leaves the old group (a vacancy) and joins the new one
		res, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g2", Role: "member"})
		if err != nil {
			t.Fatal(err)
		}
		wantAfter(t, res, "a", "g2", "member")
	})

	t.Run("an unknown device, and an empty request", func(t *testing.T) {
		_, err := resolveOne(t, haState(), MembershipChange{VDCMID: "ghost", Role: "main"})
		if !errors.Is(err, ErrNoVDCM) {
			t.Errorf("%v", err)
		}
		res, err := resolveOne(t, haState(HAMemberRef{ID: "a"}), MembershipChange{VDCMID: "a"})
		if err != nil || len(res.After) != 0 || len(res.Changed()) != 0 {
			t.Errorf("%v %+v", err, res)
		}
	})

	t.Run("the same state again changes nothing", func(t *testing.T) {
		st := haState(HAMemberRef{ID: "a", Group: "g1", Role: "main"}, HAMemberRef{ID: "b", Group: "g1", Role: "backup"})
		res, err := resolveOne(t, st, MembershipChange{VDCMID: "a", Group: "g1"}, MembershipChange{VDCMID: "b", Group: "g1", Role: "backup"})
		if err != nil || len(res.Changed()) != 0 {
			t.Errorf("%v changed %v", err, res.Changed())
		}
	})
}

// A group that is invalid from older data refuses a change that touches it, with the group's own message.
func TestResolveMembershipLegacyGroupIsNamed(t *testing.T) {
	st := haState(HAMemberRef{ID: "a"}, HAMemberRef{ID: "x", Group: "g1", Role: "main"}, HAMemberRef{ID: "y", Group: "g1", Role: "main"})
	_, err := ResolveMembership(st, []MembershipChange{{VDCMID: "a", Group: "g1", Role: "backup"}})
	wantIssue(t, err, `HA group "Mux pair"`)
	// leaving the invalid group is always possible
	if _, err := ResolveMembership(st, []MembershipChange{{VDCMID: "x", Leave: true}}); err != nil {
		t.Errorf("leaving an invalid group: %v", err)
	}
}
