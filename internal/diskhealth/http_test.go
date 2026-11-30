package diskhealth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

// passAuth lets every request through without a principal: the role matrix is tested in cmd/vdcm-monitor (routes_test.go),
// here the handlers' own checks.
type passAuth struct{}

func (passAuth) Require(_ auth.Role, next http.HandlerFunc) http.Handler          { return next }
func (passAuth) Audit(context.Context, *auth.Principal, string, string, any, any) {}

func newMux(t *testing.T) (*http.ServeMux, *rig) {
	t.Helper()
	r := newRig(t, "")
	r.tick(t, 2)
	mux := http.NewServeMux()
	(&Handlers{Auth: passAuth{}, Service: r.svc}).Register(mux)
	return mux, r
}

func do(mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestStorageEndpointShape(t *testing.T) {
	mux, _ := newMux(t)
	rec := do(mux, "GET", "/api/v1/system/storage", "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"checkedAt", "source", "level", "disks", "postgres", "victoriametrics", "unmeasured", "thresholds", "clearMarginPercent", "alarms", "issues", "sampleSeconds", "cleanup", "notices"} {
		if _, ok := got[k]; !ok {
			t.Errorf("the report lacks %q", k)
		}
	}
	for _, k := range []string{"disks", "unmeasured", "alarms", "issues", "notices"} {
		if got[k] == nil {
			t.Errorf("%q must be a list, never null", k)
		}
	}
	d := got["disks"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "volumes", "method", "totalBytes", "freeBytes", "usedBytes", "percentFree", "components", "level", "forecast"} {
		if _, ok := d[k]; !ok {
			t.Errorf("a disk lacks %q", k)
		}
	}
}

func TestCleanupRequestIsValidatedBeforeAnythingHappens(t *testing.T) {
	mux, _ := newMux(t)
	cases := []struct {
		name, body string
		want       int
	}{
		{"no dryRun: a request that forgets it must not delete", `{"stage":"logs"}`, 422},
		{"unknown stage", `{"stage":"nuke","dryRun":true}`, 422},
		{"unknown field", `{"stage":"logs","dryRun":true,"force":true}`, 400},
		{"a real run without an administrator", `{"stage":"logs","dryRun":false}`, 403},
		{"not JSON", `stage=logs`, 400},
	}
	for _, c := range cases {
		if rec := do(mux, "POST", "/api/v1/admin/storage/cleanup", c.body); rec.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, rec.Code, c.want, rec.Body)
		}
	}
	// A valid preview in a process without a database cannot run: it says so instead of panicking.
	if rec := do(mux, "POST", "/api/v1/admin/storage/cleanup", `{"stage":"logs","dryRun":true}`); rec.Code != 503 {
		t.Errorf("no cleaner: %d", rec.Code)
	}
}

func TestSettingsPutNeedsIfMatchAndAValidBody(t *testing.T) {
	mux, _ := newMux(t)
	if rec := do(mux, "PUT", "/api/v1/admin/storage/settings", `{}`); rec.Code != 428 {
		t.Errorf("no If-Match: %d", rec.Code)
	}
	req := httptest.NewRequest("PUT", "/api/v1/admin/storage/settings", strings.NewReader(`{"surprise":1}`))
	req.Header.Set("If-Match", `"x"`)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}
}

// The page reads .length of every list: a list with nothing in it must reach it as [], never as null (a fresh install
// has no history to fit a forecast to, and one null took the whole Admin page down).
func TestReportNeverSendsNullForAList(t *testing.T) {
	if f := Estimate(nil, nil); f.Windows == nil {
		t.Fatal("Estimate(nil) leaves Windows nil")
	}
	b, err := json.Marshal(Estimate(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"windows":[]`) {
		t.Fatalf("windows is not an empty list: %s", b)
	}
}
