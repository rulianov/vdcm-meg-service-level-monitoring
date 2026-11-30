package correlation

import (
	"testing"

	"vdcm-monitor/internal/service"
)

// The veto of the groups-model reconcile (two programmes of different names are not merged into one identity) does not apply to what the
// operator decided: a merge across the entities of a one_programme or same_service override, or of a programme override that was just removed.
func TestOperatorJoinLiftsTheVetoOfTheReconcile(t *testing.T) {
	out := func(id string) map[string]string { return map[string]string{"out-" + id: service.RoleOutput} }
	soc := haveSvc("soc", "d:a", "Soccer", 1, out("a"))
	oci := haveSvc("oci", "d:b", "OCI", 2, out("b"))
	merged := wantSvc("d:a", "Soccer", map[string]string{"out-a": service.RoleOutput, "out-b": service.RoleOutput})
	have := []ExistingService{soc, oci}

	plan := ReconcileModel("groups", []XService{merged}, have)
	if len(plan.Retire) != 1 || plan.Retire[0].ForwardTo != "" {
		t.Fatalf("without the operator the two programmes are not forwarded (the veto): %+v", plan.Retire)
	}
	for _, typ := range []string{"one_programme", "same_service", "different_programme_released", "one_programme_released"} {
		ov := []Override{{ID: "o", Type: typ, EntityIDs: []string{"out-a", "out-b"}}}
		plan = ReconcileModelWith("groups", []XService{merged}, have, operatorJoins(ov))
		if len(plan.Retire) != 1 || plan.Retire[0].ID != "oci" || plan.Retire[0].ForwardTo != "soc" {
			t.Errorf("%s: the absorbed service is forwarded: %+v", typ, plan.Retire)
		}
		merges := 0
		for _, e := range plan.Events {
			if e.Change == "merged" {
				merges++
			}
		}
		if merges != 2 {
			t.Errorf("%s: a merged event on each side: %d", typ, merges)
		}
	}
	// Overrides that keep services apart, and an override over other entities, change nothing.
	for _, ov := range [][]Override{
		{{ID: "o", Type: "different_programme", EntityIDs: []string{"out-a", "out-b"}}},
		{{ID: "o", Type: "never_merge", EntityIDs: []string{"out-a", "out-b"}}},
		{{ID: "o", Type: "one_programme", EntityIDs: []string{"out-a", "out-z"}}},
	} {
		plan = ReconcileModelWith("groups", []XService{merged}, have, operatorJoins(ov))
		if len(plan.Retire) != 1 || plan.Retire[0].ForwardTo != "" {
			t.Errorf("%s: still vetoed: %+v", ov[0].Type, plan.Retire)
		}
	}
}
