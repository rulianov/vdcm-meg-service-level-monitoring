package service

import (
	"strings"
	"testing"
)

// DerivedImpactOver changes exactly the two table names, and with the real names it is DerivedImpactSQL itself.
func TestDerivedImpactOver(t *testing.T) {
	for _, s := range []string{"FROM alarm_impact ai", "JOIN alarm a ON"} {
		if n := strings.Count(DerivedImpactSQL, s); n != 1 {
			t.Fatalf("DerivedImpactSQL has %d occurrences of %q, DerivedImpactOver needs exactly 1", n, s)
		}
	}
	if got := DerivedImpactOver("alarm", "alarm_impact"); got != DerivedImpactSQL {
		t.Fatalf("DerivedImpactOver with the table names changed the text:\n%s", got)
	}
	got := DerivedImpactOver("la", "li")
	if !strings.Contains(got, "FROM li ai") || !strings.Contains(got, "JOIN la a ON") || strings.Contains(got, "alarm_impact") {
		t.Fatalf("DerivedImpactOver(la, li):\n%s", got)
	}
	// uuid columns are exposed next to the text ones
	for _, c := range []string{"ai.alarm_id AS alarm_uuid", "ai.service_id AS service_uuid", "AS alarm_id", "AS entity_id", "AS service_id"} {
		if !strings.Contains(DerivedImpactSQL, c) {
			t.Errorf("DerivedImpactSQL lacks %q", c)
		}
	}
}
