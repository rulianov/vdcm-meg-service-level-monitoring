//go:build load

package load

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// SQLStats is a pgx tracer that adds up the time of every statement by its text, so that a load run can say which
// statements the API spends its time in.
type SQLStats struct {
	mu sync.Mutex
	m  map[string]*stmt
}

type stmt struct {
	N     int
	Total time.Duration
	Max   time.Duration
	Full  string // the statement as sent
	Args  []any  // the arguments of its slowest execution
}

type startKey struct{}

type started struct {
	sql  string
	args []any
	at   time.Time
}

// NewSQLStats returns an empty tracer; set it as ConnConfig.Tracer.
func NewSQLStats() *SQLStats { return &SQLStats{m: map[string]*stmt{}} }

func (s *SQLStats) add(full string, args []any, d time.Duration) {
	sql := strings.Join(strings.Fields(full), " ")
	if len(sql) > 400 {
		sql = sql[:400]
	}
	s.mu.Lock()
	st := s.m[sql]
	if st == nil {
		st = &stmt{Full: full}
		s.m[sql] = st
	}
	st.N++
	st.Total += d
	if d > st.Max {
		st.Max, st.Args = d, args
	}
	s.mu.Unlock()
}

// TraceQueryStart implements pgx.QueryTracer.
func (s *SQLStats) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, startKey{}, started{d.SQL, d.Args, time.Now()})
}

// TraceQueryEnd implements pgx.QueryTracer.
func (s *SQLStats) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if v, ok := ctx.Value(startKey{}).(started); ok {
		s.add(v.sql, v.args, time.Since(v.at))
	}
}

// Reset clears the counters.
func (s *SQLStats) Reset() {
	s.mu.Lock()
	s.m = map[string]*stmt{}
	s.mu.Unlock()
}

// Top renders the n statements with the most total time.
func (s *SQLStats) Top(n int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	type kv struct {
		k string
		v *stmt
	}
	var all []kv
	for k, v := range s.m {
		all = append(all, kv{k, v})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].v.Total > all[j].v.Total })
	var b strings.Builder
	b.WriteString("| calls | total | mean | max | statement |\n|---|---|---|---|---|\n")
	for i, x := range all {
		if i >= n {
			break
		}
		fmt.Fprintf(&b, "| %d | %v | %v | %v | `%s` |\n", x.v.N, x.v.Total.Round(time.Millisecond), (x.v.Total / time.Duration(x.v.N)).Round(10*time.Microsecond), x.v.Max.Round(time.Millisecond),
			strings.ReplaceAll(x.k, "|", "\\|"))
	}
	return b.String()
}

// Explain runs EXPLAIN (ANALYZE, BUFFERS) for the n most expensive SELECT statements with the arguments of their
// slowest execution, and returns the plans as Markdown. Only SELECTs are explained: EXPLAIN ANALYZE executes.
func (s *SQLStats) Explain(ctx context.Context, pool interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, n int) string {
	s.mu.Lock()
	type kv struct {
		k string
		v *stmt
	}
	var all []kv
	for k, v := range s.m {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v.Full)), "SELECT") || strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v.Full)), "WITH") || strings.HasPrefix(strings.TrimSpace(v.Full), "(") {
			all = append(all, kv{k, v})
		}
	}
	s.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].v.Total > all[j].v.Total })
	var b strings.Builder
	for i, x := range all {
		if i >= n {
			break
		}
		fmt.Fprintf(&b, "### %d. %d calls, total %v, slowest %v\n\n```sql\n%s\n```\nargs: %v\n\n```\n", i+1, x.v.N, x.v.Total.Round(time.Millisecond), x.v.Max.Round(time.Millisecond), strings.TrimSpace(x.v.Full), x.v.Args)
		rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+x.v.Full, x.v.Args...)
		if err != nil {
			fmt.Fprintf(&b, "explain failed: %v\n```\n\n", err)
			continue
		}
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			b.WriteString(line + "\n")
		}
		rows.Close()
		b.WriteString("```\n\n")
	}
	return b.String()
}
