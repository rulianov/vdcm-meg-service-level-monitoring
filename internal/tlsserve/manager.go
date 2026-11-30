package tlsserve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Mode is how the monitor gets its server certificate.
type Mode string

const (
	ModeOff  Mode = "off"  // plain HTTP (behind a proxy, or an SSH tunnel)
	ModeAuto Mode = "auto" // a private CA and a server certificate generated and renewed here
	ModeFile Mode = "file" // a certificate and key the operator supplies
)

// Default intervals.
const (
	// CheckEvery is how often auto mode looks at the certificate: renewal and address changes follow within hours.
	CheckEvery = 6 * time.Hour
	// DefaultReloadEvery is how often file mode looks at the files for a replaced certificate.
	DefaultReloadEvery = time.Minute
)

// Config configures a Manager.
type Config struct {
	Mode        Mode
	Dir         string   // auto: the directory of the CA and the server certificate
	Hosts       []string // auto: explicit IP addresses and DNS names
	Detect      bool     // auto: add the machine's own addresses and host name
	CertFile    string   // file
	KeyFile     string   // file
	ReloadEvery time.Duration
	Log         *slog.Logger
	Now         func() time.Time
	Detector    Detector
	// CheckEvery overrides the auto-mode check interval (tests).
	CheckEvery time.Duration
}

// Info is a snapshot for the trust page and the log. It holds no secret.
type Info struct {
	Mode          Mode
	Names         []string
	CAFingerprint string // auto only
	CASubject     string
	CANotAfter    time.Time
	LeafFinger    string
	LeafSubject   string
	LeafNotBefore time.Time
	LeafNotAfter  time.Time
	LeafIssuer    string
	CAFile        string
	Detected      bool
}

type state struct {
	cert tls.Certificate
	leaf *x509.Certificate
	mat  *Material // auto only
}

// Manager serves the current certificate to TLS handshakes and keeps it fresh.
type Manager struct {
	cfg Config
	log *slog.Logger
	cur atomic.Pointer[state]

	mu       sync.Mutex // serialises reloads
	reload   chan struct{}
	statSig  string // file mode: size+mtime of the pair last loaded (or last failed)
	lastFail string // file mode: the last reload error logged, so a bad file is not logged every minute
}

// New loads (file) or creates (auto) the certificate and fails when that is impossible, so a bad configuration
// stops the start instead of serving nothing.
func New(cfg Config) (*Manager, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ReloadEvery <= 0 {
		cfg.ReloadEvery = DefaultReloadEvery
	}
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = CheckEvery
	}
	m := &Manager{cfg: cfg, log: cfg.Log, reload: make(chan struct{}, 1)}
	switch cfg.Mode {
	case ModeAuto:
		if err := m.reconcileAuto(); err != nil {
			return nil, fmt.Errorf("tls auto: %w", err)
		}
	case ModeFile:
		if cfg.CertFile == "" || cfg.KeyFile == "" {
			return nil, fmt.Errorf("tls file: VDCM_MON_TLS_CERT_FILE and VDCM_MON_TLS_KEY_FILE are required")
		}
		if err := m.loadFile(); err != nil {
			return nil, fmt.Errorf("tls file: %w", err)
		}
	default:
		return nil, fmt.Errorf("tls mode %q is not auto or file", cfg.Mode)
	}
	return m, nil
}

// Mode returns the manager's mode.
func (m *Manager) Mode() Mode { return m.cfg.Mode }

// TLSConfig is the server configuration: TLS 1.2 minimum (1.3 preferred by Go), AEAD ciphers with forward secrecy
// only, HTTP/2 and HTTP/1.1 by ALPN, and the certificate looked up on each handshake so a renewal needs no restart.
// There is no SNI-based selection: the certificate lists every name.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// TLS 1.3 suites are not configurable (all are AEAD). For TLS 1.2: ECDHE with AES-GCM or ChaCha20 only: no CBC,
		// no static RSA key exchange, no 3DES or RC4. Every browser from 2016 on, and Android 5+, iOS 9+, supports at
		// least one of them. Both ECDSA and RSA variants, so an operator-supplied RSA certificate works in file mode.
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		},
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return &m.cur.Load().cert, nil
		},
	}
}

// Info reports the current certificate.
func (m *Manager) Info() Info {
	s := m.cur.Load()
	info := Info{Mode: m.cfg.Mode, Detected: m.cfg.Detect}
	if s == nil {
		return info
	}
	info.Names = certNames(s.leaf).List()
	info.LeafFinger = Fingerprint(s.leaf.Raw)
	info.LeafSubject = s.leaf.Subject.CommonName
	info.LeafNotBefore, info.LeafNotAfter = s.leaf.NotBefore, s.leaf.NotAfter
	info.LeafIssuer = s.leaf.Issuer.CommonName
	if s.mat != nil {
		info.CAFingerprint = Fingerprint(s.mat.CA.Raw)
		info.CASubject = s.mat.CA.Subject.CommonName
		info.CANotAfter = s.mat.CA.NotAfter
		info.CAFile = m.cfg.Dir + "/" + CAFile
	}
	return info
}

