//go:build integration

package query

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

type recordedAudit struct {
	Action, Target string
	After          map[string]any
}

// auditGuard is fakeGuard that also keeps what is audited.
type auditGuard struct {
	fakeGuard
	mu   sync.Mutex
	recs []recordedAudit
}

func (g *auditGuard) Audit(_ context.Context, _ *auth.Principal, action, target string, _, after any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	m, _ := after.(map[string]any)
	g.recs = append(g.recs, recordedAudit{action, target, m})
}

func (g *auditGuard) take() []recordedAudit {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.recs
	g.recs = nil
	return out
}

func withAudit(e *env) (*env, *auditGuard) {
	g := &auditGuard{}
	mux := http.NewServeMux()
	(&Handlers{Pool: e.pool, Auth: g, Clock: clock.NewFake(time.Now())}).Register(mux)
	return &env{t: e.t, pool: e.pool, mux: mux, id: e.id, tag: e.tag}, g
}

type bulkBody struct {
	Acknowledged, AlreadyAcknowledged, Skipped []string
	Results                                    []struct{ ID, Status, Message string }
	Counts                                     struct{ Requested, Acknowledged, AlreadyAcknowledged, Ended, NotFound int }
	Matching                                   int
}

func statusOf(b bulkBody, id string) string {
	for _, r := range b.Results {
		if r.ID == id {
			return r.Status
		}
	}
	return ""
}

func TestBulkAckIncidents(t *testing.T) {
	e0 := setup(t)
	runEngine(t)
	e, g := withAudit(e0)
	var list incList
	if code := e.get("/api/v1/incidents?vdcmId="+e.id, &list); code != 200 || list.Total < 2 {
		t.Fatalf("%d %+v", code, list.Total)
	}
	a, b := list.Items[0].ID, list.Items[1].ID
	var c string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO incident (title, severity, state, opened_at, resolved_at)
		VALUES ('old problem', 'minor', 'resolved', now(), now()) RETURNING id::text`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM incident WHERE id::text=$1`, c) })

	req := map[string]any{"ids": []string{a, b, c, "00000000-0000-0000-0000-000000000000", "not-a-uuid", a}, "comment": "  noisy source  "}
	if e.send("POST", "/api/v1/incidents/ack", "viewer", req, nil) != 403 {
		t.Fatal("a viewer cannot")
	}
	var out bulkBody
	if code := e.send("POST", "/api/v1/incidents/ack", "operator", req, &out); code != 200 {
		t.Fatalf("%d", code)
	}
	want := map[string]string{a: "acknowledged", b: "acknowledged", c: "ended", "00000000-0000-0000-0000-000000000000": "not_found", "not-a-uuid": "not_found"}
	for id, st := range want {
		if statusOf(out, id) != st {
			t.Errorf("%s: %q, want %q", id, statusOf(out, id), st)
		}
	}
	if out.Counts.Requested != 5 || out.Counts.Acknowledged != 2 || out.Counts.Ended != 1 || out.Counts.NotFound != 2 || len(out.Skipped) != 3 || len(out.Acknowledged) != 2 {
		t.Fatalf("duplicates are folded and every id is accounted for: %+v", out)
	}
	recs := g.take()
	if len(recs) != 1 || recs[0].Action != "incident.ack_bulk" || recs[0].After["comment"] != "noisy source" {
		t.Fatalf("one audit record per batch: %+v", recs)
	}
	if ids, _ := recs[0].After["acknowledged"].([]string); len(ids) != 2 {
		t.Fatalf("with the ids: %+v", recs[0].After)
	}
	var detail struct {
		Incident struct {
			State string
			Ack   struct{ By, Comment string }
		}
		RootAlarm struct{ ID string }
		Comments  []struct{ Text string }
	}
	e.get("/api/v1/incidents/"+a, &detail)
	if detail.Incident.State != "acknowledged" || detail.Incident.Ack.Comment != "noisy source" || len(detail.Comments) != 1 {
		t.Fatalf("%+v", detail)
	}
	var one struct {
		Alarm struct{ Ack *struct{ By string } }
	}
	e.get("/api/v1/alarms/"+detail.RootAlarm.ID, &one)
	if one.Alarm.Ack == nil {
		t.Fatal("the incident's alarms are acknowledged with it")
	}

	// Replay: idempotent, the first acknowledgement stays.
	if code := e.send("POST", "/api/v1/incidents/ack", "operator", map[string]any{"ids": []string{a, b}, "comment": "second"}, &out); code != 200 ||
		out.Counts.AlreadyAcknowledged != 2 || out.Counts.Acknowledged != 0 || len(out.AlreadyAcknowledged) != 2 {
		t.Fatalf("%d %+v", code, out)
	}
	e.get("/api/v1/incidents/"+a, &detail)
	if detail.Incident.Ack.Comment != "noisy source" || len(detail.Comments) != 1 {
		t.Fatalf("a replay changes nothing: %+v", detail)
	}
	// A stale acknowledgement is acknowledged again.
	if _, err := e.pool.Exec(context.Background(), `UPDATE incident SET ack_stale=true WHERE id::text=$1`, a); err != nil {
		t.Fatal(err)
	}
	if code := e.send("POST", "/api/v1/incidents/ack", "operator", map[string]any{"ids": []string{a, b}}, &out); code != 200 || statusOf(out, a) != "acknowledged" || statusOf(out, b) != "already_acknowledged" {
		t.Fatalf("%d %+v", code, out)
	}

	// Bounds.
	ids := make([]string, 201)
	for i := range ids {
		ids[i] = "00000000-0000-0000-0000-000000000000"
	}
	for name, body := range map[string]map[string]any{
		"none": {"ids": []string{}}, "201": {"ids": ids}, "long comment": {"ids": []string{a}, "comment": strings.Repeat("x", 4001)}, "unknown field": {"ids": []string{a}, "x": 1},
	} {
		code := e.send("POST", "/api/v1/incidents/ack", "operator", body, nil)
		if (name == "unknown field" && code != 400) || (name != "unknown field" && code != 422) {
			t.Errorf("%s: %d", name, code)
		}
	}
	ids = ids[:200]
	if e.send("POST", "/api/v1/incidents/ack", "operator", map[string]any{"ids": ids}, &out) != 200 || out.Counts.NotFound != 1 {
		t.Fatal("200 is the limit and is fine")
	}
}

