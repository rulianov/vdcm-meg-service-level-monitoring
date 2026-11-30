package readiness

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

type fakeAuth struct{}

func (fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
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
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tester-" + string(role), Role: role})))
	})
}

type httpRig struct {
	*rig
	mux *http.ServeMux
}

func newHTTPRig(t *testing.T) *httpRig {
	t.Helper()
	r := newRig(t)
	h := &httpRig{rig: r, mux: http.NewServeMux()}
	(&Handlers{Service: r.svc, Auth: fakeAuth{}}).Register(h.mux)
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

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	return v
}

func problemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Errors []struct{ Code string } `json:"errors"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if len(p.Errors) == 0 {
		return ""
	}
	return p.Errors[0].Code
}

const enablePath = "/api/v1/vdcms/" + vdcmA + "/readiness"

func TestRoutesAndRoles(t *testing.T) {
	h := newHTTPRig(t)
	body := EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "needed"}
	bulk := BulkRequest{VDCMIDs: []string{vdcmA}, EnableRequest: body}
	for _, tc := range []struct {
		method, path string
		body         any
		min          auth.Role
	}{
		{"GET", enablePath, nil, auth.RoleViewer},
		{"POST", enablePath + "/check", nil, auth.RoleEngineer},
		{"POST", enablePath + "/enable", body, auth.RoleEngineer},
		{"POST", "/api/v1/vdcms/readiness/enable", bulk, auth.RoleEngineer},
	} {
		if rec := h.do("", tc.method, tc.path, tc.body); rec.Code != 401 {
			t.Errorf("%s %s without a login: %d", tc.method, tc.path, rec.Code)
		}
		for _, role := range []auth.Role{auth.RoleViewer, auth.RoleOperator} {
			if !role.AtLeast(tc.min) {
				if rec := h.do(string(role), tc.method, tc.path, tc.body); rec.Code != 403 {
					t.Errorf("%s %s as %s: %d, want 403", tc.method, tc.path, role, rec.Code)
				}
			}
		}
	}
	if len(h.devs[vdcmA].requestLog()) != 0 {
		t.Fatal("a refused call contacted the device")
	}
}

func TestViewerSeesOnlyTheSummary(t *testing.T) {
	h := newHTTPRig(t)
	if _, err := h.svc.Check(ctx, h.vdcm(vdcmA)); err != nil {
		t.Fatal(err)
	}
	viewer := h.do("viewer", "GET", enablePath, nil)
	if viewer.Code != 200 {
		t.Fatal(viewer.Code)
	}
	var raw map[string]any
	_ = json.Unmarshal(viewer.Body.Bytes(), &raw)
	vm := raw["vdcm"].(map[string]any)
	if _, has := vm["hasPrivilegedCredential"]; has {
		t.Error("a viewer must not learn whether a privileged credential exists")
	}
	if raw["canEnable"] != false || raw["canEnableReason"] != nil || raw["canEnableCode"] != nil {
		t.Errorf("a viewer is told nothing about what could be switched: %v", raw)
	}
	for _, it := range raw["items"].([]any) {
		m := it.(map[string]any)
		for _, k := range []string{"reason", "change", "current", "wanted", "reasonCode"} {
			if _, has := m[k]; has {
				t.Errorf("a viewer sees %q: %v", k, m)
			}
		}
		if m["state"] != "needs_enable" {
			t.Errorf("state: %v", m)
		}
	}
	eng := decode[Readiness](t, h.do("engineer", "GET", enablePath, nil))
	if !eng.CanEnable || eng.VDCM.HasPrivilegedCredential == nil || !*eng.VDCM.HasPrivilegedCredential || itemByName(eng.Items, ItemMetrics).Change == "" {
		t.Errorf("an engineer sees the details: %+v", eng)
	}
	if rec := h.do("viewer", "GET", "/api/v1/vdcms/"+vdcmC+"/readiness", nil); rec.Code != 404 {
		t.Errorf("unknown vDCM: %d", rec.Code)
	}
	if rec := h.do("viewer", "GET", "/api/v1/vdcms/not-a-uuid/readiness", nil); rec.Code != 404 {
		t.Errorf("bad id: %d", rec.Code)
	}
}

func TestCheckEndpoint(t *testing.T) {
	h := newHTTPRig(t)
	rec := h.do("engineer", "POST", enablePath+"/check", nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rd := decode[Readiness](t, rec); !rd.Checked || rd.Overall != StateNeedsEnable {
		t.Errorf("%+v", rd)
	}
	h.devs[vdcmA].Close()
	if rec := h.do("engineer", "POST", enablePath+"/check", nil); rec.Code != 502 && rec.Code != 504 {
		t.Errorf("unreachable device: %d", rec.Code)
	}
	h.reg.edit(vdcmB, func(v *registryVDCM) { v.Enabled = false })
	rec = h.do("engineer", "POST", "/api/v1/vdcms/"+vdcmB+"/readiness/check", nil)
	if rec.Code != 409 || problemCode(t, rec) != ReasonVDCMDisabled {
		t.Errorf("disabled: %d %s", rec.Code, rec.Body)
	}
}

func TestEnableEndpointRolesPerItem(t *testing.T) {
	h := newHTTPRig(t)
	dev := h.devs[vdcmA]
	// An engineer may switch thumbnails and metrics on ...
	rec := h.do("engineer", "POST", enablePath+"/enable", EnableRequest{Items: []Item{ItemThumbnails, ItemMetrics}, Confirm: true, Reason: "engineer fix"})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	res := decode[RunResult](t, rec)
	if res.Status != "done" || !dev.thumbEnabled() || dev.restMode() != "DataPreloadAndParse" {
		t.Fatalf("%+v", res)
	}
	if rows := h.auditRows(AuditAction); len(rows) != 1 || rows[0].Actor != "tester-engineer" {
		t.Errorf("%+v", rows)
	}
	// ... but not alarms, alone or combined, nothing is written for the refused call ...
	before := len(dev.patchLog())
	for _, items := range [][]Item{{ItemAlarms}, {ItemThumbnails, ItemAlarms}} {
		rec = h.do("engineer", "POST", enablePath+"/enable", EnableRequest{Items: items, Confirm: true, Reason: "engineer wants alarms"})
		if rec.Code != 403 || problemCode(t, rec) != ReasonRoleRequired {
			t.Errorf("%v: %d %s", items, rec.Code, rec.Body)
		}
	}
	if len(dev.patchLog()) != before || dev.alarmsOff() != 5 {
		t.Fatal("a refused call wrote")
	}
	// ... a dry run of alarms is a read and is open to engineers ...
	rec = h.do("engineer", "POST", enablePath+"/enable", EnableRequest{Items: []Item{ItemAlarms}, Reason: "preview", DryRun: true})
	if rec.Code != 200 || decode[RunResult](t, rec).Status != "planned" {
		t.Errorf("dry run: %d %s", rec.Code, rec.Body)
	}
	// ... an administrator may.
	rec = h.do("admin", "POST", enablePath+"/enable", EnableRequest{Items: []Item{ItemAlarms}, Confirm: true, Reason: "admin fix"})
	if rec.Code != 200 || dev.alarmsOff() != 0 {
		t.Errorf("admin: %d %s", rec.Code, rec.Body)
	}
}

func TestEnableEndpointProblems(t *testing.T) {
	h := newHTTPRig(t)
	post := func(role, path string, body any) *httptest.ResponseRecorder { return h.do(role, "POST", path, body) }
	if rec := post("admin", enablePath+"/enable", `{"items":["metrics"],"confirm":true,"reason":"ok","surprise":1}`); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
	if rec := post("admin", enablePath+"/enable", ""); rec.Code != 400 {
		t.Errorf("empty body: %d", rec.Code)
	}
	rec := post("admin", enablePath+"/enable", EnableRequest{Items: []Item{ItemMetrics}, Confirm: false, Reason: "no confirm"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"confirm"`) {
		t.Errorf("no confirm: %d %s", rec.Code, rec.Body)
	}
	rec = post("admin", enablePath+"/enable", EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "x"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"reason"`) {
		t.Errorf("short reason: %d %s", rec.Code, rec.Body)
	}
	if rec := post("admin", "/api/v1/vdcms/"+vdcmC+"/readiness/enable", EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "ghost"}); rec.Code != 404 {
		t.Errorf("unknown vDCM: %d", rec.Code)
	}
	h.reg.edit(vdcmA, func(v *registryVDCM) { v.HasPrivPass = false })
	rec = post("admin", enablePath+"/enable", EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "no credential"})
	if rec.Code != 409 || problemCode(t, rec) != ReasonNoPrivileged {
		t.Errorf("no privileged credential: %d %s", rec.Code, rec.Body)
	}
	h.reg.edit(vdcmA, func(v *registryVDCM) { v.HasPrivPass, v.RESTState = true, "down" })
	rec = post("admin", enablePath+"/enable", EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "rest down"})
	if rec.Code != 409 || problemCode(t, rec) != ReasonRESTDown {
		t.Errorf("rest down: %d %s", rec.Code, rec.Body)
	}
	if len(h.devs[vdcmA].requestLog()) != 0 {
		t.Error("a refused call contacted the device")
	}
}

func TestBulkEndpoint(t *testing.T) {
	h := newHTTPRig(t)
	h.addDevice(vdcmC, "MUX 03", false)
	req := BulkRequest{VDCMIDs: []string{vdcmA, vdcmB, vdcmC}, EnableRequest: EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "fleet"}}
	rec := h.do("engineer", "POST", "/api/v1/vdcms/readiness/enable", req)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	res := decode[BulkResult](t, rec)
	if res.Totals != (BulkTotals{VDCMs: 3, Done: 2, Refused: 1}) {
		t.Errorf("%+v", res.Totals)
	}
	// A failure inside turns the status into 207 but the call still reports every vDCM.
	h.devs[vdcmA].mu.Lock()
	delete(h.devs[vdcmA].rest, "ApiMetricsMode")
	h.devs[vdcmA].mu.Unlock()
	req.Items = []Item{ItemMetrics}
	rec = h.do("engineer", "POST", "/api/v1/vdcms/readiness/enable", req)
	if rec.Code != 207 {
		t.Errorf("a failed item: %d %s", rec.Code, rec.Body)
	}
	// Alarms need an administrator for the whole call.
	req.Items = []Item{ItemAlarms}
	if rec = h.do("engineer", "POST", "/api/v1/vdcms/readiness/enable", req); rec.Code != 403 {
		t.Errorf("engineer + alarms: %d", rec.Code)
	}
	if rec = h.do("admin", "POST", "/api/v1/vdcms/readiness/enable", req); rec.Code != 200 {
		t.Errorf("admin + alarms: %d %s", rec.Code, rec.Body)
	}
	// Input problems.
	req.VDCMIDs = []string{"x'; drop table vdcm;--"}
	if rec = h.do("admin", "POST", "/api/v1/vdcms/readiness/enable", req); rec.Code != 422 {
		t.Errorf("bad id: %d", rec.Code)
	}
	req.VDCMIDs = nil
	if rec = h.do("admin", "POST", "/api/v1/vdcms/readiness/enable", req); rec.Code != 422 {
		t.Errorf("no ids: %d", rec.Code)
	}
}
