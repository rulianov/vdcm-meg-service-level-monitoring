//go:build integration

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

func (e *env) send(method, path, role string, body any, out any) int {
	e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v\n%s", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

// runEngine runs one pass of the alarm engine on the test database.
func runEngine(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	pool, err := store.Open(ctx, os.Getenv("VDCM_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	clk := clock.NewFake(time.Now())
	eng := &incident.Engine{Pool: pool, Clock: clk, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk}}
	if _, err := eng.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
}

type incList struct {
	Items []struct {
		ID, Title, Severity, State string
		Kind                       string
		Root                       struct {
			AlarmID, Name string
			Subject       struct{ Label, VDCMName string }
		}
		Ack *struct {
			By      string
			Comment string
			Stale   bool
		}
		AffectedServices struct {
			Count int
			Items []struct{ ServiceID, Name, Impact string }
		}
		AlarmCount int
		Flapping   bool
	}
	Total int
}

func TestIncidentsAckAndComments(t *testing.T) {
	e := setup(t)
	runEngine(t)

	var list incList
	if code := e.get("/api/v1/incidents?vdcmId="+e.id, &list); code != 200 || list.Total < 2 {
		t.Fatalf("%d %+v", code, list)
	}
	// Worst first: the TS Loss on channel 1.
	top := list.Items[0]
	if top.Root.Name != "TS Loss" || top.Severity != "critical" || top.State != "open" || top.AffectedServices.Count != 1 ||
		top.AffectedServices.Items[0].Name != "Channel 1" || top.AffectedServices.Items[0].Impact != "service" {
		t.Fatalf("%+v", top)
	}
	if top.Root.Subject.VDCMName == "" || top.AlarmCount != 1 {
		t.Fatalf("%+v", top)
	}

	var detail struct {
		Incident      incList
		RootAlarm     struct{ ID, Role, State string }
		Consequential []any
		Timeline      []struct{ Kind, Text string }
		Services      []struct{ Name string }
	}
	if code := e.get("/api/v1/incidents/"+top.ID, &detail); code != 200 || detail.RootAlarm.Role != "root" || len(detail.Services) != 1 {
		t.Fatalf("%d %+v", code, detail)
	}
	if len(detail.Timeline) == 0 || detail.Timeline[0].Kind != "incident_opened" && detail.Timeline[0].Kind != "alarm.raised" {
		t.Fatalf("timeline %+v", detail.Timeline)
	}
	if e.get("/api/v1/incidents/00000000-0000-0000-0000-000000000000", nil) != 404 || e.get("/api/v1/incidents/zzz", nil) != 404 {
		t.Fatal("unknown incidents are 404")
	}
	if e.get("/api/v1/incidents?state=bogus", nil) != 400 || e.get("/api/v1/incidents?from=yesterday", nil) != 400 {
		t.Fatal("bad filters are 400")
	}
	var svcs struct{ Items []struct{ Name string } }
	if code := e.get("/api/v1/incidents/"+top.ID+"/services", &svcs); code != 200 || len(svcs.Items) != 1 {
		t.Fatalf("%d %+v", code, svcs)
	}

	// Acknowledge needs an operator.
	if e.send("POST", "/api/v1/incidents/"+top.ID+"/ack", "viewer", map[string]any{"comment": "x"}, nil) != 403 ||
		e.send("POST", "/api/v1/incidents/"+top.ID+"/ack", "", nil, nil) != 401 {
		t.Fatal("a viewer cannot acknowledge")
	}
	var acked struct {
		State string
		Ack   struct {
			By, Comment string
			Stale       bool
		}
	}
	if code := e.send("POST", "/api/v1/incidents/"+top.ID+"/ack", "operator", map[string]any{"comment": "looking into the feed"}, &acked); code != 200 ||
		acked.State != "acknowledged" || acked.Ack.By != "t" || acked.Ack.Comment != "looking into the feed" {
		t.Fatalf("%d %+v", code, acked)
	}
	// Acknowledging does not change health.
	var svc svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&state=ALARM", &svc)
	if svc.Total != 1 {
		t.Fatalf("health is unchanged by an acknowledgement: %d", svc.Total)
	}
	var one struct {
		Alarm struct{ Ack *struct{ By string } }
	}
	e.get("/api/v1/alarms/"+detail.RootAlarm.ID, &one)
	if one.Alarm.Ack == nil || one.Alarm.Ack.By != "t" {
		t.Fatalf("the incident's alarms are acknowledged with it: %+v", one)
	}
	var unackedList incList
	e.get("/api/v1/incidents?vdcmId="+e.id+"&acknowledged=false", &unackedList)
	if unackedList.Total != list.Total-1 {
		t.Fatalf("filter acknowledged=false: %d of %d", unackedList.Total, list.Total)
	}

	// Un-acknowledge.
	if code := e.send("DELETE", "/api/v1/incidents/"+top.ID+"/ack", "operator", nil, &acked); code != 200 || acked.State != "open" {
		t.Fatalf("%d %+v", code, acked)
	}
	if e.send("DELETE", "/api/v1/incidents/"+top.ID+"/ack", "operator", nil, nil) != 409 {
		t.Fatal("not acknowledged: 409")
	}

	// Comments.
	if e.send("POST", "/api/v1/incidents/"+top.ID+"/comments", "operator", map[string]any{"text": "  "}, nil) != 422 ||
		e.send("POST", "/api/v1/incidents/"+top.ID+"/comments", "operator", map[string]any{"text": "ok", "bogus": 1}, nil) != 400 {
		t.Fatal("validation")
	}
	var c struct{ ID, Author, Text string }
	if code := e.send("POST", "/api/v1/incidents/"+top.ID+"/comments", "operator", map[string]any{"text": "Source site called"}, &c); code != 201 || c.Author != "t" {
		t.Fatalf("%d %+v", code, c)
	}
	e.get("/api/v1/incidents/"+top.ID, &detail)
	found := false
	for _, ti := range detail.Timeline {
		found = found || ti.Kind == "comment" && ti.Text == "Source site called"
	}
	if !found {
		t.Fatalf("the comment is on the incident's timeline: %+v", detail.Timeline)
	}

	// Alarm level.
	var al struct{ Ack *struct{ By, Comment string } }
	if code := e.send("POST", "/api/v1/alarms/"+detail.RootAlarm.ID+"/ack", "operator", map[string]any{"comment": "mine"}, &al); code != 200 || al.Ack == nil || al.Ack.Comment != "mine" {
		t.Fatalf("%d %+v", code, al)
	}
	var gone struct{ Ack *struct{ By, Comment string } }
	if code := e.send("DELETE", "/api/v1/alarms/"+detail.RootAlarm.ID+"/ack", "operator", nil, &gone); code != 200 || gone.Ack != nil {
		t.Fatalf("%d %+v", code, gone)
	}
	if e.send("DELETE", "/api/v1/alarms/"+detail.RootAlarm.ID+"/ack", "operator", nil, nil) != 409 ||
		e.send("POST", "/api/v1/alarms/00000000-0000-0000-0000-000000000000/ack", "operator", nil, nil) != 404 {
		t.Fatal("conflict and not found")
	}
	var cs struct {
		Items []struct{ Text, Author string }
	}
	if code := e.send("POST", "/api/v1/alarms/"+detail.RootAlarm.ID+"/comments", "operator", map[string]any{"text": "alarm note"}, nil); code != 201 {
		t.Fatalf("%d", code)
	}
	if code := e.get("/api/v1/alarms/"+detail.RootAlarm.ID+"/comments", &cs); code != 200 || len(cs.Items) < 2 {
		t.Fatalf("%d %+v: the ack comment and the note", code, cs)
	}

	// Bulk.
	var bulk struct{ Acknowledged, Skipped []string }
	ids := []string{list.Items[0].ID, "00000000-0000-0000-0000-000000000000"}
	if code := e.send("POST", "/api/v1/incidents/ack", "operator", map[string]any{"ids": ids, "comment": "bulk"}, &bulk); code != 200 || len(bulk.Acknowledged) != 1 || len(bulk.Skipped) != 1 {
		t.Fatalf("%d %+v", code, bulk)
	}
	if e.send("POST", "/api/v1/incidents/ack", "operator", map[string]any{"ids": []string{}}, nil) != 422 {
		t.Fatal("empty bulk")
	}
}

func TestAlarmListStatesAndNewFields(t *testing.T) {
	e := setup(t)
	runEngine(t)
	var open struct {
		Items []struct {
			Name, State, Role, Impact, IncidentID string
			Raised                                bool
		}
		Total int
	}
	e.get("/api/v1/alarms?vdcmId="+e.id, &open)
	for _, a := range open.Items {
		if a.Name == "TS Loss" && (a.Role != "root" || a.Impact != "service" || a.IncidentID == "" || !a.Raised) {
			t.Fatalf("%+v", a)
		}
	}
	for _, st := range []string{"soaking", "flapping", "clearing", "cleared", "all", "open"} {
		if code := e.get("/api/v1/alarms?vdcmId="+e.id+"&state="+st, nil); code != 200 {
			t.Fatalf("state=%s: %d", st, code)
		}
	}
	var ov struct{ Alarms map[string]int }
	e.get("/api/v1/overview", &ov)
	if ov.Alarms["open"] < 3 {
		t.Fatalf("%+v", ov.Alarms)
	}
}

func TestAlarmPolicyAPI(t *testing.T) {
	e := setup(t)
	var got struct {
		Classes []struct {
			Category               string
			RaiseSoakS, ClearSoakS int
			FlapCount              int
		}
		Overrides []any
	}
	if e.get("/api/v1/alarm-policy", nil) != 403 || e.send("GET", "/api/v1/alarm-policy", "engineer", nil, nil) != 403 {
		t.Fatal("the policy is for administrators")
	}
	if code := e.send("GET", "/api/v1/alarm-policy", "admin", nil, &got); code != 200 || len(got.Classes) < 13 {
		t.Fatalf("%d %+v", code, got)
	}
	byCat := map[string]int{}
	for _, c := range got.Classes {
		byCat[c.Category] = c.RaiseSoakS
	}
	if byCat["loss"] != 0 || byCat["etr290_p2"] != 15 || byCat["etr290_p1"] != 5 {
		t.Fatalf("defaults: %v", byCat)
	}
	bad := map[string]any{"classes": []map[string]any{{"category": "loss", "raiseSoakS": -1, "clearSoakS": 10, "flapCount": 5, "flapWindowS": 600, "flapHoldS": 300}}}
	if e.send("PUT", "/api/v1/alarm-policy", "admin", bad, nil) != 422 {
		t.Fatal("validation")
	}
	ok := map[string]any{"classes": []map[string]any{{"category": "etr290_p3", "raiseSoakS": 20, "clearSoakS": 15, "flapCount": 6, "flapWindowS": 600, "flapHoldS": 300}}}
	if code := e.send("PUT", "/api/v1/alarm-policy", "admin", ok, &got); code != 200 {
		t.Fatalf("%d", code)
	}
	for _, c := range got.Classes {
		if c.Category == "etr290_p3" && (c.RaiseSoakS != 20 || c.FlapCount != 6) {
			t.Fatalf("%+v", c)
		}
	}
	// Put it back for the other tests.
	ok["classes"].([]map[string]any)[0]["raiseSoakS"], ok["classes"].([]map[string]any)[0]["flapCount"] = 15, 5
	if e.send("PUT", "/api/v1/alarm-policy", "admin", ok, nil) != 200 {
		t.Fatal("restore")
	}
}
