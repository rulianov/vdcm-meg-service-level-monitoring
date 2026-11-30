package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
)

type fakeGuard struct{}

func (fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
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

type httpRig struct {
	*rig
	mux *http.ServeMux
}

func newHTTPRig(t *testing.T) *httpRig {
	r := newRig(t)
	h := &httpRig{rig: r, mux: http.NewServeMux()}
	(&Handlers{Service: r.svc, Auth: fakeGuard{}}).Register(h.mux)
	return h
}

func (h *httpRig) do(role, method, target string, body any) *httptest.ResponseRecorder {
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
	req := httptest.NewRequest(method, target, rdr)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestListRoleGating(t *testing.T) {
	h := newHTTPRig(t)
	for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 200, "engineer": 200, "admin": 200} {
		if got := h.do(role, "GET", "/api/v1/services/svc-1/actions", nil).Code; got != want {
			t.Errorf("GET as %q: %d, want %d", role, got, want)
		}
	}
}

func TestListBodyAndCanExecute(t *testing.T) {
	h := newHTTPRig(t)
	var op, eng ListResponse
	rec := h.do("operator", "GET", "/api/v1/services/svc-1/actions", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.do("engineer", "GET", "/api/v1/services/svc-1/actions", nil).Body.Bytes(), &eng); err != nil {
		t.Fatal(err)
	}
	if op.CanExecute || !eng.CanExecute || op.Total != 7 || len(op.Items) != 7 || op.ServiceID != "svc-1" || op.PathVersion != 7 {
		t.Fatalf("%+v / canExecute %v", op, eng.CanExecute)
	}
	var raw map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	first := raw["items"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "kind", "level", "title", "vdcmId", "vdcmName", "entity", "from", "to", "currentlyActive", "available"} {
		if _, ok := first[k]; !ok {
			t.Errorf("item has no %q: %v", k, first)
		}
	}
	for _, k := range []string{"plan", "Plan"} {
		if _, ok := first[k]; ok {
			t.Errorf("internal field %q leaked", k)
		}
	}
	h.paths.err = path.ErrNoService
	if got := h.do("operator", "GET", "/api/v1/services/svc-1/actions", nil).Code; got != 404 {
		t.Errorf("unknown service: %d", got)
	}
}

func TestExecuteRoleGatingAndValidation(t *testing.T) {
	h := newHTTPRig(t)
	h.writer.ts = tsResult(1, 0, true)
	a := h.action(useMain)
	url := "/api/v1/services/svc-1/actions/" + a.ID
	body := map[string]any{"confirm": true, "reason": "planned work"}
	for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 403} {
		if got := h.do(role, "POST", url, body).Code; got != want {
			t.Errorf("POST as %q: %d, want %d", role, got, want)
		}
	}
	if len(h.opened) != 0 {
		t.Fatal("a refused role must not reach the device")
	}
	for name, tc := range map[string]struct {
		body any
		want int
	}{
		"no body":        {nil, 400},
		"unknown field":  {`{"confirm":true,"reason":"abc","force":true}`, 400},
		"not confirmed":  {map[string]any{"confirm": false, "reason": "planned work"}, 422},
		"bad via":        {map[string]any{"confirm": true, "via": "phone"}, 422},
		"too long":       {map[string]any{"confirm": true, "reason": strings.Repeat("x", 501)}, 422},
		"dry, no reason": {map[string]any{"dryRun": true, "via": "path"}, 200},
		"bad json":       {`{`, 400},
		"dry no confirm": {map[string]any{"dryRun": true, "reason": "look"}, 200},
	} {
		if got := h.do("engineer", "POST", url, tc.body).Code; got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	rec := h.do("engineer", "POST", url, body)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out Outcome
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Status != StatusDone || out.Before == nil || out.After == nil {
		t.Fatalf("%+v %v", out, err)
	}
	if len(h.audits) != 1 || h.audits[0].Actor != "tester" {
		t.Fatalf("audits: %+v", h.audits)
	}
}

func TestExecuteRefusalsAreProblems(t *testing.T) {
	h := newHTTPRig(t)
	a := h.action(useMain)
	body := map[string]any{"confirm": true, "reason": "planned work"}
	if got := h.do("engineer", "POST", "/api/v1/services/svc-1/actions/act_missing", body).Code; got != 404 {
		t.Errorf("unknown action: %d", got)
	}
	dev := h.action("Switch output to backup (MUX 02)")
	rec := h.do("engineer", "POST", "/api/v1/services/svc-1/actions/"+dev.ID, body)
	var p struct {
		Status int `json:"status"`
		Errors []struct{ Code string }
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != 409 || len(p.Errors) != 1 || p.Errors[0].Code != ReasonNotSupported {
		t.Errorf("unavailable: %d %s", rec.Code, rec.Body)
	}
	h.paths.err = path.ErrNoService
	if got := h.do("engineer", "POST", "/api/v1/services/svc-1/actions/"+a.ID, body).Code; got != 404 {
		t.Errorf("unknown service: %d", got)
	}
	_ = context.Background()
}
