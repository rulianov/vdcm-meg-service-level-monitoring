//go:build integration

package textmatch

import (
	"context"
	"os"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Every pattern Regex accepts has to run on PostgreSQL without an error and give the answer Go gives for the pattern as
// the user wrote it (the highlighting uses Go, the rows come from PostgreSQL).
func TestPatternsAgreeWithPostgreSQL(t *testing.T) {
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	samples := []string{"TS 233.31.1.8:50000", "Events dropped", "ESPORT 1080 SDR S", "ts", "vdcm-gw-tc-pkg-us-east", "a.b", "a*b", "[x]", "x{", "ab12", "Alerts", "été", "line1 line2", "", "a{b"}
	patterns := []string{
		`\bts\b`, `\Bts`, `ts\z`, `^ts`, `ts$`, `^$`, `(events|alerts)`, `esport.*s$`, `[[:alpha:]]+\d`, `[^[:digit:]x]{3}`, `(?i)ESPORT`, `(?:ab)+`,
		`a{2,5}`, `a{,3}`, `x{`, `\d+\.\d+`, `\w+-\w+`, `[\d.]+:`, `a.*?b`, `[]x]`, `[a[b]`, `\.\*`, `a\*b`, `\[x\]`, `\s`, `\S+\s\S+`,
		`é`, `été`, `^[[:upper:]]`, `[[:space:]]`, `\bdropped\b`, `a{`, `.`,
	}
	for _, p := range patterns {
		pg, err := Regex(p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		re := regexp.MustCompile("(?i)" + p)
		for _, s := range samples {
			var got bool
			if err := conn.QueryRow(ctx, `SELECT $1::text ~* $2::text`, s, pg).Scan(&got); err != nil {
				t.Errorf("%s (as %s) on %q: %v", p, pg, s, err)
				continue
			}
			if want := re.MatchString(s); got != want {
				t.Errorf("%s (as %s) on %q: PostgreSQL %v, Go %v", p, pg, s, got, want)
			}
		}
	}
	// Whole words: the pattern Word builds.
	for term, want := range map[string]map[string]bool{
		"ts":   {"TS 233.31.1.8:50000": true, "Events dropped": false, "ts": true, "Alerts": false, "x-ts-y": true, "its": false},
		"1.8":  {"TS 233.31.1.8:50000": true, "ip 1.8 x": true, "1x8": false},
		"a.b":  {"a.b": true, "axb": false},
		"loss": {"Service Loss": true, "lossless": false, "Loss.": true},
	} {
		for s, w := range want {
			var got bool
			if err := conn.QueryRow(ctx, `SELECT $1::text ~* $2::text`, s, Word(term)).Scan(&got); err != nil || got != w {
				t.Errorf("word %q in %q: %v (%v), want %v", term, s, got, err, w)
			}
		}
	}
	// An unsupported pattern that slipped through would be a 2201B: it is recognised.
	err = conn.QueryRow(ctx, `SELECT 'a' ~* '(?P<n>a)'`).Scan(new(bool))
	if !IsPatternError(err) {
		t.Errorf("a pattern PostgreSQL refuses is not recognised: %v", err)
	}
}
