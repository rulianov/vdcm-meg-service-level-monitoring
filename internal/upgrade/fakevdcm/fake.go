// Package fakevdcm is a fake vDCM that speaks the upgrade part of the REST API as documented
// (reference/vdcm_api_doc.html; docs/DESIGN_VDCM_UPGRADE.md §2): sign-in, /State, versions, node
// status, the settings backup, the installer repository, the raw upload, the install request and the
// progress URL on a second port. Faults make it fail the way a real device might. It is for tests
// only and never talks to anything.
package fakevdcm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Faults switch on failure modes.
type Faults struct {
	// CutUploadAfter drops the connection after that many bytes of the first CutUploads uploads.
	CutUploadAfter int64
	CutUploads     int
	// DiskFull answers the upload with 409 (validation_issue) after reading the body.
	DiskFull bool
	// InstallExitCode is the installer's exit code (0 success).
	InstallExitCode int
	// VersionUnchanged keeps the old version after a successful install.
	VersionUnchanged bool
	// NeverBack keeps the device down after the install.
	NeverBack bool
	// BackupFails answers the settings backup with 500.
	BackupFails bool
	// NoFollow answers the install request without a follow_url; FollowDown makes the progress port refuse.
	NoFollow   bool
	FollowDown bool
	// RefuseInstall answers the install request with 409.
	RefuseInstall bool
	// UnhealthyAfterUpgrade makes /State answer NotReady once the new version is up (fails the soak).
	UnhealthyAfterUpgrade bool
}

// Device is one fake vDCM.
type Device struct {
	Server *httptest.Server
	Follow *httptest.Server

	mu         sync.Mutex
	Version    string // packageVersion now
	NewVersion string // after an install
	OSVersion  string
	Active     bool // nodeActiveState
	Faults     Faults
	// RestartFor is how long the device is down after the install (default 50 ms).
	RestartFor time.Duration
	// Steps is how many progress answers the installer gives before its exit code (default 3).
	Steps int

	installers   map[string]installer
	nextID       int
	uploads      int
	installs     int
	followIndex  int
	downUntil    time.Time
	upgraded     bool
	Requests     []string // method + path of every request, in order
	BackupBytes  []byte
	LastOSUpdate bool
}

type installer struct {
	ID, Name string
	Size     int64
	SHA256   string
}

// Received describes an installer as the fake holds it.
type Received struct {
	ID, Name string
	Size     int64
	SHA256   string
}

// New starts a fake device with the version it runs and the version an install brings.
func New(version, newVersion string) *Device {
	d := &Device{Version: version, NewVersion: newVersion, OSVersion: "9.8", installers: map[string]installer{},
		BackupBytes: []byte("\x1f\x8bfake-settings-backup-" + version)}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(d.serve))
	d.Follow = httptest.NewTLSServer(http.HandlerFunc(d.serveFollow))
	return d
}

// Close stops both listeners.
func (d *Device) Close() {
	d.Server.Close()
	d.Follow.Close()
}

// Host and Port of the REST API.
func (d *Device) Host() string { u, _ := url.Parse(d.Server.URL); return u.Hostname() }

// Port of the REST API.
func (d *Device) Port() int {
	u, _ := url.Parse(d.Server.URL)
	p, _ := strconv.Atoi(u.Port())
	return p
}

func (d *Device) followPort() string { u, _ := url.Parse(d.Follow.URL); return u.Port() }

// SetActive sets nodeActiveState.
func (d *Device) SetActive(a bool) { d.mu.Lock(); d.Active = a; d.mu.Unlock() }

// SetFaults replaces the faults.
func (d *Device) SetFaults(f Faults) { d.mu.Lock(); d.Faults = f; d.mu.Unlock() }

// Installers returns what the repository holds.
func (d *Device) Installers() []Received {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []Received{}
	for _, in := range d.installers {
		out = append(out, Received(in))
	}
	return out
}

// Counts returns how many uploads and install requests the device received.
func (d *Device) Counts() (uploads, installs int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.uploads, d.installs
}

// CurrentVersion is packageVersion now.
func (d *Device) CurrentVersion() string { d.mu.Lock(); defer d.mu.Unlock(); return d.Version }

