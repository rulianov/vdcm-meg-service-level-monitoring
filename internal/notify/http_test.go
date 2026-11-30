package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
)

type fakeAuth struct {
	mu     sync.Mutex
	audits []auditRow
}

type auditRow struct {
	Actor, Action, Target string
	Before, After         string // JSON
}

func (f *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tester", Role: role})))
	})
}

func (f *fakeAuth) Audit(_ context.Context, p *auth.Principal, action, target string, before, after any) {
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, auditRow{Actor: p.Username, Action: action, Target: target, Before: string(b), After: string(a)})
}

func (f *fakeAuth) actions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.audits {
		out = append(out, a.Action)
	}
	return out
}

type fakeTimeline struct {
	mu   sync.Mutex
	kind []string
}

func (f *fakeTimeline) Record(_ context.Context, kind, actor, serviceID, vdcmID string, _ any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kind = append(f.kind, kind+":"+serviceID+":"+vdcmID)
}

type httpRig struct {
	t    *testing.T
	cfg  *memConfig
	auth *fakeAuth
	tl   *fakeTimeline
	mux  *http.ServeMux
	now  time.Time
}

const (
	svcID  = "00000000-0000-4000-8000-0000000000a1"
	vdcmID = "00000000-0000-4000-8000-0000000000b1"
	haID   = "00000000-0000-4000-8000-0000000000c1"
)

func newHTTPRig(t *testing.T) *httpRig {
	t.Helper()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	cfg := newMemConfig()
	cfg.clock = func() time.Time { return now }
	cfg.known[svcID] = Ref{Kind: "service", Name: "News HD", MemberCount: 2}
	cfg.known[vdcmID] = Ref{Kind: "vdcm", Name: "vdcm-lab-1"}
	cfg.known[haID] = Ref{Kind: "ha_group", Name: "Pair A"}
	r := &httpRig{t: t, cfg: cfg, auth: &fakeAuth{}, tl: &fakeTimeline{}, mux: http.NewServeMux(), now: now}
	h := &Handlers{Config: cfg, Windows: cfg, Labels: cfg, Timeline: r.tl, Auth: r.auth, Keys: testKeys(t), Guard: devGuard,
		BaseURL: "https://mon.example", Clock: fixedClock{now}}
	h.Register(r.mux)
	return r
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time                       { return c.t }
func (c fixedClock) After(time.Duration) <-chan time.Time { return time.After(0) }

func (r *httpRig) do(method, path, role string, body any) (int, map[string]any, string) {
	r.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Body.String()
}

func (r *httpRig) mustCreateChannel(body map[string]any) map[string]any {
	r.t.Helper()
	code, out, raw := r.do("POST", "/api/v1/notification-channels", "engineer", body)
	if code != http.StatusCreated {
		r.t.Fatalf("create channel: %d %s", code, raw)
	}
	return out
}

func TestRolesOnEveryRoute(t *testing.T) {
	r := newHTTPRig(t)
	ch := r.mustCreateChannel(map[string]any{"name": "hook", "type": "webhook", "config": map[string]any{"url": "http://example.com/x"}})
	id := ch["id"].(string)
	for _, tc := range []struct {
		method, path string
		min          string
	}{
		{"GET", "/api/v1/notification-channels", "operator"},
		{"GET", "/api/v1/notification-channels/" + id, "operator"},
		{"POST", "/api/v1/notification-channels", "engineer"},
		{"PATCH", "/api/v1/notification-channels/" + id, "engineer"},
		{"DELETE", "/api/v1/notification-channels/" + id, "engineer"},
		{"POST", "/api/v1/notification-channels/" + id + "/test", "engineer"},
		{"GET", "/api/v1/notification-rules", "operator"},
		{"POST", "/api/v1/notification-rules", "engineer"},
		{"PUT", "/api/v1/notification-rules/order", "engineer"},
		{"PATCH", "/api/v1/notification-rules/" + id, "engineer"},
		{"DELETE", "/api/v1/notification-rules/" + id, "engineer"},
		{"POST", "/api/v1/notification-rules/" + id + "/test", "engineer"},
		{"GET", "/api/v1/notifications/deliveries", "operator"},
		{"GET", "/api/v1/maintenance-windows", "operator"},
		{"POST", "/api/v1/maintenance-windows", "operator"},
		{"DELETE", "/api/v1/maintenance-windows/" + id, "operator"},
		{"GET", "/api/v1/silences", "operator"},
		{"POST", "/api/v1/silences", "operator"},
		{"PATCH", "/api/v1/silences/" + id, "operator"},
		{"DELETE", "/api/v1/silences/" + id, "operator"},
	} {
		if code, _, _ := r.do(tc.method, tc.path, "", nil); code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", tc.method, tc.path, code)
		}
		below := map[string]string{"operator": "viewer", "engineer": "operator"}[tc.min]
		if code, _, _ := r.do(tc.method, tc.path, below, map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s %s as %s: %d, want 403", tc.method, tc.path, below, code)
		}
	}
}

