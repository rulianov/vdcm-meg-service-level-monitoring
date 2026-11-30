package redgroup

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestCompareAlarms(t *testing.T) {
	legacy := []AlarmRef{
		{Name: "redundancy_lost", Key: "lost|bak1", Entity: "bak1", ServiceID: "s1"},
		{Name: "running_on_backup", Key: "backup|bak2", Entity: "bak2", ServiceID: "s1"},
		{Name: "redundancy_lost", Key: "lost|dev", Entity: "dev", ServiceID: "s3"},
	}
	groups := []AlarmRef{
		{Name: "redundancy_lost", Key: "lost|g:input_ts|bak1", Entity: "bak1", ServiceID: "s1"},
		{Name: "redundancy_lost", Key: "lost|dev", Entity: "dev", ServiceID: "s3"},
		{Name: "redundancy_exhausted", Key: "exhausted|g2", Entity: "own", ServiceID: "s2"},
	}
	recs := CompareAlarms(t0, legacy, groups)
	type row struct{ name, entity, change string }
	var got []row
	for _, r := range recs {
		if r.Scope != "alarm" || !r.RunAt.Equal(t0) {
			t.Fatalf("%+v", r)
		}
		got = append(got, row{r.Detail["name"].(string), r.Detail["entity"].(string), r.Change})
	}
	want := []row{
		{"redundancy_exhausted", "own", "raise"},
		{"redundancy_lost", "bak1", "same"},
		{"redundancy_lost", "dev", "same"},
		{"running_on_backup", "bak2", "clear"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if recs[1].Detail["legacyKey"] != "lost|bak1" || recs[1].Detail["key"] != "lost|g:input_ts|bak1" || recs[1].ServiceID != "s1" {
		t.Fatalf("%+v", recs[1])
	}
	if _, has := recs[2].Detail["legacyKey"]; has {
		t.Fatalf("equal keys carry no legacyKey: %+v", recs[2])
	}
	// deterministic and JSON-encodable (the lines of corrplan)
	again := CompareAlarms(t0, groups, legacy)
	if len(again) != 4 {
		t.Fatal(len(again))
	}
	if _, err := json.Marshal(recs); err != nil {
		t.Fatal(err)
	}
	if len(CompareAlarms(t0, nil, nil)) != 0 {
		t.Fatal("nothing to compare")
	}
}

func TestStateRecord(t *testing.T) {
	g := tsGroup("Floating", "", 1, 1)
	st := Evaluate(specs(g, pAlm, pOK))
	r := StateRecord(t0, "svc", "g:input_ts", st, false)
	if r.Scope != "state" || r.Change != "differs" || r.ServiceID != "svc" || r.Subject != "g:input_ts" {
		t.Fatalf("%+v", r)
	}
	if r.Detail["state"] != "redundancy_lost" || !reflect.DeepEqual(r.Detail["legs"], []string{"0:lost", "1:ok"}) {
		t.Fatalf("%+v", r.Detail)
	}
	if StateRecord(t0, "", "x", st, true).Change != "same" {
		t.Fatal("same")
	}
}
