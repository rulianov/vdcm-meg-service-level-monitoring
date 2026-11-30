package vdcm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// ---- fixtures ---------------------------------------------------------------------------------------------------------

// The lab's The Gold Plaza (xCoder 01), rebuilt from the shapes of its raw entity JSON: an SRT caller main source with a
// Floating TS backup, a linear processing service with serviceBackup NonRevertive and an alternate entry that has the
// UDP input service "Jackpot" as its backup, and an output service fed by that processing service whose alternate
// entry has the UDP input service "Soccer" as its backup (docs/REDUNDANCY_REBUILD.md A.1 rule 9).
const (
	labSRTMain = `{"id":"src-main","sw_ref":"1-65532-17--","inputType":"SRT","srtSettings":{"ONID":1,"TSID":1,"mode":"Caller","tags":[],
	  "source":{"vlanId":0,"sourceIP":"198.51.100.102","interface":"Any","sourceUdp":55010,"receptionPort":0,"sourceIpOverrule":"Interface"},
	  "streamId":"","channelId":"","targetUdp":25011,"hitlessMerge":"Disabled","receiveMode":"On","receiveState":"Active",
	  "backupStream":{"mode":null,"source":{"vlanId":null,"sourceIP":null,"interface":null,"sourceUdp":null,"receptionPort":null,"sourceIpOverrule":null}},
	  "tsBackup":{"backupTSs":[{"id":"src-bk","inputType":"SRT","srtSettings":{"mode":"Caller","source":{"sourceIP":"198.51.100.102","sourceUdp":55012,"interface":"Any"},"targetUdp":25012}}],
	   "tsBackupMode":"Floating","activeBackupTS":0,"delayBackupToMain":10,"delayMainToBackup":0,"backupActivationMode":"Always"}}}`
	labSRTBackup = `{"id":"src-bk","sw_ref":"1-65532-19--","inputType":"SRT","srtSettings":{"ONID":1,"TSID":1,"mode":"Caller",
	  "source":{"vlanId":0,"sourceIP":"198.51.100.102","interface":"Any","sourceUdp":55012,"receptionPort":0,"sourceIpOverrule":"Interface"},
	  "streamId":"","channelId":"","targetUdp":25012,"hitlessMerge":"Disabled","receiveMode":"On","receiveState":"Active",
	  "tsBackup":{"backupTSs":[],"tsBackupMode":"NonRevertive","activeBackupTS":0,"delayBackupToMain":10,"delayMainToBackup":0,"backupActivationMode":"Always"}}}`
	labSources = `{"Sources":[` + labSRTMain + `,` + labSRTBackup + `,
	 {"id":"src-jeop","sw_ref":"1-0-2--","inputType":"XGRESS","xgressSettings":{"interface":"Data1","vlanId":0,"sourceIp":"10.9.9.9","targetIp":"233.30.1.4","targetUdp":50000,"channelId":"Jackpot"}},
	 {"id":"src-soc","sw_ref":"1-0-3--","inputType":"XGRESS","xgressSettings":{"interface":"Data1","vlanId":0,"sourceIp":"10.9.9.8","targetIp":"233.30.1.5","targetUdp":50001,"channelId":"Soccer"}}
	],"count":4}`
	labInputs = `{"InputServices":[
	 {"id":"is-gp","sw_ref":"1-65532-17-1-","source":{"id":"src-main","inputType":"SRT"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"The Gold Plaza"}},
	 {"id":"is-nova","sw_ref":"1-65532-19-1-","source":{"id":"src-bk","inputType":"SRT"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Nova Tournament"}},
	 {"id":"is-jeop","sw_ref":"1-0-2-1-","source":{"id":"src-jeop","inputType":"XGRESS"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Jackpot"}},
	 {"id":"is-soc","sw_ref":"1-0-3-1-","source":{"id":"src-soc","inputType":"XGRESS"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Soccer"}}
	],"count":4}`
	labOutputTSs = `{"OutputTSs":[{"id":"ots-gp","sw_ref":"1-0-19--","outputType":"SRT","interface":"Data1","targetUdp":26007,
	 "srtSettings":{"mode":"Listener","target":{"destinationIP":null,"receptionPort":34089,"destinationUdp":null},"streamId":""}}],"count":1}`
	labRoutings = `{"OutputServiceRoutings":[{"id":"os-gp","inputService":null,
	 "processedService":{"sourceId":"proc-gp","sourceUrl":"https://h/api/v2/LinearTranscodeServices/proc-gp"},
	 "descrambledService":{"descrambledServiceId":null,"descrambledServiceUrl":null},
	 "outputService":{"id":"os-gp","sid":1,"name":"The Gold Plaza","sw_ref":"1-0-19-1-","outputTS":{"id":"ots-gp","outputType":"SRT"},"externalIdentifier":""}}],"count":1}`
	labLinear = `{"LinearTranscodeServices":[{"id":"proc-gp","sw_ref":"2-65534-13-1-","name":"Linear #13",
	 "inputService":{"id":"is-gp","source":{"id":"src-main"}},"descrambledService":{"descrambledServiceId":null},
	 "processing":{"id":"proc-gp","sw_ref":"2-65534-13-1-","processingType":"HD_Transcode","channelId":"",
	  "serviceSettings":{"userName":"The Gold Plaza"},"serviceBackup":{"delayBackupToMain":10,"delayMainToBackup":0,"serviceBackupMode":"NonRevertive"},
	  "videoSettings":{"serviceId":"proc-gp"},"pipSettings":{"serviceId":null}},"outputs":[]}],"count":1}`
	labBackup = `{"sourcesBackupSettings":[
	 {"sourceId":"src-main","tsBackup":{"tsBackupMode":"Floating","delayMainToBackup":0,"delayBackupToMain":10,"backupActivationMode":"Always","activeBackupTS":0,
	  "backupTSs":[{"id":"src-bk","inputType":"SRT"}]}},
	 {"sourceId":"src-bk","tsBackup":{"tsBackupMode":"NonRevertive","delayMainToBackup":0,"delayBackupToMain":10,"backupActivationMode":"Always","activeBackupTS":0,"backupTSs":[]}},
	 {"sourceId":"src-jeop","tsBackup":{"tsBackupMode":"NonRevertive","delayMainToBackup":0,"delayBackupToMain":10,"backupActivationMode":"Always","activeBackupTS":0,"backupTSs":[]}}]}`
	labProcAlts = `{"serviceAlternates":[{"processingServiceId":"proc-gp","processingType":"Transcoding","processingService":{"name":"The Gold Plaza","sid":1},
	 "alternateSources":[{"sourceServiceId":"is-gp","sourceServiceUrl":"u","alternateSourceId":0,"activeState":"Active",
	  "backupServices":[{"backupServiceId":"is-jeop","activeState":"Inactive"}]}]}]}`
	labOutAlts = `{"serviceAlternates":[{"outputServiceId":"os-gp","outputService":{"name":"The Gold Plaza","sid":1,"outputTsId":"ots-gp"},
	 "alternateSources":[{"sourceServiceId":"proc-gp","sourceServiceUrl":"u","alternateSourceId":0,"activeState":"Active","alternateSourceName":"Alt 0",
	  "backupServices":[{"backupServiceId":"is-soc","activeState":"Inactive"}],"mergedServices":[],"mergedComponents":[]}]}]}`
)