func TestChannelSecretsAreWriteOnly(t *testing.T) {
	r := newHTTPRig(t)
	created := r.mustCreateChannel(map[string]any{"name": "Teams NOC", "type": "teams",
		"secrets": map[string]any{"webhookUrl": "https://prod.logic.azure.com/workflows/ABC?sig=SUPERSECRET"}})
	id := created["id"].(string)
	if set := created["secretsSet"].(map[string]any); set["webhookUrl"] != true || set["password"] != false {
		t.Errorf("secretsSet = %v", set)
	}
	_, _, listRaw := r.do("GET", "/api/v1/notification-channels", "operator", nil)
	_, _, oneRaw := r.do("GET", "/api/v1/notification-channels/"+id, "operator", nil)
	for name, raw := range map[string]string{"list": listRaw, "get": oneRaw} {
		if strings.Contains(raw, "SUPERSECRET") || strings.Contains(raw, "logic.azure.com") {
			t.Errorf("%s response leaks the secret: %s", name, raw)
		}
	}
	// The stored form is encrypted.
	rec, _ := r.cfg.Channel(context.Background(), id)
	if rec.SecretEnc == "" || strings.Contains(rec.SecretEnc, "SUPERSECRET") || !strings.HasPrefix(rec.SecretEnc, "k1:") {
		t.Errorf("secret_enc = %q", rec.SecretEnc)
	}
	// The audit log has no secret either.
	for _, a := range r.auth.audits {
		if strings.Contains(a.Before+a.After, "SUPERSECRET") {
			t.Errorf("audit entry %s leaks the secret", a.Action)
		}
	}
	// A PATCH without secrets keeps them; one with a new value replaces it.
	code, out, raw := r.do("PATCH", "/api/v1/notification-channels/"+id, "engineer", map[string]any{"name": "Teams NOC 2", "enabled": false})
	if code != 200 || out["name"] != "Teams NOC 2" || out["enabled"] != false || out["secretsSet"].(map[string]any)["webhookUrl"] != true {
		t.Fatalf("patch: %d %s", code, raw)
	}
	rec2, _ := r.cfg.Channel(context.Background(), id)
	if got, _ := DecryptSecrets(testKeys(t), rec2.SecretEnc); !strings.Contains(got.WebhookURL, "SUPERSECRET") {
		t.Error("a PATCH without secrets lost the stored ones")
	}
	r.do("PATCH", "/api/v1/notification-channels/"+id, "engineer", map[string]any{"secrets": map[string]any{"webhookUrl": "https://prod.logic.azure.com/workflows/NEW"}})
	rec3, _ := r.cfg.Channel(context.Background(), id)
	if got, _ := DecryptSecrets(testKeys(t), rec3.SecretEnc); !strings.HasSuffix(got.WebhookURL, "/NEW") {
		t.Error("a new secret was not stored")
	}
	// The type cannot change.
	if code, _, _ := r.do("PATCH", "/api/v1/notification-channels/"+id, "engineer", map[string]any{"type": "slack"}); code != 422 {
		t.Errorf("changing the type: %d", code)
	}
}