// AddInstaller puts a file in the repository (an old installer left there).
func (d *Device) AddInstaller(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nextID++
	id := fmt.Sprintf("inst-%d", d.nextID)
	d.installers[id] = installer{ID: id, Name: name}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (d *Device) down() bool {
	return time.Now().Before(d.downUntil) || (d.upgraded && d.Faults.NeverBack)
}

func (d *Device) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.Requests = append(d.Requests, r.Method+" "+r.URL.Path)
	if d.down() {
		d.mu.Unlock()
		// A restarting device: the connection is dropped.
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
				return
			}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	d.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/api/authenticate" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]string{"token": "Bearer fake-token", "user": "rest", "group": "Rest user"})
		return
	case p == "/State":
		d.mu.Lock()
		st := "Ready"
		if d.upgraded && d.Faults.UnhealthyAfterUpgrade {
			st = "NotReady"
		}
		d.mu.Unlock()
		writeJSON(w, 200, map[string]string{"appState": st})
		return
	}
	if r.Header.Get("Authorization") != "Bearer fake-token" {
		writeJSON(w, 401, map[string]string{"error": "Not authenticated"})
		return
	}
	switch {
	case p == "/api/v2/AppSettings/Node/Configuration/Base" && r.Method == http.MethodGet:
		d.mu.Lock()
		v := map[string]any{"versions": map[string]string{"packageVersion": d.Version, "sourceVersion": "B" + strings.TrimPrefix(d.Version, "V"), "OSName": "Rocky Linux", "OSVersion": d.OSVersion}}
		d.mu.Unlock()
		writeJSON(w, 200, v)
	case p == "/api/v2/Node/Status" && r.Method == http.MethodGet:
		d.mu.Lock()
		st := "Inactive"
		if d.Active {
			st = "Active"
		}
		d.mu.Unlock()
		writeJSON(w, 200, map[string]any{"nodeActiveState": st, "nodeOperationalFailure": false, "activeStateTime": 100})
	case p == "/api/v2/AppSettings/SettingsBackup" && r.Method == http.MethodGet:
		d.mu.Lock()
		fail, b := d.Faults.BackupFails, d.BackupBytes
		d.mu.Unlock()
		if fail {
			writeJSON(w, 500, map[string]string{"error": "backup failed"})
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(b)
	case p == "/api/v2/AppSettings/Installers" && r.Method == http.MethodGet:
		d.mu.Lock()
		list := []map[string]any{}
		for _, in := range d.installers {
			list = append(list, d.installerJSON(in))
		}
		d.mu.Unlock()
		writeJSON(w, 200, map[string]any{"Installers": list})
	case strings.HasPrefix(p, "/api/v2/AppSettings/Installers/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(p, "/api/v2/AppSettings/Installers/")
		d.mu.Lock()
		_, ok := d.installers[id]
		delete(d.installers, id)
		d.mu.Unlock()
		if !ok {
			writeJSON(w, 404, map[string]string{"error": "not found"})
			return
		}
		writeJSON(w, 200, map[string]any{"Result": []map[string]any{{"id": id, "status": 200}}})
	case p == "/api/v2/Upload/Installers" && r.Method == http.MethodPost:
		d.upload(w, r)
	case strings.HasPrefix(p, "/api/v2/AppSettings/Installers/") && r.Method == http.MethodPut:
		d.install(w, r, strings.TrimPrefix(p, "/api/v2/AppSettings/Installers/"))
	default:
		writeJSON(w, 404, map[string]string{"error": "no such resource"})
	}
}

func (d *Device) installerJSON(in installer) map[string]any {
	return map[string]any{"id": in.ID, "installer_name": in.Name, "url": "/api/v2/AppSettings/Installers/" + in.ID,
		"follow_url": "", "progressUrl": "", "startInstall": false, "os_update": false}
}

func (d *Device) upload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("file_name")
	if !strings.HasSuffix(name, ".zip") || r.Header.Get("Content-Type") != "application/octet-stream" {
		writeJSON(w, 409, map[string]any{"validation_issue": map[string]any{"errors": []map[string]string{{"field_name": "file_name", "value": name, "error": "Allowed file extension: .zip"}}}})
		return
	}
	d.mu.Lock()
	d.uploads++
	n := d.uploads
	f := d.Faults
	d.nextID++
	id := fmt.Sprintf("inst-%d", d.nextID)
	d.mu.Unlock()
	// A partial file appears in the repository while the upload runs (as on a real disk).
	d.mu.Lock()
	d.installers[id] = installer{ID: id, Name: name}
	d.mu.Unlock()
	h := sha256.New()
	var got int64
	var err error
	if f.CutUploadAfter > 0 && n <= f.CutUploads {
		got, err = io.CopyN(h, r.Body, f.CutUploadAfter)
		if err == nil {
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, herr := hj.Hijack(); herr == nil {
					_ = c.Close()
					return
				}
			}
		}
	} else {
		got, err = io.Copy(h, r.Body) // streamed, never held in memory
	}
	if err != nil {
		return
	}
	if f.DiskFull {
		writeJSON(w, 409, map[string]any{"validation_issue": map[string]any{"errors": []map[string]string{{"field_name": "file", "value": name, "error": "Not enough disk space"}}}})
		return
	}
	d.mu.Lock()
	d.installers[id] = installer{ID: id, Name: name, Size: got, SHA256: hex.EncodeToString(h.Sum(nil))}
	d.mu.Unlock()
	writeJSON(w, 201, map[string]string{"id": id, "url": "/api/v2/AppSettings/Installers/" + id, "sw_ref": ""})
}

