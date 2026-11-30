package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Software upgrade of a vDCM, as documented in the vDCM REST API 26.1.1 (reference/vdcm_api_doc.html;
// docs/DESIGN_VDCM_UPGRADE.md §2 has the full table):
//
//	settings backup     GET    /api/v2/AppSettings/SettingsBackup[?include_identity=True]   -> .tgz
//	versions            GET    /api/v2/AppSettings/Node/Configuration/Base                  -> versions.packageVersion, OSVersion
//	installers          GET    /api/v2/AppSettings/Installers                               -> {Installers:[{id, installer_name, ...}]}
//	upload              POST   /api/v2/Upload/Installers?file_name=<x>.zip                  raw application/octet-stream -> 201 {id,url,sw_ref}
//	start the install   PUT    /api/v2/AppSettings/Installers/{id}                          body Installers -> 202 {follow_url}
//	progress            GET    <follow_url>  (absolute, port 8444, no Authorization)        -> {status_updates[], follow_url, exit_code, ...}
//	delete an installer DELETE /api/v2/AppSettings/Installers/{id}
//	ready               GET    /State                                                       -> appState Ready
//
// The upload is not resumable and has no checksum on the device side: an interrupted upload is
// deleted and sent again from the start. The body of the PUT is not given beyond "Installers"; the
// Upgrader sends the installer resource as the device returned it, with startInstall and os_update
// set (to be confirmed on a real device before the first use). Nothing here restarts a device: the
// installer restarts the application itself.
//
// Like Writer, an Upgrader is built from the privileged credential and can send exactly the requests
// of upgradePermitted besides GETs and the login. It has been exercised against fakes only.

const (
	pathSettingsBackup = "/api/v2/AppSettings/SettingsBackup"
	pathNodeBase       = "/api/v2/AppSettings/Node/Configuration/Base"
	pathInstallers     = "/api/v2/AppSettings/Installers"
	pathUploadInstall  = "/api/v2/Upload/Installers"
	followPath         = "/api/v1/status_update"
	// MaxSettingsBackup bounds the .tgz read into memory (a settings backup is far smaller).
	MaxSettingsBackup = 64 << 20
)

var installerPath = regexp.MustCompile(`^` + pathInstallers + `/[A-Za-z0-9._-]{1,128}$`)

var installerFileRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,200}\.zip$`)

// ValidInstallerName reports whether name is a file name the upload accepts: a .zip (the only
// extension the device takes) with a plain name, so that it is safe in the query string.
func ValidInstallerName(name string) bool { return installerFileRe.MatchString(name) }

// UpgradeWritePatterns documents the requests an Upgrader may send besides GETs.
var UpgradeWritePatterns = []string{
	"POST " + pathUploadInstall + "?file_name=<name>.zip",
	"PUT " + pathInstallers + "/{id}",
	"DELETE " + pathInstallers + "/{id}",
}

// upgradePermitted is the allow-list of the Upgrader (no query except file_name on the upload).
func upgradePermitted(method, path string) bool {
	switch method {
	case http.MethodPost:
		return path == pathUploadInstall
	case http.MethodPut, http.MethodDelete:
		return installerPath.MatchString(path)
	}
	return false
}

// Errors of the upgrade calls.
var (
	ErrInstallerName = errors.New("vdcm: the installer must be a .zip file with a plain name")
	// ErrFollowURL: the device gave a progress URL the monitor will not call (another host, not https,
	// another path).
	ErrFollowURL = errors.New("vdcm: the progress URL does not point to the device")
)

// Upgrader is the privileged session that upgrades one vDCM.
type Upgrader struct {
	c *Client
	// long sends the upload: same transport as c, no overall timeout (the context bounds it) and
	// no redirects (a body of gigabytes cannot be replayed).
	long *http.Client
	// follow reads the progress URL (another port, no Authorization header).
	follow *http.Client
}

// NewUpgrader builds an Upgrader. cfg carries the privileged credential. It performs no network I/O.
func NewUpgrader(cfg Config) (*Upgrader, error) {
	if cfg.Login == "" || cfg.Password.Reveal() == "" {
		return nil, ErrNoPrivilegedCredential
	}
	cfg.MaxRetries = -1 // a write is never repeated blindly
	c, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	tr, _ := c.http.Transport.(*http.Transport)
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Upgrader{
		c:      c,
		long:   &http.Client{Transport: tr, CheckRedirect: noRedirect},
		follow: &http.Client{Transport: tr.Clone(), Timeout: 30 * time.Second, CheckRedirect: noRedirect},
	}, nil
}

// Close releases idle connections.
func (u *Upgrader) Close() {
	u.c.Close()
	u.follow.CloseIdleConnections()
}

// Versions is what a device reports about its software.
type Versions struct {
	Package string // packageVersion, e.g. V26.01.01
	Source  string // sourceVersion, e.g. B26.01.90
	OSName  string // V26_01_00 and later
	OS      string
}

// Versions reads GET Node/Configuration/Base.
func (u *Upgrader) Versions(ctx context.Context) (Versions, error) {
	var d struct {
		Versions versionsDTO `json:"versions"`
	}
	resp, err := u.c.Get(ctx, pathNodeBase)
	if err != nil {
		return Versions{}, fmt.Errorf("vdcm: GET %s: %w", pathNodeBase, err)
	}
	if err := decodeTolerant(resp.Body, &d); err != nil {
		return Versions{}, err
	}
	v := d.Versions
	return Versions{Package: v.PackageVersion.trimmed(), Source: v.SourceVersion.trimmed(), OSName: v.OSName.trimmed(), OS: v.OSVersion.trimmed()}, nil
}

// AppState reads GET /State (no authentication): Ready, NotReady or Unknown.
func (u *Upgrader) AppState(ctx context.Context) (string, error) {
	s, err := u.c.Probe(withRequestOpts(ctx, requestOpts{noRetry: true}))
	return s.AppState, err
}

// NodeStatus reads whether the device carries the services (nodeActiveState).
func (u *Upgrader) NodeStatus(ctx context.Context) (NodeStatus, error) { return u.c.NodeStatus(ctx) }

// SettingsBackup downloads the settings backup (.tgz). includeIdentity adds the node identity
// (include_identity=True; the device's default leaves it out).
func (u *Upgrader) SettingsBackup(ctx context.Context, includeIdentity bool) ([]byte, error) {
	p := pathSettingsBackup
	if includeIdentity {
		p += "?include_identity=True"
	}
	resp, err := u.c.Get(withRequestOpts(ctx, requestOpts{accept: "*/*", maxBytes: MaxSettingsBackup}), p)
	if err != nil {
		return nil, fmt.Errorf("vdcm: GET %s: %w", pathSettingsBackup, err)
	}
	if len(resp.Body) == 0 {
		return nil, fmt.Errorf("vdcm: GET %s: %w: the backup is empty", pathSettingsBackup, ErrDecode)
	}
	return resp.Body, nil
}

// Installer is an upgrade file on the device.
type Installer struct {
	ID   string
	Name string
	// Raw is the resource as the device returned it (sent back to start the install).
	Raw map[string]json.RawMessage
}

func installerOf(raw map[string]json.RawMessage) Installer {
	in := Installer{Raw: raw}
	var s str
	if b, ok := raw["id"]; ok && json.Unmarshal(b, &s) == nil {
		in.ID = s.trimmed()
	}
	if b, ok := raw["installer_name"]; ok && json.Unmarshal(b, &s) == nil {
		in.Name = s.trimmed()
	}
	return in
}

// Installers lists the installer repository of the device.
func (u *Upgrader) Installers(ctx context.Context) ([]Installer, error) {
	resp, err := u.c.Get(ctx, pathInstallers)
	if err != nil {
		return nil, fmt.Errorf("vdcm: GET %s: %w", pathInstallers, err)
	}
	var d struct {
		Installers []map[string]json.RawMessage `json:"Installers"`
	}
	if err := json.Unmarshal(resp.Body, &d); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecode, err)
	}
	out := make([]Installer, 0, len(d.Installers))
	for _, raw := range d.Installers {
		if in := installerOf(raw); in.ID != "" {
			out = append(out, in)
		}
	}
	return out, nil
}

// DeleteInstaller removes one installer from the device. A missing installer is not an error.
func (u *Upgrader) DeleteInstaller(ctx context.Context, id string) error {
	_, err := u.send(ctx, http.MethodDelete, pathInstallers+"/"+id, "", nil, nil, -1)
	if errors.Is(err, ErrNotSupported) {
		return nil
	}
	return err
}

// UploadResult is the answer to an upload.
type UploadResult struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// UploadInstaller streams a .zip to the device's installer repository. body is read once from the
// start; size is sent as Content-Length (the documented "-T" form for files over 2 GiB).
func (u *Upgrader) UploadInstaller(ctx context.Context, name string, body io.Reader, size int64) (UploadResult, error) {
	if !installerFileRe.MatchString(name) {
		return UploadResult{}, ErrInstallerName
	}
	q := url.Values{"file_name": {name}}
	b, err := u.send(ctx, http.MethodPost, pathUploadInstall, "application/octet-stream", q, body, size)
	if err != nil {
		return UploadResult{}, err
	}
	var r UploadResult
	var d struct {
		ID  str `json:"id"`
		URL str `json:"url"`
	}
	if err := decodeTolerant(b, &d); err != nil {
		return r, err
	}
	r.ID, r.URL = d.ID.trimmed(), d.URL.trimmed()
	if r.ID == "" {
		return r, fmt.Errorf("%w: the upload answer has no id", ErrDecode)
	}
	return r, nil
}

// StartInstall starts the installation of an uploaded installer and returns the progress URL.
// osUpdate sets os_update (documented for appliances only).
func (u *Upgrader) StartInstall(ctx context.Context, in Installer, osUpdate bool) (string, error) {
	body := map[string]json.RawMessage{}
	for k, v := range in.Raw {
		body[k] = v
	}
	body["startInstall"] = json.RawMessage("true")
	body["os_update"] = json.RawMessage(fmt.Sprint(osUpdate))
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	b, err := u.send(ctx, http.MethodPut, pathInstallers+"/"+in.ID, "application/json", nil, bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", err
	}
	var d struct {
		FollowURL str `json:"follow_url"`
	}
	if err := decodeTolerant(b, &d); err != nil {
		return "", err
	}
	return d.FollowURL.trimmed(), nil
}

// InstallStep is one line of the installer's progress.
type InstallStep struct {
	Timestamp   string `json:"timestamp"`
	Info        string `json:"info"`
	EndProgress int    `json:"endProgress"`
}

// InstallStatus is one answer of the progress URL.
type InstallStatus struct {
	Steps []InstallStep
	// Next is the URL to read next ("" when the installer is done or the device stopped answering).
	Next string
	// ExitCode is nil while the installation runs; 0 is success.
	ExitCode         *int
	RemainingSeconds int
	Progress         int
}

// FollowStatus reads one progress answer. The URL must be https on the device's own host and the
// documented path (pass it through FollowURLFor first); no Authorization is sent (the documentation
// says none is needed).
func (u *Upgrader) FollowStatus(ctx context.Context, raw string) (InstallStatus, error) {
	if err := u.checkFollow(raw); err != nil {
		return InstallStatus{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return InstallStatus{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", u.c.cfg.UserAgent)
	res, err := u.follow.Do(req)
	if err != nil {
		return InstallStatus{}, classifyTransport(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return InstallStatus{}, classifyTransport(err)
	}
	if err := classifyStatus(followPath, res.StatusCode, b); err != nil {
		return InstallStatus{}, err
	}
	var d struct {
		StatusUpdates []struct {
			Timestamp   str `json:"timestamp"`
			Info        str `json:"info"`
			EndProgress num `json:"end_progress"`
		} `json:"status_updates"`
		FollowURL     str  `json:"follow_url"`
		ExitCode      *num `json:"exit_code"`
		RemainingTime num  `json:"remaining_time"`
	}
	if err := decodeTolerant(b, &d); err != nil {
		return InstallStatus{}, err
	}
	st := InstallStatus{Next: d.FollowURL.trimmed(), RemainingSeconds: int(d.RemainingTime.int64())}
	for _, s := range d.StatusUpdates {
		p := int(s.EndProgress.int64())
		st.Steps = append(st.Steps, InstallStep{Timestamp: s.Timestamp.trimmed(), Info: s.Info.trimmed(), EndProgress: p})
		if p > st.Progress {
			st.Progress = p
		}
	}
	if d.ExitCode != nil {
		c := int(d.ExitCode.int64())
		st.ExitCode = &c
	}
	return st, nil
}

func (u *Upgrader) checkFollow(raw string) error {
	pu, err := url.Parse(raw)
	if err != nil || pu.Scheme != "https" || pu.User != nil || pu.Path != followPath {
		return ErrFollowURL
	}
	if !strings.EqualFold(pu.Hostname(), u.c.cfg.Host) {
		return ErrFollowURL
	}
	return nil
}

// FollowURLFor turns the progress URL the device gave into one on the device's own address: the
// documentation's example has the literal host "ip", so a device may answer with a host the monitor
// cannot resolve. Only the port, path and query are kept.
func (u *Upgrader) FollowURLFor(raw string) (string, error) {
	pu, err := url.Parse(raw)
	if err != nil || pu.Path != followPath || (pu.Scheme != "https" && pu.Scheme != "") {
		return "", ErrFollowURL
	}
	port := pu.Port()
	if port == "" {
		port = "8444"
	}
	if h := pu.Hostname(); h != "" && h != "ip" && !strings.EqualFold(h, u.c.cfg.Host) {
		return "", ErrFollowURL
	}
	out := url.URL{Scheme: "https", Host: net.JoinHostPort(u.c.cfg.Host, port), Path: followPath, RawQuery: pu.RawQuery}
	return out.String(), nil
}

// send performs one request from the allow-list with an optional streamed body. It logs in again
// once on a 401 only when the body can be replayed (nil or a bytes.Reader); it never retries otherwise.
func (u *Upgrader) send(ctx context.Context, method, path, contentType string, q url.Values, body io.Reader, size int64) ([]byte, error) {
	if !upgradePermitted(method, path) {
		return nil, fmt.Errorf("%w: %s %s", ErrMethodNotAllowed, method, path)
	}
	c := u.c
	target := c.base + path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	replayable := body == nil
	if br, ok := body.(*bytes.Reader); ok {
		replayable = true
		defer func() { _, _ = br.Seek(0, io.SeekStart) }()
	}
	reloggedIn := false
	for {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, err
		}
		h, err := c.authHeader(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return nil, err
		}
		if size >= 0 && body != nil {
			req.ContentLength = size
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.cfg.UserAgent)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if h != "" {
			req.Header.Set("Authorization", h)
		}
		hc := c.http
		if method == http.MethodPost {
			hc = u.long
		}
		res, err := hc.Do(req)
		if err != nil {
			return nil, classifyTransport(err)
		}
		b, rerr := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		_ = res.Body.Close()
		if rerr != nil {
			return nil, classifyTransport(rerr)
		}
		serr := classifyStatus(path, res.StatusCode, b)
		if serr == nil {
			return b, nil
		}
		if errors.Is(serr, ErrAuth) && !reloggedIn && replayable {
			reloggedIn = true
			c.invalidate(h)
			if br, ok := body.(*bytes.Reader); ok {
				_, _ = br.Seek(0, io.SeekStart)
			}
			continue
		}
		return nil, serr
	}
}
