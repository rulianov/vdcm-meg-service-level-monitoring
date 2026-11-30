package scrape

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

const tinyBody = "# TYPE up gauge\nup{job=\"x\"} 1\nvdcm_heartbeat{mgmtip=\"10.0.0.1\",type=\"running\"} 1\n"

func serverHostPort(t testing.TB, srv *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, p, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(p)
	return host, port
}

func gz(t testing.TB, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestScrapeServiceAndHostPathsAndHeaders(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path] = r.Header.Get("Accept-Encoding")
		mu.Unlock()
		w.Write([]byte(tinyBody))
	}))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	clk := clock.NewFake(epoch)
	s := New(Config{Clock: clk})

	svc, err := s.ScrapeService(context.Background(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	hst, err := s.ScrapeHost(context.Background(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	if svc.Source != SourceService || hst.Source != SourceHost || !svc.ScrapedAt.Equal(epoch) {
		t.Fatalf("snapshots: %+v %+v", svc, hst)
	}
	if svc.Bytes != len(tinyBody) || svc.SampleCount() != 2 {
		t.Fatalf("bytes=%d samples=%d", svc.Bytes, svc.SampleCount())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths["/"] != "gzip" || paths["/metrics"] != "gzip" {
		t.Fatalf("paths/Accept-Encoding = %v", paths)
	}
}

func TestEndpointURL(t *testing.T) {
	for _, c := range []struct {
		host      string
		port, def int
		path, url string
	}{
		{"192.0.2.101", 0, 9123, "/", "http://192.0.2.101:9123/"},
		{"192.0.2.101", 0, 9103, "/metrics", "http://192.0.2.101:9103/metrics"},
		{"192.0.2.101", 9999, 9103, "/metrics", "http://192.0.2.101:9999/metrics"},
		{"fd00::1", 0, 9123, "/", "http://[fd00::1]:9123/"},
	} {
		if got := endpointURL(c.host, c.port, c.def, c.path); got != c.url {
			t.Errorf("endpointURL(%q,%d) = %q, want %q", c.host, c.port, got, c.url)
		}
	}
}

func TestScrapeGzipRealCapture(t *testing.T) {
	plain := loadCapture(t, "203.0.113.104", "9123")
	zipped := gz(t, plain)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Write(plain)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(zipped)
	}))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	snap, err := New(Config{}).ScrapeService(context.Background(), host, port)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Bytes != len(plain) || len(zipped) >= len(plain)/2 {
		t.Fatalf("bytes=%d plain=%d gzip=%d", snap.Bytes, len(plain), len(zipped))
	}
	if n := len(rawParse(t, plain)); snap.SampleCount() != n {
		t.Fatalf("samples = %d, want %d", snap.SampleCount(), n)
	}
}

func TestScrapeSizeCapAppliesToDecodedBody(t *testing.T) {
	big := []byte("m 1\n" + strings.Repeat("# padding padding padding padding\n", 5000)) // ~175 KB
	for name, handler := range map[string]http.HandlerFunc{
		"plain": func(w http.ResponseWriter, r *http.Request) { w.Write(big) },
		"gzip bomb": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(gz(t, big)) // small on the wire, large decoded
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler)
			defer srv.Close()
			host, port := serverHostPort(t, srv)
			_, err := New(Config{MaxBytes: 64 << 10}).ScrapeService(context.Background(), host, port)
			if !errors.Is(err, vdcm.ErrDecode) || !errors.Is(err, ErrTooLarge) {
				t.Fatalf("err = %v, want ErrDecode+ErrTooLarge", err)
			}
		})
	}
	// Exactly at the cap is fine.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(tinyBody)) }))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	if _, err := New(Config{MaxBytes: int64(len(tinyBody))}).ScrapeService(context.Background(), host, port); err != nil {
		t.Fatalf("body at the cap: %v", err)
	}
}

func TestScrapeErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"404", http.StatusNotFound, "nope", vdcm.ErrNotSupported},
		{"405", http.StatusMethodNotAllowed, "", vdcm.ErrNotSupported},
		{"500", http.StatusInternalServerError, "boom", vdcm.ErrEndpointFailed},
		{"502", http.StatusBadGateway, "", vdcm.ErrEndpointFailed},
		{"503", http.StatusServiceUnavailable, "", vdcm.ErrEndpointFailed},
		{"429", http.StatusTooManyRequests, "", vdcm.ErrBusy},
		{"401", http.StatusUnauthorized, "", vdcm.ErrAuth},
		{"403", http.StatusForbidden, "", vdcm.ErrForbidden},
		{"400", http.StatusBadRequest, "", vdcm.ErrDecode},
		{"html 200", http.StatusOK, "<html>login</html>", vdcm.ErrDecode},
		{"empty 200", http.StatusOK, "", vdcm.ErrDecode},
		{"garbage 200", http.StatusOK, strings.Repeat("what is this\n", 50), vdcm.ErrDecode},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				w.Write([]byte(c.body))
			}))
			defer srv.Close()
			host, port := serverHostPort(t, srv)
			snap, err := New(Config{}).ScrapeHost(context.Background(), host, port)
			if snap != nil || !errors.Is(err, c.want) {
				t.Fatalf("snap=%v err=%v, want %v", snap, err, c.want)
			}
			var se *vdcm.StatusError
			if c.status != http.StatusOK && (!errors.As(err, &se) || se.Status != c.status) {
				t.Fatalf("no StatusError with %d in %v", c.status, err)
			}
		})
	}
}

func TestScrapeCorruptGzipIsDecodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write([]byte("definitely not gzip"))
	}))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	if _, err := New(Config{}).ScrapeService(context.Background(), host, port); !errors.Is(err, vdcm.ErrDecode) {
		t.Fatalf("err = %v", err)
	}
}

func TestScrapeConnectionRefusedIsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	host, port := serverHostPort(t, srv)
	srv.Close()
	_, err := New(Config{}).ScrapeService(context.Background(), host, port)
	if !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestScrapeTimeoutIsUnreachable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	host, port := serverHostPort(t, srv)
	start := time.Now()
	_, err := New(Config{Timeout: 100 * time.Millisecond}).ScrapeService(context.Background(), host, port)
	if !errors.Is(err, vdcm.ErrUnreachable) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout took %v", time.Since(start))
	}
}

func TestScrapeStalledBodyIsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000")
		w.Write([]byte("m 1\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	_, err := New(Config{Timeout: 150 * time.Millisecond}).ScrapeService(context.Background(), host, port)
	if !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestScrapeCallerCancellationIsReturnedAsIs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err := New(Config{}).ScrapeService(ctx, host, port)
	if !errors.Is(err, context.Canceled) || errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestScrapeConcurrentUse(t *testing.T) {
	plain := loadCapture(t, "192.0.2.101", "9123")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(plain) }))
	defer srv.Close()
	host, port := serverHostPort(t, srv)
	s := New(Config{})
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				if _, err := s.ScrapeService(context.Background(), host, port); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
