// Package tlsserve lets the monitor serve HTTPS itself: a private certificate
// authority and a server certificate generated from the host's real addresses
// (mode auto), or a certificate and key the operator supplies (mode file);
// a listener that answers plain HTTP on the same port with a redirect; and the
// unauthenticated pages that hand the CA certificate to browsers.
//
// Design (docs/ARCHITECTURE.md, "TLS serving"): a small private CA (ECDSA
// P-256, ten years) signs a server certificate (ECDSA P-256, one year) that
// lists every IP address and host name browsers may use. The operator trusts
// the CA once; the server certificate is renewed and re-issued for a new
// address without anyone touching a client again.
package tlsserve

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// File names inside the TLS directory.
const (
	CAFile      = "ca.crt"
	CAKeyFile   = "ca.key"
	LeafFile    = "server.crt"
	LeafKeyFile = "server.key"
)

// Lifetimes. The leaf stays below 397 days, the limit Apple and the browsers
// apply to server certificates (certificates under a CA the user installed are
// exempt, but staying inside costs nothing). The CA is long-lived on purpose:
// replacing it means installing it again on every client.
const (
	CAValidity   = 10 * 365 * 24 * time.Hour
	LeafValidity = 365 * 24 * time.Hour
	// RenewBefore is how long before it expires the server certificate is replaced.
	RenewBefore = 30 * 24 * time.Hour
	// CARenewBefore is when an expiring CA is replaced (a new CA must be trusted again; the log says so loudly).
	CARenewBefore = 30 * 24 * time.Hour
	// CAWarnBefore is when the log starts to warn that the CA is about to expire.
	CAWarnBefore = 180 * 24 * time.Hour
	// backdate makes a fresh certificate valid a day before its creation, so a client whose clock runs a little
	// slow does not see it as "not yet valid". 365 d + 1 d is still under 397 d.
	backdate = 24 * time.Hour
	// MaxLeafValidity is the longest server-certificate lifetime browsers accept for a publicly trusted
	// certificate; an existing leaf beyond it is replaced.
	MaxLeafValidity = 397 * 24 * time.Hour
)

// Options say what Ensure must produce.
type Options struct {
	Dir      string   // where the CA and server certificate live (created 0700)
	Hosts    []string // explicit IP addresses and DNS names (VDCM_MON_TLS_HOSTS)
	Detect   bool     // add the machine's host name and IPv4 addresses
	Detector Detector // SystemDetector when zero
	Now      func() time.Time
}

// Material is a usable certificate pair plus what the trust page needs.
type Material struct {
	CA        *x509.Certificate
	CAPEM     []byte
	CAKeyFile string
	Leaf      tls.Certificate // the server certificate; its private key never leaves this value and the key file
	LeafCert  *x509.Certificate
	Names     Names
	// Events describe what Ensure did, for the log: "created the certificate authority", "renewed the server
	// certificate (names changed: +192.0.2.106)". Empty when everything was reused.
	Events []string
	// CAReplaced is true when a new CA was made: every client must trust the new one.
	CAReplaced bool
}

// Fingerprint is the SHA-256 of a DER certificate as colon-separated upper-case hex, the form browsers and
// "openssl x509 -fingerprint -sha256" print.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// Ensure makes sure Dir holds a valid CA and a server certificate for the wanted names, creating or replacing
// whatever is missing, invalid, about to expire or issued for other names. It reuses a good pair untouched, so
// calling it at every start (and daily) is cheap and idempotent. The private keys are written with mode 0600.
func Ensure(o Options) (*Material, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Detector.Interfaces == nil && o.Detector.Hostname == nil {
		o.Detector = SystemDetector
	}
	if o.Dir == "" {
		return nil, errors.New("no TLS directory configured (VDCM_MON_TLS_DIR)")
	}
	want, err := WantedNames(o.Hosts, o.Detect, o.Detector)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, dirError(o.Dir, err)
	}
	_ = os.Chmod(o.Dir, 0o700) // best effort: tighten a directory created by an earlier run or by hand
	now := o.Now()
	m := &Material{Names: want, CAKeyFile: filepath.Join(o.Dir, CAKeyFile)}

	ca, caKey, why := loadCA(o.Dir, now)
	if ca == nil {
		if ca, caKey, err = createCA(o.Dir, now); err != nil {
			return nil, dirError(o.Dir, err)
		}
		m.CAReplaced = true
		if why == "" {
			m.Events = append(m.Events, "created the certificate authority")
		} else {
			m.Events = append(m.Events, "replaced the certificate authority ("+why+"): clients must trust the new one")
		}
	}
	m.CA = ca
	m.CAPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})

	leaf, why := loadLeaf(o.Dir, ca, want, now)
	if leaf == nil {
		if leaf, err = createLeaf(o.Dir, ca, caKey, want, now); err != nil {
			return nil, dirError(o.Dir, err)
		}
		m.Events = append(m.Events, "issued the server certificate ("+why+")")
	}
	m.Leaf = *leaf
	m.LeafCert = leaf.Leaf
	return m, nil
}

