package query

import (
	"testing"
	"time"

	"vdcm-monitor/internal/service"
)

func TestFoldUnitIdentityIsTheLeastReliableMember(t *testing.T) {
	now := time.Now()
	a := serviceSummary{ID: "a", Name: "News", Health: "OK", HealthSince: now, Identity: &serviceIdentity{Basis: "name", Confidence: 0.8, Reliable: true}}
	b := serviceSummary{ID: "b", Name: "Program 3 @ file", Health: "OK", HealthSince: now, Identity: &serviceIdentity{Basis: "generic_name", Confidence: 0.4, Reason: "x"}}
	c := serviceSummary{ID: "c", Name: "Other", Health: "OK", HealthSince: now}
	u := foldUnit("a", []serviceSummary{a, b, c})
	if u.Identity == nil || u.Identity.Basis != "generic_name" || u.Identity.Service != "Program 3 @ file" || u.Identity.Reliable {
		t.Fatalf("%+v", u.Identity)
	}
	if one := foldUnit("a", []serviceSummary{a}); one.Identity == nil || one.Identity.Service != "" {
		t.Fatalf("a single service names nobody: %+v", one.Identity)
	}
	if none := foldUnit("c", []serviceSummary{c}); none.Identity != nil {
		t.Fatalf("not assessed: %+v", none.Identity)
	}
	if service.ReliableIdentity != 0.70 {
		t.Fatal("the threshold of the docs")
	}
}
