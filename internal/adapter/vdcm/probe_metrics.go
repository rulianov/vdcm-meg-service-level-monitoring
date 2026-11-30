package vdcm

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MetricsCheck is the result of probing one Prometheus endpoint of a vDCM.
type MetricsCheck struct {
	OK       bool
	Status   int
	Bytes    int64
	Families int // number of "# TYPE" lines seen
	Latency  time.Duration
	Error    string
}

// CheckMetrics fetches a metrics endpoint (http://host:port/path) and counts
// the metric families, to confirm that it really serves Prometheus text. The
// endpoints need no credentials. Only the start of the body is parsed.
func CheckMetrics(ctx context.Context, host string, port int, path string, timeout time.Duration) MetricsCheck {
	var res MetricsCheck
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	start := time.Now()
	resp, err := (&http.Client{Timeout: timeout, CheckRedirect: sameHostRedirects}).Do(req)
	if err != nil {
		res.Error = classifyTransport(err).Error()
		return res
	}
	defer resp.Body.Close()
	res.Status, res.Latency = resp.StatusCode, time.Since(start)
	if resp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return res
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		res.Bytes += int64(len(line)) + 1
		if strings.HasPrefix(line, "# TYPE ") {
			res.Families++
		}
		if res.Bytes > 4<<20 && res.Families > 0 {
			break
		}
	}
	res.OK = res.Families > 0
	if !res.OK {
		res.Error = "response is not Prometheus text"
	}
	return res
}

// FetchTimeZoneOffset reads the device's UTC offset in seconds from its host
// metrics (node_time_zone_offset_seconds). Alarm timestamps are device-local
// and carry no zone, so this is what makes them comparable.
func FetchTimeZoneOffset(ctx context.Context, host string, port int, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/metrics"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := (&http.Client{Timeout: timeout, CheckRedirect: sameHostRedirects}).Do(req)
	if err != nil {
		return 0, classifyTransport(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%w: HTTP %d", ErrEndpointFailed, resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "node_time_zone_offset_seconds") {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		if i < 0 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(line[i+1:]), 64)
		if err != nil {
			continue
		}
		return int(v), nil
	}
	return 0, fmt.Errorf("%w: node_time_zone_offset_seconds not found", ErrDecode)
}