// dirError adds the usual cause of a write failure in a container.
func dirError(dir string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w (the TLS directory %s must be writable by the user the monitor runs as; in the container that is uid 10001: chown 10001:10001)", err, dir)
	}
	return err
}

// loadCA reads the CA from dir. It returns nil and a reason when the CA must be (re)created; the reason is empty
// when there is simply none yet.
func loadCA(dir string, now time.Time) (*x509.Certificate, crypto.Signer, string) {
	certPEM, err := os.ReadFile(filepath.Join(dir, CAFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, kerr := os.Stat(filepath.Join(dir, CAKeyFile)); kerr != nil {
				return nil, nil, "" // nothing there: a first start
			}
		}
		return nil, nil, "the CA certificate cannot be read"
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, CAKeyFile))
	if err != nil {
		return nil, nil, "the CA key cannot be read"
	}
	ca, err := parseCert(certPEM)
	if err != nil {
		return nil, nil, "the CA certificate is not valid PEM"
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, nil, "the CA key is not valid PEM"
	}
	if !samePublicKey(ca.PublicKey, key.Public()) {
		return nil, nil, "the CA key does not belong to the CA certificate"
	}
	if !ca.IsCA || !ca.BasicConstraintsValid || ca.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, nil, "the certificate is not a CA"
	}
	if now.Before(ca.NotBefore.Add(-time.Hour)) {
		return nil, nil, "the CA is not valid yet (check the clock)"
	}
	if !now.Add(CARenewBefore).Before(ca.NotAfter) {
		return nil, nil, "the CA expires within 30 days or has expired"
	}
	return ca, key, ""
}

// loadLeaf returns the stored server certificate when it is still good for the wanted names, or nil and why not.
func loadLeaf(dir string, ca *x509.Certificate, want Names, now time.Time) (*tls.Certificate, string) {
	certPEM, err := os.ReadFile(filepath.Join(dir, LeafFile))
	if err != nil {
		return nil, "no certificate yet"
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, LeafKeyFile))
	if err != nil {
		return nil, "the server key is missing"
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, "the stored certificate and key do not match or are unreadable"
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, "the stored certificate is unreadable"
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		if now.After(leaf.NotAfter) {
			return nil, "the server certificate has expired"
		}
		return nil, "the server certificate is not signed by the current CA or is not valid"
	}
	if leaf.NotAfter.Sub(leaf.NotBefore) > MaxLeafValidity {
		return nil, "the server certificate is valid longer than 397 days"
	}
	if !now.Add(RenewBefore).Before(leaf.NotAfter) {
		return nil, "it expires within 30 days"
	}
	if d := diffNames(want, certNames(leaf)); d != "" {
		return nil, "names changed: " + d
	}
	pair.Leaf = leaf
	return &pair, ""
}

// certNames is the set of names a certificate covers.
func certNames(c *x509.Certificate) Names {
	b := newBuilder()
	for _, d := range c.DNSNames {
		b.dns[strings.ToLower(d)] = true
	}
	for _, ip := range c.IPAddresses {
		if a, ok := addrOf(ip); ok {
			b.ips[a] = true
		}
	}
	return b.names()
}

