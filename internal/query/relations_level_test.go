package query

import (
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/service"
)

// The level and the role of the backup leg come from the relation (the redundancy group behind it) and are passed on as they
// are; a relation of the legacy model has neither and the JSON does not change.
func TestRelationsOfCarryLevelAndLegRole(t *testing.T) {
	other := map[string]relatedService{
		"nova": {Name: "Nova Tournament", Health: "OK"},
		"jeo":  {Name: "Jackpot", Health: "OK"},
		"soc":  {Name: "Soccer", Health: "OK"},
		"alt":  {Name: "Studio B", Health: "OK"},
	}
	via := map[string]relationVia{"b": {EntityID: "b", VDCMID: "d", VDCMName: "xCoder 01", Label: "IN"}}
	pairs := []service.BackupRelation{
		{MainID: "gp", BackupID: "nova", BackupEntity: "b", Index: 1, Kind: service.RelKindTSBackup, LegRole: "backup"},
		{MainID: "gp", BackupID: "jeo", BackupEntity: "b", Index: 1, Kind: service.RelKindSvcAlternate, LegRole: "backup"},
		{MainID: "gp", BackupID: "soc", BackupEntity: "b", Index: 1, Kind: service.RelKindOutAlternate, LegRole: "backup"},
		{MainID: "gp", BackupID: "alt", BackupEntity: "b", Index: 2, Kind: service.RelKindSvcAlternate, LegRole: "alternate"},
	}
	got := relationsOf([]string{"gp"}, pairs, other, via)
	if len(got) != 4 {
		t.Fatalf("one relation per other service: %+v", got)
	}
	by := map[string]serviceRelation{}
	for _, r := range got {
		by[r.ServiceID] = r
	}
	for id, want := range map[string][2]string{
		"nova": {"ts_backup", "backup"},
		"jeo":  {"svc_alternate", "backup"},
		"soc":  {"out_alternate", "backup"},
		"alt":  {"svc_alternate", "alternate"},
	} {
		if r := by[id]; r.Level != want[0] || r.LegRole != want[1] || r.Kind != relBackedUpBy {
			t.Errorf("%s: level %q legRole %q kind %q, want %v", id, r.Level, r.LegRole, r.Kind, want)
		}
	}
	// Seen from the backup side the level and the role are the same fact.
	back := relationsOf([]string{"alt"}, pairs, map[string]relatedService{"gp": {Name: "The Gold Plaza", Health: "OK"}}, via)
	if len(back) != 1 || back[0].Kind != relBackupOf || back[0].Level != "svc_alternate" || back[0].LegRole != "alternate" {
		t.Fatalf("seen from the alternate: %+v", back)
	}
}

func TestRelationsOfKeepsTwoLevelsOfOnePairApart(t *testing.T) {
	other := map[string]relatedService{"b": {Name: "B"}}
	via := map[string]relationVia{"e": {EntityID: "e"}}
	pairs := []service.BackupRelation{
		{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1, Kind: service.RelKindTSBackup},
		{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1, Kind: service.RelKindSvcAlternate},
	}
	if got := relationsOf([]string{"m"}, pairs, other, via); len(got) != 2 {
		t.Fatalf("a TS backup and a service alternate of the same pair are two relations: %+v", got)
	}
	// Twin edges of one level still collapse to one.
	twins := []service.BackupRelation{
		{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1, Kind: service.RelKindTSBackup},
		{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1, Kind: service.RelKindTSBackup, Active: true},
	}
	if got := relationsOf([]string{"m"}, twins, other, via); len(got) != 1 || !got[0].Active {
		t.Fatalf("twins: %+v", got)
	}
}

func TestRelationJSONOmitsLevelAndLegRoleOfALegacyRelation(t *testing.T) {
	other := map[string]relatedService{"b": {Name: "B"}}
	via := map[string]relationVia{"e": {EntityID: "e"}}
	legacy := relationsOf([]string{"m"}, []service.BackupRelation{{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1}}, other, via)
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "level") || strings.Contains(string(raw), "legRole") {
		t.Fatalf("a legacy relation has neither field: %s", raw)
	}
	grouped := relationsOf([]string{"m"}, []service.BackupRelation{{MainID: "m", BackupID: "b", BackupEntity: "e", Index: 1, Kind: "out_alternate", LegRole: "merged"}}, other, via)
	raw, _ = json.Marshal(grouped)
	if !strings.Contains(string(raw), `"level":"out_alternate"`) || !strings.Contains(string(raw), `"legRole":"merged"`) {
		t.Fatalf("tags: %s", raw)
	}
}
