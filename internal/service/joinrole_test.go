package service

import (
	"math/rand"
	"testing"
)

var allRoles = []string{RoleInput, RoleProcessing, RoleProfile, RoleOutput, RolePackager, RoleDecodeOut, RoleSource, RoleOutputTS, RoleReceiver, RoleLeg}

// engineJoinBefore is the join the correlation engine used before JoinRole existed (internal/correlation/services.go buildXService):
// JoinRole must be exactly it, so that moving the engine onto JoinRole changes nothing there.
func engineJoinBefore(cur, role string) string {
	switch {
	case cur == RoleLeg && role != RoleLeg:
		return role
	case role != RoleLeg && role < cur:
		return role
	}
	return cur
}

func TestJoinRoleIsTheEngineRule(t *testing.T) {
	for _, a := range allRoles {
		for _, b := range allRoles {
			if got, want := JoinRole(a, b), engineJoinBefore(a, b); got != want {
				t.Errorf("JoinRole(%q, %q) = %q, the engine joined %q", a, b, got, want)
			}
		}
	}
}

func TestJoinRoleACarryRoleBeatsALeg(t *testing.T) {
	for _, r := range allRoles {
		if r == RoleLeg {
			continue
		}
		if JoinRole(RoleLeg, r) != r || JoinRole(r, RoleLeg) != r {
			t.Errorf("leg and %q join to %q / %q, want %q", r, JoinRole(RoleLeg, r), JoinRole(r, RoleLeg), r)
		}
	}
	// The case of the lab (Syncast Sport): the old Syncer took the smaller string, "leg" < "source".
	if got := JoinRole(RoleLeg, RoleSource); got != RoleSource {
		t.Fatalf("leg + source = %q, want source", got)
	}
	if JoinRole(RoleLeg, RoleLeg) != RoleLeg {
		t.Fatal("leg + leg is a leg")
	}
}

// The join must not depend on the order of the parts: commutative, associative, idempotent, and any fold of a shuffled list of roles
// gives the same role.
func TestJoinRoleIsOrderIndependent(t *testing.T) {
	for _, a := range allRoles {
		if JoinRole(a, a) != a {
			t.Errorf("JoinRole(%q, %q) is not %q", a, a, a)
		}
		for _, b := range allRoles {
			if JoinRole(a, b) != JoinRole(b, a) {
				t.Errorf("JoinRole(%q, %q) = %q but JoinRole(%q, %q) = %q", a, b, JoinRole(a, b), b, a, JoinRole(b, a))
			}
			for _, c := range allRoles {
				if JoinRole(JoinRole(a, b), c) != JoinRole(a, JoinRole(b, c)) {
					t.Errorf("not associative on %q %q %q", a, b, c)
				}
			}
		}
	}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 500; i++ {
		n := 1 + r.Intn(6)
		roles := make([]string, n)
		for k := range roles {
			roles[k] = allRoles[r.Intn(len(allRoles))]
		}
		fold := func(rs []string) string {
			out := rs[0]
			for _, x := range rs[1:] {
				out = JoinRole(out, x)
			}
			return out
		}
		want := fold(roles)
		for s := 0; s < 5; s++ {
			r.Shuffle(n, func(i, j int) { roles[i], roles[j] = roles[j], roles[i] })
			if got := fold(roles); got != want {
				t.Fatalf("fold of %v = %q, another order gave %q", roles, got, want)
			}
		}
	}
}