func TestBulkAckAlarms(t *testing.T) {
	e0 := setup(t)
	runEngine(t)
	e, g := withAudit(e0)
	var open struct {
		Items []struct{ ID, Name string }
		Total int
	}
	e.get("/api/v1/alarms?vdcmId="+e.id, &open)
	if open.Total < 3 {
		t.Fatalf("%+v", open)
	}
	a, b, c := open.Items[0].ID, open.Items[1].ID, open.Items[2].ID
	if _, err := e.pool.Exec(context.Background(), `UPDATE alarm SET state='cleared', cleared_at=now() WHERE id::text=$1`, c); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE alarm SET ack_by='x', ack_at=now() WHERE id::text=$1`, b); err != nil {
		t.Fatal(err)
	}
	var out bulkBody
	req := map[string]any{"ids": []string{a, b, c, "00000000-0000-0000-0000-000000000000"}, "comment": "checked"}
	if e.send("POST", "/api/v1/alarms/ack", "viewer", req, nil) != 403 {
		t.Fatal("viewer")
	}
	if code := e.send("POST", "/api/v1/alarms/ack", "operator", req, &out); code != 200 {
		t.Fatalf("%d", code)
	}
	if statusOf(out, a) != "acknowledged" || statusOf(out, b) != "already_acknowledged" || statusOf(out, c) != "ended" || out.Counts.NotFound != 1 {
		t.Fatalf("%+v", out)
	}
	var cs struct{ Items []struct{ Text string } }
	e.get("/api/v1/alarms/"+a+"/comments", &cs)
	if len(cs.Items) != 1 || cs.Items[0].Text != "checked" {
		t.Fatalf("the one comment is on each acknowledged alarm: %+v", cs)
	}
	e.get("/api/v1/alarms/"+b+"/comments", &cs)
	if len(cs.Items) != 0 {
		t.Fatal("an alarm that was acknowledged already gets no second comment")
	}
	var detail struct{ Events []struct{ Kind string } }
	e.get("/api/v1/alarms/"+a, &detail)
	found := false
	for _, ev := range detail.Events {
		found = found || ev.Kind == "ack"
	}
	if !found {
		t.Fatalf("the ack is in the alarm's history: %+v", detail)
	}
	recs := g.take()
	if len(recs) != 1 || recs[0].Action != "alarm.ack_bulk" {
		t.Fatalf("%+v", recs)
	}
	if e.send("POST", "/api/v1/alarms/ack", "operator", req, &out) != 200 || out.Counts.Acknowledged != 0 || out.Counts.AlreadyAcknowledged != 2 {
		t.Fatalf("replay: %+v", out)
	}
}

func TestAckMatching(t *testing.T) {
	e0 := setup(t)
	runEngine(t)
	e, g := withAudit(e0)
	filter := map[string]any{"vdcmId": []string{e.id}}

	// Alarms: preview, wrong phrase, stale count, unknown filter, then the real call.
	var pre struct {
		Matching      int
		Limit         int
		TooMany       bool
		ConfirmPhrase string
		Sample        []struct{ ID, Title string }
	}
	if e.send("POST", "/api/v1/alarms/ack-matching", "viewer", map[string]any{"filter": filter, "dryRun": true}, nil) != 403 {
		t.Fatal("viewer")
	}
	if code := e.send("POST", "/api/v1/alarms/ack-matching", "operator", map[string]any{"filter": filter, "dryRun": true}, &pre); code != 200 ||
		pre.Matching < 3 || pre.Limit != MaxAckMatching || pre.ConfirmPhrase == "" || len(pre.Sample) == 0 || len(pre.Sample) > 5 {
		t.Fatalf("%d %+v", code, pre)
	}
	if len(g.take()) != 0 {
		t.Fatal("a preview writes nothing")
	}
	real := func(path string, body map[string]any, out any) int {
		return e.send("POST", path, "operator", body, out)
	}
	n := pre.Matching
	if real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": n}, nil) != 422 ||
		real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": n, "confirm": "ack all"}, nil) != 422 ||
		real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "confirm": pre.ConfirmPhrase}, nil) != 422 {
		t.Fatal("the count and the typed phrase are required")
	}
	if real("/api/v1/alarms/ack-matching", map[string]any{"filter": map[string]any{"bogus": []string{"x"}}, "dryRun": true}, nil) != 422 ||
		real("/api/v1/alarms/ack-matching", map[string]any{"filter": map[string]any{"state": []string{"nope"}}, "dryRun": true}, nil) != 422 {
		t.Fatal("unknown filters and values are refused")
	}
	// The match mode of the list (whole word, regular expression) is part of the filter; a bad pattern is a 422.
	var modes struct{ Matching int }
	withMode := func(extra map[string][]string) map[string]any {
		f := map[string]any{"vdcmId": []string{e.id}}
		for k, v := range extra {
			f[k] = v
		}
		return map[string]any{"filter": f, "dryRun": true}
	}
	if real("/api/v1/alarms/ack-matching", withMode(map[string][]string{"q": {"ts"}, "qWord": {"true"}}), &modes) != 200 ||
		real("/api/v1/alarms/ack-matching", withMode(map[string][]string{"q": {`^ts loss$`}, "qRegex": {"true"}}), &modes) != 200 {
		t.Fatal("qWord and qRegex are filters of the alarm list")
	}
	if real("/api/v1/alarms/ack-matching", withMode(map[string][]string{"q": {"(oops"}, "qRegex": {"true"}}), nil) != 422 {
		t.Fatal("a pattern that does not parse is refused")
	}
	if real("/api/v1/incidents/ack-matching", withMode(map[string][]string{"q": {"ts"}, "qWord": {"true"}}), nil) != 200 {
		t.Fatal("and of the incident list")
	}
	if real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": MaxAckMatching + 1, "confirm": "ACK " + itoa(MaxAckMatching+1)}, nil) != 422 {
		t.Fatal("more than the limit is refused")
	}
	var conflict struct{ Matching int }
	if code := real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": n + 1, "confirm": "ACK " + itoa(n+1)}, &conflict); code != 409 {
		t.Fatalf("the set changed since the preview: %d", code)
	}
	var done bulkBody
	if code := real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": n, "confirm": pre.ConfirmPhrase, "comment": "all of it"}, &done); code != 200 ||
		done.Matching != n || done.Counts.Acknowledged != n {
		t.Fatalf("%d %+v", code, done)
	}
	recs := g.take()
	if len(recs) != 1 || recs[0].Action != "alarm.ack_matching" || recs[0].After["filter"] == nil {
		t.Fatalf("one audit record with the filter: %+v", recs)
	}
	// Nothing is left to acknowledge: the preview says 0 and the real call is refused.
	if real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "dryRun": true}, &pre) != 200 || pre.Matching != 0 {
		t.Fatalf("%+v", pre)
	}
	if real("/api/v1/alarms/ack-matching", map[string]any{"filter": filter, "expectedCount": 0, "confirm": "ACK 0"}, nil) != 422 {
		t.Fatal("nothing to acknowledge is not a request")
	}

	// Incidents: the same flow; stale acknowledgements count as open.
	if code := real("/api/v1/incidents/ack-matching", map[string]any{"filter": map[string]any{"vdcmId": []string{e.id}, "severity": []string{"critical"}}, "dryRun": true}, &pre); code != 200 || pre.Matching < 1 {
		t.Fatalf("%d %+v", code, pre)
	}
	n = pre.Matching
	if code := real("/api/v1/incidents/ack-matching", map[string]any{"filter": map[string]any{"vdcmId": []string{e.id}, "severity": []string{"critical"}}, "expectedCount": n, "confirm": pre.ConfirmPhrase}, &done); code != 200 || done.Counts.Acknowledged != n {
		t.Fatalf("%d %+v", code, done)
	}
	real("/api/v1/incidents/ack-matching", map[string]any{"filter": map[string]any{"vdcmId": []string{e.id}, "severity": []string{"critical"}}, "dryRun": true}, &pre)
	if pre.Matching != 0 {
		t.Fatalf("what was acknowledged is no longer a match: %+v", pre)
	}
	var left incList
	e.get("/api/v1/incidents?vdcmId="+e.id+"&acknowledged=false&severity=critical", &left)
	if left.Total != 0 {
		t.Fatalf("%+v", left.Total)
	}
	if recs := g.take(); len(recs) != 1 || recs[0].Action != "incident.ack_matching" {
		t.Fatalf("%+v", recs)
	}
}