func TestChannelValidationAndConflicts(t *testing.T) {
	r := newHTTPRig(t)
	code, out, raw := r.do("POST", "/api/v1/notification-channels", "engineer", map[string]any{"name": "", "type": "email", "config": map[string]any{"host": "127.0.0.1", "port": 25, "security": "none"}})
	if code != 422 {
		t.Fatalf("code %d %s", code, raw)
	}
	var fields []string
	for _, e := range out["errors"].([]any) {
		fields = append(fields, e.(map[string]any)["field"].(string))
	}
	// devGuard allows loopback, so only the real problems are listed.
	for _, want := range []string{"name", "config.from", "config.to"} {
		if !has(fields, want) {
			t.Errorf("no issue on %s in %v", want, fields)
		}
	}
	if code, _, _ := r.do("POST", "/api/v1/notification-channels", "engineer", map[string]any{"name": "x", "type": "webhook", "bogus": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	r.mustCreateChannel(map[string]any{"name": "dup", "type": "webhook", "config": map[string]any{"url": "https://example.com/a"}})
	if code, _, _ := r.do("POST", "/api/v1/notification-channels", "engineer", map[string]any{"name": "dup", "type": "webhook", "config": map[string]any{"url": "https://example.com/b"}}); code != 409 {
		t.Errorf("duplicate name: %d", code)
	}
	// With the production guard the SSRF targets are refused.
	h := &Handlers{Config: r.cfg, Windows: r.cfg, Auth: r.auth, Keys: testKeys(t), Guard: Guard{}}
	mux := http.NewServeMux()
	h.Register(mux)
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://127.0.0.1:8080/", "http://localhost/x"} {
		b, _ := json.Marshal(map[string]any{"name": "ssrf-" + u, "type": "webhook", "config": map[string]any{"url": u}})
		req := httptest.NewRequest("POST", "/api/v1/notification-channels", bytes.NewReader(b))
		req.Header.Set("X-Test-Role", "engineer")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 422 {
			t.Errorf("%s accepted: %d", u, rec.Code)
		}
	}
}

func TestChannelTestEndpointSendsAndLogs(t *testing.T) {
	r := newHTTPRig(t)
	srv, c := mock(t, 200, "ok")
	ch := r.mustCreateChannel(map[string]any{"name": "slack", "type": "slack", "secrets": map[string]any{"webhookUrl": srv.URL + "/services/T/B/SECRETPART"}})
	id := ch["id"].(string)
	code, out, raw := r.do("POST", "/api/v1/notification-channels/"+id+"/test", "engineer", nil)
	if code != 200 || out["ok"] != true || out["httpStatus"] != float64(200) || out["deliveryId"] == "" {
		t.Fatalf("test send: %d %s", code, raw)
	}
	if hits, path, _, body := c.snapshot(); hits != 1 || !strings.HasSuffix(path, "SECRETPART") || !strings.Contains(string(body), "TEST") {
		t.Errorf("the mock saw hits=%d path=%q", hits, path)
	}
	// Logged like any delivery, as a test event.
	code, list, _ := r.do("GET", "/api/v1/notifications/deliveries?status=sent", "operator", nil)
	items := list["items"].([]any)
	if code != 200 || len(items) != 1 || items[0].(map[string]any)["event"] != "test" || items[0].(map[string]any)["channelName"] != "slack" {
		t.Fatalf("delivery log: %d %v", code, list)
	}
	// A failing target reports the failure and keeps the secret out of it.
	r.mux = http.NewServeMux()
	bad, _ := mock(t, 404, "no_service SECRETPART")
	r.mustCreateChannelOn(t, "bad", bad.URL+"/services/T/B/SECRETPART")
}

func (r *httpRig) mustCreateChannelOn(t *testing.T, name, url string) {
	t.Helper()
	h := &Handlers{Config: r.cfg, Windows: r.cfg, Labels: r.cfg, Auth: r.auth, Keys: testKeys(t), Guard: devGuard, Clock: fixedClock{r.now}}
	h.Register(r.mux)
	code, out, raw := r.do("POST", "/api/v1/notification-channels", "engineer", map[string]any{"name": name, "type": "slack", "secrets": map[string]any{"webhookUrl": url}})
	if code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	code, res, raw := r.do("POST", "/api/v1/notification-channels/"+out["id"].(string)+"/test", "engineer", nil)
	if code != 200 || res["ok"] != false || !strings.HasPrefix(res["error"].(string), "HTTP 404") || strings.Contains(raw, "SECRETPART") {
		t.Errorf("failed test: %d %s", code, raw)
	}
}

func TestRuleLifecycleAndValidation(t *testing.T) {
	r := newHTTPRig(t)
	ch := r.mustCreateChannel(map[string]any{"name": "hook", "type": "webhook", "config": map[string]any{"url": "https://example.com/x"}})
	cid := ch["id"].(string)
	good := map[string]any{"name": "Critical to NOC", "channelIds": []string{cid}, "groupWaitSeconds": 30, "repeatSeconds": 3600,
		"match": map[string]any{"minSeverity": "major", "events": []string{"open", "flapping"}, "categories": []string{"etr290_p1"},
			"serviceTags": []string{"premium"}, "alarmNamePattern": "^SRT", "schedule": map[string]any{"tz": "Europe/Berlin", "days": []int{1, 2, 3, 4, 5}, "from": "08:00", "to": "18:00"}},
		"notifyOnResolve": true}
	code, rule, raw := r.do("POST", "/api/v1/notification-rules", "engineer", good)
	if code != 201 || rule["notifyOnResolve"] != true || rule["enabled"] != true {
		t.Fatalf("create: %d %s", code, raw)
	}
	id := rule["id"].(string)
	// Partial update keeps the rest.
	code, rule, raw = r.do("PATCH", "/api/v1/notification-rules/"+id, "engineer", map[string]any{"enabled": false, "match": map[string]any{"minSeverity": "critical"}})
	got, _ := r.cfg.Rule(context.Background(), id)
	if code != 200 || got.Enabled || got.Match.MinSeverity != "critical" || got.Match.AlarmNamePattern != "^SRT" || got.RepeatS != 3600 || !got.NotifyOnResolve {
		t.Fatalf("patch: %d %s\n%+v", code, raw, got)
	}
	// Invalid rules.
	for name, body := range map[string]map[string]any{
		"no name":            {"name": "", "channelIds": []string{cid}},
		"no channel":         {"name": "x", "channelIds": []string{}},
		"unknown channel":    {"name": "x", "channelIds": []string{"00000000-0000-4000-8000-0000000000ff"}},
		"bad severity":       {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"minSeverity": "bad"}},
		"bad event":          {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"events": []string{"escalated"}}},
		"bad regexp":         {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"alarmNamePattern": "(["}},
		"bad schedule zone":  {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"schedule": map[string]any{"tz": "No/Where", "from": "00:00", "to": "24:00"}}},
		"bad schedule time":  {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"schedule": map[string]any{"from": "9", "to": "24:00"}}},
		"group wait too big": {"name": "x", "channelIds": []string{cid}, "groupWaitSeconds": 99999},
		"repeat too short":   {"name": "x", "channelIds": []string{cid}, "repeatSeconds": 5},
		"bad vdcm id":        {"name": "x", "channelIds": []string{cid}, "match": map[string]any{"vdcmIds": []string{"nope"}}},
	} {
		if code, _, raw := r.do("POST", "/api/v1/notification-rules", "engineer", body); code != 422 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	// Ordering.
	_, second, _ := r.do("POST", "/api/v1/notification-rules", "engineer", map[string]any{"name": "Second", "channelIds": []string{cid}})
	id2 := second["id"].(string)
	code, ordered, raw := r.do("PUT", "/api/v1/notification-rules/order", "engineer", map[string]any{"ids": []string{id2, id}})
	items := ordered["items"].([]any)
	if code != 200 || items[0].(map[string]any)["id"] != id2 || items[1].(map[string]any)["position"] != float64(1) {
		t.Fatalf("order: %d %s", code, raw)
	}
	if code, _, _ := r.do("PUT", "/api/v1/notification-rules/order", "engineer", map[string]any{"ids": []string{id2}}); code != 422 {
		t.Errorf("incomplete order: %d", code)
	}
	// Deleting a channel takes it out of the rules.
	if code, _, _ := r.do("DELETE", "/api/v1/notification-channels/"+cid, "engineer", nil); code != 204 {
		t.Fatal("delete channel")
	}
	if got, _ := r.cfg.Rule(context.Background(), id2); len(got.ChannelIDs) != 0 {
		t.Errorf("rule still lists the deleted channel: %v", got.ChannelIDs)
	}
	if code, _, _ := r.do("DELETE", "/api/v1/notification-rules/"+id, "engineer", nil); code != 204 {
		t.Error("delete rule")
	}
	if code, _, _ := r.do("GET", "/api/v1/notification-rules/"+id, "operator", nil); code != 404 {
		t.Error("deleted rule still readable")
	}
	want := []string{"notification_channel.create", "notification_rule.create", "notification_rule.update", "notification_rule.create", "notification_rule.reorder", "notification_channel.delete", "notification_rule.delete"}
	if got := r.auth.actions(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("audit actions = %v", got)
	}
}

