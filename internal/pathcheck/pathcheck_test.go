package pathcheck

import (
	"testing"

	"vdcm-monitor/internal/path"
)

func TestFindingKeyIsStableAndPerFinding(t *testing.T) {
	a := Finding{ServiceID: "s1", ServiceName: "OCI", VDCMID: "v1", Diagnostic: path.Diagnostic{Code: "link_same_group_label", Detail: "d1", Devices: []string{"v1", "v2"}}}
	b := a
	if a.Key() != b.Key() {
		t.Fatal("the key must not change between cycles")
	}
	b.Diagnostic.Detail = "d2"
	if a.Key() == b.Key() {
		t.Fatal("two findings of one service are two alarms")
	}
	c := a.Condition()
	if c.Name != AlarmName || c.Key != a.Key() || c.Detail["serviceId"] != "s1" || c.Subject == "" {
		t.Fatalf("%+v", c)
	}
}
