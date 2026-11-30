//go:build load

package load

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	mrand "math/rand"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// IDs are real identifiers the virtual users ask for.
type IDs struct {
	Services      []string // every active service
	AlarmServices []string // services with an open alarm
	VDCMs         []string
	Incidents     []string
	Terms         []string // search terms
	Channels      []string
}

// SampleIDs reads identifiers from the database, in a fixed order, so runs are comparable.
func SampleIDs(ctx context.Context, pool *pgxpool.Pool) (IDs, error) {
	var ids IDs
	var err error
	get := func(dst *[]string, q string) {
		if err != nil {
			return
		}
		*dst, err = idsOf(ctx, pool, q)
	}
	get(&ids.Services, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY md5(id::text) LIMIT 2000`)
	get(&ids.AlarmServices, `SELECT DISTINCT m.service_id::text FROM alarm a JOIN service_member m ON m.entity_id = a.entity_id
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL WHERE a.state IN ('open','flapping','clearing') ORDER BY 1 LIMIT 300`)
	get(&ids.VDCMs, `SELECT id::text FROM vdcm ORDER BY name`)
	get(&ids.Incidents, `SELECT id::text FROM incident ORDER BY opened_at DESC LIMIT 300`)
	get(&ids.Channels, `SELECT DISTINCT channel_id FROM service WHERE retired_at IS NULL AND channel_id <> '' ORDER BY 1 LIMIT 300`)
	ids.Terms = []string{"News", "Sport", "Movies HD", "Kids", "Music", "CH001", "CH0420", "gw-0", "tc-01", "Premier", "Weather 5", "CC Error", "TS Loss", "172.20.0", "xyz-none"}
	if err == nil && len(ids.Services) == 0 {
		err = fmt.Errorf("no services in the database: run the dataset build first")
	}
	return ids, err
}

// Users creates n viewer accounts with a live session each and returns the session cookie values. The password hash is
// empty, so these accounts can never sign in; the sessions are the only way in.
func Users(ctx context.Context, pool *pgxpool.Pool, n int) ([]string, error) {
	var out []string
	for i := 0; i < n; i++ {
		var uid string
		if err := pool.QueryRow(ctx, `INSERT INTO app_user (username, role) VALUES ($1,'viewer')
			ON CONFLICT (username) DO UPDATE SET role='viewer' RETURNING id::text`, fmt.Sprintf("loaduser%02d", i)).Scan(&uid); err != nil {
			return nil, err
		}
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		cookie := hex.EncodeToString(b)
		if _, err := pool.Exec(ctx, `INSERT INTO session (id, user_id, csrf_token, expires_at) VALUES ($1,$2::uuid,'x', now() + interval '12 hours')`, HashToken(cookie), uid); err != nil {
			return nil, err
		}
		out = append(out, cookie)
	}
	return out, nil
}

// Endpoint is one request type of the read mix.
type Endpoint struct {
	Name   string
	Weight int
	Path   func(r *mrand.Rand, ids *IDs) string
}

func pick(r *mrand.Rand, s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[r.Intn(len(s))]
}

func esc(s string) string { return url.QueryEscape(s) }

// IsReport tells the reports over the whole fleet, which take seconds by nature: they run on a profile of their own
// and not in the mix of the interactive pages.
func IsReport(e Endpoint) bool { return strings.HasPrefix(e.Name, "report") }

// Mix is the realistic read mix of the web UI: the overview and lists the pages poll, detail pages, search, path,
// timeline and reports.
func Mix() []Endpoint {
	day := func() string { // a one-day window ending now, as the timeline and charts ask
		return "from=" + esc(time.Now().Add(-24*time.Hour).UTC().Format(time.RFC3339))
	}
	return []Endpoint{
		{"overview", 20, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/overview" }},
		{"services", 10, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?limit=100" }},
		{"services page N", 3, func(r *mrand.Rand, ids *IDs) string {
			return fmt.Sprintf("/api/v1/services?limit=100&cursor=%d", 100*r.Intn(90))
		}},
		{"services state filter", 5, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?limit=100&state=ALARM&state=WARNING" }},
		{"services group=channel", 7, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?group=channel&limit=100" }},
		{"services group=channel q", 2, func(r *mrand.Rand, ids *IDs) string {
			return "/api/v1/services?group=channel&limit=100&q=" + esc(pick(r, ids.Terms))
		}},
		{"services q", 4, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?limit=100&q=" + esc(pick(r, ids.Terms)) }},
		{"services vdcm filter", 4, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?limit=100&vdcmId=" + pick(r, ids.VDCMs) }},
		{"services function filter", 2, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services?limit=100&function=abr" }},
		{"service detail", 12, func(r *mrand.Rand, ids *IDs) string {
			if r.Intn(3) == 0 {
				return "/api/v1/services/" + pick(r, ids.AlarmServices)
			}
			return "/api/v1/services/" + pick(r, ids.Services)
		}},
		{"service path", 6, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/services/" + pick(r, ids.Services) + "/path" }},
		{"service timeline", 4, func(r *mrand.Rand, ids *IDs) string {
			return "/api/v1/services/" + pick(r, ids.Services) + "/timeline?" + day()
		}},
		{"service availability", 3, func(r *mrand.Rand, ids *IDs) string {
			return "/api/v1/services/" + pick(r, ids.Services) + "/availability"
		}},
		{"alarms open", 8, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/alarms?limit=100" }},
		{"alarms filtered", 4, func(r *mrand.Rand, ids *IDs) string {
			switch r.Intn(3) {
			case 0:
				return "/api/v1/alarms?limit=100&severity=critical&severity=major"
			case 1:
				return "/api/v1/alarms?limit=100&vdcmId=" + pick(r, ids.VDCMs)
			}
			return "/api/v1/alarms?limit=100&serviceId=" + pick(r, ids.AlarmServices)
		}},
		{"alarms cleared 24h", 2, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/alarms?limit=100&state=cleared&" + day() }},
		{"incidents open", 6, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/incidents?limit=100" }},
		{"incidents resolved", 2, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/incidents?state=resolved&limit=100" }},
		{"incident detail", 2, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/incidents/" + pick(r, ids.Incidents) }},
		{"search", 5, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/search?q=" + esc(pick(r, ids.Terms)) }},
		{"vdcm entities", 1, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/vdcms/" + pick(r, ids.VDCMs) + "/entities" }},
		{"report availability", 2, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/reports/availability?groupBy=service" }},
		{"report availability by vdcm", 1, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/reports/availability?groupBy=vdcm" }},
		{"report top-offenders", 1, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/reports/top-offenders" }},
		{"ha-groups", 1, func(r *mrand.Rand, ids *IDs) string { return "/api/v1/ha-groups" }},
	}
}

// Sample is one finished request.
type Sample struct {
	Dur    time.Duration
	Status int
	Bytes  int
}

// EndpointStats is the result for one endpoint.
type EndpointStats struct {
	Name          string
	N, Errors     int
	P50, P95, P99 time.Duration
	Max           time.Duration
	AvgBytes      int
	Codes         map[int]int
}

// RunConfig describes one load run.
type RunConfig struct {
	BaseURL            string
	Cookies            []string // one session per virtual user
	Duration           time.Duration
	ThinkMin, ThinkMax time.Duration
	Seed               int64
	CookieName         string
	Mix                []Endpoint
	// Only, if set, restricts the run to the named endpoints; ExcludeReports leaves out the fleet reports.
	Only           []string
	ExcludeReports bool
}

// Result is a finished run.
type Result struct {
	Wall      time.Duration
	Requests  int
	Errors    int
	PerSecond float64
	Stats     []EndpointStats
	All       EndpointStats
}

// Run starts one virtual user per cookie. Each loops: pick an endpoint by weight, request it, wait for the think time.
func Run(ctx context.Context, cfg RunConfig, ids *IDs) Result {
	mix := cfg.Mix
	if cfg.ExcludeReports {
		var m []Endpoint
		for _, e := range mix {
			if !IsReport(e) {
				m = append(m, e)
			}
		}
		mix = m
	}
	if len(cfg.Only) > 0 {
		var m []Endpoint
		for _, e := range mix {
			for _, o := range cfg.Only {
				if e.Name == o {
					m = append(m, e)
				}
			}
		}
		mix = m
	}
	total := 0
	for _, e := range mix {
		total += e.Weight
	}
	tr := &http.Transport{MaxIdleConns: 256, MaxIdleConnsPerHost: 256, IdleConnTimeout: 30 * time.Second}
	client := &http.Client{Transport: tr, Timeout: 60 * time.Second}
	var mu sync.Mutex
	samples := map[string][]Sample{}
	codes := map[string]map[int]int{}
	deadline := time.Now().Add(cfg.Duration)
	var wg sync.WaitGroup
	started := time.Now()
	for u, cookie := range cfg.Cookies {
		wg.Add(1)
		go func(u int, cookie string) {
			defer wg.Done()
			r := mrand.New(mrand.NewSource(cfg.Seed + int64(u)*7919))
			time.Sleep(time.Duration(r.Int63n(int64(time.Second)))) // spread the start
			for time.Now().Before(deadline) && ctx.Err() == nil {
				n := r.Intn(total)
				var ep Endpoint
				for _, e := range mix {
					if n < e.Weight {
						ep = e
						break
					}
					n -= e.Weight
				}
				path := ep.Path(r, ids)
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cfg.BaseURL+path, nil)
				req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: cookie})
				t0 := time.Now()
				resp, err := client.Do(req)
				s := Sample{}
				if err != nil {
					s.Status = -1
				} else {
					b, _ := io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					s.Status, s.Bytes = resp.StatusCode, int(b)
				}
				s.Dur = time.Since(t0)
				mu.Lock()
				samples[ep.Name] = append(samples[ep.Name], s)
				if codes[ep.Name] == nil {
					codes[ep.Name] = map[int]int{}
				}
				codes[ep.Name][s.Status]++
				mu.Unlock()
				if cfg.ThinkMax > 0 {
					time.Sleep(cfg.ThinkMin + time.Duration(r.Int63n(int64(cfg.ThinkMax-cfg.ThinkMin)+1)))
				}
			}
		}(u, cookie)
	}
	wg.Wait()
	res := Result{Wall: time.Since(started)}
	var all []Sample
	names := make([]string, 0, len(samples))
	for n := range samples {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		st := summarize(n, samples[n])
		st.Codes = codes[n]
		res.Stats = append(res.Stats, st)
		all = append(all, samples[n]...)
	}
	res.All = summarize("ALL", all)
	res.Requests, res.Errors = res.All.N, res.All.Errors
	res.PerSecond = float64(res.Requests) / res.Wall.Seconds()
	return res
}

func summarize(name string, s []Sample) EndpointStats {
	st := EndpointStats{Name: name, N: len(s)}
	var d []time.Duration
	bytes := 0
	for _, x := range s {
		d = append(d, x.Dur)
		bytes += x.Bytes
		if x.Status < 200 || x.Status >= 300 {
			st.Errors++
		}
	}
	st.P50, st.P95, st.P99, st.Max = Quantile(d, 0.5), Quantile(d, 0.95), Quantile(d, 0.99), Quantile(d, 1)
	if len(s) > 0 {
		st.AvgBytes = bytes / len(s)
	}
	return st
}

// Markdown renders the result as a table.
func (r Result) Markdown() string {
	var b strings.Builder
	b.WriteString("| Endpoint | n | err | p50 | p95 | p99 | max | avg KB |\n|---|---|---|---|---|---|---|---|\n")
	row := func(s EndpointStats) {
		fmt.Fprintf(&b, "| %s | %d | %d | %v | %v | %v | %v | %.1f |\n", s.Name, s.N, s.Errors, ms(s.P50), ms(s.P95), ms(s.P99), ms(s.Max), float64(s.AvgBytes)/1024)
	}
	for _, s := range r.Stats {
		row(s)
	}
	row(r.All)
	fmt.Fprintf(&b, "\n%d requests in %v = %.1f req/s, %d errors\n", r.Requests, r.Wall.Round(time.Second), r.PerSecond, r.Errors)
	return b.String()
}

func ms(d time.Duration) string {
	return fmt.Sprintf("%.1f ms", math.Round(float64(d)/float64(time.Millisecond)*10)/10)
}
