package notify

import (
	"strings"
	"testing"
)

// The notification of a lost or degraded backup says so, names the leg, the programme and the failing block (the subject
// of the monitor's redundancy_lost and redundancy_degraded alarms, internal/redundancy/groups.go).
func TestBackupAlarmsAreWordedForTheOperator(t *testing.T) {
	lost := goldenAlarm(1, "redundancy_lost", "warning")
	lost.Category = "redundancy"
	lost.EntityName = "SRT caller :55012"
	lost.Subject = `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	degraded := lost
	degraded.ID, degraded.Name = "00000000-0000-4000-8000-000000000002", "redundancy_degraded"
	degraded.Subject = `Service The Gold Plaza: Backup degraded: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") has a degraded feed chain, ` +
		`it may not deliver when it is needed (feed chain: OUT SRT :26010 on Source state WARNING)`
	other := goldenAlarm(3, "redundancy_lost", "warning") // the main of a group that runs on its backup: not a lost backup
	other.Category, other.Subject = "redundancy", "Service X: main IN s-0 on dev-A is not healthy, the service runs on a backup"

	if lost.DisplayName() != "Backup lost" || degraded.DisplayName() != "Backup degraded" || other.DisplayName() != "redundancy_lost" {
		t.Fatalf("%q %q %q", lost.DisplayName(), degraded.DisplayName(), other.DisplayName())
	}
	m := BuildMessage("d1", DeliveryPayload{Rule: "NOC", Event: EventOpen, Alarms: []AlarmFacts{lost}, Total: 1}, "https://monitor.example.com", goldenNow)
	text := m.Text()
	for _, want := range []string{"Alarm opened: Backup lost", "- Backup lost (warning)", "SRT caller :55012", `programme "Nova Tournament"`, "Transcode Nova Tournament on Source alarm Service Loss"} {
		if !strings.Contains(text, want) {
			t.Errorf("the message lacks %q:\n%s", want, text)
		}
	}
	m = BuildMessage("d2", DeliveryPayload{Rule: "NOC", Event: EventOpen, Alarms: []AlarmFacts{degraded}, Total: 1}, "", goldenNow)
	for _, want := range []string{"Alarm opened: Backup degraded", "- Backup degraded (warning)", "OUT SRT :26010 on Source state WARNING"} {
		if !strings.Contains(m.Text(), want) {
			t.Errorf("the text lacks %q:\n%s", want, m.Text())
		}
	}
	for _, want := range []string{"Backup degraded", "OUT SRT :26010 on Source state WARNING"} {
		if !strings.Contains(m.HTML(), want) {
			t.Errorf("the HTML lacks %q", want)
		}
	}
	// Rules keep matching the alarm's own name; other alarms and categories are worded as before.
	if lost.Name != "redundancy_lost" || goldenAlarm(9, "SRT input link lost", "major").Where() != "vdcm-lab-1 › Output TS 3" {
		t.Fatal("the name and the where of other alarms are unchanged")
	}
}