func labDevice(t *testing.T) *synth {
	t.Helper()
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, labSources)
	s.route("/api/v2/InputServices", 200, labInputs)
	s.route("/api/v2/OutputTSs", 200, labOutputTSs)
	s.route("/api/v3/OutputServiceRoutings", 200, labRoutings)
	s.route("/api/v2/LinearTranscodeServices", 200, labLinear)
	s.route("/api/v2/Sources/Backup", 200, labBackup)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, labProcAlts)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, labOutAlts)
	return s
}

func bp(b bool) *bool { return &b }
func ip(i int) *int   { return &i }

func gLeg(ent Ref, raw string, role redgroup.Role, idx, parent, alt int, name string, act *bool, state string) GroupLeg {
	return GroupLeg{Entity: ent, RawID: raw, Role: role, Index: idx, Parent: parent, AlternateID: alt, Name: name, Active: act, State: state}
}

func groupByLevel(t *testing.T, gs []Group, level redgroup.Level, owner Ref) Group {
	t.Helper()
	for _, g := range gs {
		if g.Level == level && g.Owner == owner {
			return g
		}
	}
	t.Fatalf("no %s group of %v in %d groups", level, owner, len(gs))
	return Group{}
}

func dumpGroups(gs []Group) string {
	var sb strings.Builder
	for _, g := range gs {
		fmt.Fprintf(&sb, "%s %v %s %+v\n", g.Level, g.Owner, g.Selection, g.Policy)
		for i, l := range g.Legs {
			act := "nil"
			if l.Active != nil {
				act = fmt.Sprint(*l.Active)
			}
			fmt.Fprintf(&sb, "   %d %v raw=%s sub=%q %s idx=%d parent=%d alt=%d name=%q active=%s state=%q\n", i, l.Entity, l.RawID, l.Sub, l.Role,
				l.Index, l.Parent, l.AlternateID, l.Name, act, l.State)
		}
	}
	return sb.String()
}

// ---- the lab golden ---------------------------------------------------------------------------------------------------

func TestGroupsLabGolden(t *testing.T) {
	inv := synthInventory(t, labDevice(t))
	if len(inv.Warnings) != 0 || !inv.GroupsComplete {
		t.Fatalf("warnings %v, GroupsComplete %v", inv.Warnings, inv.GroupsComplete)
	}
	d10 := 10
	d0 := 0
	want := []Group{
		{Owner: ref(KindSource, "src-main"), Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
			Policy: redgroup.Policy{Mode: "Floating", Activation: "Always", DelayMainToBackupS: &d0, DelayBackupToMainS: &d10},
			Legs: []GroupLeg{
				gLeg(ref(KindSource, "src-main"), "src-main", redgroup.RoleMain, 0, -1, -1, "", bp(true), ""),
				gLeg(ref(KindSource, "src-bk"), "src-bk", redgroup.RoleBackup, 1, 0, -1, "", bp(false), ""),
			}},
		{Owner: ref(KindOutputService, "os-gp"), Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect,
			Legs: []GroupLeg{
				gLeg(ref(KindProcessingService, "proc-gp"), "proc-gp", redgroup.RoleMain, 0, -1, 0, "Alt 0", bp(true), "Active"),
				gLeg(ref(KindInputService, "is-soc"), "is-soc", redgroup.RoleBackup, 1, 0, 0, "", bp(false), "Inactive"),
			}},
		{Owner: ref(KindProcessingService, "proc-gp"), Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect,
			Policy: redgroup.Policy{Mode: "NonRevertive", DelayMainToBackupS: &d0, DelayBackupToMainS: &d10},
			Legs: []GroupLeg{
				gLeg(ref(KindInputService, "is-gp"), "is-gp", redgroup.RoleMain, 0, -1, 0, "", bp(true), "Active"),
				gLeg(ref(KindInputService, "is-jeop"), "is-jeop", redgroup.RoleBackup, 1, 0, 0, "", bp(false), "Inactive"),
			}},
	}
	if !reflect.DeepEqual(inv.Groups, want) {
		t.Fatalf("groups:\n%s\nwant:\n%s", dumpGroups(inv.Groups), dumpGroups(want))
	}
	// The legacy edges are what they were.
	e := edgeOf(t, inv, EdgeTSBackup, ref(KindSource, "src-main"), ref(KindSource, "src-bk"))
	if e.Attrs["mode"] != "Floating" || e.Active == nil || *e.Active {
		t.Errorf("ts_backup edge %+v", e)
	}
	edgeOf(t, inv, EdgeBackup, ref(KindInputService, "is-jeop"), ref(KindProcessingService, "proc-gp"))
	edgeOf(t, inv, EdgeBackup, ref(KindInputService, "is-soc"), ref(KindOutputService, "os-gp"))
	edgeOf(t, inv, EdgeRoutes, ref(KindProcessingService, "proc-gp"), ref(KindOutputService, "os-gp"))
}

// ---- rule 5: the backup source's own default is gone -----------------------------------------------------------------

