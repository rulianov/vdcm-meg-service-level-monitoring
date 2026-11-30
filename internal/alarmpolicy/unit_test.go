package alarmpolicy

import (
	"testing"

	"vdcm-monitor/internal/alarm"
)

func TestKeyRoundTrip(t *testing.T) {
	id := 55
	for _, k := range []Key{{TypeID: &id}, {Name: "Fan Speed / Low"}, {Name: "Überhitzung"}} {
		got, err := ParseKey(k.String())
		if err != nil {
			t.Fatalf("%v: %v", k, err)
		}
		if (got.TypeID == nil) != (k.TypeID == nil) || got.Name != k.Name || (k.TypeID != nil && *got.TypeID != *k.TypeID) {
			t.Fatalf("%+v became %+v", k, got)
		}
	}
	for _, bad := range []string{"", "id:", "id:0", "id:-3", "id:abc", "id:9999999999", "name:", "name:***", "name:" + "AAAA", "55", "x:1"} {
		if bad == "name:AAAA" { // valid base64 of NUL bytes: still a name, only checked for emptiness
			continue
		}
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestRequestValidation(t *testing.T) {
	i := func(n int) *int { return &n }
	s := func(v string) *string { return &v }
	b := alarm.OverrideBounds
	ok := []Request{
		{Severity: s("info")},
		{Category: s("other")},
		{RaiseSoakS: i(0)},
		{RaiseSoakS: i(b.MaxRaiseSoakS), ClearSoakS: i(b.MaxClearSoakS), FlapCount: i(b.MaxFlapCount), FlapWindowS: i(b.MinFlapWindowS), FlapHoldS: i(b.MaxFlapHoldS)},
	}
	for _, r := range ok {
		if ve := r.Validate(); ve != nil {
			t.Errorf("%+v: %v", r, ve.Fields)
		}
	}
	bad := map[string]Request{
		"severity":    {Severity: s("fatal")},
		"category":    {Category: s("x")},
		"raiseSoakS":  {RaiseSoakS: i(b.MaxRaiseSoakS + 1)},
		"clearSoakS":  {ClearSoakS: i(-1)},
		"flapCount":   {FlapCount: i(1)},
		"flapWindowS": {FlapWindowS: i(b.MinFlapWindowS - 1)},
		"flapHoldS":   {FlapHoldS: i(b.MaxFlapHoldS + 1)},
		"note":        {Severity: s("minor"), Note: s(string(make([]rune, b.MaxNoteLen+1)))},
		"name":        {Severity: s("minor"), Name: s("  ")},
		"":            {},
	}
	for field, r := range bad {
		ve := r.Validate()
		if ve == nil {
			t.Errorf("%s: accepted", field)
			continue
		}
		found := false
		for _, f := range ve.Fields {
			found = found || f.Field == field
		}
		if !found {
			t.Errorf("%s: reported %+v", field, ve.Fields)
		}
	}
	// An override that only disables itself is not an override.
	off := false
	if (Request{Enabled: &off}).Validate() == nil {
		t.Error("enabled alone sets nothing")
	}
}
