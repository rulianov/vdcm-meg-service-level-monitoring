package upgrade

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

// roleAuth lets a request through when the X-Role header is at least the route's role.
type roleAuth struct{}

func (roleAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Role"))
		if !role.AtLeast(min) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "u-" + string(role), Role: role})))
	})
}

type client struct {
	t    *testing.T
	srv  *httptest.Server
	role string
}

func (c client) do(method, path string, body io.Reader, out any, hdr ...string) int {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.srv.URL+path, body)
	req.Header.Set("X-Role", c.role)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := c.srv.Client().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if out != nil && res.StatusCode < 300 {
		if err := json.Unmarshal(b, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
	if res.StatusCode >= 300 && out == nil {
		c.t.Logf("%s %s -> %d %s", method, path, res.StatusCode, b)
	}
	return res.StatusCode
}

func jsonBody(v any) io.Reader { b, _ := json.Marshal(v); return bytes.NewReader(b) }

func TestHTTPUploadPlanRunAndDownload(t *testing.T) {
	r := newRig(t, "V26.01.03")
	d := r.device(idA, "xcoder", "", "standalone", true)
	mux := http.NewServeMux()
	(&Handlers{Service: r.s, Auth: roleAuth{}}).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	admin := client{t, srv, "admin"}
	eng := client{t, srv, "engineer"}

	// Engineers may not upload.
	if code := eng.do("POST", "/api/v1/upgrade/packages", jsonBody(PackageRequest{FileName: "a.zip", Size: 10}), nil); code != 403 {
		t.Fatalf("engineer upload: %d", code)
	}
	if code := admin.do("POST", "/api/v1/upgrade/packages", jsonBody(PackageRequest{FileName: "a.tar", Size: 10}), nil); code != 422 {
		t.Fatalf("non-zip: %d", code)
	}

	data := bytes.Repeat([]byte("0123456789abcdef"), 1000)
	var p Package
	if code := admin.do("POST", "/api/v1/upgrade/packages", jsonBody(PackageRequest{FileName: "vdcm-26.1.3.zip", Size: int64(len(data)), SHA256: shaHex(data), Version: "26.1.3"}), &p); code != 201 {
		t.Fatalf("create: %d", code)
	}
	put := func(off int, chunk []byte) int {
		return admin.do("PUT", fmt.Sprintf("/api/v1/upgrade/packages/%s/content?offset=%d", p.ID, off), bytes.NewReader(chunk), &p,
			"Content-Type", "application/octet-stream", "X-Chunk-SHA256", shaHex(chunk))
	}
	if code := put(0, data[:6000]); code != 200 || p.Received != 6000 {
		t.Fatalf("chunk 1: %d %+v", code, p)
	}
	// A lost answer: the browser sends the first chunk again and is told where to resume.
	if code := put(0, data[:6000]); code != 409 {
		t.Fatalf("repeated chunk: %d", code)
	}
	var st Package
	eng.do("GET", "/api/v1/upgrade/packages/"+p.ID, nil, &st)
	if st.Received != 6000 || st.State != PackageUploading {
		t.Fatalf("status: %+v", st)
	}
	if code := put(6000, data[6000:]); code != 200 || p.State != PackageReady || p.SHA256 != shaHex(data) {
		t.Fatalf("last chunk: %d %+v", code, p)
	}
	var info StorageInfo
	eng.do("GET", "/api/v1/upgrade/storage", nil, &info)
	if info.UsedBytes < int64(len(data)) || info.Dir == "" {
		t.Fatalf("storage: %+v", info)
	}

	req := JobRequest{PackageID: p.ID, VDCMIDs: []string{idA}, Options: Options{Strategy: StrategySingle, SoakSeconds: soak(0)}, Reason: "lab test"}
	var plan Plan
	if code := eng.do("POST", "/api/v1/upgrade/plan", jsonBody(req), &plan); code != 200 || len(plan.Targets) != 1 {
		t.Fatalf("plan: %d %+v", code, plan)
	}
	if code := eng.do("POST", "/api/v1/upgrade/jobs", jsonBody(req), nil); code != 403 {
		t.Fatalf("engineer creates a job: %d", code)
	}
	var j Job
	if code := admin.do("POST", "/api/v1/upgrade/jobs", jsonBody(req), &j); code != 201 {
		t.Fatalf("job: %d", code)
	}
	if code := admin.do("POST", "/api/v1/upgrade/jobs/"+j.ID+"/start", jsonBody(StartRequest{Confirm: true}), nil); code != 422 {
		t.Fatalf("start before pre-flight: %d", code)
	}
	if code := eng.do("POST", "/api/v1/upgrade/jobs/"+j.ID+"/preflight", nil, nil); code != 403 {
		t.Fatalf("engineer pre-flight: %d", code)
	}
	if code := admin.do("POST", "/api/v1/upgrade/jobs/"+j.ID+"/preflight", nil, &j); code != 200 || j.Preflight == nil || !j.Preflight.OK {
		t.Fatalf("pre-flight: %d %+v", code, j.Preflight)
	}
	if up, inst := d.Counts(); up+inst != 0 {
		t.Fatal("the dry run wrote to the device")
	}
	if code := admin.do("POST", "/api/v1/upgrade/jobs/"+j.ID+"/start", jsonBody(StartRequest{}), nil); code != 422 {
		t.Fatalf("start without confirm: %d", code)
	}
	if code := admin.do("POST", "/api/v1/upgrade/jobs/"+j.ID+"/start", jsonBody(StartRequest{Confirm: true}), &j); code != 202 || j.State != JobRunning {
		t.Fatalf("start: %d %s", code, j.State)
	}
	// The package cannot be deleted while the job runs.
	if code := admin.do("DELETE", "/api/v1/upgrade/packages/"+p.ID, nil, nil); code != 409 {
		t.Fatalf("delete in use: %d", code)
	}
	j = r.drive(j.ID)
	if j.State != JobSucceeded {
		t.Fatalf("job %s %s", j.State, j.Message)
	}
	var evs struct{ Items []Event }
	eng.do("GET", "/api/v1/upgrade/jobs/"+j.ID+"/events", nil, &evs)
	if len(evs.Items) < 5 {
		t.Fatalf("events: %+v", evs)
	}
	var bs struct{ Items []Backup }
	eng.do("GET", "/api/v1/vdcms/"+idA+"/backups", nil, &bs)
	if len(bs.Items) != 1 {
		t.Fatalf("backups: %+v", bs)
	}
	dl := httptest.NewRecorder()
	rq := httptest.NewRequest("GET", "/api/v1/upgrade/backups/"+bs.Items[0].ID+"/download", nil)
	rq.Header.Set("X-Role", "engineer")
	mux.ServeHTTP(dl, rq)
	if dl.Code != 403 {
		t.Fatalf("engineer download: %d", dl.Code)
	}
	dl = httptest.NewRecorder()
	rq.Header.Set("X-Role", "admin")
	mux.ServeHTTP(dl, rq)
	if dl.Code != 200 || !bytes.Equal(dl.Body.Bytes(), d.BackupBytes) || !strings.Contains(dl.Header().Get("Content-Disposition"), ".tgz") {
		t.Fatalf("download: %d %q", dl.Code, dl.Header().Get("Content-Disposition"))
	}
	// After the job the package can go (the history row stays).
	if code := admin.do("DELETE", "/api/v1/upgrade/packages/"+p.ID, nil, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := r.s.Files.Open(p.ID); err == nil {
		t.Fatal("the package file is still on disk")
	}
}

func TestHTTPBadIDsAndOffsets(t *testing.T) {
	r := newRig(t, "")
	mux := http.NewServeMux()
	(&Handlers{Service: r.s, Auth: roleAuth{}}).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	admin := client{t, srv, "admin"}
	if code := admin.do("GET", "/api/v1/upgrade/jobs/not-a-uuid", nil, nil); code != 404 {
		t.Fatalf("bad id: %d", code)
	}
	if code := admin.do("PUT", "/api/v1/upgrade/packages/"+r.pkg.ID+"/content?offset=-1", strings.NewReader("x"), nil); code != 422 {
		t.Fatalf("bad offset: %d", code)
	}
	if code := admin.do("PUT", "/api/v1/upgrade/packages/"+r.pkg.ID+"/content?offset=0", strings.NewReader("x"), nil); code != 409 {
		t.Fatalf("chunk to a ready package: %d", code)
	}
}
