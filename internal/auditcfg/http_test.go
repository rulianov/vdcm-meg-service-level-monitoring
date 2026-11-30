package auditcfg

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vdcm-monitor/internal/auth"
)

type fakeAuth struct {
	mu     sync.Mutex
	audits []auditRow
}

type auditRow struct {
	Actor, Action, Target string
	Before, After         map[string]any
}

func (f *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tester", Role: role})))
	})
}

func (f *fakeAuth) Audit(_ context.Context, p *auth.Principal, action, target string, before, after any) {
	conv := func(v any) map[string]any {
		b, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	row := auditRow{Actor: "system", Action: action, Target: target, Before: conv(before), After: conv(after)}
	if p != nil {
		row.Actor = p.Username
	}
	f.mu.Lock()
	f.audits = append(f.audits, row)
	f.mu.Unlock()
}

type httpRig struct {
	*rig
	mux  *http.ServeMux
	auth *fakeAuth
}

func newHTTPRig(t *testing.T, withPriv bool) *httpRig {
	t.Helper()
	r := newRig(t, withPriv)
	h := &httpRig{rig: r, mux: http.NewServeMux(), auth: &fakeAuth{}}
	(&Handlers{Service: r.svc, Registry: r.reg, Auth: h.auth}).Register(h.mux)
	return h
}

func (h *httpRig) do(role, method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var rdr *bytes.Reader
	switch b := body.(type) {
	case nil:
		rdr = bytes.NewReader(nil)
	case string:
		rdr = bytes.NewReader([]byte(b))
	default:
		raw, _ := json.Marshal(b)
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rdr)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return m
}

func TestRolesOfTheAuditEndpoints(t *testing.T) {
	h := newHTTPRig(t, true)
	type call struct {
		method, path string
		body         any
		min          string // lowest role that gets through
	}
	for _, c := range []call{
		{"GET", "/api/v1/alarm-audit/profiles", nil, "viewer"},
		{"GET", "/api/v1/alarm-audit/summary", nil, "viewer"},
		{"GET", "/api/v1/vdcms/v1/alarm-audit", nil, "viewer"},
		{"POST", "/api/v1/vdcms/v1/alarm-audit/run", nil, "engineer"},
		{"POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{}, "admin"},
	} {
		if rec := h.do("", c.method, c.path, c.body); rec.Code != 401 {
			t.Errorf("%s %s without a login: %d", c.method, c.path, rec.Code)
		}
		order := []string{"viewer", "operator", "engineer", "admin"}
		for i, role := range order {
			rec := h.do(role, c.method, c.path, c.body)
			allowed := i >= indexOf(order, c.min)
			if allowed && (rec.Code == 401 || rec.Code == 403) {
				t.Errorf("%s %s as %s: %d, should be allowed", c.method, c.path, role, rec.Code)
			}
			if !allowed && rec.Code != 403 {
				t.Errorf("%s %s as %s: %d, want 403", c.method, c.path, role, rec.Code)
			}
		}
	}
	// None of that, remediation included (dry run only for the admin), changed the device.
	if n := len(h.dev.patchLog()); n != 0 {
		t.Fatalf("%d PATCH requests", n)
	}
}

func indexOf(s []string, v string) int {
	for i := range s {
		if s[i] == v {
			return i
		}
	}
	return -1
}

func TestProfilesEndpoint(t *testing.T) {
	h := newHTTPRig(t, false)
	rec := h.do("viewer", "GET", "/api/v1/alarm-audit/profiles", nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []Profile `json:"items"`
		Total int       `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Total != 1 || len(out.Items[0].Items) != 10 || out.Items[0].Name != BaselineName {
		t.Fatalf("%+v", out)
	}
}

func TestLatestBeforeAndAfterARun(t *testing.T) {
	h := newHTTPRig(t, true)
	m := decode(t, h.do("viewer", "GET", "/api/v1/vdcms/v1/alarm-audit", nil))
	if m["status"] != "never" || m["checkedAt"] != nil || len(m["findings"].([]any)) != 0 {
		t.Fatalf("%v", m)
	}
	if rec := h.do("viewer", "GET", "/api/v1/vdcms/nope/alarm-audit", nil); rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
	if rec := h.do("viewer", "GET", "/api/v1/vdcms/v1/alarm-audit?profileId=nope", nil); rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}

	rec := h.do("engineer", "POST", "/api/v1/vdcms/v1/alarm-audit/run", nil) // no body at all
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	m = decode(t, rec)
	if m["status"] != "ok" || m["drifted"].(float64) != 1 || m["required"].(float64) != 10 || m["trigger"] != "api" {
		t.Fatalf("%v", m)
	}
	vd := m["vdcm"].(map[string]any)
	if vd["name"] != "Source 01" || vd["hasPrivilegedCredential"] != true {
		t.Fatalf("%v", vd)
	}
	var pat map[string]any
	for _, f := range m["findings"].([]any) {
		if f.(map[string]any)["alarmId"].(float64) == 34 {
			pat = f.(map[string]any)
		}
	}
	if pat == nil || pat["status"] != "northbound_off" || pat["remediable"] != true || pat["name"] != "PAT Error" ||
		pat["expected"].(map[string]any)["enableNorthbound"] != true || pat["actual"].(map[string]any)["enableNorthbound"] != false {
		t.Fatalf("%v", pat)
	}
	// The same through GET, and with a JSON body naming the profile.
	if m2 := decode(t, h.do("viewer", "GET", "/api/v1/vdcms/v1/alarm-audit", nil)); m2["drifted"].(float64) != 1 {
		t.Fatalf("%v", m2)
	}
	if rec := h.do("engineer", "POST", "/api/v1/vdcms/v1/alarm-audit/run", map[string]any{"profileId": "p1"}); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	for body, want := range map[string]int{`{"profileId":`: 400, `{"nope":1}`: 400, `{"profileId":"zzz"}`: 404} {
		if rec := h.do("engineer", "POST", "/api/v1/vdcms/v1/alarm-audit/run", body); rec.Code != want {
			t.Errorf("%s: %d, want %d", body, rec.Code, want)
		}
	}
	if rec := h.do("engineer", "POST", "/api/v1/vdcms/nope/alarm-audit/run", nil); rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestRunOnAnUnreachableDeviceIsABadGateway(t *testing.T) {
	h := newHTTPRig(t, false)
	h.dev.Close()
	rec := h.do("engineer", "POST", "/api/v1/vdcms/v1/alarm-audit/run", nil)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "cannot be reached") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestSummaryListsDriftPerVDCM(t *testing.T) {
	h := newHTTPRig(t, false)
	_, _ = h.svc.Run(context.Background(), "v1", TriggerLoop)
	m := decode(t, h.do("viewer", "GET", "/api/v1/alarm-audit/summary", nil))
	items := m["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("%v", m)
	}
	it := items[0].(map[string]any)
	if it["vdcmId"] != "v1" || it["drifted"].(float64) != 1 || it["required"].(float64) != 10 || it["status"] != "ok" {
		t.Fatalf("%v", it)
	}
	tot := m["totals"].(map[string]any)
	if tot["vdcms"].(float64) != 1 || tot["drifted"].(float64) != 1 || tot["driftedAlarms"].(float64) != 1 || tot["compliant"].(float64) != 0 {
		t.Fatalf("%v", tot)
	}
	if p := m["profile"].(map[string]any); p["name"] != BaselineName || p["required"].(float64) != 10 {
		t.Fatalf("%v", p)
	}
}

// ---- remediation -----------------------------------------------------------------

func TestRemediationIsADryRunByDefault(t *testing.T) {
	h := newHTTPRig(t, true)
	rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", nil) // empty body
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	if m["dryRun"] != true || m["canApply"] != true || m["confirmWith"] != "Source 01" || m["outcome"] != nil {
		t.Fatalf("%v", m)
	}
	ch := m["changes"].([]any)
	if len(ch) != 1 {
		t.Fatalf("%v", ch)
	}
	c := ch[0].(map[string]any)
	if c["scope"] != "xgress" || c["alarmId"].(float64) != 34 || c["name"] != "PAT Error" ||
		c["before"].(map[string]any)["enableNorthbound"] != false || c["after"].(map[string]any)["enableNorthbound"] != true {
		t.Fatalf("%v", c)
	}
	// "apply": false is a dry run too, even with a correct confirmation.
	rec = h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"apply": false, "confirm": "Source 01"})
	if decode(t, rec)["dryRun"] != true {
		t.Fatalf("%s", rec.Body)
	}
	if n := len(h.dev.patchLog()); n != 0 || len(h.auth.audits) != 0 {
		t.Fatalf("a dry run wrote: %d PATCH, %d audit rows", n, len(h.auth.audits))
	}
	if _, nb := h.dev.alarm("Xgress", 34); nb {
		t.Fatal("device changed")
	}
}

func TestApplyNeedsATypedConfirmationNamingTheVDCM(t *testing.T) {
	h := newHTTPRig(t, true)
	for name, body := range map[string]any{
		"missing":    map[string]any{"apply": true},
		"wrong":      map[string]any{"apply": true, "confirm": "Source 02"},
		"the id":     map[string]any{"apply": true, "confirm": "v1"},
		"other case": map[string]any{"apply": true, "confirm": "source 01"},
	} {
		rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", body)
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"field":"confirm"`) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if n := len(h.dev.patchLog()); n != 0 {
		t.Fatalf("%d PATCH", n)
	}
}

func TestApplyRemediationEndToEnd(t *testing.T) {
	h := newHTTPRig(t, true)
	rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"apply": true, "confirm": "Source 01"})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	m := decode(t, rec)
	out := m["outcome"].(map[string]any)
	if m["dryRun"] != false || len(out["applied"].([]any)) != 1 || len(out["failed"].([]any)) != 0 {
		t.Fatalf("%v", m)
	}
	ap := out["applied"].([]any)[0].(map[string]any)
	if ap["verified"] != true || ap["actual"].(map[string]any)["enableNorthbound"] != true || ap["alarmId"].(float64) != 34 {
		t.Fatalf("%v", ap)
	}
	if a := m["audit"].(map[string]any); a["drifted"].(float64) != 0 || a["trigger"] != "remediation" {
		t.Fatalf("the response carries the fresh audit: %v", a)
	}
	if _, nb := h.dev.alarm("Xgress", 34); !nb {
		t.Fatal("device not changed")
	}
	// An audit row by the caller, with before and after, and no secret anywhere.
	if len(h.auth.audits) != 1 {
		t.Fatalf("%+v", h.auth.audits)
	}
	row := h.auth.audits[0]
	if row.Actor != "tester" || row.Action != ActionPatch || row.Target != h.vdcm.MgmtHost ||
		row.Before["enableNorthbound"] != false || row.After["enableNorthbound"] != true || row.After["verified"] != true ||
		row.Before["alarmName"] != "PAT Error" || row.After["vdcmName"] != "Source 01" {
		t.Fatalf("%+v", row)
	}
	all, _ := json.Marshal(h.auth.audits)
	all = append(all, rec.Body.Bytes()...)
	for _, secret := range []string{adminPass, guestPass, "Bearer ", "secretEnc", "SecretEnc"} {
		if bytes.Contains(all, []byte(secret)) {
			t.Errorf("a response or audit row contains %q", secret)
		}
	}
	// A second apply finds nothing to do.
	rec = h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"apply": true, "confirm": "Source 01"})
	if m := decode(t, rec); rec.Code != 200 || len(m["changes"].([]any)) != 0 || len(m["outcome"].(map[string]any)["applied"].([]any)) != 0 {
		t.Fatalf("%d %v", rec.Code, m)
	}
	if n := len(h.dev.patchLog()); n != 1 {
		t.Fatalf("%d PATCH", n)
	}
}

