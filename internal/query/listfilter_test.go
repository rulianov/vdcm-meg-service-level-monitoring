package query

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestPIDsOf(t *testing.T) {
	for _, c := range []struct {
		name, subject, detail string
		want                  []string
	}{
		{"measure detail", "xCoder 01", `{"measureDetail":{"PID":["481"],"TS":["233.1.1.1:50000"]}}`, []string{"481"}},
		{"several, sorted, without repeats", "", `{"measureDetail":{"PID":["482","481","481"]}}`, []string{"481", "482"}},
		{"the subject is the fallback", "Board 2, UserTag novax, Service 153, PID 503", `{"measureDetail":{}}`, []string{"503"}},
		{"the measure detail wins", "PID 503", `{"measureDetail":{"PID":["481"]}}`, []string{"481"}},
		{"none is an empty list, never nil", "xCoder 01", `{}`, []string{}},
		{"not a PID is dropped", "", `{"measureDetail":{"PID":["abc","99999999"]}}`, []string{}},
		{"broken detail", "", `not json`, []string{}},
		{"no detail", "", ``, []string{}},
	} {
		got := pidsOf(c.subject, []byte(c.detail))
		if got == nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %#v, want %#v", c.name, got, c.want)
		}
	}
}

func TestTimeRangeFilter(t *testing.T) {
	run := func(raw string) (string, []string, string) {
		q, _ := url.ParseQuery(raw)
		var conds []string
		problem := timeRangeFilter(q, "a.opened_at", "a.cleared_at", func(cond string, _ any) { conds = append(conds, cond) })
		return strings.Join(conds, " AND "), conds, problem
	}
	if _, conds, problem := run(""); len(conds) != 0 || problem != "" {
		t.Fatalf("no range: %v %q", conds, problem)
	}
	got, _, problem := run("from=2026-11-07T10:00:00Z&to=2026-11-07T11:00:00Z")
	if problem != "" || got != "a.opened_at <= ? AND (a.cleared_at IS NULL OR a.cleared_at >= ?)" {
		t.Fatalf("range: %q %q", got, problem)
	}
	for raw, want := range map[string]string{
		"from=yesterday": "from must be an RFC 3339 time",
		"to=2026-11-07":  "to must be an RFC 3339 time",
		"from=2026-11-07T11:00:00Z&to=2026-11-07T10:00:00Z": "from must not be after to",
	} {
		if _, _, problem := run(raw); problem != want {
			t.Errorf("%s: %q, want %q", raw, problem, want)
		}
	}
	// A zero-length range is allowed: "what was open at this instant".
	if _, _, problem := run("from=2026-11-07T10:00:00Z&to=2026-11-07T10:00:00Z"); problem != "" {
		t.Fatalf("an instant: %q", problem)
	}
}

func TestFilterTerms(t *testing.T) {
	terms, _, problem := filterTerms(url.Values{"q": {"  PTS   error\t481 "}})
	if problem != "" || !slices.Equal(terms, []string{"PTS", "error", "481"}) {
		t.Fatalf("%v %q", terms, problem)
	}
	if terms, _, _ := filterTerms(url.Values{"q": {"a b c d e f g h i j"}}); len(terms) != maxFilterTerms {
		t.Fatalf("only the first words count: %v", terms)
	}
	if _, _, problem := filterTerms(url.Values{"q": {strings.Repeat("é", maxFilterTextRunes+1)}}); problem == "" {
		t.Fatal("too long")
	}
	if _, _, problem := filterTerms(url.Values{"q": {strings.Repeat("é", maxFilterTextRunes)}}); problem != "" {
		t.Fatalf("the limit counts characters, not bytes: %q", problem)
	}
	if terms, _, _ := filterTerms(url.Values{"q": {"   "}}); len(terms) != 0 {
		t.Fatal("blank is no filter")
	}
}

