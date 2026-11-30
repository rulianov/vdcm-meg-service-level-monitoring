//go:build load

package load

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Cycle is one periodic loop body.
type Cycle struct {
	Name     string
	Interval time.Duration
	Fn       func(ctx context.Context) error
}

// CycleStat is the measurement of one loop.
type CycleStat struct {
	Name       string
	Interval   time.Duration
	Runs       int
	P50, P95   time.Duration
	Max        time.Duration
	Errors     int
	FirstError string
}

// Activity is what the sampler saw in the database while something ran.
type Activity struct {
	Samples         int
	MaxConns        int           // connections of the database that were not idle
	MaxActive       int           // connections running a statement
	MaxLockWaiters  int           // connections waiting for a lock
	LongestXact     time.Duration // age of the oldest open transaction
	LongestXactSQL  string        // its last statement
	LongestLockWait time.Duration
	LockWaitSQL     string
	PGCPUSeconds    float64 // CPU time used by all postgres processes in the window (shared host: includes others)
}

// Sampler polls pg_stat_activity of one database until stopped.
type Sampler struct {
	pool *pgxpool.Pool
	db   string
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	a    Activity
	cpu0 float64
}

// StartSampler begins sampling every 50 ms.
func StartSampler(ctx context.Context, pool *pgxpool.Pool, db string) *Sampler {
	s := &Sampler{pool: pool, db: db, stop: make(chan struct{}), done: make(chan struct{}), cpu0: pgCPU()}
	go func() {
		defer close(s.done)
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.sample(ctx)
			}
		}
	}()
	return s
}

func (s *Sampler) sample(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.pool.Query(cctx, `SELECT state, wait_event_type, coalesce(extract(epoch FROM now()-xact_start),0), coalesce(extract(epoch FROM now()-state_change),0), left(query, 120)
		FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid() AND backend_type = 'client backend'`, s.db)
	if err != nil {
		return
	}
	defer rows.Close()
	var conns, active, lockers int
	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var state string
		var wt *string
		var xact, sc float64
		var q string
		if err := rows.Scan(&state, &wt, &xact, &sc, &q); err != nil {
			return
		}
		if state != "idle" {
			conns++
		}
		if state == "active" {
			active++
		}
		if wt != nil && *wt == "Lock" {
			lockers++
			if d := time.Duration(sc * float64(time.Second)); d > s.a.LongestLockWait {
				s.a.LongestLockWait, s.a.LockWaitSQL = d, q
			}
		}
		if state != "idle" || xact > 0 {
			if d := time.Duration(xact * float64(time.Second)); d > s.a.LongestXact && !strings.HasPrefix(q, "LISTEN") {
				s.a.LongestXact, s.a.LongestXactSQL = d, q
			}
		}
	}
	s.a.Samples++
	s.a.MaxConns, s.a.MaxActive, s.a.MaxLockWaiters = max(s.a.MaxConns, conns), max(s.a.MaxActive, active), max(s.a.MaxLockWaiters, lockers)
}

// Stop ends the sampling and returns what was seen.
func (s *Sampler) Stop() Activity {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	s.a.PGCPUSeconds = pgCPU() - s.cpu0
	return s.a
}

// pgCPU sums the CPU seconds of every postgres process on the host (ps cputime, 10 ms resolution).
func pgCPU() float64 {
	out, err := exec.Command("ps", "-axo", "cputime,command").Output()
	if err != nil {
		return 0
	}
	var total float64
	for _, l := range strings.Split(string(out), "\n") {
		if !strings.Contains(l, "postgres:") && !strings.Contains(l, "/postgres ") {
			continue
		}
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		total += parseCPU(f[0])
	}
	return total
}

// parseCPU parses ps "[dd-]hh:mm:ss" and macOS "mm:ss.ss".
func parseCPU(s string) float64 {
	days := 0.0
	if i := strings.Index(s, "-"); i > 0 {
		d, _ := strconv.Atoi(s[:i])
		days, s = float64(d), s[i+1:]
	}
	parts := strings.Split(s, ":")
	sec := 0.0
	for _, p := range parts {
		v, _ := strconv.ParseFloat(p, 64)
		sec = sec*60 + v
	}
	return days*86400 + sec
}

// Measure runs every cycle `runs` times, one after the other, with the sampler on, and returns the statistics.
func Measure(ctx context.Context, pool *pgxpool.Pool, db string, cycles []Cycle, runs int, logf Logf) ([]CycleStat, map[string]Activity) {
	var stats []CycleStat
	act := map[string]Activity{}
	for _, c := range cycles {
		s := StartSampler(ctx, pool, db)
		var d []time.Duration
		st := CycleStat{Name: c.Name, Interval: c.Interval}
		for i := 0; i < runs; i++ {
			t0 := time.Now()
			err := c.Fn(ctx)
			d = append(d, time.Since(t0))
			if err != nil {
				st.Errors++
				if st.FirstError == "" {
					st.FirstError = err.Error()
				}
			}
		}
		a := s.Stop()
		st.Runs, st.P50, st.P95, st.Max = runs, Quantile(d, 0.5), Quantile(d, 0.95), Quantile(d, 1)
		stats = append(stats, st)
		act[c.Name] = a
		logf("%-28s interval %-6v runs %d  p50 %-9v p95 %-9v max %-9v err %d  | db: maxActive %d, lockWaiters %d, longestXact %v, cpu %.1fs  %s",
			c.Name, c.Interval, runs, st.P50.Round(time.Microsecond), st.P95.Round(time.Microsecond), st.Max.Round(time.Microsecond), st.Errors,
			a.MaxActive, a.MaxLockWaiters, a.LongestXact.Round(time.Millisecond), a.PGCPUSeconds, st.FirstError)
	}
	return stats, act
}

// SortedKeys is a helper for stable output.
func SortedKeys[V any](m map[string]V) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// Table renders cycle statistics as a Markdown table.
func Table(stats []CycleStat, act map[string]Activity) string {
	var b strings.Builder
	b.WriteString("| Loop | Interval | p50 | p95 | max | longest xact | max lock waiters | PG CPU (s) |\n|---|---|---|---|---|---|---|---|\n")
	for _, s := range stats {
		a := act[s.Name]
		fmt.Fprintf(&b, "| %s | %v | %v | %v | %v | %v | %d | %.1f |\n", s.Name, s.Interval, s.P50.Round(time.Millisecond), s.P95.Round(time.Millisecond), s.Max.Round(time.Millisecond),
			a.LongestXact.Round(time.Millisecond), a.MaxLockWaiters, a.PGCPUSeconds)
	}
	return b.String()
}
