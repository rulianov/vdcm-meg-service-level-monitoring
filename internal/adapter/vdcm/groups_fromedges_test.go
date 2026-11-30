package vdcm

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"vdcm-monitor/internal/redgroup"
)

// rowsOf turns an inventory into the rows redgroup.FromEdges reads. Attrs go through JSON, as they do in the database
// (integers come back as float64).
func rowsOf(t *testing.T, inv Inventory) ([]redgroup.EntityRow, []redgroup.EdgeRow, func(Ref) string) {
	t.Helper()
	id := func(r Ref) string { return "e:" + r.String() }
	roundTrip := func(m map[string]any) map[string]any {
		b, _ := json.Marshal(m)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	var ents []redgroup.EntityRow
	for _, e := range inv.Entities {
		ents = append(ents, redgroup.EntityRow{ID: id(e.Ref()), VDCMID: "v1", Kind: string(e.Kind), NativeID: e.NativeID, Attrs: roundTrip(e.Attrs)})
	}
	var edges []redgroup.EdgeRow
	for _, e := range inv.Edges {
		edges = append(edges, redgroup.EdgeRow{From: id(e.From), To: id(e.To), Kind: string(e.Kind), Active: e.Active, Attrs: roundTrip(e.Attrs)})
	}
	return ents, edges, id
}

// storedOf converts an adapter group to the stored form, as redstore.FromInventory does. Policy delays are dropped
// (FromEdges does not know them).
func storedOf(g Group, id func(Ref) string, now time.Time) redgroup.Group {
	out := redgroup.Group{ID: redgroup.GroupID(id(g.Owner), g.Level), VDCMID: "v1", OwnerEntityID: id(g.Owner), Level: g.Level,
		Selection: g.Selection, Policy: g.Policy, ObservedAt: now}
	out.Policy.DelayMainToBackupS, out.Policy.DelayBackupToMainS = nil, nil
	for _, l := range g.Legs {
		sl := redgroup.Leg{EntityID: id(l.Entity), RawID: l.RawID, Sub: l.Sub, Role: l.Role, Index: l.Index, Name: l.Name, Active: l.Active, State: l.State}
		if l.Parent >= 0 {
			sl.Parent = &l.Parent
			p := l.Parent
			sl.Parent = &p
		}
		if l.AlternateID >= 0 {
			a := l.AlternateID
			sl.AlternateID = &a
		}
		out.Legs = append(out.Legs, sl)
	}
	return out
}

func TestFromEdgesEqualsTheAdapterGroups(t *testing.T) {
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	rich := synthDevice(t)
	rich.route("/api/v2/Sources", 200, `{"Sources":[
	 {"id":"srt-hm","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Caller","hitlessMerge":"Enabled","source":{"sourceIP":"10.1.1.1","sourceUdp":1000,"interface":"Any"}}},
	 {"id":"x-hm","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.1","targetUdp":5000,"hitlessMerge":{"mode":"OtherIP_UDP"}}},
	 {"id":"x-off","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.4","targetUdp":5000,"hitlessMerge":{"mode":"Disabled"}}},
	 {"id":"m","inputType":"SRT","srtSettings":{"targetUdp":25002,"mode":"Caller","source":{"sourceIP":"10.1.1.9","sourceUdp":1000,"interface":"Any"}}},
	 {"id":"b1","inputType":"SRT","srtSettings":{"targetUdp":25003,"mode":"Caller","source":{"sourceIP":"10.1.1.9","sourceUdp":1001,"interface":"Any"}}},
	 {"id":"b2","inputType":"SRT","srtSettings":{"targetUdp":25004,"mode":"Caller","source":{"sourceIP":"10.1.1.9","sourceUdp":1002,"interface":"Any"}}},
	 {"id":"b3","inputType":"SRT","srtSettings":{"targetUdp":25005,"mode":"Caller","source":{"sourceIP":"10.1.1.9","sourceUdp":1003,"interface":"Any"}}}
	],"count":7}`)
	rich.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[{"sourceId":"m","tsBackup":{"tsBackupMode":"Mixed","backupActivationMode":"Auto","activeBackupTS":2,"delayMainToBackup":4,"delayBackupToMain":8,
	  "backupTSs":[{"id":"b1"},{"id":"b2"},{"id":"b3"}]}}]}`)
	rich.route("/api/v2/InputServices", 200, `{"InputServices":[
	 {"id":"is1","source":{"id":"m"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"A"}},
	 {"id":"is2","source":{"id":"b1"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"B"}},
	 {"id":"is3","source":{"id":"b2"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"C"}},
	 {"id":"is4","source":{"id":"b3"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"D"}},
	 {"id":"is5","source":{"id":"srt-hm"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"E"}},
	 {"id":"is6","source":{"id":"x-hm"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"F"}},
	 {"id":"is7","source":{"id":"x-off"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"G"}}]}`)
	rich.route("/api/v2/LinearTranscodeServices", 200, `{"LinearTranscodeServices":[{"id":"lt1","name":"L","inputService":{"id":"is1"},
	 "processing":{"id":"lt1","serviceSettings":{"userName":"L"},"serviceBackup":{"serviceBackupMode":"Revertive","delayMainToBackup":1,"delayBackupToMain":2},"videoSettings":{"serviceId":"lt1"}},"outputs":[]}]}`)
	rich.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"lt1","alternateSources":[
	 {"sourceServiceId":"is1","alternateSourceId":0,"activeState":"Active","alternateSourceName":"Main","backupServices":[{"backupServiceId":"is2","activeState":"Inactive"},{"backupServiceId":"is7","activeState":"Inactive"}]},
	 {"sourceServiceId":"is6","alternateSourceId":1,"activeState":"Inactive","backupServices":[{"backupServiceId":"is3","activeState":"Active"}]}]}]}`)
	rich.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[{"id":"r","processedService":{"sourceId":"lt1","sourceUrl":"https://h/api/v2/LinearTranscodeServices/lt1"},
	 "outputService":{"id":"os1","name":"Out","sid":1,"outputTS":{"id":"ots2"}}}]}`)
	rich.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os1","alternateSources":[
	 {"sourceServiceId":"lt1","alternateSourceId":0,"activeState":"Active","backupServices":[{"backupServiceId":"is2","activeState":"Inactive"}]},
	 {"sourceServiceId":"is3","alternateSourceId":1,"activeState":"Inactive"}]}]}`)

	// The output service says its own failover mode (OutputServices): the stored group and the edge fallback agree on it.
	withOutPolicy := labDevice(t)
	withOutPolicy.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", "Mixed", "2", "9"}))
	richOut := synthDevice(t)
	for p, r := range rich.routes {
		richOut.route(p, r.status, r.body)
	}
	richOut.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os1", "Floating", "0", "10"}))

	for name, s := range map[string]*synth{"lab": labDevice(t), "synth": synthDevice(t), "rich": rich, "lab with output policy": withOutPolicy, "rich with output policy": richOut} {
		t.Run(name, func(t *testing.T) {
			inv := synthInventory(t, s)
			ents, edges, id := rowsOf(t, inv)
			got := redgroup.FromEdges(ents, edges, now)
			var want []redgroup.Group
			for _, g := range inv.Groups {
				if g.Level == redgroup.LevelInputURL {
					continue // no edge and no attribute says it
				}
				want = append(want, storedOf(g, id, now))
			}
			sort.Slice(want, func(i, j int) bool { return want[i].ID < want[j].ID })
			sort.Slice(got, func(i, j int) bool { return got[i].ID < got[j].ID })
			if len(want) == 0 {
				t.Fatal("no groups to compare")
			}
			if len(got) != len(want) {
				t.Errorf("%d groups, adapter has %d", len(got), len(want))
			}
			for i := 0; i < len(got) && i < len(want); i++ {
				if !reflect.DeepEqual(got[i], want[i]) {
					gb, _ := json.Marshal(got[i])
					wb, _ := json.Marshal(want[i])
					t.Errorf("group %s:\nFromEdges %s\nadapter   %s", want[i].ID, gb, wb)
				}
			}
		})
	}
}