func TestApplyIsRefusedWithoutAPrivilegedCredential(t *testing.T) {
	h := newHTTPRig(t, false)
	rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"apply": true, "confirm": "Source 01"})
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "privileged credential") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if n := len(h.dev.patchLog()); n != 0 || len(h.auth.audits) != 0 {
		t.Fatalf("%d PATCH %d audits", n, len(h.auth.audits))
	}
	if len(h.dev.requests) != 0 {
		t.Fatalf("the device must not even be contacted: %v", h.dev.requests)
	}
	// The dry run still works and says it cannot be applied.
	m := decode(t, h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", nil))
	if m["canApply"] != false || m["reason"] == "" || len(m["changes"].([]any)) != 1 {
		t.Fatalf("%v", m)
	}
}

func TestApplyReportsAWriteThatFailed(t *testing.T) {
	h := newHTTPRig(t, true)
	h.dev.ignoreWrites = true
	rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"apply": true, "confirm": "Source 01"})
	if rec.Code != http.StatusMultiStatus {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	out := decode(t, rec)["outcome"].(map[string]any)
	if len(out["failed"].([]any)) != 1 || len(out["applied"].([]any)) != 0 {
		t.Fatalf("%v", out)
	}
	if len(h.auth.audits) != 1 || h.auth.audits[0].After["verified"] != false {
		t.Fatalf("%+v", h.auth.audits)
	}
}

func TestRemediationValidatesItems(t *testing.T) {
	h := newHTTPRig(t, true)
	rec := h.do("admin", "POST", "/api/v1/vdcms/v1/alarm-audit/remediate", map[string]any{"items": []map[string]any{{"scope": "bogus", "alarmId": 1}}})
	if rec.Code != 422 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = h.do("admin", "POST", "/api/v1/vdcms/nope/alarm-audit/remediate", nil)
	if rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
}

// pgAuth lets integration tests send every request as an admin and record
// audit entries through the real auth.Service.
type pgAuth struct {
	Service *auth.Service
	actor   string
}

func (p *pgAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: p.actor, Role: auth.RoleAdmin})))
	})
}

func (p *pgAuth) Audit(ctx context.Context, pr *auth.Principal, action, target string, before, after any) {
	p.Service.Audit(ctx, pr, action, target, before, after)
}

func doReq(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
