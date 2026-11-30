package tlsserve

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

func fixed(t time.Time) func() time.Time { return func() time.Time { return t } }

func opts(dir string, now time.Time, hosts ...string) Options {
	return Options{Dir: dir, Hosts: hosts, Now: fixed(now)}
}

func mustEnsure(t *testing.T, o Options) *Material {
	t.Helper()
	m, err := Ensure(o)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readCert(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "CERTIFICATE" {
		t.Fatalf("%s is not a PEM certificate", path)
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEnsureIssuesACertificateBrowsersAccept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	m := mustEnsure(t, opts(dir, t0, "192.0.2.105", "monitor.example.net", "fd00::5", "192.168.1.10"))
	ca, leaf := readCert(t, filepath.Join(dir, CAFile)), readCert(t, filepath.Join(dir, LeafFile))

	// SubjectAltName: every address and name asked for, plus the loopback names, always.
	var ips []string
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	for _, want := range []string{"192.0.2.105", "192.168.1.10", "fd00::5", "127.0.0.1", "::1"} {
		if !contains(ips, want) {
			t.Errorf("SAN IPs %v lack %s", ips, want)
		}
	}
	for _, want := range []string{"monitor.example.net", "localhost"} {
		if !contains(leaf.DNSNames, want) {
			t.Errorf("SAN DNS names %v lack %s", leaf.DNSNames, want)
		}
	}
	if len(leaf.EmailAddresses)+len(leaf.URIs) != 0 {
		t.Error("only DNS and IP names")
	}

	// Leaf: server authentication only, digital signature, not a CA, ECDSA P-256 with SHA-256.
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Errorf("EKU %v", leaf.ExtKeyUsage)
	}
	if leaf.KeyUsage != x509.KeyUsageDigitalSignature {
		t.Errorf("key usage %v", leaf.KeyUsage)
	}
	if leaf.IsCA || !leaf.BasicConstraintsValid {
		t.Errorf("basicConstraints CA=%v valid=%v: want an explicit CA:FALSE", leaf.IsCA, leaf.BasicConstraintsValid)
	}
	if leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 || leaf.PublicKeyAlgorithm != x509.ECDSA {
		t.Errorf("algorithms %v %v", leaf.SignatureAlgorithm, leaf.PublicKeyAlgorithm)
	}
	if pk, ok := leaf.PublicKey.(*ecdsa.PublicKey); !ok || pk.Curve != elliptic.P256() {
		t.Errorf("leaf key %T", leaf.PublicKey)
	}
	if d := leaf.NotAfter.Sub(leaf.NotBefore); d > 397*24*time.Hour {
		t.Errorf("leaf valid %v, over the 397 day limit", d)
	}
	if leaf.NotBefore.After(t0) || leaf.NotAfter.Before(t0.Add(300*24*time.Hour)) {
		t.Errorf("validity %v..%v", leaf.NotBefore, leaf.NotAfter)
	}
	if leaf.Version != 3 {
		t.Errorf("version %d", leaf.Version)
	}

	// CA: a proper CA that can sign leaves and nothing below them.
	if !ca.IsCA || !ca.BasicConstraintsValid || ca.MaxPathLen != 0 || !ca.MaxPathLenZero {
		t.Errorf("CA constraints: CA=%v pathlen=%d zero=%v", ca.IsCA, ca.MaxPathLen, ca.MaxPathLenZero)
	}
	if ca.KeyUsage&x509.KeyUsageCertSign == 0 || ca.KeyUsage&x509.KeyUsageDigitalSignature != 0 {
		t.Errorf("CA key usage %v", ca.KeyUsage)
	}
	if len(ca.SubjectKeyId) == 0 || !bytes.Equal(leaf.AuthorityKeyId, ca.SubjectKeyId) {
		t.Error("the leaf must name its issuer by key id")
	}
	if !strings.HasPrefix(ca.Subject.CommonName, "vDCM Monitor Local CA ") {
		t.Errorf("CA name %q", ca.Subject.CommonName)
	}
	if ca.NotAfter.Sub(ca.NotBefore) < 9*365*24*time.Hour {
		t.Error("the CA is long-lived")
	}
	if ca.Subject.String() == leaf.Subject.String() || leaf.Issuer.String() != ca.Subject.String() {
		t.Error("issuer and subject names")
	}
	if ca.SerialNumber.Sign() <= 0 || leaf.SerialNumber.Sign() <= 0 || ca.SerialNumber.Cmp(leaf.SerialNumber) == 0 {
		t.Error("serial numbers must be positive and distinct")
	}
	if leaf.SerialNumber.BitLen() < 64 {
		t.Errorf("serial of %d bits is not random enough", leaf.SerialNumber.BitLen())
	}

	// The chain verifies with each address and name, as a browser checks it, and not for others.
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, host := range append(ips, leaf.DNSNames...) {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: host, CurrentTime: t0, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			t.Errorf("Verify for %s: %v", host, err)
		}
		if err := leaf.VerifyHostname(host); err != nil {
			t.Errorf("VerifyHostname %s: %v", host, err)
		}
	}
	for _, other := range []string{"192.0.2.106", "evil.example.com", "other.example.net"} {
		if leaf.VerifyHostname(other) == nil {
			t.Errorf("certificate also valid for %s", other)
		}
	}
	// The CA alone is not a server certificate for anything the leaf is not: it has no names.
	if len(ca.DNSNames)+len(ca.IPAddresses) != 0 {
		t.Error("the CA lists no names")
	}

	// Files: private keys 0600 and never in the certificate files; the directory is private.
	for _, f := range []string{CAKeyFile, LeafKeyFile} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st, err)
		}
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v", st.Mode().Perm())
	}
	for _, f := range []string{CAFile, LeafFile} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		if bytes.Contains(b, []byte("PRIVATE KEY")) {
			t.Errorf("%s holds a private key", f)
		}
	}
	if len(m.Events) != 2 {
		t.Errorf("events %v", m.Events)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 4 {
		t.Errorf("leftover temporary files: %v", entries)
	}
}