func (d *Device) install(w http.ResponseWriter, r *http.Request, id string) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.installers[id]; !ok {
		writeJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	if d.Faults.RefuseInstall {
		writeJSON(w, 409, map[string]any{"validation_issue": map[string]any{"errors": []map[string]string{{"field_name": "id", "value": id, "error": "Installation of different products is not allowed"}}}})
		return
	}
	if b, ok := body["startInstall"].(bool); !ok || !b {
		writeJSON(w, 409, map[string]string{"error": "startInstall not set"})
		return
	}
	d.LastOSUpdate, _ = body["os_update"].(bool)
	d.installs++
	d.followIndex = 0
	follow := ""
	if !d.Faults.NoFollow {
		// The documentation's example host is the literal "ip".
		follow = "https://ip:" + d.followPort() + "/api/v1/status_update?index=0"
	}
	if d.Faults.NoFollow || d.Faults.FollowDown {
		d.finishInstallLocked()
	}
	writeJSON(w, 202, map[string]string{"follow_url": follow})
}

// finishInstallLocked applies the outcome of the installer: a restart and (unless a fault says
// otherwise) the new version.
func (d *Device) finishInstallLocked() {
	if d.Faults.InstallExitCode != 0 {
		return
	}
	restart := d.RestartFor
	if restart <= 0 {
		restart = 50 * time.Millisecond
	}
	d.downUntil = time.Now().Add(restart)
	d.upgraded = true
	if !d.Faults.VersionUnchanged {
		d.Version = d.NewVersion
	}
}

func (d *Device) serveFollow(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Faults.FollowDown || r.URL.Path != "/api/v1/status_update" || r.Header.Get("Authorization") != "" {
		writeJSON(w, 404, map[string]string{"error": "no"})
		return
	}
	steps := d.Steps
	if steps <= 0 {
		steps = 3
	}
	d.followIndex++
	i := d.followIndex
	resp := map[string]any{
		"status_updates": []map[string]any{{"timestamp": time.Now().UTC().Format(time.RFC3339), "info": fmt.Sprintf("step %d of %d", min(i, steps), steps), "step_duration": 1, "end_progress": min(100, i*100/steps)}},
		"new_index":      i, "remaining_time": max(0, steps-i), "exit_code": nil,
		"follow_url": "https://ip:" + d.followPort() + "/api/v1/status_update?index=" + strconv.Itoa(i),
	}
	if i >= steps {
		resp["exit_code"] = d.Faults.InstallExitCode
		if d.Faults.InstallExitCode != 0 {
			resp["status_updates"] = []map[string]any{{"info": "Installation failed: license VDCM_VERSION_V27 missing", "end_progress": 60}}
		}
		resp["follow_url"] = ""
		d.finishInstallLocked()
	}
	writeJSON(w, 200, resp)
}

// Addr is host:port of the REST API.
func (d *Device) Addr() string { return net.JoinHostPort(d.Host(), strconv.Itoa(d.Port())) }
