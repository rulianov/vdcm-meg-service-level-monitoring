package tlsserve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type filePair struct{ cert, key string }

// newFilePair writes a certificate and key the way an operator would supply them (a pair from some CA).
func newFilePair(t *testing.T, hosts ...string) filePair {
	t.Helper()
	src := t.TempDir()
	mustEnsure(t, Options{Dir: src, Hosts: hosts, Now: time.Now})
	out := t.TempDir()
	p := filePair{filepath.Join(out, "cert.pem"), filepath.Join(out, "key.pem")}
	copyFile(t, filepath.Join(src, LeafFile), p.cert, 0o644)
	copyFile(t, filepath.Join(src, LeafKeyFile), p.key, 0o600)
	return p
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, mode); err != nil {
		t.Fatal(err)
	}
}

func served(t *testing.T, m *Manager) *x509.Certificate {
	t.Helper()
	c, err := m.TLSConfig().GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestFileModeReloadsAReplacedCertificate(t *testing.T) {
	a := newFilePair(t, "10.1.1.1")
	m, err := New(Config{Mode: ModeFile, CertFile: a.cert, KeyFile: a.key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	first := served(t, m)
	if first.VerifyHostname("10.1.1.1") != nil {
		t.Fatal("not the supplied certificate")
	}

	// Nothing changed: nothing reloaded.
	m.refresh(false)
	if served(t, m).SerialNumber.Cmp(first.SerialNumber) != 0 {
		t.Fatal("reloaded without a change")
	}

	// A renewed pair is picked up without a restart.
	b := newFilePair(t, "10.2.2.2")
	copyFile(t, b.cert, a.cert, 0o644)
	copyFile(t, b.key, a.key, 0o600)
	future := time.Now().Add(time.Minute)
	_ = os.Chtimes(a.cert, future, future)
	m.refresh(false)
	second := served(t, m)
	if second.SerialNumber.Cmp(first.SerialNumber) == 0 || second.VerifyHostname("10.2.2.2") != nil {
		t.Fatal("the replaced certificate was not loaded")
	}

	// A half-written or mismatching pair keeps the old certificate serving.
	c := newFilePair(t, "10.3.3.3")
	copyFile(t, c.cert, a.cert, 0o644) // new certificate, old key
	_ = os.Chtimes(a.cert, future.Add(time.Minute), future.Add(time.Minute))
	m.refresh(false)
	if served(t, m).SerialNumber.Cmp(second.SerialNumber) != 0 {
		t.Fatal("a bad pair replaced a good one")
	}
	_ = os.WriteFile(a.cert, []byte("garbage"), 0o644)
	m.refresh(true)
	if served(t, m).SerialNumber.Cmp(second.SerialNumber) != 0 {
		t.Fatal("garbage replaced a good pair")
	}

	// Fixed, and SIGHUP (force) loads it although the stat did not change.
	copyFile(t, c.cert, a.cert, 0o644)
	copyFile(t, c.key, a.key, 0o600)
	m.refresh(true)
	if served(t, m).VerifyHostname("10.3.3.3") != nil {
		t.Fatal("the repaired pair was not loaded")
	}
}

func TestFileModeNeedsAPair(t *testing.T) {
	if _, err := New(Config{Mode: ModeFile, Log: slog.New(slog.DiscardHandler)}); err == nil {
		t.Error("no files")
	}
	if _, err := New(Config{Mode: ModeFile, CertFile: "/nonexistent.pem", KeyFile: "/nonexistent.key", Log: slog.New(slog.DiscardHandler)}); err == nil {
		t.Error("missing files")
	}
	if _, err := New(Config{Mode: "off"}); err == nil {
		t.Error("only auto and file build a manager")
	}
}

func TestFileModeAcceptsAnRSACertificate(t *testing.T) {
	// The cipher list has ECDHE-RSA suites so an operator's RSA certificate works. Exercised by the handshake in the
	// integration test of the binary; here the list itself is checked for both key types.
	m, _ := New(Config{Mode: ModeAuto, Dir: t.TempDir(), Log: slog.New(slog.DiscardHandler)})
	var ec, rsa int
	for _, c := range m.TLSConfig().CipherSuites {
		for _, s := range tls.CipherSuites() {
			if s.ID == c {
				if s.Insecure {
					t.Errorf("%s is insecure", s.Name)
				}
				if len(s.SupportedVersions) == 1 && s.SupportedVersions[0] == tls.VersionTLS13 {
					t.Errorf("%s is a TLS 1.3 suite", s.Name)
				}
			}
		}
		name := tls.CipherSuiteName(c)
		switch {
		case strings.Contains(name, "ECDSA"):
			ec++
		case strings.Contains(name, "RSA"):
			rsa++
		}
		if strings.Contains(name, "CBC") || strings.Contains(name, "3DES") || strings.Contains(name, "RC4") || !strings.Contains(name, "ECDHE") {
			t.Errorf("%s is not a modern AEAD suite with forward secrecy", name)
		}
	}
	if ec != 3 || rsa != 3 {
		t.Errorf("ecdsa %d rsa %d", ec, rsa)
	}
	if m.TLSConfig().MinVersion != tls.VersionTLS12 {
		t.Error("TLS 1.2 is the floor")
	}
}

func TestAutoModeFollowsAChangingAddress(t *testing.T) {
	var mu sync.Mutex
	addr := "10.0.0.1/24"
	det := Detector{
		Interfaces: func() ([]net.Addr, error) {
			mu.Lock()
			defer mu.Unlock()
			return []net.Addr{ipnet(addr)}, nil
		},
		Hostname: func() (string, error) { return "box", nil },
	}
	dir := t.TempDir()
	m, err := New(Config{Mode: ModeAuto, Dir: dir, Detect: true, Detector: det, CheckEvery: 20 * time.Millisecond, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	first := served(t, m)
	if first.VerifyHostname("10.0.0.1") != nil || first.VerifyHostname("box") != nil {
		t.Fatal("the detected address and host name are in the certificate")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }() // Run may be writing files: wait before the temporary directory is removed
	mu.Lock()
	addr = "10.0.0.2/24" // DHCP gave the host another address
	mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for served(t, m).VerifyHostname("10.0.0.2") != nil {
		if time.Now().After(deadline) {
			t.Fatal("the certificate did not follow the address change")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Same CA: clients that trust it keep trusting.
	roots := x509.NewCertPool()
	p, _, _ := m.CA()
	roots.AppendCertsFromPEM(p)
	if _, err := served(t, m).Verify(x509.VerifyOptions{Roots: roots, DNSName: "10.0.0.2"}); err != nil {
		t.Fatal(err)
	}
	if m.Info().CAFingerprint == "" || len(m.Info().Names) == 0 {
		t.Fatal("info")
	}
}

func TestAutoModeReloadOnDemand(t *testing.T) {
	m, err := New(Config{Mode: ModeAuto, Dir: t.TempDir(), Hosts: []string{"10.0.0.1"}, CheckEvery: time.Hour, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }() // Run may be writing files: wait before the temporary directory is removed
	m.cfg.Hosts = []string{"10.0.0.9"}  // what an edited setting plus SIGHUP amounts to
	m.Reload()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		ok := served(t, m).VerifyHostname("10.0.0.9") == nil
		m.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Reload did not re-issue the certificate")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
