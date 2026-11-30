package notify

import "testing"

func TestGoldenWebhook(t *testing.T) {
	ps := goldenPayloads()
	ps["backup"] = chatBackupPayload()
	for _, name := range []string{"opened", "backup"} {
		golden(t, name+".webhook.json", pretty(webhookPayload(goldenMessage(name, ps[name]))))
	}
	golden(t, "opened.alertmanager.json", pretty(alertmanagerPayload(goldenMessage("opened", ps["opened"]))))
	golden(t, "backup.alertmanager.json", pretty(alertmanagerPayload(goldenMessage("backup", ps["backup"]))))
}
