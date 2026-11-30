package query

import (
	"encoding/json"
	"slices"
	"testing"

	"vdcm-monitor/internal/service"
)

func TestRelationsOfSeenFromBothSides(t *testing.T) {
	other := map[string]relatedService{
		"fiesta": {Name: "FIESTA", Health: "OK"},
		"jeo":    {Name: "Jackpot", Health: "WARNING", AlarmCount: 2, Worst: &relationIssue{Name: "TS loss", Severity: "major", Category: "loss"}},
		"alp":    {Name: "alpha", Health: "OK"},
	}
	via := map[string]relationVia{"b1": {EntityID: "b1", VDCMID: "d", VDCMName: "xCoder", Label: "IN 1"}, "b2": {EntityID: "b2", VDCMID: "d", VDCMName: "xCoder", Label: "IN 2"}}
	pairs := []service.BackupRelation{
		{MainID: "fiesta", BackupID: "jeo", BackupEntity: "b1", Index: 1, Active: true},
		{MainID: "fiesta", BackupID: "alp", BackupEntity: "b2", Index: 1},
	}
	got := relationsOf([]string{"fiesta"}, pairs, other, via)
	if len(got) != 2 || got[0].ServiceID != "alp" || got[1].ServiceID != "jeo" || got[0].Kind != relBackedUpBy {
		t.Fatalf("same index, ordered by name: %+v", got)
	}
	if j := got[1]; !j.Active || j.AlarmCount != 2 || j.WorstIssue == nil || j.WorstIssue.Name != "TS loss" || j.Via.Label != "IN 1" {
		t.Fatalf("details of the backup: %+v", j)
	}
	got = relationsOf([]string{"jeo"}, pairs, other, via)
	if len(got) != 1 || got[0].Kind != relBackupOf || got[0].ServiceID != "fiesta" || got[0].Name != "FIESTA" {
		t.Fatalf("seen from the backup: %+v", got)
	}
}

func TestRelationsOfIndexBeforeNameAndGroups(t *testing.T) {
	other := map[string]relatedService{"m": {Name: "M"}, "z": {Name: "Zulu"}, "a": {Name: "Alpha"}}
	via := map[string]relationVia{"e": {EntityID: "e"}}
	pairs := []service.BackupRelation{
		{MainID: "m", BackupID: "a", BackupEntity: "e", Index: 2},
		{MainID: "m2", BackupID: "z", BackupEntity: "e", Index: 1},
	}
	// A group of two members: the relations of both, each other service as its own entry, by index.
	got := relationsOf([]string{"m", "m2"}, pairs, other, via)
	if len(got) != 2 || got[0].ServiceID != "z" || got[1].ServiceID != "a" {
		t.Fatalf("%+v", got)
	}
}

func TestRelationsOfDeduplicatesTwinEdges(t *testing.T) {
	other := map[string]relatedService{"b": {Name: "B"}}
	via := map[string]relationVia{"e1": {EntityID: "e1"}, "e2": {EntityID: "e2"}}
	pairs := []service.BackupRelation{
		{MainID: "m", BackupID: "b", BackupEntity: "e1", Index: 1, Active: false},
		{MainID: "m", BackupID: "b", BackupEntity: "e2", Index: 1, Active: true},
	}
	got := relationsOf([]string{"m"}, pairs, other, via)
	if len(got) != 1 || !got[0].Active || got[0].Via.EntityID != "e2" {
		t.Fatalf("one entry per service and index, the active twin: %+v", got)
	}
	// Two indexes of the same pair are two backups.
	pairs[1].Index = 2
	if got = relationsOf([]string{"m"}, pairs, other, via); len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestRelationsOfSkipsWhatDisappeared(t *testing.T) {
	pairs := []service.BackupRelation{{MainID: "m", BackupID: "gone", BackupEntity: "e", Index: 1}}
	got := relationsOf([]string{"m"}, pairs, map[string]relatedService{}, map[string]relationVia{"e": {}})
	if got == nil || len(got) != 0 {
		t.Fatalf("an empty array, not nil: %#v", got)
	}
	if b, _ := json.Marshal(got); string(b) != "[]" {
		t.Fatalf("%s", b)
	}
	if got = relationsOf([]string{"x"}, pairs, nil, nil); !slices.Equal(got, []serviceRelation{}) {
		t.Fatalf("%+v", got)
	}
}

func TestServiceRelationJSONShape(t *testing.T) {
	b, _ := json.Marshal(serviceRelation{Kind: relBackupOf, ServiceID: "s", Name: "n", Health: "OK", Index: 1})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"kind", "serviceId", "name", "health", "alarmCount", "active", "index", "via"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	if _, ok := m["worstIssue"]; ok {
		t.Errorf("worstIssue is omitted when there is none: %s", b)
	}
	via := m["via"].(map[string]any)
	for _, k := range []string{"entityId", "vdcmId", "vdcmName", "label"} {
		if _, ok := via[k]; !ok {
			t.Errorf("missing via.%s", k)
		}
	}
}
