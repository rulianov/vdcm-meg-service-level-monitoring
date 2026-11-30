package vdcm

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// The failover mode of an output service's backups is on the output service itself: GET /api/v2/OutputServices carries
// serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain} (API doc OutputService_serviceBackup, guide
// p.1003-1004 "Output Service Backup"). The routing list and BulkAlternates do not have it, and no captured device has an
// output with a backup, so the shape below is the documented one (example of GET /api/v2/OutputServices).

// outSvcList builds a documented OutputServices answer: one full-looking item per (id, mode, delays).
func outSvcList(items ...[4]string) string {
	var parts []string
	for _, it := range items {
		parts = append(parts, fmt.Sprintf(`{"id":%q,"sw_ref":"1-0-19-1-","name":"x","sid":1,"streaming":"On","forceSID":true,
		 "outputTS":{"id":"ots-gp","outputType":"SRT"},"alternatePCR":{"sourceId":"00000000-0000-0000-0000-000000000000","enable":false,"noInput":false,"pcrPid":33},
		 "serviceBackup":{"serviceBackupMode":%q,"delayMainToBackup":%s,"delayBackupToMain":%s},"pids":[{"outputPid":32,"type":"PMT"}]}`,
			it[0], it[1], it[2], it[3]))
	}
	return `{"count":` + fmt.Sprint(len(items)) + `,"OutputServices":[` + strings.Join(parts, ",") + `]}`
}

func labOutGroup(t *testing.T, inv Inventory) Group {
	t.Helper()
	return groupByLevel(t, inv.Groups, redgroup.LevelOutAlternate, ref(KindOutputService, "os-gp"))
}

func TestOutAlternatePolicyIsTheOutputServicesOwnServiceBackup(t *testing.T) {
	s := labDevice(t)
	// A mode that differs from the processing service's NonRevertive 0/10: the two settings are separate.
	s.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", "Revertive", "3", "45"}))
	inv := synthInventory(t, s)
	if len(inv.Warnings) != 0 || !inv.GroupsComplete {
		t.Fatalf("warnings %v, GroupsComplete %v", inv.Warnings, inv.GroupsComplete)
	}
	d3, d45, d0, d10 := 3, 45, 0, 10
	out := labOutGroup(t, inv)
	if want := (redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: &d3, DelayBackupToMainS: &d45}); !reflect.DeepEqual(out.Policy, want) {
		t.Errorf("out_alternate policy %+v, want %+v", out.Policy, want)
	}
	if out.Policy.Activation != "" {
		t.Errorf("service backup has no activation, got %q", out.Policy.Activation)
	}
	svc := groupByLevel(t, inv.Groups, redgroup.LevelSvcAlternate, ref(KindProcessingService, "proc-gp"))
	if want := (redgroup.Policy{Mode: "NonRevertive", DelayMainToBackupS: &d0, DelayBackupToMainS: &d10}); !reflect.DeepEqual(svc.Policy, want) {
		t.Errorf("svc_alternate policy %+v, want %+v (processing.serviceBackup, untouched)", svc.Policy, want)
	}
	// The entity carries the mode for redgroup.FromEdges; the processing service keeps its own.
	if m := entityOf(t, inv, KindOutputService, "os-gp").Attrs["serviceBackupMode"]; m != "Revertive" {
		t.Errorf("output service attr serviceBackupMode = %v", m)
	}
	if m := entityOf(t, inv, KindProcessingService, "proc-gp").Attrs["serviceBackupMode"]; m != "NonRevertive" {
		t.Errorf("processing service attr serviceBackupMode = %v", m)
	}
	n := 0
	for _, u := range s.requested() {
		if u == "/api/v2/OutputServices" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("OutputServices read %d times, want once; requests %v", n, s.requested())
	}
}

