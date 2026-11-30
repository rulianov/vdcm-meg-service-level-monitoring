package tsdb

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

func TestAppendSample(t *testing.T) {
	b, ok := appendSample(nil, "vdcm_x", map[string]string{"b": "2", "a": `q"uo\te` + "\n", "bad-name": "x"}, 1.5e7, 1700000000123)
	if !ok {
		t.Fatal("not ok")
	}
	want := `vdcm_x{a="q\"uo\\te\n",b="2"} 1.5e+07 1700000000123` + "\n"
	if string(b) != want {
		t.Fatalf("got %q want %q", b, want)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, ok := appendSample(nil, "m", nil, v, 1); ok {
			t.Fatalf("%v should be skipped", v)
		}
	}
	if _, ok := appendSample(nil, "9bad", nil, 1, 1); ok {
		t.Fatal("bad name accepted")
	}
	if b, _ := appendSample(nil, "m", nil, 3, 5); string(b) != "m 3 5\n" {
		t.Fatalf("%q", b)
	}
}

// fakeStore records import requests and can be told to fail.
type fakeStore struct {
	mu     sync.Mutex
	bodies []string
	status atomic.Int32 // 0 = 204
	calls  atomic.Int32
}

func (f *fakeStore) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if r.URL.Path != ImportPath || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if s := f.status.Load(); s != 0 {
			http.Error(w, "nope", int(s))
			return
		}
		var rd io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("gzip: %v", err)
			}
			rd = zr
		}
		b, _ := io.ReadAll(rd)
		f.mu.Lock()
		f.bodies = append(f.bodies, string(b))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
}

func (f *fakeStore) all() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.bodies, "")
}

func fast(urls ...string) Config {
	return Config{URLs: urls, FlushInterval: 5 * time.Millisecond, BackoffMin: 5 * time.Millisecond, BackoffMax: 20 * time.Millisecond, Timeout: 2 * time.Second}
}

func sample(name string, v float64, ts int64) scrape.Sample {
	return scrape.Sample{Name: name, Labels: map[string]string{"vdcm_id": "v1", "source": "svc"}, Value: v, TimestampMs: ts}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWriterDeliversAndStampsTime(t *testing.T) {
	fs := &fakeStore{}
	srv := httptest.NewServer(fs.handler(t))
	defer srv.Close()
	fc := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	cfg := fast(srv.URL + "/")
	cfg.Clock = fc
	w := NewWriter(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)

	w.Samples("v1", []scrape.Sample{sample("a_total", 1, 0), sample("b", 2, 1_699_999_999_000), sample("c", math.NaN(), 0)})
	eventually(t, "delivery", func() bool { return w.Stats().SamplesSent == 2 })
	cancel()
	w.Close()

	got := fs.all()
	for _, line := range []string{
		`a_total{source="svc",vdcm_id="v1"} 1 1700000000000`, // stamped with the call time
		`b{source="svc",vdcm_id="v1"} 2 1699999999000`,       // own timestamp kept
	} {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("missing %q in %q", line, got)
		}
	}
	st := w.Stats()
	if st.SamplesInvalid != 1 || st.SamplesDropped != 0 || !st.Healthy() || st.QueuedBytes != 0 || st.LastSuccess.IsZero() {
		t.Fatalf("%+v", st)
	}
	if w.Check(context.Background()) != nil {
		t.Fatal("check")
	}
}

