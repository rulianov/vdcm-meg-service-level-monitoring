package scrape

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// switchable serves a body that the test can replace or fail.
type switchable struct {
	mu     sync.Mutex
	body   []byte
	status int
	hits   atomic.Int64
}

func (s *switchable) set(body string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body, s.status = []byte(body), status
}

func (s *switchable) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.hits.Add(1)
	s.mu.Lock()
	body, status := s.body, s.status
	s.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
	}
	w.Write(body)
}

type loopRig struct {
	loop         *Loop
	sink         *RecordingSink
	clk          *clock.Fake
	svc, host    *switchable
	svcSrv, hSrv *httptest.Server
}

func newLoopRig(t *testing.T, svcBody, hostBody string) *loopRig {
	t.Helper()
	r := &loopRig{sink: &RecordingSink{}, clk: clock.NewFake(epoch), svc: &switchable{}, host: &switchable{}}
	r.svc.set(svcBody, 0)
	r.host.set(hostBody, 0)
	r.svcSrv, r.hSrv = httptest.NewServer(r.svc), httptest.NewServer(r.host)
	t.Cleanup(r.svcSrv.Close)
	t.Cleanup(r.hSrv.Close)
	host, sp := serverHostPort(t, r.svcSrv)
	_, hp := serverHostPort(t, r.hSrv)
	r.loop = NewLoop(LoopConfig{
		VDCMID: "vdcm-7", Host: host, ServicePort: sp, HostPort: hp,
		Scraper: New(Config{Clock: r.clk}), Differ: NewDiffer(r.clk, 0), Sink: r.sink,
	})
	return r
}

const svcText = `# TYPE vdcm_ts_status_gauge gauge
vdcm_ts_status_gauge{TS=":1",direction="in",port="1",channel_id="c",type="Input_TSLoss"} 0
vdcm_heartbeat{mgmtip="10.0.0.9",type="running"} 1
python_info{version="3"} 1
vdcm_ts_in_bitrate_gauge{TS=":1"} 1000
`

func TestLoopServicePublishesChangesAndSamples(t *testing.T) {
	r := newLoopRig(t, svcText, "node_time_seconds 1.7939e+09\n")
	run := r.loop.ServiceRun()
	ctx := context.Background()

	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
	calls := r.sink.ObservationCalls()
	if len(calls) != 1 || !calls[0].Full || len(calls[0].Obs) != 2 || calls[0].VDCMID != "vdcm-7" {
		t.Fatalf("first run: %+v", calls)
	}
	samples := r.sink.SampleCalls()
	if len(samples) != 1 || len(samples[0].Samples) != 3 { // python_info dropped
		t.Fatalf("samples: %+v", samples)
	}
	for _, s := range samples[0].Samples {
		if s.Labels["vdcm_id"] != "vdcm-7" || s.Labels["source"] != "svc" {
			t.Fatalf("labels = %v", s.Labels)
		}
	}

	// Unchanged: samples flow, observations do not.
	r.clk.Advance(ServiceInterval)
	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(r.sink.ObservationCalls()) != 1 || len(r.sink.SampleCalls()) != 2 {
		t.Fatalf("unchanged run: %d obs calls, %d sample calls", len(r.sink.ObservationCalls()), len(r.sink.SampleCalls()))
	}

	// One gauge flips: one change, not a full snapshot.
	r.svc.set(strings.Replace(svcText, `type="Input_TSLoss"} 0`, `type="Input_TSLoss"} 1`, 1), 0)
	r.clk.Advance(ServiceInterval)
	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
	calls = r.sink.ObservationCalls()
	if len(calls) != 2 || calls[1].Full || len(calls[1].Obs) != 1 || calls[1].Obs[0].Change != ChangeChanged {
		t.Fatalf("changed run: %+v", calls)
	}

	// Five minutes on: the full snapshot returns, even with nothing changed.
	r.clk.Advance(5 * time.Minute)
	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
	calls = r.sink.ObservationCalls()
	if len(calls) != 3 || !calls[2].Full || len(calls[2].Obs) != 2 {
		t.Fatalf("full run: %+v", calls[len(calls)-1])
	}
}