func TestOutAlternatePolicyEveryMode(t *testing.T) {
	for _, mode := range []string{"NonRevertive", "Revertive", "Floating", "Mixed"} {
		t.Run(mode, func(t *testing.T) {
			s := labDevice(t)
			s.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", mode, "0", "10"}))
			g := labOutGroup(t, synthInventory(t, s))
			if g.Policy.Mode != mode || g.Policy.DelayMainToBackupS == nil || *g.Policy.DelayMainToBackupS != 0 ||
				g.Policy.DelayBackupToMainS == nil || *g.Policy.DelayBackupToMainS != 10 {
				t.Errorf("policy %+v", g.Policy)
			}
		})
	}
}

func TestOutAlternatePolicyDelaysAreOptional(t *testing.T) {
	s := labDevice(t)
	s.route("/api/v2/OutputServices", 200, `{"OutputServices":[{"id":"os-gp","serviceBackup":{"serviceBackupMode":"Floating"}}]}`)
	g := labOutGroup(t, synthInventory(t, s))
	if g.Policy != (redgroup.Policy{Mode: "Floating"}) {
		t.Errorf("policy %+v: a delay the device did not give stays unknown", g.Policy)
	}
}

// The device is only asked when an output service has a backup, alternate or merged service.
func TestOutputServicesIsReadOnlyWhenSomethingNeedsIt(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os1","alternateSources":[
	  {"sourceServiceId":"is1","alternateSourceId":0,"activeState":"Active","backupServices":[],"mergedServices":[]}]}]}`)
	inv := synthInventory(t, s)
	if s.hit("/api/v2/OutputServices?") || wasRequested(s.requested(), "/api/v2/OutputServices") {
		t.Errorf("OutputServices read although no output service has a backup: %v", s.requested())
	}
	if !inv.GroupsComplete {
		t.Errorf("GroupsComplete false; warnings %v", inv.Warnings)
	}
	for name, alts := range map[string]string{
		"backup":    `{"sourceServiceId":"is1","alternateSourceId":0,"backupServices":[{"backupServiceId":"is2"}]}`,
		"alternate": `{"sourceServiceId":"is1","alternateSourceId":0},{"sourceServiceId":"is2","alternateSourceId":1}`,
		"merged":    `{"sourceServiceId":"is1","alternateSourceId":0,"mergedServices":[{"mergedServiceId":"is2"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSynth(t)
			s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os1","alternateSources":[`+alts+`]}]}`)
			synthInventory(t, s)
			if !wasRequested(s.requested(), "/api/v2/OutputServices") {
				t.Errorf("OutputServices not read: %v", s.requested())
			}
		})
	}
}

func wasRequested(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// Alternates alone are program switching: no failover mode, whatever the output service says about its backups.
func TestOutAlternateWithoutBackupServiceHasNoMode(t *testing.T) {
	s := labDevice(t)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os-gp","outputService":{"name":"The Gold Plaza","sid":1,"outputTsId":"ots-gp"},
	 "alternateSources":[{"sourceServiceId":"proc-gp","alternateSourceId":0,"activeState":"Active","alternateSourceName":"Alt 0"},
	  {"sourceServiceId":"is-soc","alternateSourceId":1,"activeState":"Inactive","alternateSourceName":"Alt 1"}]}]}`)
	s.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", "NonRevertive", "0", "10"}))
	inv := synthInventory(t, s)
	g := labOutGroup(t, inv)
	if g.Policy != (redgroup.Policy{}) {
		t.Errorf("policy %+v on a group of alternates only", g.Policy)
	}
	if _, ok := entityOf(t, inv, KindOutputService, "os-gp").Attrs["serviceBackupMode"]; ok {
		t.Error("serviceBackupMode attr on an output service whose group has no backup")
	}
}

func TestOutAlternatePolicyIsUnknownWhenTheDeviceDoesNotSayIt(t *testing.T) {
	for _, c := range []struct {
		name, body string
	}{
		{"service not in the list", outSvcList([4]string{"other", "Revertive", "0", "10"})},
		{"no serviceBackup member", `{"OutputServices":[{"id":"os-gp","name":"The Gold Plaza"}]}`},
		{"serviceBackup null", `{"OutputServices":[{"id":"os-gp","serviceBackup":null}]}`},
		{"empty list", `{"OutputServices":[],"count":0}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := labDevice(t)
			s.route("/api/v2/OutputServices", 200, c.body)
			inv := synthInventory(t, s)
			if g := labOutGroup(t, inv); g.Policy != (redgroup.Policy{}) {
				t.Errorf("policy %+v, want unknown", g.Policy)
			}
			if !inv.GroupsComplete {
				t.Error("a list that does not name the service is still a complete read")
			}
		})
	}
}