// CA returns the CA certificate as PEM and DER; ok is false outside auto mode.
func (m *Manager) CA() (pemBytes, der []byte, ok bool) {
	s := m.cur.Load()
	if s == nil || s.mat == nil {
		return nil, nil, false
	}
	return s.mat.CAPEM, s.mat.CA.Raw, true
}

// LogStartup writes what an operator needs to find and verify the certificate. Never a private key.
func (m *Manager) LogStartup() {
	info := m.Info()
	switch info.Mode {
	case ModeAuto:
		m.log.Info("tls: serving HTTPS with a generated certificate",
			"ca_sha256", info.CAFingerprint, "ca", info.CASubject, "ca_file", info.CAFile,
			"ca_expires", info.CANotAfter.UTC().Format(time.DateOnly),
			"names", info.Names, "server_expires", info.LeafNotAfter.UTC().Format(time.DateOnly))
		if left := info.CANotAfter.Sub(m.cfg.Now()); left < CAWarnBefore {
			m.log.Warn("tls: the certificate authority expires soon; a new one will be created and must be trusted again",
				"ca_expires", info.CANotAfter.UTC().Format(time.DateOnly))
		}
	case ModeFile:
		m.log.Info("tls: serving HTTPS with the supplied certificate", "subject", info.LeafSubject, "issuer", info.LeafIssuer,
			"sha256", info.LeafFinger, "names", info.Names, "expires", info.LeafNotAfter.UTC().Format(time.DateOnly))
		if left := info.LeafNotAfter.Sub(m.cfg.Now()); left < 14*24*time.Hour {
			m.log.Warn("tls: the supplied certificate expires within 14 days or has expired", "expires", info.LeafNotAfter.UTC().Format(time.DateOnly))
		}
	}
}

// Reload checks the certificate now (SIGHUP): auto mode re-reads the directory and the addresses, file mode
// re-reads the files. It returns at once; the work is done by Run.
func (m *Manager) Reload() {
	select {
	case m.reload <- struct{}{}:
	default:
	}
}

// Run keeps the certificate fresh until ctx ends: auto mode every CheckEvery, file mode every ReloadEvery (a
// stat of both files), and either way on Reload.
func (m *Manager) Run(ctx context.Context) {
	every := m.cfg.CheckEvery
	if m.cfg.Mode == ModeFile {
		every = m.cfg.ReloadEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		force := false
		select {
		case <-ctx.Done():
			return
		case <-m.reload:
			force = true
		case <-t.C:
		}
		m.refresh(force)
	}
}

// refresh is one pass of Run, separated so that tests can call it.
func (m *Manager) refresh(force bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch m.cfg.Mode {
	case ModeAuto:
		if err := m.reconcileAuto(); err != nil {
			m.log.Error("tls: renewing the certificate failed; the previous one stays in use", "error", err.Error())
		}
	case ModeFile:
		if !force && m.statSig == m.signature() {
			return
		}
		if err := m.loadFile(); err != nil {
			if err.Error() != m.lastFail {
				m.lastFail = err.Error()
				m.log.Error("tls: the supplied certificate could not be reloaded; the previous one stays in use", "error", err.Error())
			}
			return
		}
		m.lastFail = ""
		m.LogStartup()
	}
}

func (m *Manager) reconcileAuto() error {
	mat, err := Ensure(Options{Dir: m.cfg.Dir, Hosts: m.cfg.Hosts, Detect: m.cfg.Detect, Detector: m.cfg.Detector, Now: m.cfg.Now})
	if err != nil {
		return err
	}
	first := m.cur.Load() == nil
	m.cur.Store(&state{cert: mat.Leaf, leaf: mat.LeafCert, mat: mat})
	for _, e := range mat.Events {
		if mat.CAReplaced && !first {
			m.log.Warn("tls: " + e)
		} else {
			m.log.Info("tls: " + e)
		}
	}
	return nil
}

// signature identifies the state of the certificate and key files; a replaced file changes it.
func (m *Manager) signature() string {
	sig := ""
	for _, p := range []string{m.cfg.CertFile, m.cfg.KeyFile} {
		st, err := os.Stat(p)
		if err != nil {
			sig += "missing;"
			continue
		}
		sig += fmt.Sprintf("%d:%d;", st.Size(), st.ModTime().UnixNano())
	}
	return sig
}

func (m *Manager) loadFile() error {
	sig := m.signature()
	pair, err := tls.LoadX509KeyPair(m.cfg.CertFile, m.cfg.KeyFile)
	m.statSig = sig // also after a failure: a bad file is retried only when it changes (or on SIGHUP)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	pair.Leaf = leaf
	if now := m.cfg.Now(); now.After(leaf.NotAfter) {
		// Serving an expired certificate is still better than not serving: the browser says why.
		m.log.Warn("tls: the supplied certificate has expired", "expired", leaf.NotAfter.UTC().Format(time.DateOnly))
	}
	m.cur.Store(&state{cert: pair, leaf: leaf})
	return nil
}