func TestEnsureReusesAGoodCertificate(t *testing.T) {
	dir := t.TempDir()
	a := mustEnsure(t, opts(dir, t0, "192.0.2.105"))
	before := fileBytes(t, dir)
	b := mustEnsure(t, opts(dir, t0.Add(48*time.Hour), "192.0.2.105"))
	if len(b.Events) != 0 || b.CAReplaced {
		t.Fatalf("a second call changed something: %v", b.Events)
	}
	if !bytes.Equal(a.Leaf.Certificate[0], b.Leaf.Certificate[0]) || !bytes.Equal(a.CA.Raw, b.CA.Raw) {
		t.Fatal("certificates differ")
	}
	if after := fileBytes(t, dir); fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatal("files were rewritten")
	}
	// The order of the host list does not matter.
	mustEnsure(t, opts(dir, t0, "192.0.2.105", "192.0.2.105", " localhost "))
}

func TestEnsureRenewsWhenTheNamesChange(t *testing.T) {
	dir := t.TempDir()
	first := mustEnsure(t, opts(dir, t0, "192.0.2.105"))

	added := mustEnsure(t, opts(dir, t0, "192.0.2.105", "192.0.2.106", "monitor.example.net"))
	if added.CAReplaced || !bytes.Equal(first.CA.Raw, added.CA.Raw) {
		t.Fatal("a new address must keep the CA, or every client would have to trust again")
	}
	if len(added.Events) != 1 || !strings.Contains(added.Events[0], "+192.0.2.106") || !strings.Contains(added.Events[0], "+monitor.example.net") {
		t.Fatalf("events %v", added.Events)
	}
	if added.LeafCert.SerialNumber.Cmp(first.LeafCert.SerialNumber) == 0 {
		t.Fatal("a re-issued certificate needs a new serial number")
	}
	if err := added.LeafCert.VerifyHostname("192.0.2.106"); err != nil {
		t.Fatal(err)
	}

	removed := mustEnsure(t, opts(dir, t0, "192.0.2.106"))
	if len(removed.Events) != 1 || !strings.Contains(removed.Events[0], "-192.0.2.105") {
		t.Fatalf("events %v", removed.Events)
	}
	if removed.LeafCert.VerifyHostname("192.0.2.105") == nil {
		t.Fatal("the old address is still in the certificate")
	}
	// The leaf chains to the original CA throughout.
	roots := x509.NewCertPool()
	roots.AddCert(first.CA)
	if _, err := removed.LeafCert.Verify(x509.VerifyOptions{Roots: roots, DNSName: "192.0.2.106", CurrentTime: t0}); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureRenewsNearExpiryButKeepsTheCA(t *testing.T) {
	dir := t.TempDir()
	first := mustEnsure(t, opts(dir, t0, "192.0.2.105"))
	if m := mustEnsure(t, opts(dir, t0.Add(320*24*time.Hour), "192.0.2.105")); len(m.Events) != 0 {
		t.Fatalf("renewed too early: %v", m.Events)
	}
	late := t0.Add(340 * 24 * time.Hour) // 25 days left of 366
	m := mustEnsure(t, opts(dir, late, "192.0.2.105"))
	if len(m.Events) != 1 || !strings.Contains(m.Events[0], "30 days") {
		t.Fatalf("events %v", m.Events)
	}
	if m.CAReplaced || !bytes.Equal(m.CA.Raw, first.CA.Raw) {
		t.Fatal("renewal must keep the CA")
	}
	if !m.LeafCert.NotAfter.After(late.Add(300 * 24 * time.Hour)) {
		t.Fatalf("renewed certificate ends %v", m.LeafCert.NotAfter)
	}
	// An expired certificate is replaced as well.
	m = mustEnsure(t, opts(dir, late.Add(500*24*time.Hour), "192.0.2.105"))
	if len(m.Events) != 1 {
		t.Fatalf("events %v", m.Events)
	}
}

func TestEnsureReplacesAnExpiringOrBrokenCA(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, dir string) time.Time{
		"expiring": func(t *testing.T, dir string) time.Time { return t0.Add(CAValidity - 10*24*time.Hour) },
		"key missing": func(t *testing.T, dir string) time.Time {
			_ = os.Remove(filepath.Join(dir, CAKeyFile))
			return t0
		},
		"certificate corrupt": func(t *testing.T, dir string) time.Time {
			_ = os.WriteFile(filepath.Join(dir, CAFile), []byte("not pem"), 0o644)
			return t0
		},
		"key of another CA": func(t *testing.T, dir string) time.Time {
			other := t.TempDir()
			mustEnsure(t, opts(other, t0))
			b, _ := os.ReadFile(filepath.Join(other, CAKeyFile))
			_ = os.WriteFile(filepath.Join(dir, CAKeyFile), b, 0o600)
			return t0
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			first := mustEnsure(t, opts(dir, t0, "192.0.2.105"))
			now := damage(t, dir)
			m := mustEnsure(t, opts(dir, now, "192.0.2.105"))
			if !m.CAReplaced || bytes.Equal(m.CA.Raw, first.CA.Raw) {
				t.Fatal("the CA was not replaced")
			}
			if !strings.Contains(strings.Join(m.Events, ";"), "must trust the new one") {
				t.Fatalf("the log must say that clients need the new CA: %v", m.Events)
			}
			roots := x509.NewCertPool()
			roots.AddCert(m.CA)
			if _, err := m.LeafCert.Verify(x509.VerifyOptions{Roots: roots, DNSName: "192.0.2.105", CurrentTime: now}); err != nil {
				t.Fatalf("the new leaf does not chain to the new CA: %v", err)
			}
			if Fingerprint(m.CA.Raw) == Fingerprint(first.CA.Raw) {
				t.Fatal("same fingerprint")
			}
		})
	}
}