func TestLoopHostSourceIsIndependentOfService(t *testing.T) {
	r := newLoopRig(t, svcText, "node_network_up{device=\"eth0\"} 1\nnode_cpu_seconds_total{cpu=\"0\",mode=\"idle\"} 5\nnode_cpu_seconds_total{cpu=\"1\",mode=\"idle\"} 6\n")
	ctx := context.Background()
	if err := r.loop.ServiceRun()(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.loop.HostRun()(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.loop.ServiceRun()(ctx); err != nil {
		t.Fatal(err)
	}
	obs := r.sink.ObservationCalls()
	if len(obs) != 2 || !obs[1].Full || obs[1].Obs[0].Source != SourceHost || obs[1].Obs[0].Fact.(InterfaceState).Device != "eth0" {
		t.Fatalf("obs calls = %+v", obs)
	}
	hostSamples := r.sink.SampleCalls()[1].Samples
	if len(hostSamples) != 3 { // node_network_up + one aggregated idle series + the CPU count gauge
		t.Fatalf("host samples = %+v", hostSamples)
	}
	for _, s := range hostSamples {
		if s.Name == FamilyCPUCount && s.Value != 2 {
			t.Fatalf("cpu count = %v, want 2", s.Value)
		}
	}
}

func TestLoopMapsErrorsAndKeepsDifferIntact(t *testing.T) {
	r := newLoopRig(t, svcText, "m 1\n")
	run := r.loop.ServiceRun()
	ctx := context.Background()
	if err := run(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(r.sink.SampleCalls())

	for _, c := range []struct {
		status int
		body   string
		want   error
	}{
		{404, "", vdcm.ErrNotSupported},
		{500, "", vdcm.ErrEndpointFailed},
		{200, "<html>", vdcm.ErrDecode},
	} {
		r.svc.set(c.body, c.status)
		if err := run(ctx); !errors.Is(err, c.want) {
			t.Fatalf("status %d: err = %v, want %v", c.status, err, c.want)
		}
	}
	r.svcSrv.Close()
	if err := run(ctx); !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("closed server: err = %v", err)
	}
	if len(r.sink.SampleCalls()) != before || len(r.sink.ObservationCalls()) != 1 {
		t.Fatal("failed scrapes must not reach the sink")
	}

	// The failures did not make the facts "removed": recovery is a quiet run.
	srv := httptest.NewServer(r.svc)
	defer srv.Close()
	r.svc.set(svcText, 0)
	host, port := serverHostPort(t, srv)
	l := NewLoop(LoopConfig{VDCMID: "vdcm-7", Host: host, ServicePort: port, Scraper: New(Config{Clock: r.clk}), Differ: r.loop.cfg.Differ, Sink: r.sink})
	if err := l.ServiceRun()(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(r.sink.ObservationCalls()); got != 1 {
		t.Fatalf("recovery produced %d observation calls, want none new", got-1)
	}
}

func TestLoopCancelledContext(t *testing.T) {
	r := newLoopRig(t, svcText, "m 1\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.loop.ServiceRun()(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoopIntervals(t *testing.T) {
	if ServiceInterval != 15*time.Second || HostInterval != 30*time.Second {
		t.Fatal("intervals changed")
	}
}

func TestLoopConcurrentRunsRace(t *testing.T) {
	plainSvc := loadCapture(t, "192.0.2.101", "9123")
	plainHost := loadCapture(t, "192.0.2.101", "9103")
	r := newLoopRig(t, string(plainSvc), string(plainHost))
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				if err := r.loop.ServiceRun()(context.Background()); err != nil {
					t.Error(err)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				if err := r.loop.HostRun()(context.Background()); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if n := len(r.sink.SampleCalls()); n != 24 {
		t.Fatalf("sample calls = %d", n)
	}
	// Exactly one full snapshot per source: all later runs are unchanged.
	full := 0
	for _, c := range r.sink.ObservationCalls() {
		if c.Full {
			full++
		}
	}
	if full != 2 {
		t.Fatalf("full snapshots = %d, want 2", full)
	}
}