func TestOutAlternatePolicyFromTheListFailure(t *testing.T) {
	for _, c := range []struct {
		name     string
		status   int
		complete bool
	}{
		// A device fault must not rewrite the stored policy with "unknown": no group is written at all.
		{"500", 500, false},
		{"409", 409, false},
		// A release or account that does not offer the list: the mode is unknown, the groups still count.
		{"403", 403, true},
		{"404", 404, true},
		{"410", 410, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := labDevice(t)
			s.route("/api/v2/OutputServices", c.status, `{"code":1}`)
			inv := synthInventory(t, s)
			if inv.GroupsComplete != c.complete {
				t.Errorf("GroupsComplete = %v, want %v (warnings %v)", inv.GroupsComplete, c.complete, inv.Warnings)
			}
			if g := labOutGroup(t, inv); g.Policy != (redgroup.Policy{}) {
				t.Errorf("policy %+v after a failed read", g.Policy)
			}
			if len(inv.Warnings) == 0 {
				t.Error("a failed read leaves no warning")
			}
		})
	}
}

func TestOutAlternatePolicyUndecodableItemKeepsGroupsIncomplete(t *testing.T) {
	s := labDevice(t)
	s.route("/api/v2/OutputServices", 200, `{"OutputServices":["not an object"]}`)
	if inv := synthInventory(t, s); inv.GroupsComplete {
		t.Error("GroupsComplete true with an unreadable item")
	}
}

// A routing item that embeds serviceBackup (the v2 routing list is documented with the full output service) supplies the
// mode when OutputServices is not offered; OutputServices wins when both are there.
func TestOutAlternatePolicyFromAnEmbeddedRoutingItem(t *testing.T) {
	routing := strings.Replace(labRoutings, `"externalIdentifier":""}`,
		`"externalIdentifier":"","serviceBackup":{"serviceBackupMode":"Floating","delayMainToBackup":1,"delayBackupToMain":2}}`, 1)
	if routing == labRoutings {
		t.Fatal("fixture not edited")
	}
	s := labDevice(t)
	s.route("/api/v3/OutputServiceRoutings", 200, routing)
	s.route("/api/v2/OutputServices", 404, `{"code":404}`)
	d1, d2 := 1, 2
	if g := labOutGroup(t, synthInventory(t, s)); !reflect.DeepEqual(g.Policy, redgroup.Policy{Mode: "Floating", DelayMainToBackupS: &d1, DelayBackupToMainS: &d2}) {
		t.Errorf("embedded policy %+v", g.Policy)
	}
	s.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", "Mixed", "5", "6"}))
	if g := labOutGroup(t, synthInventory(t, s)); g.Policy.Mode != "Mixed" {
		t.Errorf("OutputServices must win over the routing item, got %+v", g.Policy)
	}
}

