//go:build integration

package monitor

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/health"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// The real host scrape of the reference vDCM (192.0.2.101), fetched by the real
// scrape loop over HTTP, reaches the health recorder through ScrapeSink.Also
// and is stored for the API.
func TestHostScrapeReachesTheHealthSummary(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "reference", "captures", "192.0.2.101", "metrics-9103.prom"))
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}
	r := newRig(t)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(host.Close)

	st := &health.Store{Pool: r.pool}
	rec := &health.Recorder{Store: st, Clock: clock.Real{}}
	sink := &ScrapeSink{Pool: r.pool, Alarms: &alarm.Monitor{Pool: r.pool, Clock: clock.Real{}}, Clock: clock.Real{}, Also: rec}
	l := &ScrapeLoops{Scraper: scrape.New(scrape.Config{}), Differ: scrape.NewDiffer(clock.Real{}, 0), Sink: sink, Observed: NewObserved(nil)}
	h, hp := hostPort(t, host)
	loops := l.Factory()(collector.Target{ID: r.id, Address: net.JoinHostPort(h, "8443"), MetricsSvcPort: 1, MetricsHostPort: hp})
	if err := loops[1].Run(r.ctx); err != nil { // the host loop
		t.Fatal(err)
	}

	got, err := st.Load(r.ctx, r.id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host == nil || got.HostAt == nil {
		t.Fatal("the host summary was not stored")
	}
	if n := len(got.Host.Processes.Processes); n != 26 {
		t.Errorf("process groups = %d, want 26", n)
	}
	if b := got.Host.Interfaces.Bonds; len(b) != 1 || b[0].Name != "bond0" || b[0].Active != 2 || b[0].Degraded {
		t.Errorf("bonds = %+v", b)
	}
	if got.Host.Host.Hostname != "costa-mesa-vdcm-bm-03" {
		t.Errorf("hostname = %q", got.Host.Host.Hostname)
	}
	// The clock skew is stored by the sink next to it, from the same scrape.
	if got.Reachable.SkewMs == nil {
		t.Error("clock skew not stored")
	}
}