func TestFilterTermsModes(t *testing.T) {
	terms, mode, problem := filterTerms(url.Values{"q": {"TS loss"}, "qWord": {"true"}})
	if problem != "" || !mode.Word || len(terms) != 2 || terms[0] != `(^|[^[:alnum:]_])TS($|[^[:alnum:]_])` {
		t.Fatalf("whole words: %q %+v %q", terms, mode, problem)
	}
	terms, mode, problem = filterTerms(url.Values{"q": {`ESPORT.*SDR S$`}, "qRegex": {"true"}})
	if problem != "" || !mode.Regex || !slices.Equal(terms, []string{`ESPORT.*SDR S$`}) {
		t.Fatalf("one pattern, spaces kept: %q %+v %q", terms, mode, problem)
	}
	if _, _, problem := filterTerms(url.Values{"q": {"(oops"}, "qRegex": {"true"}}); !strings.Contains(problem, "regular expression") {
		t.Fatalf("a bad pattern is a problem for the user: %q", problem)
	}
	// The same text is no problem when it is matched as plain words.
	if _, _, problem := filterTerms(url.Values{"q": {"(oops"}}); problem != "" {
		t.Fatalf("plain text: %q", problem)
	}
}

func TestTermSQLPlaceholders(t *testing.T) {
	// Every word is bound once per place it is looked for: 5 places for an alarm, 3 for an incident, in either mode.
	for name, c := range map[string]struct {
		sql  string
		want int
	}{
		"alarm": {alarmTermSQL, 5}, "alarm pattern": {alarmTermPatternSQL, 5},
		"incident": {incidentTermSQL, 3}, "incident pattern": {incidentTermPatternSQL, 3},
	} {
		if n := strings.Count(c.sql, "?"); n != c.want {
			t.Errorf("%s: %d placeholders, want %d", name, n, c.want)
		}
	}
	if strings.Contains(alarmTermSQL, "~*") || !strings.Contains(alarmTermPatternSQL, "~* ?::text") || strings.Contains(alarmTermPatternSQL, "strpos") {
		t.Error("the two conditions use different operators")
	}
}

func TestFilterPartsQuotedNames(t *testing.T) {
	terms, names, _, problem := filterParts(url.Values{"q": {`"Service Loss" esport  "ts loss"`}})
	if problem != "" || !slices.Equal(names, []string{"Service Loss", "ts loss"}) || !slices.Equal(terms, []string{"esport"}) {
		t.Fatalf("%q %q %q", terms, names, problem)
	}
	// Whole words keep working for the rest.
	terms, names, mode, _ := filterParts(url.Values{"q": {`"Service Loss" ts`}, "qWord": {"true"}})
	if !mode.Word || len(names) != 1 || len(terms) != 1 || terms[0] != `(^|[^[:alnum:]_])ts($|[^[:alnum:]_])` {
		t.Fatalf("%q %q %+v", terms, names, mode)
	}
	// A regular expression keeps its quotes.
	terms, names, _, problem = filterParts(url.Values{"q": {`"a|b"`}, "qRegex": {"true"}})
	if problem != "" || len(names) != 0 || !slices.Equal(terms, []string{`"a|b"`}) {
		t.Fatalf("%q %q %q", terms, names, problem)
	}
	// The length limit counts the whole text, quotes included; the word count is shared.
	if _, _, _, problem := filterParts(url.Values{"q": {`"` + strings.Repeat("é", maxFilterTextRunes) + `"`}}); problem == "" {
		t.Fatal("too long")
	}
	terms, names, _, _ = filterParts(url.Values{"q": {`"a" "b" "c" "d" 1 2 3 4 5 6 7 8`}})
	if len(names)+len(terms) != maxFilterTerms {
		t.Fatalf("%d names and %d words", len(names), len(terms))
	}
	// An unclosed quote is plain text.
	terms, names, _, _ = filterParts(url.Values{"q": {`"loss`}})
	if len(names) != 0 || !slices.Equal(terms, []string{`"loss`}) {
		t.Fatalf("%q %q", terms, names)
	}
}