func TestWriterRetriesAfterOutageWithoutLoss(t *testing.T) {
	fs := &fakeStore{}
	fs.status.Store(503)
	srv := httptest.NewServer(fs.handler(t))
	defer srv.Close()
	w := NewWriter(fast(srv.URL))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	for i := 0; i < 5; i++ {
		w.Samples("v1", []scrape.Sample{sample("m", float64(i), int64(1000+i))})
	}
	eventually(t, "failures", func() bool { return w.Stats().ConsecutiveFails >= 2 })
	if st := w.Stats(); st.SamplesSent != 0 || st.SamplesDropped != 0 || st.QueuedChunks != 5 || st.LastError == "" {
		t.Fatalf("%+v", st)
	}
	if w.Check(context.Background()) == nil {
		t.Fatal("check should fail during the outage")
	}
	fs.status.Store(0)
	eventually(t, "recovery", func() bool { return w.Stats().SamplesSent == 5 })
	if got := strings.Count(fs.all(), "\n"); got != 5 {
		t.Fatalf("%d lines delivered", got)
	}
	if st := w.Stats(); !st.Healthy() || st.QueuedBytes != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestWriterBoundDropsOldestAndNeverBlocks(t *testing.T) {
	// No sender runs: the queue is all there is.
	cfg := fast("http://127.0.0.1:1")
	line, _ := appendSample(nil, "m", map[string]string{"vdcm_id": "v1", "source": "svc"}, 1, 1000)
	cfg.BufferBytes = int64(len(line)) * 3
	w := NewWriter(cfg)
	start := time.Now()
	for i := 0; i < 1000; i++ {
		w.Samples("v1", []scrape.Sample{sample("m", float64(i%10), 1000)})
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Samples blocked")
	}
	st := w.Stats()
	if st.QueuedChunks != 3 || st.QueuedBytes > cfg.BufferBytes || st.SamplesDropped != 997 || st.SamplesQueued != 1000 {
		t.Fatalf("%+v", st)
	}
	// What remains is the newest data.
	t0 := w.targets[0]
	if got := string(t0.q[2].data); !strings.Contains(got, " 9 ") { // value of i=999 is 9
		t.Fatalf("newest chunk was dropped: %q", got)
	}
	// A chunk larger than the whole bound is dropped, not queued.
	big := make([]scrape.Sample, 100)
	for i := range big {
		big[i] = sample("m", 1, 1000)
	}
	w.Samples("v1", big)
	if st := w.Stats(); st.SamplesDropped != 997+100 || st.QueuedChunks != 3 {
		t.Fatalf("%+v", st)
	}
}

func TestWriterDropsDataOlderThanTheWindow(t *testing.T) {
	fc := clock.NewFake(time.UnixMilli(1_700_000_000_000))
	cfg := fast("http://127.0.0.1:1")
	cfg.Clock = fc
	cfg.BufferAge = 10 * time.Minute
	w := NewWriter(cfg)
	w.Samples("v1", []scrape.Sample{sample("old", 1, 1000)})
	fc.Advance(9 * time.Minute)
	w.Samples("v1", []scrape.Sample{sample("mid", 1, 1000)})
	fc.Advance(2 * time.Minute) // "old" is 11 minutes old, "mid" 2
	w.Samples("v1", []scrape.Sample{sample("new", 1, 1000)})
	st := w.Stats()
	if st.QueuedChunks != 2 || st.SamplesDropped != 1 {
		t.Fatalf("%+v", st)
	}
}

func TestWriterRefusedDataIsDroppedNotRetried(t *testing.T) {
	fs := &fakeStore{}
	fs.status.Store(400)
	srv := httptest.NewServer(fs.handler(t))
	defer srv.Close()
	w := NewWriter(fast(srv.URL))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	w.Samples("v1", []scrape.Sample{sample("m", 1, 1000)})
	eventually(t, "rejection", func() bool { return w.Stats().SamplesRejected == 1 })
	time.Sleep(30 * time.Millisecond)
	if fs.calls.Load() != 1 || w.Stats().QueuedChunks != 0 || !w.Stats().Healthy() {
		t.Fatalf("calls=%d %+v", fs.calls.Load(), w.Stats())
	}
}

func TestWriterTwoInstancesAreIndependent(t *testing.T) {
	good, bad := &fakeStore{}, &fakeStore{}
	bad.status.Store(500)
	gs, bs := httptest.NewServer(good.handler(t)), httptest.NewServer(bad.handler(t))
	defer gs.Close()
	defer bs.Close()
	w := NewWriter(fast(gs.URL, bs.URL, gs.URL)) // duplicate URL is ignored
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	w.Samples("v1", []scrape.Sample{sample("m", 1, 1000)})
	eventually(t, "good instance", func() bool { return strings.Contains(good.all(), "m{") })
	eventually(t, "bad instance failing", func() bool { return w.TargetStats()[1].ConsecutiveFails > 0 })
	ts := w.TargetStats()
	if len(ts) != 2 || ts[0].SamplesSent != 1 || ts[1].QueuedChunks != 1 {
		t.Fatalf("%+v", ts)
	}
	if w.Check(context.Background()) != nil {
		t.Fatal("one healthy instance is enough")
	}
	cancel()
	w.Close()
}

func TestWriterWithoutURLsIsInert(t *testing.T) {
	w := NewWriter(Config{})
	w.Start(context.Background())
	w.Samples("v1", []scrape.Sample{sample("m", 1, 1000)})
	w.Close()
	if st := w.Stats(); st.SamplesQueued != 0 {
		t.Fatalf("%+v", st)
	}
}

// What the store receives for the CPU of a real host: the reducer's output through the writer, as the import body. The
// CPU counters arrive summed over cpu (one line per mode, no cpu label) and the CPU count arrives as its own gauge, once.
// The metric catalogue reads the count from that gauge (host.cpu_cores): there is no cpu label left in the store to count.
func TestWriterStoresCPUSummedPerModeWithTheCountGauge(t *testing.T) {
	for _, ip := range []string{"192.0.2.103", "203.0.113.103", "192.0.2.100"} {
		body, err := os.ReadFile("../../reference/captures/" + ip + "/metrics-9103.prom")
		if err != nil {
			t.Skipf("no capture: %v", err)
		}
		fams, _, err := scrape.Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		cpus := 0 // counted on the raw text, not through the parser
		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(line, `node_cpu_seconds_total{`) && strings.Contains(line, `mode="idle"`) {
				cpus++
			}
		}
		fs := &fakeStore{}
		srv := httptest.NewServer(fs.handler(t))
		fc := clock.NewFake(time.UnixMilli(1_700_000_000_000))
		cfg := fast(srv.URL + "/")
		cfg.Clock = fc
		w := NewWriter(cfg)
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx)
		reduced := scrape.Reduce(&scrape.Snapshot{Source: scrape.SourceHost, Families: fams}, "v1")
		w.Samples("v1", reduced)
		eventually(t, "delivery", func() bool { return w.Stats().SamplesSent == uint64(len(reduced)) })
		cancel()
		w.Close()
		srv.Close()

		var modes, counts int
		for _, line := range strings.Split(fs.all(), "\n") {
			switch {
			case strings.HasPrefix(line, "node_cpu_seconds_total{"):
				modes++
				if strings.Contains(line, "cpu=") {
					t.Errorf("%s: a stored CPU line has a cpu label: %s", ip, line)
				}
			case strings.HasPrefix(line, scrape.FamilyCPUCount+"{"):
				counts++
				want := fmt.Sprintf(`%s{source="host",vdcm_id="v1"} %d 1700000000000`, scrape.FamilyCPUCount, cpus)
				if line != want {
					t.Errorf("%s: %q, want %q", ip, line, want)
				}
			}
		}
		if modes != 8 || counts != 1 || cpus < 2 {
			t.Errorf("%s: %d CPU mode lines, %d count lines, %d CPUs in the capture", ip, modes, counts, cpus)
		}
	}
}
