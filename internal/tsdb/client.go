package tsdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxResponse caps what the client reads from the store.
const maxResponse = 64 << 20

// ErrUnavailable wraps every failure to get an answer from the store (connect,
// timeout, 5xx, unreadable body). A rejected query (4xx) is a *QueryError.
var ErrUnavailable = errors.New("metrics store unavailable")

// QueryError is a query the store refused (bad expression, too many series).
type QueryError struct {
	Status  int
	Message string
}

func (e *QueryError) Error() string {
	return fmt.Sprintf("metrics store rejected the query (%d): %s", e.Status, e.Message)
}

// Client queries a VictoriaMetrics instance through its Prometheus-compatible
// HTTP API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// Timeout bounds one request (default 30 s).
	Timeout time.Duration
}

// Series is one result series of a range query.
type Series struct {
	Labels map[string]string
	Points []Point
}

// Point is one value; NaN means the store returned a non-finite number.
type Point struct {
	T int64 // unix seconds
	V float64
}

// Sample is one result of an instant query.
type Sample struct {
	Labels map[string]string
	Point  Point
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// QueryRange runs an expression over [start, end] with the given step.
func (c *Client) QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Series, error) {
	form := url.Values{
		"query": {query},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.FormatInt(int64(step/time.Second), 10)},
	}
	var data struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string    `json:"metric"`
			Values [][2]json.RawMessage `json:"values"`
		} `json:"result"`
	}
	if err := c.post(ctx, "/api/v1/query_range", form, &data); err != nil {
		return nil, err
	}
	out := make([]Series, 0, len(data.Result))
	for _, r := range data.Result {
		s := Series{Labels: r.Metric, Points: make([]Point, 0, len(r.Values))}
		for _, v := range r.Values {
			p, ok := parsePoint(v)
			if ok {
				s.Points = append(s.Points, p)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// Query runs an instant query at the given time.
func (c *Client) Query(ctx context.Context, query string, at time.Time) ([]Sample, error) {
	form := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}}
	var data struct {
		Result []struct {
			Metric map[string]string  `json:"metric"`
			Value  [2]json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := c.post(ctx, "/api/v1/query", form, &data); err != nil {
		return nil, err
	}
	out := make([]Sample, 0, len(data.Result))
	for _, r := range data.Result {
		if p, ok := parsePoint(r.Value); ok {
			out = append(out, Sample{Labels: r.Metric, Point: p})
		}
	}
	return out, nil
}

// Health pings /health.
func (c *Client) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/health", nil)
	if err != nil {
		return err
	}
	res, err := c.http().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: /health returned %d", ErrUnavailable, res.StatusCode)
	}
	return nil
}

func parsePoint(v [2]json.RawMessage) (Point, bool) {
	var ts float64
	if json.Unmarshal(v[0], &ts) != nil {
		return Point{}, false
	}
	var s string
	if json.Unmarshal(v[1], &s) != nil {
		return Point{}, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) {
		f = math.NaN()
	}
	return Point{T: int64(ts), V: f}, true
}

func (c *Client) post(ctx context.Context, path string, form url.Values, data any) error {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := c.http().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if len(body) > maxResponse {
		return &QueryError{Status: http.StatusRequestEntityTooLarge, Message: "result too large"}
	}
	if res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("%w: %d %s", ErrUnavailable, res.StatusCode, snippet(body))
	}
	if res.StatusCode/100 != 2 {
		return &QueryError{Status: res.StatusCode, Message: snippet(body)}
	}
	var env struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("%w: unreadable answer: %v", ErrUnavailable, err)
	}
	if env.Status != "success" {
		return &QueryError{Status: http.StatusBadRequest, Message: env.Error}
	}
	if err := json.Unmarshal(env.Data, data); err != nil {
		return fmt.Errorf("%w: unreadable answer: %v", ErrUnavailable, err)
	}
	return nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
