//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/tlsserve"
)

// With TLS on and a real database: sign-in over HTTPS sets a Secure session cookie, the CSRF and Origin checks accept
// the https origin, a state-changing request works, the live channel works over wss, a cross-site origin is still
// refused, and sign-in over plain HTTP on the HTTPS port is refused.
func TestSignInAndLiveChannelOverTLS(t *testing.T) {
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	password := "Tls-" + hex.EncodeToString(raw) // a throw-away value for the scratch database

	cfg := config.Default()
	cfg.Roles = []config.Role{config.RoleAPI}
	cfg.DatabaseURL, cfg.AutoMigrate = dsn, true
	cfg.BootstrapAdminUser, cfg.BootstrapAdminPassword = "tls-admin", password
	cfg.TLSMode, cfg.TLSDir, cfg.TLSHosts, cfg.TLSDetect = "auto", filepath.Join(t.TempDir(), "tls"), []string{"192.0.2.105"}, "false"
	port, _, stop := startServer(t, cfg)
	defer stop()
	base := "https://127.0.0.1:" + port
	origin := base

	roots := poolFromFile(t, filepath.Join(cfg.TLSDir, tlsserve.CAFile))
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar, Timeout: 10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true},
	}
	do := func(method, path string, body any, hdr map[string]string) (*http.Response, []byte) {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, base+path, rd)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp, buf.Bytes()
	}

	// Sign in the way a browser does: with an https Origin.
	resp, body := do("POST", "/api/v1/auth/login", map[string]string{"username": "tls-admin", "password": password}, map[string]string{"Origin": origin, "Sec-Fetch-Site": "same-origin"})
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d %s", resp.StatusCode, body)
	}
	var sess struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(body, &sess)
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.DefaultCookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatalf("session cookie over TLS: %+v", cookie)
	}
	if sess.CSRFToken == "" {
		t.Fatal("no CSRF token")
	}
	if resp.Header.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS with a generated certificate")
	}

	// A state-changing request with the CSRF token and the https origin passes; with another origin it does not.
	prefs := map[string]any{"theme": "dark"}
	resp, body = do("PATCH", "/api/v1/auth/session/preferences", prefs, map[string]string{"Origin": origin, "X-CSRF-Token": sess.CSRFToken})
	if resp.StatusCode >= 400 {
		t.Fatalf("PATCH with the https origin: %d %s", resp.StatusCode, body)
	}
	resp, _ = do("PATCH", "/api/v1/auth/session/preferences", prefs, map[string]string{"Origin": "https://evil.example", "X-CSRF-Token": sess.CSRFToken})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin PATCH: %d", resp.StatusCode)
	}

	// The live channel over wss with the same session.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "wss://127.0.0.1:"+port+"/api/v1/ws", &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": {origin}, "Cookie": {cookie.Name + "=" + cookie.Value}},
	})
	if err != nil {
		t.Fatalf("wss: %v", err)
	}
	_, msg, err := ws.Read(ctx)
	if err != nil || !strings.Contains(string(msg), `"hello"`) {
		t.Fatalf("first frame over wss: %s %v", msg, err)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
	// A page on another site cannot open the socket with the user's cookie.
	_, hresp, err := websocket.Dial(ctx, "wss://127.0.0.1:"+port+"/api/v1/ws", &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Origin": {"https://evil.example"}, "Cookie": {cookie.Name + "=" + cookie.Value}},
	})
	if err == nil || hresp == nil || hresp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site wss: %v %v", err, hresp)
	}

	// Plain HTTP on the HTTPS port: a sign-in is refused, not served.
	plain := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	b, _ := json.Marshal(map[string]string{"username": "tls-admin", "password": "wrong"})
	pr, err := plain.Post("http://127.0.0.1:"+port+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	pr.Body.Close()
	if pr.StatusCode != http.StatusBadRequest || len(pr.Cookies()) != 0 {
		t.Fatalf("plain sign-in: %d", pr.StatusCode)
	}
}