// The fast loop has no inventory and writes no policy: its group keeps Policy{} (the stored policy comes from discovery).
func TestFastLoopGroupsStayWithoutPolicy(t *testing.T) {
	s := labDevice(t)
	s.route("/api/v2/OutputServices", 200, outSvcList([4]string{"os-gp", "Revertive", "0", "10"}))
	st, err := s.client(t).Redundancy(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range st.Groups {
		if g.Level == redgroup.LevelOutAlternate && g.Policy != (redgroup.Policy{}) {
			t.Errorf("fast loop policy %+v", g.Policy)
		}
	}
	if wasRequested(s.requested(), "/api/v2/OutputServices") {
		t.Error("the fast loop must not read OutputServices")
	}
}

// ---- on a real capture: lab device 192.0.2.103 (xCoder), with The Gold Plaza given a backup ------------------------------

// The capture predates the lab backup of The Gold Plaza; it is edited in the BulkAlternates answer (an input service of the
// capture as the backup, the lab's Soccer) and OutputServices is served in the documented shape for every output service
// of the capture's routing list, The Gold Plaza being Revertive 3/45 and the rest NonRevertive 0/10 (the defaults).
func TestRealCaptureOutputServiceBackupPolicy(t *testing.T) {
	const ip, goldPlaza = "192.0.2.103", "00010000-0000-0006-0000-000800000001"
	rp := newReplay(t, ip)
	inputs := rawList(t, ip, "api_v2_InputServices", "InputServices")
	if len(inputs) == 0 {
		t.Skip("capture has no input services")
	}
	soccer := jsonField(inputs[0], "id")
	rp.editBody("/api/v2/OutputServices/BulkAlternates", func(b json.RawMessage) json.RawMessage {
		var doc struct {
			ServiceAlternates []map[string]any `json:"serviceAlternates"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		for _, a := range doc.ServiceAlternates {
			if a["outputServiceId"] == goldPlaza {
				alt := a["alternateSources"].([]any)[0].(map[string]any)
				alt["backupServices"] = []any{map[string]any{"backupServiceId": soccer, "activeState": "Inactive"}}
			}
		}
		out, _ := json.Marshal(doc)
		return out
	})
	var items [][4]string
	for _, raw := range rawList(t, ip, "api_v3_OutputServiceRoutings", "OutputServiceRoutings") {
		var r struct {
			OutputService struct {
				ID string `json:"id"`
			} `json:"outputService"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		osID := r.OutputService.ID
		mode, d1, d2 := "NonRevertive", "0", "10"
		if osID == goldPlaza {
			mode, d1, d2 = "Revertive", "3", "45"
		}
		items = append(items, [4]string{osID, mode, d1, d2})
	}
	rp.setBody("/api/v2/OutputServices", outSvcList(items...))
	ctx := testCtx(t)
	inv, err := rp.client(t).Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g := groupByLevel(t, inv.Groups, redgroup.LevelOutAlternate, ref(KindOutputService, goldPlaza))
	d3, d45 := 3, 45
	if want := (redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: &d3, DelayBackupToMainS: &d45}); !reflect.DeepEqual(g.Policy, want) {
		t.Fatalf("The Gold Plaza out_alternate policy %+v, want %+v\n%s", g.Policy, want, dumpGroups([]Group{g}))
	}
	if len(g.Legs) != 2 || g.Legs[1].Role != redgroup.RoleBackup {
		t.Errorf("legs:\n%s", dumpGroups([]Group{g}))
	}
	// Its processing service keeps the processing.serviceBackup of the capture, whatever the output service says.
	for _, og := range inv.Groups {
		if og.Level == redgroup.LevelSvcAlternate && og.Policy.Mode == "Revertive" {
			t.Errorf("svc_alternate %v took the output service's mode", og.Owner)
		}
	}
	// No other output service of the capture has a backup: exactly one out_alternate group.
	n := 0
	for _, og := range inv.Groups {
		if og.Level == redgroup.LevelOutAlternate {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d out_alternate groups, want 1", n)
	}
}

// An unedited capture (no output service has a backup) is not asked for OutputServices at all.
func TestRealCaptureWithoutBackupsDoesNotReadOutputServices(t *testing.T) {
	_, r := readInventory(t, "192.0.2.103")
	for _, u := range r.requested() {
		if u == "/api/v2/OutputServices" {
			t.Errorf("OutputServices read: %v", r.requested())
		}
	}
}
