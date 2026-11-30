package alarm

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func gaugeEntities() *EntityIndex {
	return NewEntityIndex([]EntityRef{
		{ID: "src", Kind: vdcm.KindSource, MetricTS: ":25063"},
		{ID: "in-svc-2", Kind: vdcm.KindInputService, MetricTS: ":25063", ServiceID: "2"},
		{ID: "in-svc-1", Kind: vdcm.KindInputService, MetricTS: ":25063", ServiceID: "1"},
		{ID: "out-ts", Kind: vdcm.KindOutputTS, MetricTS: "233.31.1.8:50000"},
		{ID: "out-svc", Kind: vdcm.KindOutputService, MetricTS: "233.31.1.8:50000", ServiceID: "1"},
		{ID: "ltts", Kind: vdcm.KindOutputLTTS, MetricTS: "233.31.1.9:50000"},
	})
}

func TestBindGauge(t *testing.T) {
	ix := gaugeEntities()
	for _, tc := range []struct {
		name      string
		ts, svc   string
		out       bool
		want      string
		wantFound bool
	}{
		{"input TS", ":25063", "", false, "src", true},
		{"input service picks its number", ":25063", "2", false, "in-svc-2", true},
		{"output TS", "233.31.1.8:50000", "", true, "out-ts", true},
		{"output service", "233.31.1.8:50000", "1", true, "out-svc", true},
		{"loop-through output", "233.31.1.9:50000", "", true, "ltts", true},
		{"the output side never binds to the input side", ":25063", "", true, "", false},
		{"unknown service number", ":25063", "9", false, "", false},
		{"unknown TS", ":1", "", false, "", false},
	} {
		got, ok := ix.BindGauge(tc.ts, tc.svc, tc.out)
		if ok != tc.wantFound || got.ID != tc.want {
			t.Errorf("%s: %q found=%v, want %q found=%v", tc.name, got.ID, ok, tc.want, tc.wantFound)
		}
	}
}

func TestStatusConditions(t *testing.T) {
	ix := gaugeEntities()
	cs := StatusConditions(ix, []Gauge{
		{Type: "Input_TSLoss", TS: ":25063"},
		{Type: "Input_Svc_Loss", TS: ":25063", ServiceID: "2"},
		{Type: "Output_TSLoss", TS: "233.31.1.8:50000"},
		{Type: "Output_Svc_Loss", TS: "233.31.1.8:50000", ServiceID: "1"},
		{Type: "Input_TSLoss", TS: ":25063"},   // the same series twice: one alarm
		{Type: "Input_InBackup", TS: ":25063"}, // not a loss gauge
		{Type: "Input_Svc_Loss", TS: ":25063"}, // a service gauge without a service
		{Type: "Input_TSLoss", TS: ":99"},      // unknown TS: on the vDCM
		{Type: "Output_Svc_Loss", TS: "x", ServiceID: "7"},
	})
	want := map[string]string{ // alarm name + TS -> entity
		"ts_loss :25063":                       "src",
		"service_loss :25063":                  "in-svc-2",
		"output_ts_loss 233.31.1.8:50000":      "out-ts",
		"output_service_loss 233.31.1.8:50000": "out-svc",
		"ts_loss :99":                          "",
		"output_service_loss x":                "",
	}
	if len(cs) != len(want) {
		t.Fatalf("%d conditions, want %d: %+v", len(cs), len(want), cs)
	}
	for _, c := range cs {
		ts, _ := c.Detail["ts"].(string)
		ent, ok := want[c.Name+" "+ts]
		if !ok || c.EntityID != ent {
			t.Errorf("%s %s bound to %q, want %q", c.Name, ts, c.EntityID, ent)
		}
		if c.Category != CatLoss || c.Severity != SevCritical || !c.MergeLoss {
			t.Errorf("%s: %s/%s merge=%v, want a critical loss alarm that merges", c.Name, c.Category, c.Severity, c.MergeLoss)
		}
	}
	// Identities differ by name, direction, TS and service, and are stable.
	again := StatusConditions(ix, []Gauge{{Type: "Input_Svc_Loss", TS: ":25063", ServiceID: "2"}})
	if len(again) != 1 || again[0].Key != "service_loss|in|:25063|2" {
		t.Fatalf("%+v", again)
	}
}

func TestStatusConditionsWithoutEntities(t *testing.T) {
	cs := StatusConditions(nil, []Gauge{{Type: "Input_TSLoss", TS: ":1"}})
	if len(cs) != 1 || cs[0].EntityID != "" || cs[0].Detail["boundBy"] != "vdcm" {
		t.Fatalf("%+v", cs)
	}
	if len(StatusConditions(nil, nil)) != 0 {
		t.Fatal("no gauges, no conditions")
	}
}
