package scrape

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// capturesDir holds the real scrapes of the five lab vDCMs.
const capturesDir = "../../reference/captures"

var labDevices = []string{"192.0.2.103", "203.0.113.104", "192.0.2.101", "203.0.113.103", "192.0.2.100"}

// loadCapture reads reference/captures/<ip>/metrics-<port>.prom or skips.
func loadCapture(t testing.TB, ip, port string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(capturesDir, ip, "metrics-"+port+".prom"))
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}
	return b
}

func snapshotOf(t testing.TB, ip, port string, src Source) *Snapshot {
	t.Helper()
	body := loadCapture(t, ip, port)
	fams, skipped, err := Parse(body)
	if err != nil {
		t.Fatalf("parse %s:%s: %v", ip, port, err)
	}
	if skipped != 0 {
		t.Fatalf("%s:%s: %d lines skipped, want 0", ip, port, skipped)
	}
	return &Snapshot{Source: src, Families: fams, Bytes: len(body)}
}

// rawSample is produced by the independent line parser below. It shares no
// code with Parse and does not use expfmt.
type rawSample struct {
	name   string
	labels map[string]string
	value  float64
	ts     int64
}

// id is a canonical text of the sample for multiset comparison.
func (r rawSample) id() string {
	keys := make([]string, 0, len(r.labels))
	for k := range r.labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(r.name)
	for _, k := range keys {
		fmt.Fprintf(&b, ",%s=%q", k, r.labels[k])
	}
	fmt.Fprintf(&b, " %s @%d", fmtFloat(r.value), r.ts)
	return b.String()
}

// rawParse reads exposition lines with a deliberately naive scanner: one
// sample per non-comment line, quotes and backslash escapes honoured inside
// label values.
func rawParse(t testing.TB, data []byte) []rawSample {
	t.Helper()
	var out []rawSample
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		s, err := rawLine(line)
		if err != nil {
			t.Fatalf("raw parser, line %d %q: %v", n+1, line, err)
		}
		out = append(out, s)
	}
	return out
}

func rawLine(line string) (rawSample, error) {
	s := rawSample{labels: map[string]string{}}
	i := strings.IndexAny(line, "{ \t")
	if i < 0 {
		return s, fmt.Errorf("no value")
	}
	s.name = line[:i]
	rest := line[i:]
	if rest[0] == '{' {
		var err error
		if rest, err = rawLabels(rest[1:], s.labels); err != nil {
			return s, err
		}
	}
	f := strings.Fields(rest)
	if len(f) < 1 || len(f) > 2 {
		return s, fmt.Errorf("bad value part %q", rest)
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return s, err
	}
	s.value = v
	if len(f) == 2 {
		if s.ts, err = strconv.ParseInt(f[1], 10, 64); err != nil {
			return s, err
		}
	}
	return s, nil
}

// rawLabels consumes `k="v",k2="v2"}` and returns the text after the brace.
func rawLabels(in string, into map[string]string) (string, error) {
	for {
		in = strings.TrimLeft(in, " ,")
		if strings.HasPrefix(in, "}") {
			return in[1:], nil
		}
		eq := strings.Index(in, "=\"")
		if eq < 0 {
			return "", fmt.Errorf("label without value in %q", in)
		}
		name := in[:eq]
		in = in[eq+2:]
		var v strings.Builder
		i := 0
		for ; i < len(in); i++ {
			c := in[i]
			if c == '\\' && i+1 < len(in) {
				i++
				switch in[i] {
				case 'n':
					v.WriteByte('\n')
				default:
					v.WriteByte(in[i])
				}
				continue
			}
			if c == '"' {
				break
			}
			v.WriteByte(c)
		}
		if i >= len(in) {
			return "", fmt.Errorf("unterminated label value")
		}
		into[name] = v.String()
		in = in[i+1:]
	}
}

func countRaw(raw []rawSample, name string) int {
	n := 0
	for _, r := range raw {
		if r.name == name {
			n++
		}
	}
	return n
}

func countRawWhere(raw []rawSample, name string, pred func(rawSample) bool) int {
	n := 0
	for _, r := range raw {
		if r.name == name && pred(r) {
			n++
		}
	}
	return n
}

// parseText parses inline exposition text and fails the test on error.
func parseText(t testing.TB, text string) *Snapshot {
	t.Helper()
	fams, _, err := Parse([]byte(text))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return &Snapshot{Families: fams}
}

func countKind(facts []Fact, k Kind) int {
	n := 0
	for _, f := range facts {
		if f.Kind() == k {
			n++
		}
	}
	return n
}
