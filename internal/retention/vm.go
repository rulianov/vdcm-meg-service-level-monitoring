package retention

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// VMInfo is the retention of the metrics store as VictoriaMetrics reports it.
// The monitor cannot change or trim it: it is the -retentionPeriod flag of the
// VictoriaMetrics process (VM_RETENTION in deploy/compose/compose.yaml).
type VMInfo struct {
	// Configured is false when the monitor has no tsdb_url.
	Configured bool `json:"configured"`
	Reachable  bool `json:"reachable"`
	// Retention is the flag value as VictoriaMetrics prints it, for example "90d" or "12".
	Retention string `json:"retention,omitempty"`
	// Days is the period in days (a month counts as 31 days, as VictoriaMetrics counts it).
	Days  float64 `json:"days,omitempty"`
	Error string  `json:"error,omitempty"`
}

var flagRetention = regexp.MustCompile(`^-retentionPeriod="?([^"\s]+)"?\s*$`)

// ParseVMRetention converts a -retentionPeriod value to days. VictoriaMetrics
// reads a bare number as months (31 days each) and accepts the suffixes h, d,
// w and y (365 days).
func ParseVMRetention(v string) (float64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, fmt.Errorf("empty retention")
	}
	unit := 31.0 // months
	num := v
	switch last := v[len(v)-1]; last {
	case 'h':
		unit, num = 1.0/24, v[:len(v)-1]
	case 'd':
		unit, num = 1, v[:len(v)-1]
	case 'w':
		unit, num = 7, v[:len(v)-1]
	case 'y':
		unit, num = 365, v[:len(v)-1]
	}
	n, err := strconv.ParseFloat(num, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("cannot read retention %q", v)
	}
	return n * unit, nil
}

// ParseVMFlags extracts the retention from the text of VictoriaMetrics' /flags page.
func ParseVMFlags(r io.Reader) (string, bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if m := flagRetention.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// FetchVMInfo reads the effective retention from baseURL/flags. An empty
// baseURL reports a store that is not configured.
func FetchVMInfo(ctx context.Context, hc *http.Client, baseURL string) VMInfo {
	if baseURL == "" {
		return VMInfo{}
	}
	info := VMInfo{Configured: true}
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/flags", nil)
	if err != nil {
		info.Error = "invalid tsdb_url"
		return info
	}
	res, err := hc.Do(req)
	if err != nil {
		info.Error = "the metrics store cannot be reached"
		return info
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("the metrics store answered %d for /flags", res.StatusCode)
		return info
	}
	info.Reachable = true
	raw, ok := ParseVMFlags(io.LimitReader(res.Body, 4<<20))
	if !ok {
		info.Error = "the metrics store does not report -retentionPeriod"
		return info
	}
	info.Retention = raw
	if d, err := ParseVMRetention(raw); err == nil {
		info.Days = d
	} else {
		info.Error = err.Error()
	}
	return info
}

// vmURL joins a path to the store's base URL.
func vmURL(base, path string) string { return strings.TrimRight(base, "/") + path }

// vmForm posts a form and returns the status and a short body.
func vmForm(ctx context.Context, hc *http.Client, target string, form url.Values) (int, string, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := hc.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return res.StatusCode, strings.TrimSpace(string(b)), nil
}
