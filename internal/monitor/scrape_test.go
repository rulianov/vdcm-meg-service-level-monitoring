package monitor

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

const svcMetrics = `# TYPE vdcm_ts_status_gauge gauge
vdcm_ts_status_gauge{TS=":25063",board="1",channel_id="c",direction="in",port="local",type="Input_TSLoss"} 1.0
vdcm_ts_status_gauge{TS=":25064",board="1",channel_id="d",direction="in",port="local",type="Input_TSLoss"} 0.0
`

const hostMetrics = `# TYPE node_time_zone_offset_seconds gauge
node_time_zone_offset_seconds{time_zone="PST"} -28800
`

func hostPort(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()
	h, p, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return h, n
}

func TestScrapeLoopsRegisterBothEndpoints(t *testing.T) {
	var svcHits, hostHits atomic.Int64
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svcHits.Add(1)
		w.Write([]byte(svcMetrics))
	}))
	defer svc.Close()
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostHits.Add(1)
		w.Write([]byte(hostMetrics))
	}))
	defer host.Close()
	h, sp := hostPort(t, svc)
	_, hp := hostPort(t, host)

	clk := clock.NewFake(t0)
	sink := &scrape.RecordingSink{}
	obs := NewObserved(clk)
	var evaluated []string
	l := &ScrapeLoops{
		Scraper: scrape.New(scrape.Config{Clock: clk}), Differ: scrape.NewDiffer(clk, 0), Sink: sink, Observed: obs,
		AfterService: func(_ context.Context, id string) { evaluated = append(evaluated, id) },
	}
	loops := l.Factory()(collector.Target{ID: "v1", Address: net.JoinHostPort(h, "8443"), MetricsSvcPort: sp, MetricsHostPort: hp})

	if len(loops) != 2 {
		t.Fatalf("%d loops, want the service and the host scrape", len(loops))
	}
	svcLoop, hostLoop := loops[0], loops[1]
	if svcLoop.Name != "svc_metrics" || svcLoop.Class != collector.ClassSvcMetrics || svcLoop.Interval != 15*time.Second {
		t.Fatalf("%+v", svcLoop)
	}
	if hostLoop.Name != "host_metrics" || hostLoop.Class != collector.ClassHostMetrics || hostLoop.Interval != 30*time.Second {
		t.Fatalf("%+v", hostLoop)
	}
	if err := svcLoop.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := hostLoop.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if svcHits.Load() != 1 || hostHits.Load() != 1 {
		t.Fatalf("each loop scrapes its own endpoint once: svc %d host %d", svcHits.Load(), hostHits.Load())
	}
	calls := sink.ObservationCalls()
	if len(calls) != 2 || !calls[0].Full || !calls[1].Full {
		t.Fatalf("the first scrape of each endpoint is a full snapshot: %+v", calls)
	}
	if len(sink.SampleCalls()) != 2 {
		t.Fatal("the series of both scrapes reach the sink")
	}
	if len(evaluated) != 1 || evaluated[0] != "v1" {
		t.Fatalf("the status alarms are evaluated once, after the service scrape: %v", evaluated)
	}
	v := obs.view("v1")
	if v.scrapes[scrape.SourceService].lastOK.IsZero() || v.scrapes[scrape.SourceHost].lastOK.IsZero() {
		t.Fatalf("both endpoints are recorded as fresh: %+v", v.scrapes)
	}

	// An unchanged second scrape produces no observations (the Differ is shared), but is still fresh.
	if err := svcLoop.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sink.ObservationCalls()) != 2 {
		t.Fatal("an unchanged scrape must not produce observations")
	}

	// Restarting the loops of the vDCM starts the Differ over: the next scrape is full again.
	loops = l.Factory()(collector.Target{ID: "v1", Address: net.JoinHostPort(h, "8443"), MetricsSvcPort: sp, MetricsHostPort: hp})
	if err := loops[0].Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := sink.ObservationCalls(); len(c) != 3 || !c[2].Full {
		t.Fatalf("%+v", c)
	}
}

func TestScrapeFailureIsReportedToTheSupervisorAndNotEvaluated(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	h, sp := hostPort(t, srv)
	evaluated := 0
	obs := NewObserved(nil)
	l := &ScrapeLoops{
		Scraper: scrape.New(scrape.Config{}), Differ: scrape.NewDiffer(nil, 0), Sink: &scrape.RecordingSink{}, Observed: obs,
		AfterService: func(context.Context, string) { evaluated++ },
	}
	loops := l.Factory()(collector.Target{ID: "v1", Address: h + ":8443", MetricsSvcPort: sp})
	if err := loops[0].Run(context.Background()); err == nil {
		t.Fatal("a 404 must be reported as an error so that the supervisor can classify it")
	}
	if evaluated != 0 {
		t.Fatal("a failed scrape says nothing about the gauges")
	}
	if s := obs.view("v1").scrapes[scrape.SourceService]; !s.lastOK.IsZero() || s.lastErr == "" {
		t.Fatalf("%+v", s)
	}
}