func attrsHash(attrs map[string]any) string {
	b, _ := json.Marshal(attrs)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestGroupsBackupSourceLosesItsOwnDefaultModeAttrs(t *testing.T) {
	inv := synthInventory(t, labDevice(t))
	main, bk := entityOf(t, inv, KindSource, "src-main"), entityOf(t, inv, KindSource, "src-bk")
	// The main keeps the statement of the mode; the backup's own NonRevertive default (the lab's a620446a said NonRevertive
	// while the edge said Floating) is not an attribute any more.
	if main.Attrs["tsBackupMode"] != "Floating" || main.Attrs["activeBackupTS"] != 0 || main.Attrs["backupCount"] != 1 {
		t.Errorf("main attrs %v", main.Attrs)
	}
	for _, k := range []string{"tsBackupMode", "activeBackupTS"} {
		if _, has := bk.Attrs[k]; has {
			t.Errorf("backup source still has %s: %v", k, bk.Attrs)
		}
	}
	if bk.Attrs["backupOf"] != "src-main" || bk.Attrs["backupIndex"] != 1 {
		t.Errorf("backup attrs %v", bk.Attrs)
	}
	// What the old rule produced, rebuilt by hand: the content hash of the backup source changes (one config_change
	// event, accepted), and the main's does not.
	legacy := map[string]any{}
	for k, v := range bk.Attrs {
		legacy[k] = v
	}
	legacy["tsBackupMode"], legacy["activeBackupTS"] = "NonRevertive", 0
	if attrsHash(legacy) == attrsHash(bk.Attrs) {
		t.Error("the content hash of the backup source did not change")
	}
	// A source that is the backup of one main and the main of its own group keeps its own statement.
	s := labDevice(t)
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[
	 {"sourceId":"src-main","tsBackup":{"tsBackupMode":"Floating","backupActivationMode":"Always","activeBackupTS":1,"backupTSs":[{"id":"src-bk"}]}},
	 {"sourceId":"src-bk","tsBackup":{"tsBackupMode":"Revertive","backupActivationMode":"Always","activeBackupTS":0,"backupTSs":[{"id":"src-jeop"}]}}]}`)
	inv2 := synthInventory(t, s)
	bk2 := entityOf(t, inv2, KindSource, "src-bk")
	if bk2.Attrs["tsBackupMode"] != "Revertive" || bk2.Attrs["backupOf"] != "src-main" {
		t.Errorf("a backup that is also a main keeps its attrs: %v", bk2.Attrs)
	}
	// Deterministic.
	if !reflect.DeepEqual(inv.Groups, synthInventory(t, labDevice(t)).Groups) {
		t.Error("groups differ between two builds")
	}
}

// ---- input_ts: mode x activation x 1, 3 and 7 backups -----------------------------------------------------------------

func tsItemJSON(mode, activation string, active, n int) string {
	var bks []string
	for i := 1; i <= n; i++ {
		bks = append(bks, fmt.Sprintf(`{"id":"b%d","inputType":"SRT"}`, i))
	}
	return fmt.Sprintf(`{"sourceId":"m","tsBackup":{"tsBackupMode":%q,"backupActivationMode":%q,"activeBackupTS":%d,"delayMainToBackup":3,"delayBackupToMain":12,"backupTSs":[%s]}}`,
		mode, activation, active, strings.Join(bks, ","))
}

func decodeJSON[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := decodeTolerant([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestGroupsInputTSTable(t *testing.T) {
	all := func(Ref) bool { return true }
	for _, mode := range []string{"Revertive", "NonRevertive", "Floating", "Mixed"} {
		for _, act := range []string{"Always", "Auto"} {
			for _, n := range []int{1, 3, 7} {
				for _, active := range []int{0, n} {
					name := fmt.Sprintf("%s/%s/%d backups/active %d", mode, act, n, active)
					t.Run(name, func(t *testing.T) {
						g, ok := tsBackupGroup(decodeJSON[sourcesBackupItemDTO](t, tsItemJSON(mode, act, active, n)), all)
						if !ok || len(g.Legs) != n+1 {
							t.Fatalf("ok %v, legs %d", ok, len(g.Legs))
						}
						if g.Level != redgroup.LevelInputTS || g.Selection != redgroup.SelectionSelect || g.Owner != ref(KindSource, "m") {
							t.Errorf("group %+v", g)
						}
						p := g.Policy
						if p.Mode != mode || p.Activation != act || p.DelayMainToBackupS == nil || *p.DelayMainToBackupS != 3 || *p.DelayBackupToMainS != 12 {
							t.Errorf("policy %+v", p)
						}
						if g.Legs[0].Role != redgroup.RoleMain || g.Legs[0].Parent != -1 || g.Legs[0].Index != 0 || g.Legs[0].RawID != "m" {
							t.Errorf("main leg %+v", g.Legs[0])
						}
						for i := 1; i <= n; i++ {
							l := g.Legs[i]
							if l.Role != redgroup.RoleBackup || l.Index != i || l.Parent != 0 || l.RawID != fmt.Sprintf("b%d", i) || l.AlternateID != -1 {
								t.Errorf("leg %d %+v", i, l)
							}
						}
						pos, known := redgroup.Group{Legs: []redgroup.Leg{}}.ActiveSet()
						_, _ = pos, known
						trues := 0
						for i, l := range g.Legs {
							if l.Active == nil {
								t.Fatalf("leg %d Active nil although the device said activeBackupTS", i)
							}
							if *l.Active {
								trues++
								if i != active {
									t.Errorf("leg %d active, want %d", i, active)
								}
							}
						}
						if trues != 1 {
							t.Errorf("%d legs active", trues)
						}
					})
				}
			}
		}
	}
}

func TestGroupsInputTSFailSafe(t *testing.T) {
	all := func(Ref) bool { return true }
	// No activeBackupTS: the device says nothing, so no leg states anything. No mode, no delays: unknown.
	g, ok := tsBackupGroup(decodeJSON[sourcesBackupItemDTO](t, `{"sourceId":"m","tsBackup":{"backupTSs":[{"id":"b1"}]}}`), all)
	if !ok || g.Policy != (redgroup.Policy{}) {
		t.Fatalf("ok %v policy %+v", ok, g.Policy)
	}
	for _, l := range g.Legs {
		if l.Active != nil {
			t.Errorf("Active %v, want nil", *l.Active)
		}
	}
	// Garbage mode type, a null slot (keeps its number), a slot without id, the sentinel delay.
	g, ok = tsBackupGroup(decodeJSON[sourcesBackupItemDTO](t,
		`{"sourceId":"m","tsBackup":{"tsBackupMode":{"x":1},"delayMainToBackup":9223372036854775807,"activeBackupTS":3,"backupTSs":[{"id":"b1"},null,{"id":"b3"},{}]}}`), all)
	if !ok || len(g.Legs) != 3 || g.Legs[2].Index != 3 || g.Legs[2].RawID != "b3" || g.Legs[1].Index != 1 {
		t.Fatalf("ok %v legs %+v", ok, g.Legs)
	}
	if g.Policy.Mode != "" || g.Policy.DelayMainToBackupS != nil || g.Legs[2].Active == nil || !*g.Legs[2].Active {
		t.Errorf("policy %+v leg %+v", g.Policy, g.Legs[2])
	}
	// No backup, or an empty id only: never a group.
	for _, js := range []string{`{"sourceId":"m","tsBackup":{"backupTSs":[]}}`, `{"sourceId":"m","tsBackup":{"backupTSs":[{"id":""}]}}`, `{"sourceId":"","tsBackup":{"backupTSs":[{"id":"b"}]}}`} {
		if _, ok := tsBackupGroup(decodeJSON[sourcesBackupItemDTO](t, js), all); ok {
			t.Errorf("group for %s", js)
		}
	}
	// A backup the inventory does not know keeps a zero Entity and its RawID.
	g, _ = tsBackupGroup(decodeJSON[sourcesBackupItemDTO](t, tsItemJSON("Floating", "Always", 0, 1)), func(r Ref) bool { return r.NativeID == "m" })
	if g.Legs[0].Entity != ref(KindSource, "m") || g.Legs[1].Entity != (Ref{}) || g.Legs[1].RawID != "b1" {
		t.Errorf("legs %+v", g.Legs)
	}
}

// ---- alternates ----------------------------------------------------------------------------------------------------------

func altsJSON(t *testing.T, s string) []alternateSourceDTO {
	t.Helper()
	return decodeJSON[struct {
		A []alternateSourceDTO `json:"alternateSources"`
	}](t, `{"alternateSources":`+s+`}`).A
}

func idResolver(known ...string) entityResolver {
	set := map[string]bool{}
	for _, k := range known {
		set[k] = true
	}
	return func(id string) (Ref, bool) {
		if set[id] {
			return Ref{KindInputService, id}, true
		}
		return Ref{}, false
	}
}

func TestGroupsAlternatesShapes(t *testing.T) {
	owner := ref(KindProcessingService, "p")
	res := idResolver("a", "b", "c", "d", "e", "f", "m1", "m2", "mb1", "mb2")
	build := func(js string, mainIdx int) (Group, bool) {
		return alternatesGroup(owner, redgroup.LevelSvcAlternate, altsJSON(t, js), mainIdx, res, redgroup.Policy{})
	}
	t.Run("one entry, no backup: no group", func(t *testing.T) {
		if _, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"activeState":"Active"}]`, 0); ok {
			t.Error("a group with one leg was emitted")
		}
	})
	t.Run("two entries, no backup", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"activeState":"Active"},{"sourceServiceId":"b","alternateSourceId":1,"activeState":"Inactive","alternateSourceName":"Alt 1"}]`, 0)
		if !ok || len(g.Legs) != 2 {
			t.Fatalf("ok %v legs %d", ok, len(g.Legs))
		}
		if g.Legs[0].Role != redgroup.RoleMain || g.Legs[1].Role != redgroup.RoleAlternate || g.Legs[1].Index != 1 || g.Legs[1].Parent != -1 ||
			g.Legs[1].Name != "Alt 1" || g.Legs[1].AlternateID != 1 {
			t.Errorf("legs %+v", g.Legs)
		}
	})
	t.Run("main with 1 and with 2 backups", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"activeState":"Active","backupServices":[{"backupServiceId":"b","activeState":"Inactive"},{"backupServiceId":"c","activeState":"Active"}]}]`, 0)
		if !ok || len(g.Legs) != 3 {
			t.Fatalf("ok %v legs %d", ok, len(g.Legs))
		}
		for i, want := range []struct {
			raw         string
			role        redgroup.Role
			idx, parent int
			active      bool
			state       string
		}{{"a", redgroup.RoleMain, 0, -1, true, "Active"}, {"b", redgroup.RoleBackup, 1, 0, false, "Inactive"}, {"c", redgroup.RoleBackup, 2, 0, true, "Active"}} {
			l := g.Legs[i]
			if l.RawID != want.raw || l.Role != want.role || l.Index != want.idx || l.Parent != want.parent || l.Active == nil || *l.Active != want.active || l.State != want.state || l.AlternateID != 0 {
				t.Errorf("leg %d = %+v, want %+v", i, l, want)
			}
		}
	})
	t.Run("a backup under an alternate has the alternate as parent", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0},{"sourceServiceId":"b","alternateSourceId":1,"backupServices":[{"backupServiceId":"c"}]}]`, 0)
		if !ok || len(g.Legs) != 3 {
			t.Fatalf("ok %v legs %d", ok, len(g.Legs))
		}
		if g.Legs[1].RawID != "b" || g.Legs[2].RawID != "c" || g.Legs[2].Parent != 1 || g.Legs[2].AlternateID != 1 || g.Legs[2].Index != 1 {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("merged with two backups", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"mergedServices":[
		   {"mergedServiceId":"m1","backupServices":[{"mergedBackupServiceId":"mb1","activeState":"Inactive"},{"mergedBackupServiceId":"mb2","activeState":"Active"}]},
		   {"mergedServiceId":"m2"}]}]`, 0)
		if !ok {
			t.Fatal("no group")
		}
		type row struct {
			raw         string
			role        redgroup.Role
			idx, parent int
		}
		var got []row
		for _, l := range g.Legs {
			got = append(got, row{l.RawID, l.Role, l.Index, l.Parent})
		}
		want := []row{{"a", redgroup.RoleMain, 0, -1}, {"m1", redgroup.RoleMerged, 0, -1}, {"mb1", redgroup.RoleBackup, 1, 1}, {"mb2", redgroup.RoleBackup, 2, 1}, {"m2", redgroup.RoleMerged, 1, -1}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("legs %v\nwant %v", got, want)
		}
		if g.Legs[1].Active != nil || g.Legs[3].Active == nil || !*g.Legs[3].Active {
			t.Errorf("a merged leg states nothing; its backup states Active: %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("the main is not the first entry", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0},{"sourceServiceId":"b","alternateSourceId":1,"backupServices":[{"backupServiceId":"c"}]}]`, 1)
		if !ok || g.Legs[0].RawID != "b" || g.Legs[0].Role != redgroup.RoleMain || g.Legs[0].Index != 1 || g.Legs[1].RawID != "c" || g.Legs[1].Parent != 0 ||
			g.Legs[2].RawID != "a" || g.Legs[2].Role != redgroup.RoleAlternate || g.Legs[2].Index != 0 {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("an unknown main takes the first entry that has an input", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"`+zeroUUID+`","alternateSourceId":0},{"sourceServiceId":"b","alternateSourceId":1},{"sourceServiceId":"c","alternateSourceId":2}]`, -1)
		if !ok || g.Legs[0].RawID != "b" || g.Legs[0].Role != redgroup.RoleMain {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("virtual alternates", func(t *testing.T) {
		for _, virt := range []string{zeroUUID, ""} {
			g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"activeState":"Active"},{"sourceServiceId":"`+virt+`","alternateSourceId":4,"activeState":"Inactive","alternateSourceName":"Slate"}]`, 0)
			if !ok || len(g.Legs) != 2 {
				t.Fatalf("ok %v legs %d", ok, len(g.Legs))
			}
			v := g.Legs[1]
			if v.Role != redgroup.RoleVirtual || v.Entity != (Ref{}) || v.RawID != zeroUUID || v.AlternateID != 4 || v.Index != 1 || v.Parent != -1 || v.Name != "Slate" {
				t.Errorf("virtual leg %+v", v)
			}
		}
		if _, ok := build(`[{"sourceServiceId":"`+zeroUUID+`","alternateSourceId":0},{"alternateSourceId":1}]`, -1); ok {
			t.Error("a group of virtual alternates only has no input to protect")
		}
	})
	t.Run("an unresolved leg keeps its raw id", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a","alternateSourceId":0,"backupServices":[{"backupServiceId":"unknown-id"}]}]`, 0)
		if !ok || g.Legs[1].Entity != (Ref{}) || g.Legs[1].RawID != "unknown-id" {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("no resolver (fast loop): zero entities, raw ids", func(t *testing.T) {
		g, ok := alternatesGroup(owner, redgroup.LevelSvcAlternate, altsJSON(t, `[{"sourceServiceId":"a","alternateSourceId":0,"backupServices":[{"backupServiceId":"b"}]}]`), -1, nil, redgroup.Policy{})
		if !ok || g.Legs[0].Entity != (Ref{}) || g.Legs[1].Entity != (Ref{}) || g.Legs[0].RawID != "a" || g.Legs[1].RawID != "b" {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
	t.Run("a device that gives no activeState and no alternateSourceId", func(t *testing.T) {
		g, ok := build(`[{"sourceServiceId":"a"},{"sourceServiceId":"b"}]`, -1)
		if !ok || g.Legs[0].Active != nil || g.Legs[0].AlternateID != -1 || g.Legs[0].State != "" {
			t.Errorf("legs %s", dumpGroups([]Group{g}))
		}
	})
}

// ---- the whole inventory: alternates, merges, virtual legs, descrambling, the policy sources --------------------------------

func TestGroupsSynthDevice(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	// Processing lt1: configured input is3 (main, Inactive) with backup is5 (Active); is4 is an alternate on air.
	g := groupByLevel(t, inv.Groups, redgroup.LevelSvcAlternate, ref(KindProcessingService, "lt1"))
	want := []GroupLeg{
		gLeg(ref(KindInputService, "is3"), "is3", redgroup.RoleMain, 0, -1, 0, "", bp(false), "Inactive"),
		gLeg(ref(KindInputService, "is5"), "is5", redgroup.RoleBackup, 1, 0, 0, "", bp(true), "Active"),
		gLeg(ref(KindInputService, "is4"), "is4", redgroup.RoleAlternate, 1, -1, 1, "", bp(true), "Active"),
	}
	if !reflect.DeepEqual(g.Legs, want) {
		t.Errorf("lt1:\n%s", dumpGroups([]Group{g}))
	}
	if g.Policy.Mode != "Revertive" || g.Policy.Activation != "" || g.Policy.DelayMainToBackupS != nil {
		t.Errorf("lt1 policy %+v (the synthetic serviceBackup has a mode only)", g.Policy)
	}
	// Output os1: routed is1, backup is2, merged is4 with backup is5, alternate is3. out_alternate has no policy.
	g = groupByLevel(t, inv.Groups, redgroup.LevelOutAlternate, ref(KindOutputService, "os1"))
	want = []GroupLeg{
		gLeg(ref(KindInputService, "is1"), "is1", redgroup.RoleMain, 0, -1, 0, "", bp(true), "Active"),
		gLeg(ref(KindInputService, "is2"), "is2", redgroup.RoleBackup, 1, 0, 0, "", bp(false), "Inactive"),
		gLeg(ref(KindInputService, "is4"), "is4", redgroup.RoleMerged, 0, -1, 0, "", nil, ""),
		gLeg(ref(KindInputService, "is5"), "is5", redgroup.RoleBackup, 1, 2, 0, "", bp(false), "Inactive"),
		gLeg(ref(KindInputService, "is3"), "is3", redgroup.RoleAlternate, 1, -1, 1, "", bp(false), "Inactive"),
	}
	if !reflect.DeepEqual(g.Legs, want) || g.Policy != (redgroup.Policy{}) {
		t.Errorf("os1:\n%s", dumpGroups([]Group{g}))
	}
	// The SRT output TS with dual streaming: out_merge, two legs on the owner.
	g = groupByLevel(t, inv.Groups, redgroup.LevelOutMerge, ref(KindOutputTS, "ots2"))
	if g.Selection != redgroup.SelectionMerge || len(g.Legs) != 2 || g.Legs[1].Sub != "backup_socket" || g.Legs[1].Role != redgroup.RoleBackup ||
		g.Legs[0].Entity != ref(KindOutputTS, "ots2") || g.Legs[1].Entity != ref(KindOutputTS, "ots2") || g.Legs[1].Parent != 0 {
		t.Errorf("out_merge:\n%s", dumpGroups([]Group{g}))
	}
	g = groupByLevel(t, inv.Groups, redgroup.LevelInputTS, ref(KindSource, "s1"))
	if g.Policy.Mode != "Revertive" || g.Policy.Activation != "Always" || g.Legs[1].Active == nil || !*g.Legs[1].Active {
		t.Errorf("s1:\n%s", dumpGroups([]Group{g}))
	}
	// Groups are sorted by (Level, Owner).
	for i := 1; i < len(inv.Groups); i++ {
		a, b := inv.Groups[i-1], inv.Groups[i]
		if a.Level > b.Level || (a.Level == b.Level && a.Owner.String() >= b.Owner.String()) {
			t.Errorf("order: %s %v before %s %v", a.Level, a.Owner, b.Level, b.Owner)
		}
	}
	if !inv.GroupsComplete {
		t.Error("GroupsComplete false on a complete read")
	}
}

func TestGroupsVirtualAlternateIsNotUnresolved(t *testing.T) {
	s := labDevice(t)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"proc-gp","processingType":"Transcoding","processingService":{"name":"The Gold Plaza","sid":1},
	 "alternateSources":[{"sourceServiceId":"is-gp","alternateSourceId":0,"activeState":"Active"},
	                     {"sourceServiceId":"`+zeroUUID+`","alternateSourceId":1,"activeState":"Inactive"}]}]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os-gp","outputService":{"name":"The Gold Plaza","sid":1,"outputTsId":"ots-gp"},
	 "alternateSources":[{"sourceServiceId":"proc-gp","alternateSourceId":0,"activeState":"Active"},
	                     {"sourceServiceId":"","alternateSourceId":1,"activeState":"Inactive","alternateSourceName":"Slate"}]}]}`)
	inv := synthInventory(t, s)
	for _, w := range inv.Warnings {
		if strings.Contains(w, "could not be resolved") {
			t.Errorf("warning %q: a virtual alternate is not unresolved", w)
		}
	}
	for _, o := range []struct {
		level redgroup.Level
		owner Ref
	}{{redgroup.LevelSvcAlternate, ref(KindProcessingService, "proc-gp")}, {redgroup.LevelOutAlternate, ref(KindOutputService, "os-gp")}} {
		g := groupByLevel(t, inv.Groups, o.level, o.owner)
		if len(g.Legs) != 2 || g.Legs[1].Role != redgroup.RoleVirtual || g.Legs[1].Entity != (Ref{}) || g.Legs[1].RawID != zeroUUID || g.Legs[1].AlternateID != 1 {
			t.Errorf("%s: %s", o.level, dumpGroups([]Group{g}))
		}
	}
	// A real unresolved source is still counted.
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"proc-gp","alternateSources":[
	 {"sourceServiceId":"is-gp","alternateSourceId":0},{"sourceServiceId":"nope","alternateSourceId":1}]}]}`)
	inv = synthInventory(t, s)
	found := false
	for _, w := range inv.Warnings {
		found = found || strings.Contains(w, "1 alternate or routing source(s) could not be resolved")
	}
	if !found {
		t.Errorf("warnings %v", inv.Warnings)
	}
	g := groupByLevel(t, inv.Groups, redgroup.LevelSvcAlternate, ref(KindProcessingService, "proc-gp"))
	if g.Legs[1].Entity != (Ref{}) || g.Legs[1].RawID != "nope" || g.Legs[1].Role != redgroup.RoleAlternate {
		t.Errorf("unresolved leg %+v", g.Legs[1])
	}
}

