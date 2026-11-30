package health

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// labServer serves the recorded REST responses of one lab device from
// reference/captures. Authentication is answered with 404, which the adapter
// reads as "authentication disabled on the device". Paths with no recording
// answer 404.
func labServer(t testing.TB, ip string) *vdcm.Client {
	t.Helper()
	dir := filepath.Join(capturesDir, ip)
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("capture not available: %v", err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := strings.ReplaceAll(strings.Trim(r.URL.Path, "/"), "/", "_")
		body, err := os.ReadFile(filepath.Join(dir, base+".json"))
		if err != nil {
			// The captures of status calls carry their query in the file name.
			matches, _ := filepath.Glob(filepath.Join(dir, base+"_*.json"))
			if len(matches) == 0 || r.URL.Path == "/api/authenticate" {
				http.NotFound(w, r)
				return
			}
			body, _ = os.ReadFile(matches[0])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	c, err := vdcm.NewClient(vdcm.Config{Host: u.Hostname(), Port: port, TLS: vdcm.TLSInsecure, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// labREST reads the device status and the slow facts of a lab device through
// the real adapter and the recorded responses.
func labREST(t testing.TB, ip string, at time.Time) (AppView, SlowView) {
	t.Helper()
	c := labServer(t, ip)
	node, err := c.NodeStatus(t.Context())
	if err != nil {
		t.Fatalf("%s: node status: %v", ip, err)
	}
	app, err := c.AppStatus(t.Context())
	if err != nil {
		t.Fatalf("%s: app status: %v", ip, err)
	}
	sf, err := c.SlowFacts(t.Context())
	if err != nil {
		t.Fatalf("%s: slow facts: %v", ip, err)
	}
	return AppFromAdapter(at, &node, &app), SlowFromAdapter(at, sf)
}

func TestLabApplicationStatus(t *testing.T) {
	a, _ := labREST(t, "192.0.2.101", t0)
	if a.Node == nil || !a.Node.Active || a.Node.ActiveState != "Active" || a.Node.OperationalFailure || a.Node.ActiveForSeconds != 525871 {
		t.Errorf("node = %+v", a.Node)
	}
	if a.Xgress == nil || a.Xgress.OperationalFailure || a.VMFP == nil || a.VMFP.OperationalFailure {
		t.Errorf("xgress = %+v vmfp = %+v", a.Xgress, a.VMFP)
	}
	if len(a.Ports) != 2 || a.Ports[0].Interface != "Data1" || a.Ports[1].Interface != "Data2" || a.Ports[1].Number != 2 ||
		a.Ports[0].Streaming != "Active" || a.Ports[0].LinkLoss || a.Ports[1].LinkLoss {
		t.Errorf("ports = %+v", a.Ports)
	}
	if len(a.Proxies) != 0 {
		t.Errorf("proxies = %+v", a.Proxies)
	}

	// 203.0.113.103 has two ECMg proxies whose connection is closed.
	a, _ = labREST(t, "203.0.113.103", t0)
	if len(a.Proxies) != 2 {
		t.Fatalf("proxies = %+v", a.Proxies)
	}
	for _, p := range a.Proxies {
		if p.Kind != "ECMg" || p.Connected || len(p.Connections) != 1 || p.Connections[0].State != "connectionClosed" {
			t.Errorf("proxy = %+v, want an ECMg with a closed connection", p)
		}
	}
	// 203.0.113.104 has an EMMg that waits for its socket.
	a, _ = labREST(t, "203.0.113.104", t0)
	if len(a.Proxies) != 1 || a.Proxies[0].Kind != "EMMg" || a.Proxies[0].Connected || a.Proxies[0].State != "waitingSocketConnection" {
		t.Errorf("proxies = %+v", a.Proxies)
	}
}

func TestLabLicences(t *testing.T) {
	_, sv := labREST(t, "192.0.2.101", t0)
	l := sv.Licence
	if l == nil {
		t.Fatal("no licence")
	}
	if l.State != "authorized" || l.Type != "timeLimited" || l.Mode != "managed" || l.HostID != "0000FCH2216V1QL" || l.ServerID != "30E38462D9DFAF6" {
		t.Errorf("licence = %+v", l)
	}
	if l.ExpiresInSeconds == nil || *l.ExpiresInSeconds != 92268263 || l.ExpiresAt == nil {
		t.Fatalf("expiry = %v", l.ExpiresInSeconds)
	}
	if want := t0.Add(92268263 * time.Second); !l.ExpiresAt.Equal(want) {
		t.Errorf("expires at %v, want %v", l.ExpiresAt, want)
	}
	if l.ExpiringSoon {
		t.Error("a licence with 1068 days left is not expiring soon")
	}
	if l.EvalSecondsLeft == nil || *l.EvalSecondsLeft != 1296000 {
		t.Errorf("eval period left = %v", l.EvalSecondsLeft)
	}
	if len(l.Functions) != 10 {
		t.Fatalf("functions = %d, want 10", len(l.Functions))
	}
	var srt LicenceFunction
	for _, f := range l.Functions {
		if f.Name == "SRT Receiver - Feeder per stream" {
			srt = f
		}
	}
	if srt.Tag != "VDCM_XGRESS_P1" || srt.Count != 22 || srt.Entitlement != 550 || srt.Available != 0 {
		t.Errorf("SRT function = %+v", srt)
	}
	if sv.TimeSync == nil || sv.TimeSync.Type != "via chronyd" || len(sv.TimeSync.Servers) != 1 {
		t.Fatalf("time sync = %+v", sv.TimeSync)
	}
	s := sv.TimeSync.Servers[0]
	if s.Server != "192.0.2.26" || !s.Selected || s.Stratum != "5" || s.Reach != "377" || s.Offset != "-67ns" || s.OffsetSeconds == nil {
		t.Errorf("time server = %+v", s)
	}
}

// A synthetic expired and a perpetual licence (the lab has neither).
func TestLicenceExpiryMarker(t *testing.T) {
	week := int64(6 * 24 * 3600)
	soon := licenceView(t0, &vdcm.Licence{Type: "timeLimited", State: "authorized", ExpiresInSeconds: &week})
	if !soon.ExpiringSoon || soon.ExpiresAt == nil {
		t.Errorf("6 days left: %+v", soon)
	}
	gone := int64(-3600)
	past := licenceView(t0, &vdcm.Licence{Type: "timeLimited", ExpiresInSeconds: &gone})
	if !past.ExpiringSoon || !past.ExpiresAt.Before(t0) {
		t.Errorf("expired: %+v", past)
	}
	zero := int64(0)
	perp := licenceView(t0, &vdcm.Licence{Type: "perpetual", ExpiresInSeconds: &zero})
	if perp.ExpiringSoon || perp.ExpiresAt != nil || perp.ExpiresInSeconds != nil {
		t.Errorf("perpetual: %+v", perp)
	}
}