func TestEnsureReissuesALeafOfAnotherCA(t *testing.T) {
	dir := t.TempDir()
	mustEnsure(t, opts(dir, t0, "192.0.2.105"))
	other := t.TempDir()
	mustEnsure(t, opts(other, t0, "192.0.2.105"))
	for _, f := range []string{LeafFile, LeafKeyFile} { // a leaf and key from some other installation
		b, _ := os.ReadFile(filepath.Join(other, f))
		_ = os.WriteFile(filepath.Join(dir, f), b, 0o600)
	}
	m := mustEnsure(t, opts(dir, t0, "192.0.2.105"))
	if len(m.Events) != 1 || !strings.Contains(m.Events[0], "not signed by the current CA") {
		t.Fatalf("events %v", m.Events)
	}
	// A mismatched cert and key are replaced as well.
	b, _ := os.ReadFile(filepath.Join(other, LeafKeyFile))
	_ = os.WriteFile(filepath.Join(dir, LeafKeyFile), b, 0o600)
	if m := mustEnsure(t, opts(dir, t0, "192.0.2.105")); len(m.Events) != 1 {
		t.Fatalf("events %v", m.Events)
	}
}

func TestEnsureErrors(t *testing.T) {
	if _, err := Ensure(Options{}); err == nil {
		t.Error("no directory")
	}
	if _, err := Ensure(opts(t.TempDir(), t0, "10.0.0.1:8080")); err == nil {
		t.Error("a host with a port")
	}
	file := filepath.Join(t.TempDir(), "afile")
	_ = os.WriteFile(file, nil, 0o600)
	if _, err := Ensure(opts(filepath.Join(file, "sub"), t0)); err == nil {
		t.Error("a directory that cannot be created")
	}
	if os.Geteuid() != 0 {
		ro := t.TempDir()
		_ = os.Chmod(ro, 0o500)
		defer os.Chmod(ro, 0o700)
		_, err := Ensure(opts(filepath.Join(ro, "tls"), t0))
		if err == nil || !strings.Contains(err.Error(), "10001") {
			t.Errorf("a read-only parent must be reported with the uid hint: %v", err)
		}
	}
}

func TestSerialsAreRandomAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		s, err := randomSerial()
		if err != nil || s.Sign() <= 0 || s.BitLen() > 127 {
			t.Fatal(s, err)
		}
		if seen[s.String()] {
			t.Fatal("duplicate serial")
		}
		seen[s.String()] = true
	}
}

func TestFingerprintFormat(t *testing.T) {
	der := []byte("anything")
	sum := sha256.Sum256(der)
	got := Fingerprint(der)
	if len(got) != 32*3-1 || got != strings.ToUpper(got) || strings.Count(got, ":") != 31 {
		t.Fatalf("%q", got)
	}
	if strings.ReplaceAll(got, ":", "") != strings.ToUpper(fmt.Sprintf("%x", sum)) {
		t.Fatal("not the SHA-256")
	}
}

func fileBytes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = string(b)
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
