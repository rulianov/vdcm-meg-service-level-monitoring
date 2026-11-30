//go:build integration

package alarm

import (
	"fmt"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func catalogueAlarm(app string, id int, name, sev string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: app, TypeID: id, Text: name, Subject: "Board 1", Board: 1, Port: 65532, TSRef: 6, Sub1: 65535, Sub2: 65535,
		Severity: sev, Status: "Open", DeviceTime: "2026/11/05 22:00:00", Raw: []byte(`{}`)}
}

// The ingestion stores what Classify says: with the catalogue v2 on, the two alarms of id 994 are filed apart and a
// Warning packager alarm keeps its severity; with it off, v1 (both 994 are ca, minor; the packager alarm is major).
func TestIngestStoresTheCatalogueV2Classification(t *testing.T) {
	want := map[bool]map[string]string{
		false: {"XGRESS/994": "ca/minor", "Node/994": "ca/minor", "XGRESS/970": "packager/major"},
		true:  {"XGRESS/994": "other/major", "Node/994": "ca/major", "XGRESS/970": "packager/warning"},
	}
	for _, v2 := range []bool{false, true} {
		UseCatalogueV2.Store(v2)
		r := newRig(t)
		res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{
			catalogueAlarm("XGRESS", 994, "ECT Timeout", "Major"),
			catalogueAlarm("Node", 994, "No EMMG Connection Available", "Major"),
			catalogueAlarm("XGRESS", 970, "Packager Key Server did not provide IV", "Warning"),
		})
		UseCatalogueV2.Store(false)
		if err != nil || res.Raised != 3 {
			t.Fatalf("v2=%v: %+v %v", v2, res, err)
		}
		rows, err := r.pool.Query(r.ctx, `SELECT app, type_id, category, severity FROM alarm WHERE vdcm_id::text=$1`, r.id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for rows.Next() {
			var app, cat, sev string
			var id int
			if err := rows.Scan(&app, &id, &cat, &sev); err != nil {
				t.Fatal(err)
			}
			got[fmt.Sprintf("%s/%d", app, id)] = cat + "/" + sev
		}
		rows.Close()
		for k, w := range want[v2] {
			if got[k] != w {
				t.Errorf("v2=%v %s: stored %q, want %q", v2, k, got[k], w)
			}
		}
	}
}