func TestRuleTestSendsThroughItsChannels(t *testing.T) {
	r := newHTTPRig(t)
	a, ca := mock(t, 200, "")
	b, cb := mock(t, 500, "boom")
	idA := r.mustCreateChannel(map[string]any{"name": "a", "type": "webhook", "config": map[string]any{"url": a.URL}})["id"].(string)
	idB := r.mustCreateChannel(map[string]any{"name": "b", "type": "webhook", "config": map[string]any{"url": b.URL}})["id"].(string)
	_, rule, _ := r.do("POST", "/api/v1/notification-rules", "engineer", map[string]any{"name": "R", "enabled": false, "channelIds": []string{idA, idB}})
	code, out, raw := r.do("POST", "/api/v1/notification-rules/"+rule["id"].(string)+"/test", "engineer", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	res := out["results"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["ok"] != true || res[1].(map[string]any)["ok"] != false {
		t.Errorf("results: %s", raw)
	}
	if h, _, _, body := ca.snapshot(); h != 1 || !strings.Contains(string(body), `"rule":"R"`) {
		t.Errorf("channel a: hits=%d body=%s", h, body)
	}
	if h, _, _, _ := cb.snapshot(); h != 1 {
		t.Error("channel b not contacted")
	}
}

func TestDeliveryLogFilters(t *testing.T) {
	r := newHTTPRig(t)
	for i, st := range []string{StatusSent, StatusFailed, StatusSuppressed, StatusDead} {
		r.cfg.deliveries = append(r.cfg.deliveries, DeliveryRow{ChannelName: "c", Delivery: Delivery{
			ID: "00000000-0000-4000-8000-00000000010" + string(rune('0'+i)), CreatedAt: r.now.Add(-time.Duration(i) * time.Hour), ChannelID: "c1", Event: EventOpen, Status: st,
			Attempts: i, Payload: DeliveryPayload{Rule: "Rule", Event: EventOpen, Total: 1, Alarms: []AlarmFacts{{Name: "Input lost", Severity: "major"}}}, Note: "n"}})
	}
	code, out, _ := r.do("GET", "/api/v1/notifications/deliveries?status=failed&status=dead", "operator", nil)
	if code != 200 || out["total"] != float64(2) {
		t.Errorf("status filter: %d %v", code, out)
	}
	first := out["items"].([]any)[0].(map[string]any)
	if first["title"] != "[MAJOR] Alarm opened: Input lost" || first["ruleName"] != "Rule" || first["nextAttemptAt"] == nil {
		t.Errorf("row: %v", first)
	}
	if code, _, _ := r.do("GET", "/api/v1/notifications/deliveries?status=weird", "operator", nil); code != 400 {
		t.Errorf("bad status: %d", code)
	}
	if code, _, _ := r.do("GET", "/api/v1/notifications/deliveries?from=yesterday", "operator", nil); code != 400 {
		t.Errorf("bad from: %d", code)
	}
	if code, _, _ := r.do("GET", "/api/v1/notifications/deliveries?channelId=x", "operator", nil); code != 400 {
		t.Errorf("bad channel id: %d", code)
	}
	_, out, _ = r.do("GET", "/api/v1/notifications/deliveries?limit=1", "operator", nil)
	if out["nextCursor"] != "1" || len(out["items"].([]any)) != 1 {
		t.Errorf("paging: %v", out)
	}
	code, one, raw := r.do("GET", "/api/v1/notifications/deliveries/00000000-0000-4000-8000-000000000101", "operator", nil)
	if code != 200 || one["payload"] == nil {
		t.Errorf("detail: %d %s", code, raw)
	}
}

func TestMaintenanceWindowAPI(t *testing.T) {
	r := newHTTPRig(t)
	body := map[string]any{"scope": map[string]any{"serviceIds": []string{svcID}, "tags": []string{"lab"}}, "from": "2026-11-06T11:00:00Z", "to": "2026-11-06T14:00:00Z",
		"tz": "Europe/Berlin", "reason": "Core switch upgrade"}
	code, w, raw := r.do("POST", "/api/v1/maintenance-windows", "operator", body)
	if code != 201 || w["createdBy"] != "tester" || w["state"] != "active" || len(w["occurrences"].([]any)) != 1 {
		t.Fatalf("create: %d %s", code, raw)
	}
	id := w["id"].(string)
	// Validation.
	for name, mut := range map[string]func(map[string]any){
		"no reason":   func(m map[string]any) { m["reason"] = "" },
		"empty scope": func(m map[string]any) { m["scope"] = map[string]any{} },
		"end before":  func(m map[string]any) { m["to"] = "2026-11-06T10:00:00Z" },
		"unknown service": func(m map[string]any) {
			m["scope"] = map[string]any{"serviceIds": []string{"00000000-0000-4000-8000-0000000000ee"}}
		},
		"a vDCM given as a service": func(m map[string]any) { m["scope"] = map[string]any{"serviceIds": []string{vdcmID}} },
		"bad id":                    func(m map[string]any) { m["scope"] = map[string]any{"vdcmIds": []string{"abc"}} },
		"bad recurrence":            func(m map[string]any) { m["recurrence"] = map[string]any{"freq": "monthly"} },
		"bad zone":                  func(m map[string]any) { m["tz"] = "Mars/Base" },
	} {
		b := map[string]any{}
		for k, v := range body {
			b[k] = v
		}
		mut(b)
		if code, _, raw := r.do("POST", "/api/v1/maintenance-windows", "operator", b); code != 422 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	// Recurring window, listed with its occurrences and labels.
	rec := map[string]any{"scope": map[string]any{"vdcmIds": []string{vdcmID}, "haGroupIds": []string{haID}}, "from": "2026-11-09T02:00:00Z", "to": "2026-11-09T04:00:00Z",
		"reason": "Weekly patching", "recurrence": map[string]any{"freq": "weekly", "days": []int{1}}}
	if code, _, raw := r.do("POST", "/api/v1/maintenance-windows", "operator", rec); code != 201 {
		t.Fatalf("recurring: %d %s", code, raw)
	}
	code, list, raw := r.do("GET", "/api/v1/maintenance-windows?from=2026-11-06T00:00:00Z&to=2026-11-24T00:00:00Z", "operator", nil)
	items := list["items"].([]any)
	if code != 200 || len(items) != 2 || items[0].(map[string]any)["state"] != "active" {
		t.Fatalf("list: %d %s", code, raw)
	}
	weekly := items[1].(map[string]any)
	if n := len(weekly["occurrences"].([]any)); n != 3 || weekly["state"] != "upcoming" {
		t.Errorf("weekly occurrences in the range = %d, state %v", n, weekly["state"])
	}
	labels := list["labels"].(map[string]any)
	if labels[svcID].(map[string]any)["name"] != "News HD" || labels[haID].(map[string]any)["kind"] != "ha_group" {
		t.Errorf("labels = %v", labels)
	}
	// A service is labelled as its merged service: the name and how many services it is (omitted for a device or HA group).
	if labels[svcID].(map[string]any)["memberCount"] != float64(2) || labels[haID].(map[string]any)["memberCount"] != nil {
		t.Errorf("member counts in the labels: %v", labels)
	}
	if code, _, _ := r.do("GET", "/api/v1/maintenance-windows?from=2026-01-01T00:00:00Z&to=2027-12-01T00:00:00Z", "operator", nil); code != 400 {
		t.Error("a range of almost two years")
	}
	// Edit and delete.
	code, upd, raw := r.do("PATCH", "/api/v1/maintenance-windows/"+id, "operator", map[string]any{"reason": "Extended", "to": "2026-11-06T16:00:00Z"})
	if code != 200 || upd["reason"] != "Extended" || upd["createdBy"] != "tester" {
		t.Fatalf("patch: %d %s", code, raw)
	}
	if code, _, _ := r.do("DELETE", "/api/v1/maintenance-windows/"+id, "operator", nil); code != 204 {
		t.Error("delete")
	}
	if code, _, _ := r.do("GET", "/api/v1/maintenance-windows/"+id, "operator", nil); code != 404 {
		t.Error("deleted window still readable")
	}
	if got := strings.Join(r.auth.actions(), ","); got != "maintenance_window.create,maintenance_window.create,maintenance_window.update,maintenance_window.delete" {
		t.Errorf("audit actions = %s", got)
	}
	if len(r.tl.kind) != 4 || !strings.HasPrefix(r.tl.kind[0], "maintenance:") {
		t.Errorf("timeline events = %v", r.tl.kind)
	}
}

func TestSilenceAPI(t *testing.T) {
	r := newHTTPRig(t)
	code, s, raw := r.do("POST", "/api/v1/silences", "operator", map[string]any{"matcher": map[string]any{"alarmName": "SRT*", "serviceId": svcID}, "durationSeconds": 7200, "reason": "Known issue, vendor ticket 4711"})
	if code != 201 || s["state"] != "active" || s["createdBy"] != "tester" || s["to"] != "2026-11-06T14:00:00Z" {
		t.Fatalf("create: %d %s", code, raw)
	}
	id := s["id"].(string)
	for name, body := range map[string]map[string]any{
		"empty matcher":     {"matcher": map[string]any{}, "durationSeconds": 60, "reason": "x"},
		"no end":            {"matcher": map[string]any{"alarmName": "x"}, "reason": "x"},
		"both ends":         {"matcher": map[string]any{"alarmName": "x"}, "durationSeconds": 60, "to": "2026-11-07T00:00:00Z", "reason": "x"},
		"in the past":       {"matcher": map[string]any{"alarmName": "x"}, "to": "2026-11-06T11:00:00Z", "reason": "x"},
		"too long":          {"matcher": map[string]any{"alarmName": "x"}, "durationSeconds": 200 * 86400, "reason": "x"},
		"no reason":         {"matcher": map[string]any{"alarmName": "x"}, "durationSeconds": 60, "reason": " "},
		"bad service id":    {"matcher": map[string]any{"serviceId": "nope"}, "durationSeconds": 60, "reason": "x"},
		"unknown service":   {"matcher": map[string]any{"serviceId": "00000000-0000-4000-8000-0000000000ee"}, "durationSeconds": 60, "reason": "x"},
		"vDCM as a service": {"matcher": map[string]any{"serviceId": vdcmID}, "durationSeconds": 60, "reason": "x"},
	} {
		if code, _, raw := r.do("POST", "/api/v1/silences", "operator", body); code != 422 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	_, list, _ := r.do("GET", "/api/v1/silences", "operator", nil)
	if len(list["items"].([]any)) != 1 || list["labels"].(map[string]any)[svcID].(map[string]any)["name"] != "News HD" {
		t.Errorf("list = %v", list)
	}
	// Ending an active silence expires it now; it drops out of the default list.
	if code, _, _ := r.do("DELETE", "/api/v1/silences/"+id, "operator", nil); code != 204 {
		t.Fatal("end")
	}
	_, list, _ = r.do("GET", "/api/v1/silences", "operator", nil)
	if n := len(list["items"].([]any)); n != 0 {
		t.Errorf("an ended silence is still listed: %v", list)
	}
	_, list, _ = r.do("GET", "/api/v1/silences?include=expired", "operator", nil)
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["state"] != "expired" {
		t.Errorf("include=expired: %v", list)
	}
	// Ending it again removes the row.
	r.do("DELETE", "/api/v1/silences/"+id, "operator", nil)
	if code, _, _ := r.do("GET", "/api/v1/silences/"+id, "operator", nil); code != 404 {
		t.Error("a deleted silence is still there")
	}
	if got := strings.Join(r.auth.actions(), ","); got != "silence.create,silence.end,silence.delete" {
		t.Errorf("audit = %s", got)
	}
	if len(r.tl.kind) != 3 || r.tl.kind[0] != "silence:"+svcID+":" {
		t.Errorf("timeline = %v", r.tl.kind)
	}
}

func TestSilenceActuallySuppressesAnAlarm(t *testing.T) {
	// The silence created through the API is the one the notifier reads.
	r := newHTTPRig(t)
	_, _, raw := r.do("POST", "/api/v1/silences", "operator", map[string]any{"matcher": map[string]any{"vdcmId": vdcmID}, "durationSeconds": 3600, "reason": "x"})
	sl, _ := r.cfg.Silences(context.Background(), r.now)
	if len(sl) != 1 {
		t.Fatalf("no silence stored: %s", raw)
	}
	f := AlarmFacts{ID: "a", VDCMID: vdcmID}
	if _, ok := (Suppressors{Silences: sl}).Check(f, r.now.Add(time.Minute)); !ok {
		t.Error("the stored silence does not match its alarm")
	}
	if _, ok := (Suppressors{Silences: sl, Windows: []maintenance.Window{}}).Check(f, r.now.Add(2*time.Hour)); ok {
		t.Error("the silence outlived its end")
	}
}

func TestSilencePatch(t *testing.T) {
	r := newHTTPRig(t)
	_, s, raw := r.do("POST", "/api/v1/silences", "operator", map[string]any{"matcher": map[string]any{"alarmName": "SRT*", "serviceId": svcID}, "durationSeconds": 3600, "reason": "first"})
	id, _ := s["id"].(string)
	if id == "" {
		t.Fatalf("create: %s", raw)
	}
	// A new reason and a longer period; the matcher stays.
	code, got, raw := r.do("PATCH", "/api/v1/silences/"+id, "operator", map[string]any{"reason": "vendor ticket 4711", "durationSeconds": 7200})
	if code != 200 || got["reason"] != "vendor ticket 4711" || got["to"] != "2026-11-06T14:00:00Z" || got["createdBy"] != "tester" {
		t.Fatalf("reason and period: %d %s", code, raw)
	}
	if m := got["matcher"].(map[string]any); m["alarmName"] != "SRT*" || m["serviceId"] != svcID {
		t.Errorf("the matcher changed: %v", m)
	}
	// A new matcher replaces the old one whole.
	code, got, raw = r.do("PATCH", "/api/v1/silences/"+id, "operator", map[string]any{"matcher": map[string]any{"vdcmId": vdcmID}})
	m := got["matcher"].(map[string]any)
	if code != 200 || m["vdcmId"] != vdcmID || m["alarmName"] != nil || m["serviceId"] != nil || got["to"] != "2026-11-06T14:00:00Z" {
		t.Fatalf("matcher: %d %s", code, raw)
	}
	for name, body := range map[string]map[string]any{
		"empty matcher":   {"matcher": map[string]any{}},
		"blank reason":    {"reason": " "},
		"end in the past": {"to": "2026-11-06T11:00:00Z"},
		"too long":        {"durationSeconds": 200 * 86400},
		"unknown service": {"matcher": map[string]any{"serviceId": "00000000-0000-4000-8000-0000000000ee"}},
	} {
		if code, _, raw := r.do("PATCH", "/api/v1/silences/"+id, "operator", body); code != 422 {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
	if code, _, _ := r.do("PATCH", "/api/v1/silences/00000000-0000-4000-8000-0000000000ee", "operator", map[string]any{"reason": "x"}); code != 404 {
		t.Errorf("unknown silence: %d", code)
	}
	// An ended silence is brought back by giving it a future end.
	r.do("DELETE", "/api/v1/silences/"+id, "operator", nil)
	if code, got, raw := r.do("PATCH", "/api/v1/silences/"+id, "operator", map[string]any{"durationSeconds": 600}); code != 200 || got["state"] != "active" {
		t.Errorf("extend an ended silence: %d %s", code, raw)
	}
	if acts := strings.Join(r.auth.actions(), ","); !strings.Contains(acts, "silence.update,silence.update,silence.end,silence.update") {
		t.Errorf("audit = %s", acts)
	}
}
