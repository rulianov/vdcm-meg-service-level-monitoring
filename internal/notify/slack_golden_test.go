package notify

import "testing"

// chatBackupPayload is a backup alarm (a lost backup leg) for the Slack, Teams and webhook goldens.
func chatBackupPayload() DeliveryPayload {
	a := goldenAlarm(3, "redundancy_lost", "warning")
	a.Category, a.EntityName = "redundancy", "SRT caller :55012"
	a.Subject = `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	a.Services = []ServiceRef{{Name: "The Gold Plaza"}}
	return DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}
}

func TestGoldenSlack(t *testing.T) {
	ps := goldenPayloads()
	ps["backup"] = chatBackupPayload()
	for _, name := range []string{"opened", "resolved", "grouped", "backup", "test"} {
		golden(t, name+".slack.json", pretty(slackPayload(goldenMessage(name, ps[name]))))
	}
}
