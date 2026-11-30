package thumb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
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

func httpRig(t *testing.T) (*rig, *http.ServeMux) {
	r := newRig(t, fastLimits())
	mux := http.NewServeMux()
	(&Handlers{Service: r.svc, Auth: fakeGuard{}}).Register(mux)
	return r, mux
}

func get(mux *http.ServeMux, role, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHandlerRoles(t *testing.T) {
	_, mux := httpRig(t)
	for _, target := range []string{"/api/v1/services/svc-1/thumbnails", "/api/v1/services/svc-1/thumbnails/a-src/image"} {
		for role, want := range map[string]int{"": 401, "viewer": 200, "operator": 200, "engineer": 200, "admin": 200} {
			if got := get(mux, role, target).Code; got != want {
				t.Errorf("%s as %q: %d, want %d", target, role, got, want)
			}
		}
	}
}

func TestHandlerListing(t *testing.T) {
	_, mux := httpRig(t)
	rec := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}
	var l Listing
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	if l.ServiceID != "svc-1" || !l.Enabled || l.RefreshSeconds != 5 || l.PathVersion != 4 || len(l.Positions) != 6 {
		t.Fatalf("listing %+v", l)
	}
	if got := get(mux, "viewer", "/api/v1/services/nope/thumbnails").Code; got != 404 {
		t.Errorf("unknown service: %d", got)
	}
}

func TestHandlerImage(t *testing.T) {
	r, mux := httpRig(t)
	rec := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	if h.Get("Content-Type") != "image/jpeg" {
		t.Errorf("content type %q", h.Get("Content-Type"))
	}
	if cc := h.Get("Cache-Control"); cc != "private, max-age=5" {
		t.Errorf("cache-control %q", cc)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff missing")
	}
	if _, err := time.Parse(time.RFC3339, h.Get("X-Captured-At")); err != nil {
		t.Errorf("X-Captured-At %q", h.Get("X-Captured-At"))
	}
	if h.Get("X-Thumbnail-Stale") != "" {
		t.Error("a fresh picture is not stale")
	}
	if string(rec.Body.Bytes()) != string(jpeg) {
		t.Error("the bytes were changed")
	}
	// Nothing of the device in the headers.
	u, _ := url.Parse(r.devs[devA].URL)
	for k, v := range h {
		if strings.Contains(strings.Join(v, ","), u.Host) {
			t.Errorf("header %s exposes the device: %v", k, v)
		}
	}
	// A cached read a second later says how long it may be reused.
	r.clock.Advance(2 * time.Second)
	if cc := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image").Header().Get("Cache-Control"); cc != "private, max-age=3" {
		t.Errorf("cache-control of a cached read: %q", cc)
	}
	if rec := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image?fresh=maybe"); rec.Code != 400 {
		t.Errorf("fresh=maybe: %d", rec.Code)
	}
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Errorf("%d captures", n)
	}
}

func TestHandlerStaleHeader(t *testing.T) {
	r, mux := httpRig(t)
	get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image")
	r.devs[devA].set(func(d *fakeDevice) { d.status = 500 })
	r.clock.Advance(6 * time.Second)
	rec := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image")
	if rec.Code != 200 || rec.Header().Get("X-Thumbnail-Stale") != "1" || rec.Header().Get("Cache-Control") != "private, max-age=0" {
		t.Errorf("%d %v", rec.Code, rec.Header())
	}
}

func TestHandlerProblems(t *testing.T) {
	r, mux := httpRig(t)
	cases := []struct {
		name, target string
		prep         func()
		status       int
		code         string
	}{
		{"unknown service", "/api/v1/services/nope/thumbnails/a-src/image", nil, 404, ""},
		{"unknown position", "/api/v1/services/svc-1/thumbnails/zzz/image", nil, 404, ""},
		{"unsupported kind", "/api/v1/services/svc-1/thumbnails/b-http/image", nil, 404, ReasonUnsupportedKind},
		{"unreachable hop", "/api/v1/services/svc-1/thumbnails/c-src/image", nil, 502, ReasonDeviceUnreachable},
		{"no video", "/api/v1/services/svc-1/thumbnails/b-src/image", func() { r.devs[devB].set(func(d *fakeDevice) { d.status = 404 }) }, 404, ReasonNoVideo},
		{"device failed", "/api/v1/services/svc-1/thumbnails/a-src/image", func() { r.devs[devA].set(func(d *fakeDevice) { d.status = 500 }) }, 502, ReasonFetchFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.prep != nil {
				tc.prep()
			}
			rec := get(mux, "viewer", tc.target)
			if rec.Code != tc.status {
				t.Fatalf("%d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("content type %q", ct)
			}
			var p struct {
				Detail string
				Errors []struct{ Code string }
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &p)
			if tc.code != "" && (len(p.Errors) != 1 || p.Errors[0].Code != tc.code) {
				t.Errorf("problem %s", rec.Body)
			}
			for _, d := range r.devs {
				u, _ := url.Parse(d.URL)
				if strings.Contains(rec.Body.String(), u.Host) || strings.Contains(rec.Body.String(), "device says no") {
					t.Errorf("the problem exposes the device: %s", rec.Body)
				}
			}
		})
	}
}

func TestStatusOf(t *testing.T) {
	want := map[string]int{
		ReasonDisabled: 404, ReasonDeviceDisabled: 404, ReasonUnsupportedKind: 404, ReasonNoAddress: 404, ReasonNoVideo: 404,
		ReasonBusy: 429, ReasonTimeout: 504, ReasonDeviceUnreachable: 502, ReasonFetchFailed: 502, ReasonNoCredential: 502, ReasonNotPermitted: 502,
	}
	for code, st := range want {
		if got := StatusOf(code); got != st {
			t.Errorf("%s: %d, want %d", code, got, st)
		}
		if ReasonText(code) == "No picture is available." {
			t.Errorf("%s has no text", code)
		}
	}
}

func TestBusyAnswerAsksToRetry(t *testing.T) {
	r, mux := httpRig(t)
	r.devs[devA].set(func(d *fakeDevice) { d.status = 429 })
	rec := get(mux, "viewer", "/api/v1/services/svc-1/thumbnails/a-src/image")
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Errorf("%d %v", rec.Code, rec.Header())
	}
}