// diffNames describes how have differs from want ("+10.0.0.5 -10.0.0.4"), empty when they are equal.
func diffNames(want, have Names) string {
	w, h := map[string]bool{}, map[string]bool{}
	for _, n := range want.List() {
		w[n] = true
	}
	for _, n := range have.List() {
		h[n] = true
	}
	var parts []string
	for _, n := range want.List() {
		if !h[n] {
			parts = append(parts, "+"+n)
		}
	}
	for _, n := range have.List() {
		if !w[n] {
			parts = append(parts, "-"+n)
		}
	}
	return strings.Join(parts, " ")
}

func createCA(dir string, now time.Time) (*x509.Certificate, crypto.Signer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	ski, err := keyID(&key.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	// A random suffix keeps two installations' CAs apart: browsers and keychains treat two different CAs with the
	// same name and the same serial as a conflict (Firefox: SEC_ERROR_REUSED_ISSUER_AND_SERIAL).
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "vDCM Monitor Local CA " + strings.ToUpper(hex.EncodeToString(ski[:3])),
			Organization: []string{"vDCM Monitor"},
		},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.Add(CAValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0, // it signs the server certificate and nothing below it
		MaxPathLenZero:        true,
		SubjectKeyId:          ski,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	// Key first: a crash between the two files leaves a key without a certificate, which loadCA treats as "replace".
	if err := writeKey(filepath.Join(dir, CAKeyFile), key); err != nil {
		return nil, nil, err
	}
	if err := writeFileAtomic(filepath.Join(dir, CAFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func createLeaf(dir string, ca *x509.Certificate, caKey crypto.Signer, n Names, now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}
	ski, err := keyID(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		// Browsers ignore the common name and read the SubjectAltName; it is here for humans and old tools.
		Subject:               pkix.Name{CommonName: leafCN(n), Organization: []string{"vDCM Monitor"}},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.Add(LeafValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature, // ECDSA needs no keyEncipherment
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		DNSNames:              n.DNS,
		SubjectKeyId:          ski,
	}
	for _, ip := range n.IPs {
		tmpl.IPAddresses = append(tmpl.IPAddresses, net.IP(ip.AsSlice()))
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	if err := writeKey(filepath.Join(dir, LeafKeyFile), key); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(dir, LeafFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}, nil
}

// leafCN picks the first DNS name that is not localhost, else the first non-loopback address, else localhost.
func leafCN(n Names) string {
	for _, d := range n.DNS {
		if d != "localhost" {
			return truncate(d, 64)
		}
	}
	for _, ip := range n.IPs {
		if !ip.IsLoopback() {
			return ip.String()
		}
	}
	return "localhost"
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// randomSerial is a positive 127-bit random number: serial numbers must be unique per issuer, and random ones
// cannot collide or be predicted.
func randomSerial() (*big.Int, error) {
	for {
		n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
		if err != nil {
			return nil, err
		}
		if n.Sign() > 0 {
			return n, nil
		}
	}
}

// keyID is the SubjectKeyIdentifier: the SHA-256 of the public key, cut to 20 bytes.
func keyID(pub *ecdsa.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return sum[:20], nil
}

func samePublicKey(a, b any) bool {
	ak, ok1 := a.(*ecdsa.PublicKey)
	bk, ok2 := b.(*ecdsa.PublicKey)
	return ok1 && ok2 && ak.Equal(bk)
}

func parseCert(p []byte) (*x509.Certificate, error) {
	blk, _ := pem.Decode(p)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return nil, errors.New("no CERTIFICATE block")
	}
	return x509.ParseCertificate(blk.Bytes)
}

func parseKey(p []byte) (crypto.Signer, error) {
	blk, _ := pem.Decode(p)
	if blk == nil {
		return nil, errors.New("no PEM block")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	s, ok := k.(crypto.Signer)
	if !ok {
		return nil, errors.New("not a signing key")
	}
	return s, nil
}

func writeKey(path string, key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
}

// writeFileAtomic writes data to a temporary file in the same directory (created with the final mode, so a
// private key is never readable by others, not even briefly), syncs it and renames it over path.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(name) }
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
