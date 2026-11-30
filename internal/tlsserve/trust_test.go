package tlsserve

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func trustMux(t *testing.T) (*Manager, *http.ServeMux) {
	t.Helper()
	m, err := New(Config{Mode: ModeAuto, Dir: t.TempDir(), Hosts: []string{"192.0.2.105"}, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Mount(mux, m)
	return m, mux
}

func fetch(mux http.Handler, path, host string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "http://"+host+path, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestCADownloads(t *testing.T) {
	m, mux := trustMux(t)
	pemBytes, der, ok := m.CA()
	if !ok {
		t.Fatal("no CA")
	}

	rec := fetch(mux, "/tls/ca.crt", "192.0.2.105:8080")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/x-x509-ca-cert" {
		t.Fatalf("ca.crt: %d %v", rec.Code, rec.Header())
	}
	blk, _ := pem.Decode(rec.Body.Bytes())
	if blk == nil || blk.Type != "CERTIFICATE" || !bytes.Equal(blk.Bytes, der) || !bytes.Equal(rec.Body.Bytes(), pemBytes) {
		t.Fatal("ca.crt is not the CA in PEM form")
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "vdcm-monitor-ca.crt") {
		t.Errorf("Content-Disposition %q", cd)
	}

	rec = fetch(mux, "/tls/ca.cer", "192.0.2.105:8080")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/x-x509-ca-cert" || !bytes.Equal(rec.Body.Bytes(), der) {
		t.Fatalf("ca.cer: %d %v", rec.Code, rec.Header())
	}
	cert, err := x509.ParseCertificate(rec.Body.Bytes())
	if err != nil || !cert.IsCA {
		t.Fatalf("ca.cer is not a DER CA certificate: %v", err)
	}
	if strings.Contains(string(pemBytes), "PRIVATE") || bytes.Contains(rec.Body.Bytes(), []byte("PRIVATE")) {
		t.Fatal("the download must never contain a key")
	}

	// Only GET (and HEAD).
	req := httptest.NewRequest("POST", "/tls/ca.crt", nil)
	post := httptest.NewRecorder()
	mux.ServeHTTP(post, req)
	if post.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", post.Code)
	}
}

func TestMobileConfigIsAValidProfileOfTheCA(t *testing.T) {
	m, mux := trustMux(t)
	_, der, _ := m.CA()
	rec := fetch(mux, "/tls/ca.mobileconfig", "192.0.2.105:8080")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/x-apple-aspen-config" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	body := rec.Body.Bytes()
	// Well-formed XML plist.
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = true
	var tokens []string
	var data string
	var last string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not well-formed XML: %v", err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			last = e.Name.Local
		case xml.CharData:
			s := strings.TrimSpace(string(e))
			if s == "" {
				continue
			}
			tokens = append(tokens, last+"="+s)
			if last == "data" {
				data = strings.Join(strings.Fields(s), "")
			}
		}
	}
	joined := strings.Join(tokens, "\n")
	for _, want := range []string{"string=com.apple.security.root", "string=Configuration", "integer=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("profile lacks %q:\n%s", want, joined)
		}
	}
	got, err := base64.StdEncoding.DecodeString(data)
	if err != nil || !bytes.Equal(got, der) {
		t.Fatalf("the payload is not the CA certificate: %v", err)
	}
	// UUIDs are stable and well-formed, and two payloads do not share one.
	again := fetch(mux, "/tls/ca.mobileconfig", "192.0.2.105:8080").Body.Bytes()
	if !bytes.Equal(body, again) {
		t.Error("the profile is not deterministic: a reinstall would not replace the old one")
	}
	if u := uuidFrom("a"); len(u) != 36 || u[14] != '5' || u == uuidFrom("b") {
		t.Errorf("uuid %q", u)
	}
	// The host name goes into the description, escaped.
	if p := MobileConfig(der, "CA <x>", `a"&<b`); !bytes.Contains(p, []byte("CA &lt;x&gt;")) || bytes.Contains(p, []byte(`a"&<b`)) {
		t.Error("values must be XML-escaped")
	}
}

func TestTrustPage(t *testing.T) {
	m, mux := trustMux(t)
	info := m.Info()
	for _, path := range []string{"/tls", "/tls/"} {
		rec := fetch(mux, path, "192.0.2.105:8080")
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %v", path, rec.Code, rec.Header())
		}
		page := rec.Body.String()
		for _, want := range []string{
			info.CAFingerprint, // verifiable out of band
			"192.0.2.105",      // the server's names
			"/tls/ca.crt", "/tls/ca.cer", "/tls/ca.mobileconfig",
			"security add-trusted-cert", "certutil -addstore", "update-ca-certificates", "update-ca-trust",
			"security.enterprise_roots.enabled", "Certificate Trust Settings", "Install a certificate", "certmgr.msc",
			"openssl x509 -in ca.crt -noout -fingerprint -sha256",
			"http://192.0.2.105:8080/tls", // the plain path that works before anything is trusted
		} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: page lacks %q", path, want)
			}
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") || strings.Contains(page, "<script") {
			t.Errorf("the page runs no script; CSP %q", csp)
		}
		if strings.Contains(page, "PRIVATE KEY") {
			t.Error("a key on the page")
		}
	}
	// A hostile Host header cannot inject markup.
	rec := fetch(mux, "/tls", "x\"><script>alert(1)</script>")
	if strings.Contains(rec.Body.String(), "<script>alert") {
		t.Error("Host header injection")
	}
}

func TestNothingIsMountedOutsideAutoMode(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, nil)
	f := newFilePair(t)
	m, err := New(Config{Mode: ModeFile, CertFile: f.cert, KeyFile: f.key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	Mount(mux, m)
	for _, p := range []string{"/tls", "/tls/ca.crt"} {
		if rec := fetch(mux, p, "h"); rec.Code != http.StatusNotFound {
			t.Errorf("%s in file mode: %d", p, rec.Code)
		}
	}
	if _, _, ok := m.CA(); ok {
		t.Error("file mode has no CA of its own")
	}
}
