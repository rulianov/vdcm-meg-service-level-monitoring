//go:build live

package vdcm

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"
)

// Read-only checks against a real vDCM that need no credentials:
//
//	VDCM_LIVE_HOST=192.0.2.103 go test -tags=live -run Live -v ./internal/adapter/vdcm
func liveHost(t *testing.T) (string, int) {
	t.Helper()
	h := os.Getenv("VDCM_LIVE_HOST")
	if h == "" {
		t.Skip("VDCM_LIVE_HOST not set")
	}
	port := 8443
	if p := os.Getenv("VDCM_LIVE_PORT"); p != "" {
		port, _ = strconv.Atoi(p)
	}
	return h, port
}

func TestLiveProbeAndPinning(t *testing.T) {
	host, port := liveHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Without trust the device is rejected: it presents a self-signed certificate.
	verify, _ := NewClient(Config{Host: host, Port: port, TLS: TLSVerify})
	if _, err := verify.Probe(ctx); err == nil {
		t.Log("device certificate is trusted by the system roots")
	}

	fp, err := CertificateFingerprint(ctx, host, port, 10*time.Second)
	if err != nil {
		t.Fatalf("fingerprint: %v", err)
	}
	t.Logf("certificate fingerprint %s", fp)

	pinned, err := NewClient(Config{Host: host, Port: port, TLS: TLSPinned, Fingerprint: fp})
	if err != nil {
		t.Fatal(err)
	}
	st, err := pinned.Probe(ctx)
	if err != nil {
		t.Fatalf("probe with pinned certificate: %v", err)
	}
	t.Logf("/State appState=%q", st.AppState)
	if st.AppState == "" {
		t.Fatal("empty appState")
	}

	wrong, _ := NewClient(Config{Host: host, Port: port, TLS: TLSPinned, Fingerprint: "00" + fp[2:]})
	if _, err := wrong.Probe(ctx); err == nil {
		t.Fatal("a wrong pin must be rejected")
	}
}
