package notify

import (
	"strings"
	"testing"
)

// The message names the real network endpoint after the entity: "(net :34004)". The entity name itself is unchanged
// (rules match on it), and an alarm without an endpoint reads as before.
func TestWhereCarriesTheNetworkEndpoint(t *testing.T) {
	a := goldenAlarm(9, "SRT input link lost", "major")
	if got := a.Where(); got != "vdcm-lab-1 › Output TS 3" {
		t.Fatalf("without an endpoint: %q", got)
	}
	for net, want := range map[string]string{
		":34004":              "vdcm-lab-1 › Output TS 3 (net :34004)",
		"← 192.0.2.16:34001":  "vdcm-lab-1 › Output TS 3 (net ← 192.0.2.16:34001)",
		"→ 203.0.113.12:5000": "vdcm-lab-1 › Output TS 3 (net → 203.0.113.12:5000)",
	} {
		a.EntityNet = net
		if got := a.Where(); got != want {
			t.Errorf("Where() = %q, want %q", got, want)
		}
	}
	if a.EntityName != "Output TS 3" {
		t.Errorf("the entity name changed: %q", a.EntityName)
	}
	// In the text and the HTML of the message.
	a.EntityNet = "→ 203.0.113.12:5000"
	m := BuildMessage("d3", DeliveryPayload{Rule: "NOC", Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "", goldenNow)
	if !strings.Contains(m.Text(), "Where: vdcm-lab-1 › Output TS 3 (net → 203.0.113.12:5000)") ||
		!strings.Contains(m.HTML(), "Output TS 3 (net → 203.0.113.12:5000)") {
		t.Errorf("the message lacks the endpoint:\n%s", m.Text())
	}
	// A redundancy alarm keeps its subject after the entity.
	a.Category, a.Subject = "redundancy", "Backup lost: x"
	if got := a.Where(); got != "vdcm-lab-1 › Output TS 3 (net → 203.0.113.12:5000) › Backup lost: x" {
		t.Errorf("redundancy where: %q", got)
	}
}
