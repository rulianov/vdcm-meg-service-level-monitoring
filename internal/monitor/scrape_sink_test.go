package monitor

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
)

func TestStatusFlagsGroupGaugesByEntity(t *testing.T) {
	ix := alarm.NewEntityIndex([]alarm.EntityRef{
		{ID: "src", Kind: vdcm.KindSource, MetricTS: ":25000"},
		{ID: "isvc", Kind: vdcm.KindInputService, MetricTS: ":25000", ServiceID: "1"},
		{ID: "ots", Kind: vdcm.KindOutputTS, MetricTS: "233.31.1.2:50000"},
		{ID: "osvc", Kind: vdcm.KindOutputService, MetricTS: "233.31.1.2:50000", ServiceID: "1"},
	})
	flags, unbound := statusFlags(ix, map[string]gaugeFact{
		"a": {typ: "Input_TSLoss", ts: ":25000", value: 1},
		"b": {typ: "Input_InBackup", ts: ":25000", value: 0},
		"c": {typ: "Input_Svc_Loss", ts: ":25000", serviceID: "1", value: 0},
		"d": {typ: "Input_Svc_Present", ts: ":25000", serviceID: "1", value: 1},
		"e": {typ: "Output_TSLoss", ts: "233.31.1.2:50000", value: 0},
		"f": {typ: "Output_Svc_Loss", ts: "233.31.1.2:50000", serviceID: "1", value: 1},
		"g": {typ: "Input_TSLoss", ts: ":99", value: 1}, // no such entity
	})
	if unbound != 1 || len(flags) != 4 {
		t.Fatalf("unbound %d, flags %v", unbound, flags)
	}
	if got := canonicalFlags(flags["src"]); got != `{"Input_InBackup":0,"Input_TSLoss":1}` {
		t.Fatalf("flags are rendered with sorted keys: %s", got)
	}
	if got := canonicalFlags(flags["osvc"]); got != `{"Output_Svc_Loss":1}` {
		t.Fatal(got)
	}
	if got := canonicalFlags(flags["isvc"]); got != `{"Input_Svc_Loss":0,"Input_Svc_Present":1}` {
		t.Fatal(got)
	}
}
