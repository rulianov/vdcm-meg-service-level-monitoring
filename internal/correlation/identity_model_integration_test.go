//go:build integration

package correlation_test

import (
	"slices"
	"sort"
	"testing"
)

// The identity list (Admin › Service identity) and the override results describe the services the round stored, in the
// model in force: after a settled round every live service has exactly one identity entry and no entry names a service the
// next round would create (an internal note that is not part of this repository). Before the fix Compute always ran the
// legacy model, so under groups these corpora listed merged or missing services.
func TestIdentityListFollowsTheModel(t *testing.T) {
	for _, corpus := range []string{"out_alternate", "shared_backup", "svc_alternate_backup", "whole_lab"} {
		for _, model := range []string{"legacy", "groups"} {
			t.Run(corpus+"/"+model, func(t *testing.T) {
				p := newPipeline(t, corpus, model, nil, nil)
				p.settle()
				ids, err := p.eng.Identities(p.ctx)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, s := range ids {
					if s.ServiceID == "" {
						t.Errorf("entry %q names a service the next round would create, not a stored one", s.Name)
						continue
					}
					got = append(got, s.ServiceID)
				}
				sort.Strings(got)
				if want := p.liveIDs(); !slices.Equal(got, want) {
					t.Fatalf("identity entries %d, live services %d: the list does not describe the stored services", len(got), len(want))
				}
			})
		}
	}
}
