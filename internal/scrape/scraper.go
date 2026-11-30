package scrape

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// Defaults of the two endpoints and of a scrape.
const (
	DefaultServicePort = 9123
	DefaultHostPort    = 9103
	DefaultTimeout     = 10 * time.Second
	DefaultMaxBytes    = 32 << 20

	servicePath = "/"
	hostPath    = "/metrics"
)

// ErrTooLarge is wrapped (together with vdcm.ErrDecode) when a body exceeds
// the size cap.
var ErrTooLarge = errors.New("metrics body exceeds the size cap")

// Config tunes a Scraper. Zero values select the defaults.
type Config struct {
	// Client replaces the default HTTP client (tests, proxies). Its Timeout,
	// if any, applies in addition to Timeout.
	Client *http.Client
	// Clock supplies ScrapedAt and Duration; default clock.Real.
	Clock clock.Clock
	// Timeout bounds one scrape, connect to last body byte; default 10 s.
	Timeout time.Duration
	// MaxBytes caps the decoded body; default 32 MiB.
	MaxBytes int64
}

// Scraper fetches and parses vDCM metric endpoints. It is safe for concurrent
// use and holds no per-device state.
type Scraper struct {
	client   *http.Client
	clock    clock.Clock
	timeout  time.Duration
	maxBytes int64
}

// New returns a Scraper.
func New(cfg Config) *Scraper {
	s := &Scraper{client: cfg.Client, clock: cfg.Clock, timeout: cfg.Timeout, maxBytes: cfg.MaxBytes}
	if s.client == nil {
		s.client = defaultClient()
	}
	if s.clock == nil {
		s.clock = clock.Real{}
	}
	if s.timeout <= 0 {
		s.timeout = DefaultTimeout
	}
	if s.maxBytes <= 0 {
		s.maxBytes = DefaultMaxBytes
	}
	return s
}

// defaultClient has no proxy (the vDCMs sit on the management network) and
// leaves compression to Scraper, which negotiates and decodes gzip itself so
// that the size cap applies to the decoded body.
func defaultClient() *http.Client {
	return &http.Client{CheckRedirect: sameHostRedirects, Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: DefaultTimeout}).DialContext,
		DisableCompression:    true,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: DefaultTimeout,
	}}
}

// sameHostRedirects follows a redirect only within the device that was asked,
// so that a metrics endpoint cannot send the monitor to other hosts.
func sameHostRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
		return http.ErrUseLastResponse
	}
	return nil
}

// ScrapeService fetches http://host:port/. A port of 0 means 9123.
func (s *Scraper) ScrapeService(ctx context.Context, host string, port int) (*Snapshot, error) {
	return s.ScrapeURL(ctx, endpointURL(host, port, DefaultServicePort, servicePath), SourceService)
}

// ScrapeHost fetches http://host:port/metrics. A port of 0 means 9103.
func (s *Scraper) ScrapeHost(ctx context.Context, host string, port int) (*Snapshot, error) {
	return s.ScrapeURL(ctx, endpointURL(host, port, DefaultHostPort, hostPath), SourceHost)
}

func endpointURL(host string, port, def int, path string) string {
	if port <= 0 {
		port = def
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + path
}

// ScrapeURL fetches and parses one metrics URL. Errors wrap the adapter's
// typed errors (vdcm.ErrUnreachable, ErrDecode, ErrEndpointFailed,
// ErrNotSupported, ...) so that the supervisor can classify them; a cancelled
// caller context is returned as ctx.Err() unchanged.
func (s *Scraper) ScrapeURL(ctx context.Context, url string, src Source) (*Snapshot, error) {
	tctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	start := s.clock.Now()
	body, scrapedAt, err := s.fetch(tctx, url)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	families, skipped, err := Parse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", vdcm.ErrDecode, url, err)
	}
	return &Snapshot{
		ScrapedAt:    scrapedAt,
		Source:       src,
		Families:     families,
		Bytes:        len(body),
		Duration:     s.clock.Now().Sub(start),
		SkippedLines: skipped,
	}, nil
}

// fetch performs the GET and returns the decoded body and the time at which
// the response headers arrived.
func (s *Scraper) fetch(ctx context.Context, url string) ([]byte, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %v", vdcm.ErrUnreachable, err)
	}
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Accept", "text/plain;version=0.0.4")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: %v", vdcm.ErrUnreachable, err)
	}
	defer resp.Body.Close()
	at := s.clock.Now()
	if resp.StatusCode != http.StatusOK {
		return nil, at, statusError(url, resp)
	}
	body, err := s.readBody(resp)
	if err != nil {
		return nil, at, bodyError(url, err)
	}
	return body, at, nil
}

// readBody decodes gzip when the device used it and enforces the size cap on
// the decoded stream.
func (s *Scraper) readBody(resp *http.Response) ([]byte, error) {
	var r io.Reader = resp.Body
	if resp.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, &decodeError{err}
		}
		defer zr.Close()
		r = zr
	}
	body, err := io.ReadAll(io.LimitReader(r, s.maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > s.maxBytes {
		return nil, ErrTooLarge
	}
	return body, nil
}

// decodeError marks a corrupt-content failure (as opposed to a network one).
type decodeError struct{ err error }

func (e *decodeError) Error() string { return e.err.Error() }
func (e *decodeError) Unwrap() error { return e.err }

func bodyError(url string, err error) error {
	var (
		de      *decodeError
		corrupt flate.CorruptInputError
	)
	switch {
	case errors.Is(err, ErrTooLarge):
		return fmt.Errorf("%w: %s: %w", vdcm.ErrDecode, url, err)
	case errors.As(err, &de), errors.As(err, &corrupt),
		errors.Is(err, gzip.ErrChecksum), errors.Is(err, gzip.ErrHeader):
		return fmt.Errorf("%w: %s: %v", vdcm.ErrDecode, url, err)
	default: // reset, timeout or cancel while the body was streaming
		return fmt.Errorf("%w: %s: %v", vdcm.ErrUnreachable, url, err)
	}
}

// statusError maps an HTTP status to the adapter's typed errors: 404 (and
// 405/410) is ErrNotSupported, 5xx is ErrEndpointFailed, 429 is ErrBusy,
// 401/403 are ErrAuth/ErrForbidden and anything else is ErrDecode.
func statusError(url string, resp *http.Response) error {
	var kind error
	switch code := resp.StatusCode; {
	case code == http.StatusNotFound, code == http.StatusGone, code == http.StatusMethodNotAllowed:
		kind = vdcm.ErrNotSupported
	case code >= 500:
		kind = vdcm.ErrEndpointFailed
	case code == http.StatusTooManyRequests:
		kind = vdcm.ErrBusy
	case code == http.StatusUnauthorized:
		kind = vdcm.ErrAuth
	case code == http.StatusForbidden:
		kind = vdcm.ErrForbidden
	default:
		kind = vdcm.ErrDecode
	}
	head, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	return &vdcm.StatusError{Kind: kind, Status: resp.StatusCode, Path: url, Body: string(head)}
}