func TestGroupsDescrambledLegResolvesToItsInputService(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/DescramblingRoutings", 200, `{"DescramblingRoutings":[{"id":"d1","inputService":{"id":"is2"},"descrambling":{"descramblingType":"CAM"},
	  "outputs":[{"outputId":"o1","descrambledServiceId":"ds-1","outputService":{"id":"os1"}}]}]}`)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"lt1","alternateSources":[
	 {"sourceServiceId":"is3","alternateSourceId":0,"activeState":"Active"},{"sourceServiceId":"ds-1","alternateSourceId":1,"activeState":"Inactive"}]}]}`)
	inv := synthInventory(t, s)
	g := groupByLevel(t, inv.Groups, redgroup.LevelSvcAlternate, ref(KindProcessingService, "lt1"))
	if len(g.Legs) != 2 || g.Legs[1].Entity != ref(KindInputService, "is2") || g.Legs[1].RawID != "ds-1" || g.Legs[1].Role != redgroup.RoleAlternate {
		t.Errorf("descrambled leg: %s", dumpGroups([]Group{g}))
	}
	edgeOf(t, inv, EdgeAlternate, ref(KindInputService, "is2"), ref(KindProcessingService, "lt1"))
}

func TestGroupsProfileAndProcessingServiceAlternates(t *testing.T) {
	// An alternate that is a profile or another processing service is a leg of the owner like an input service.
	s := synthDevice(t)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os2","alternateSources":[
	 {"sourceServiceId":"lt1","alternateSourceId":0,"activeState":"Active"},{"sourceServiceId":"is3","alternateSourceId":1,"activeState":"Inactive"}]}]}`)
	inv := synthInventory(t, s)
	g := groupByLevel(t, inv.Groups, redgroup.LevelOutAlternate, ref(KindOutputService, "os2"))
	if g.Legs[0].Entity != ref(KindProcessingService, "lt1") || g.Legs[0].Role != redgroup.RoleMain || g.Legs[1].Entity != ref(KindInputService, "is3") {
		t.Errorf("os2: %s", dumpGroups([]Group{g}))
	}
}

// ---- input_merge, out_merge, input_url ---------------------------------------------------------------------------------------

func TestGroupsMergeAndURL(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/Sources", 200, `{"Sources":[
	 {"id":"srt-hm","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Caller","hitlessMerge":"Enabled","source":{"sourceIP":"10.1.1.1","sourceUdp":1000,"interface":"Any"},
	   "backupStream":{"mode":"Caller","source":{"sourceIP":"10.1.1.2","sourceUdp":1001,"interface":"Any"}}}},
	 {"id":"srt-off","inputType":"SRT","srtSettings":{"targetUdp":25002,"mode":"Caller","hitlessMerge":"Disabled","source":{"sourceIP":"10.1.1.3","sourceUdp":1002,"interface":"Any"}}},
	 {"id":"rist-hm","inputType":"RIST","ristSettings":{"targetUdp":25003,"mode":"Listener","hitlessMerge":"Enabled","source":{"receptionPort":2000,"interface":"Any"}}},
	 {"id":"x-hm","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.1","targetUdp":5000,"hitlessMerge":{"mode":"OtherIP_UDP","backupSocket":{"sourceIp":"10.9.9.9","targetIp":"233.1.1.2"}}}},
	 {"id":"x-sameip","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.3","targetUdp":5000,"hitlessMerge":{"mode":"SameIP_UDP_2_4"}}},
	 {"id":"x-off","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.4","targetUdp":5000,"hitlessMerge":{"mode":"Disabled"}}},
	 {"id":"x-none","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.5","targetUdp":5000}},
	 {"id":"http-all","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"http://a/x.ts","backupUrl":"http://b/x.ts","secondaryMainUrl":"http://c/x.ts","secondaryBackupUrl":"http://d/x.ts","targetUdp":25010}},
	 {"id":"hls-one","inputType":"ABR2TS","abr2tsSettings":{"protocol":"ABR","ABR_Url":"http://a/x.m3u8","secondaryBackupUrl":"http://d/x.m3u8","targetUdp":25011}},
	 {"id":"http-none","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"http://a/y.ts","targetUdp":25012}},
	 {"id":"rtmp","inputType":"ABR2TS","abr2tsSettings":{"protocol":"RTMP_PULL","ABR_Url":"rtmp://a/y","backupUrl":"rtmp://b/y","targetUdp":25013}}
	],"count":11}`)
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[]}`)
	s.route("/api/v2/InputServices", 200, `{"InputServices":[]}`)
	s.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[]}`)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	s.route("/api/v2/LinearTranscodeServices", 200, `{"LinearTranscodeServices":[]}`)
	inv := synthInventory(t, s)
	for _, id := range []string{"srt-hm", "rist-hm", "x-hm", "x-sameip"} {
		g := groupByLevel(t, inv.Groups, redgroup.LevelInputMerge, ref(KindSource, id))
		if g.Selection != redgroup.SelectionMerge || len(g.Legs) != 2 || g.Legs[0].Role != redgroup.RoleMain || g.Legs[0].Sub != "" ||
			g.Legs[1].Role != redgroup.RoleBackup || g.Legs[1].Sub != "backup_socket" || g.Legs[1].Parent != 0 || g.Legs[1].Entity != ref(KindSource, id) {
			t.Errorf("%s:\n%s", id, dumpGroups([]Group{g}))
		}
	}
	var merges, urls []string
	for _, g := range inv.Groups {
		switch g.Level {
		case redgroup.LevelInputMerge:
			merges = append(merges, g.Owner.NativeID)
		case redgroup.LevelInputURL:
			urls = append(urls, g.Owner.NativeID)
		}
	}
	if !reflect.DeepEqual(merges, []string{"rist-hm", "srt-hm", "x-hm", "x-sameip"}) {
		t.Errorf("input_merge owners %v", merges)
	}
	if !reflect.DeepEqual(urls, []string{"hls-one", "http-all"}) {
		t.Errorf("input_url owners %v (no backup URL, or RTMP: no group)", urls)
	}
	g := groupByLevel(t, inv.Groups, redgroup.LevelInputURL, ref(KindSource, "http-all"))
	var subs []string
	for _, l := range g.Legs {
		subs = append(subs, l.Sub)
		if l.Active != nil || l.Entity != ref(KindSource, "http-all") {
			t.Errorf("url leg %+v", l)
		}
	}
	if g.Selection != redgroup.SelectionSelect || !reflect.DeepEqual(subs, []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}) ||
		g.Legs[0].Role != redgroup.RoleMain || g.Legs[3].Role != redgroup.RoleBackup || g.Legs[3].Index != 3 || g.Legs[3].Parent != 0 {
		t.Errorf("http-all:\n%s", dumpGroups([]Group{g}))
	}
	if g.Legs[0].Name != "http://a/x.ts" || g.Legs[3].Name != "http://d/x.ts" {
		t.Errorf("http-all leg names (the URL as shown):\n%s", dumpGroups([]Group{g}))
	}
	g = groupByLevel(t, inv.Groups, redgroup.LevelInputURL, ref(KindSource, "hls-one"))
	if len(g.Legs) != 2 || g.Legs[1].Sub != "url:secondary_backup" || g.Legs[1].Index != 1 || g.Legs[1].Name != "http://d/x.m3u8" {
		t.Errorf("hls-one:\n%s", dumpGroups([]Group{g}))
	}
}

func TestGroupsOutMergeNeedsDualStreamingEnabled(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/OutputTSs", 200, `{"OutputTSs":[
	 {"id":"on","outputType":"SRT","interface":"Data1","targetUdp":1,"srtSettings":{"mode":"Caller","dualStreaming":"Enabled","target":{"destinationIP":"10.0.0.1","destinationUdp":9},"backupStream":{"target":{"destinationIP":"10.0.0.2","destinationUdp":9}}}},
	 {"id":"off","outputType":"SRT","interface":"Data1","targetUdp":2,"srtSettings":{"mode":"Caller","dualStreaming":"Disabled","target":{"destinationIP":"10.0.0.3","destinationUdp":9}}},
	 {"id":"rist","outputType":"RIST","interface":"Data1","targetUdp":3,"ristSettings":{"mode":"Caller","dualStreaming":"Enabled","target":{"destinationIP":"10.0.0.4","destinationUdp":9}}},
	 {"id":"udp","outputType":"XGRESS","interface":"Data1","targetIp":"239.1.1.1","targetUdp":4}],"count":4}`)
	s.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	inv := synthInventory(t, s)
	var owners []string
	for _, g := range inv.Groups {
		if g.Level == redgroup.LevelOutMerge {
			owners = append(owners, g.Owner.String())
		}
	}
	if !reflect.DeepEqual(owners, []string{"output_ts/on", "output_ts/rist"}) {
		t.Errorf("out_merge owners %v", owners)
	}
}

// ---- GroupsComplete -----------------------------------------------------------------------------------------------------------

func TestGroupsCompleteFalseWhenAFeedingListFails(t *testing.T) {
	for _, c := range []struct {
		name, path string
		status     int
		complete   bool
	}{
		{"all read", "", 0, true},
		{"sources 500", "/api/v2/Sources", 500, false},
		{"sources 403", "/api/v2/Sources", 403, false},
		{"sources/backup 500", "/api/v2/Sources/Backup", 500, false},
		{"sources/backup 404", "/api/v2/Sources/Backup", 404, false},
		{"processing alternates 500", "/api/v2/ProcessingServices/BulkAlternates", 500, false},
		{"output alternates 500", "/api/v2/OutputServices/BulkAlternates", 500, false},
		{"routings 500", "/api/v3/OutputServiceRoutings", 500, false},
		{"input services 500", "/api/v2/InputServices", 500, false},
		{"output TSs 500", "/api/v2/OutputTSs", 500, false},
		{"linear transcode 500", "/api/v2/LinearTranscodeServices", 500, false},
		{"descrambling 500", "/api/v2/DescramblingRoutings", 500, false},
		// A list the release does not offer holds nothing: it does not stop a deletion.
		{"decode 403", "/api/v2/DecodeServices", 403, true},
		{"descrambling 404", "/api/v2/DescramblingRoutings", 404, true},
		{"packagers 500 feed no group", "/api/v2/Packagers", 500, true},
		{"srtSource 500 feeds no group", "/api/v2/Sources/srtSource", 500, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := labDevice(t)
			if c.path != "" {
				s.route(c.path, c.status, `{"code":1}`)
			}
			inv := synthInventory(t, s)
			if inv.GroupsComplete != c.complete {
				t.Errorf("GroupsComplete = %v, want %v (warnings %v)", inv.GroupsComplete, c.complete, inv.Warnings)
			}
			// Whatever failed, the groups that could be read are still there, and no leg is invented.
			for _, g := range inv.Groups {
				if len(g.Legs) < 2 {
					t.Errorf("group with %d legs: %v", len(g.Legs), g.Owner)
				}
			}
		})
	}
}

func TestGroupsAGroupWithOneLegIsNeverEmitted(t *testing.T) {
	// The lab shape: most services have one alternate entry and no backup; no TS backup configured.
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, `{"Sources":[{"id":"s","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.1","targetUdp":5000}}]}`)
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[{"sourceId":"s","tsBackup":{"tsBackupMode":"NonRevertive","activeBackupTS":0,"backupTSs":[]}}]}`)
	s.route("/api/v2/InputServices", 200, `{"InputServices":[{"id":"is","source":{"id":"s"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"A"}}]}`)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os","alternateSources":[{"sourceServiceId":"is","alternateSourceId":0,"activeState":"Active","backupServices":[],"mergedServices":[],"mergedComponents":[]}]}]}`)
	s.route("/api/v2/OutputTSs", 200, `{"OutputTSs":[{"id":"ots","outputType":"XGRESS","interface":"Data1","targetIp":"239.1.1.1","targetUdp":1}]}`)
	s.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[{"id":"os","inputService":{"id":"is"},"outputService":{"id":"os","name":"A","sid":1,"outputTS":{"id":"ots"}}}]}`)
	inv := synthInventory(t, s)
	if len(inv.Groups) != 0 || !inv.GroupsComplete {
		t.Errorf("groups %s complete %v", dumpGroups(inv.Groups), inv.GroupsComplete)
	}
}

// ---- Client.Redundancy: the fast loop ------------------------------------------------------------------------------------------

func TestRedundancyFillsGroupsFromItsOwnCalls(t *testing.T) {
	s := labDevice(t)
	c := s.client(t)
	st, err := c.Redundancy(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !st.GroupsComplete || len(st.Warnings) != 0 {
		t.Fatalf("complete %v warnings %v", st.GroupsComplete, st.Warnings)
	}
	// Three groups: input_ts, out_alternate, svc_alternate, in that order; Entity zero everywhere, RawID set.
	if len(st.Groups) != 3 {
		t.Fatalf("groups:\n%s", dumpGroups(st.Groups))
	}
	for _, g := range st.Groups {
		for i, l := range g.Legs {
			if l.Entity != (Ref{}) || l.RawID == "" {
				t.Errorf("%s leg %d: %+v", g.Level, i, l)
			}
		}
	}
	ts, out, svc := st.Groups[0], st.Groups[1], st.Groups[2]
	if ts.Level != redgroup.LevelInputTS || ts.Owner != ref(KindSource, "src-main") || ts.Legs[0].RawID != "src-main" || ts.Legs[1].RawID != "src-bk" ||
		ts.Legs[1].Parent != 0 || ts.Legs[0].Active == nil || !*ts.Legs[0].Active {
		t.Errorf("input_ts:\n%s", dumpGroups([]Group{ts}))
	}
	if out.Level != redgroup.LevelOutAlternate || out.Owner != ref(KindOutputService, "os-gp") || out.Legs[0].RawID != "proc-gp" || out.Legs[1].RawID != "is-soc" || out.Legs[1].Parent != 0 {
		t.Errorf("out_alternate:\n%s", dumpGroups([]Group{out}))
	}
	if svc.Level != redgroup.LevelSvcAlternate || svc.Owner != ref(KindProcessingService, "proc-gp") || svc.Legs[0].RawID != "is-gp" || svc.Legs[1].RawID != "is-jeop" ||
		svc.Legs[1].Active == nil || *svc.Legs[1].Active || svc.Legs[1].State != "Inactive" {
		t.Errorf("svc_alternate:\n%s", dumpGroups([]Group{svc}))
	}
	// It uses its own three calls (and Node/Status) and never the inventory lists.
	for _, u := range s.requested() {
		p := strings.SplitN(u, "?", 2)[0]
		switch p {
		case "/api/v2/Sources/Backup", "/api/v2/OutputServices/BulkAlternates", "/api/v2/ProcessingServices/BulkAlternates", "/api/v2/Node/Status":
		default:
			t.Errorf("Redundancy requested %s", u)
		}
	}
	// The legacy state is unchanged.
	if len(st.TSBackup) != 1 || len(st.ServiceAlternates) != 2 {
		t.Errorf("TSBackup %d ServiceAlternates %d", len(st.TSBackup), len(st.ServiceAlternates))
	}
}

func TestRedundancyGroupsCompleteOnlyWhenAllThreeCallsWereRead(t *testing.T) {
	for _, p := range []string{"/api/v2/Sources/Backup", "/api/v2/OutputServices/BulkAlternates", "/api/v2/ProcessingServices/BulkAlternates"} {
		s := labDevice(t)
		s.route(p, 500, `{"code":1}`)
		st, err := s.client(t).Redundancy(testCtx(t))
		if err != nil {
			t.Fatal(err)
		}
		if st.GroupsComplete || len(st.Warnings) != 1 {
			t.Errorf("%s: complete %v warnings %v", p, st.GroupsComplete, st.Warnings)
		}
		if len(st.Groups) != 2 {
			t.Errorf("%s: the two other levels are still reported:\n%s", p, dumpGroups(st.Groups))
		}
	}
}

// legKeys is what redstore.ApplyState matches a leg by: RawID, the class of the role (main and alternate are one class),
// the RawID of the parent leg; plus Index, and the alternate id for a virtual leg (several share the zero RawID).
func legKeys(g Group) []string {
	class := func(r redgroup.Role) string {
		if r == redgroup.RoleMain || r == redgroup.RoleAlternate {
			return "root"
		}
		return string(r)
	}
	var out []string
	for _, l := range g.Legs {
		parent := ""
		if l.Parent >= 0 {
			parent = g.Legs[l.Parent].RawID
		}
		alt := ""
		if l.Role == redgroup.RoleVirtual {
			alt = fmt.Sprint(l.AlternateID)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%d", l.RawID, class(l.Role), l.Sub, parent, alt, l.Index))
	}
	sort.Strings(out)
	return out
}

// The inventory build and the fast build must give the same leg set for the same device state (ApplyState treats any
// difference as a mismatch). The fast call cannot know the configured main input or the routed upstream, so it takes
// entry 0 as the main: the role differs (main versus alternate, one class) and so does the position, never the keys.
func TestRedundancyGroupsLegSetsEqualTheInventoryOnes(t *testing.T) {
	s := labDevice(t)
	// Mixed with 3 backups on the main source.
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[{"sourceId":"src-main","tsBackup":{"tsBackupMode":"Mixed","backupActivationMode":"Always",
	  "activeBackupTS":2,"delayMainToBackup":1,"delayBackupToMain":2,"backupTSs":[{"id":"src-bk"},{"id":"src-jeop"},{"id":"src-soc"}]}}]}`)
	// Processing: the configured input is-gp is entry 1 (not entry 0): main with 2 backups, a merged leg with a backup
	// (one id the inventory does not know), another entry first, and a virtual alternate.
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"proc-gp","processingType":"Transcoding","alternateSources":[
	 {"sourceServiceId":"is-nova","alternateSourceId":0,"activeState":"Inactive"},
	 {"sourceServiceId":"is-gp","alternateSourceId":1,"activeState":"Active","backupServices":[{"backupServiceId":"is-jeop","activeState":"Inactive"},{"backupServiceId":"is-soc","activeState":"Inactive"}],
	  "mergedServices":[{"mergedServiceId":"is-soc","backupServices":[{"mergedBackupServiceId":"x2","activeState":"Inactive"}]}]},
	 {"sourceServiceId":"`+zeroUUID+`","alternateSourceId":2,"activeState":"Inactive","alternateSourceName":"Slate"}]}]}`)
	// Output: the routed upstream proc-gp is entry 1 here; a virtual alternate with an empty id.
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os-gp","alternateSources":[
	 {"sourceServiceId":"is-nova","alternateSourceId":0,"activeState":"Inactive"},
	 {"sourceServiceId":"proc-gp","alternateSourceId":1,"activeState":"Active","alternateSourceName":"Alt 1","backupServices":[{"backupServiceId":"is-soc","activeState":"Inactive"}]},
	 {"sourceServiceId":"","alternateSourceId":2,"activeState":"Inactive"}]}]}`)
	inv := synthInventory(t, s)
	st, err := s.client(t).Redundancy(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !inv.GroupsComplete || !st.GroupsComplete {
		t.Fatalf("complete: inventory %v fast %v", inv.GroupsComplete, st.GroupsComplete)
	}
	fast := map[string]Group{}
	for _, g := range st.Groups {
		fast[string(g.Level)+" "+g.Owner.String()] = g
	}
	n := 0
	for _, g := range inv.Groups {
		switch g.Level {
		case redgroup.LevelInputTS, redgroup.LevelSvcAlternate, redgroup.LevelOutAlternate:
		default:
			continue
		}
		n++
		f, ok := fast[string(g.Level)+" "+g.Owner.String()]
		if !ok {
			t.Errorf("no fast group for %s %v", g.Level, g.Owner)
			continue
		}
		if a, b := legKeys(g), legKeys(f); !reflect.DeepEqual(a, b) {
			t.Errorf("%s %v: leg sets differ\ninventory %v\nfast      %v", g.Level, g.Owner, a, b)
		}
		if g.Level == redgroup.LevelInputTS && !reflect.DeepEqual(g.Legs, withoutEntities(f.Legs, g.Legs)) {
			t.Errorf("input_ts legs differ beyond the entities:\n%s\n%s", dumpGroups([]Group{g}), dumpGroups([]Group{f}))
		}
	}
	if n != 3 || len(st.Groups) != 3 {
		t.Fatalf("%d inventory groups compared, %d fast groups", n, len(st.Groups))
	}
	// The cases were really in the data.
	ts := fast["input_ts source/src-main"]
	svc := fast["svc_alternate processing_service/proc-gp"]
	out := fast["out_alternate output_service/os-gp"]
	if len(ts.Legs) != 4 {
		t.Errorf("Mixed with 3 backups: %d legs", len(ts.Legs))
	}
	if inv.Groups[0].Policy.Mode != "Mixed" {
		t.Errorf("policy %+v", inv.Groups[0].Policy)
	}
	roles := func(g Group) map[redgroup.Role]int {
		m := map[redgroup.Role]int{}
		for _, l := range g.Legs {
			m[l.Role]++
		}
		return m
	}
	if r := roles(svc); r[redgroup.RoleVirtual] != 1 || r[redgroup.RoleMerged] != 1 || r[redgroup.RoleBackup] != 3 {
		t.Errorf("svc roles %v", r)
	}
	if r := roles(out); r[redgroup.RoleVirtual] != 1 || r[redgroup.RoleBackup] != 1 {
		t.Errorf("out roles %v", r)
	}
	// The roles may differ between the two builds (the fast loop cannot read the configured main), the class does not.
	invSvc := groupByLevel(t, inv.Groups, redgroup.LevelSvcAlternate, ref(KindProcessingService, "proc-gp"))
	if invSvc.Legs[0].RawID != "is-gp" || invSvc.Legs[0].Role != redgroup.RoleMain || svc.Legs[0].RawID != "is-nova" || svc.Legs[0].Role != redgroup.RoleMain {
		t.Errorf("main: inventory %s fast %s", dumpGroups([]Group{invSvc}), dumpGroups([]Group{svc}))
	}
}

func withoutEntities(legs, like []GroupLeg) []GroupLeg {
	out := append([]GroupLeg(nil), legs...)
	for i := range out {
		if i < len(like) {
			out[i].Entity = like[i].Entity
		}
	}
	return out
}
