package appsettings

import (
	"encoding/json"
	"strings"
	"testing"
)

// The three switches of docs/REDUNDANCY_DELTAS.md 2.6 default to false, are not validated, and a stored value that
// predates them reads false.
func TestRedundancyModelSwitchesDefaultToFalse(t *testing.T) {
	d := DefaultRedundancyModel()
	if d.StatusAlarms || d.SpliceMonitor || d.CatalogueV2 {
		t.Fatalf("every new switch defaults to false: %+v", d)
	}
	v := DefaultRedundancyModel()
	if err := json.Unmarshal([]byte(`{"model":"shadow","fastLoopSeconds":45}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.StatusAlarms || v.SpliceMonitor || v.CatalogueV2 || v.Model != ModelShadow || v.FastLoopSeconds != 45 {
		t.Fatalf("a stored value without the keys reads false: %+v", v)
	}
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRedundancyModelSwitchesRoundTripAndAreNotValidated(t *testing.T) {
	in := RedundancyModel{Model: ModelLegacy, FastLoopSeconds: 30, StatusAlarms: true, SpliceMonitor: true, CatalogueV2: true}
	if err := in.Validate(); err != nil {
		t.Fatalf("the switches are not validated: %v", err)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"statusAlarms":true`, `"spliceMonitor":true`, `"catalogueV2":true`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("%s missing from %s", key, raw)
		}
	}
	var out RedundancyModel
	if err := json.Unmarshal(raw, &out); err != nil || out != in {
		t.Fatalf("%+v %v", out, err)
	}
	// A false switch is still written, so that a client can read the three keys of the setting.
	raw, _ = json.Marshal(DefaultRedundancyModel())
	for _, key := range []string{`"statusAlarms":false`, `"spliceMonitor":false`, `"catalogueV2":false`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("%s missing from %s", key, raw)
		}
	}
}
