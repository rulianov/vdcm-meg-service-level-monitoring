package notify

import "testing"

func TestGoldenTeams(t *testing.T) {
	ps := goldenPayloads()
	ps["backup"] = chatBackupPayload()
	for _, name := range []string{"opened", "resolved", "grouped", "backup"} {
		golden(t, name+".teams.json", pretty(teamsPayload(goldenMessage(name, ps[name]))))
	}
}
