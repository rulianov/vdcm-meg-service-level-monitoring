package textmatch

import (
	"net/url"
	"strings"
	"testing"
)

func TestFromQuery(t *testing.T) {
	cases := []struct {
		q    url.Values
		want Mode
	}{
		{url.Values{}, Mode{}},
		{url.Values{"qWord": {"true"}}, Mode{Word: true}},
		{url.Values{"qWord": {"1"}}, Mode{Word: true}},
		{url.Values{"qRegex": {"true"}}, Mode{Regex: true}},
		{url.Values{"qRegex": {"true"}, "qWord": {"true"}}, Mode{Regex: true}}, // a pattern writes its own boundaries
		{url.Values{"qWord": {"false"}, "qRegex": {"no"}}, Mode{}},
	}
	for _, c := range cases {
		if got := FromQuery(c.q); got != c.want {
			t.Errorf("%v: got %+v, want %+v", c.q, got, c.want)
		}
	}
}

func TestTerms(t *testing.T) {
	sub, _ := Mode{}.Terms("  input   loss ", 8, 120)
	if strings.Join(sub, "|") != "input|loss" {
		t.Errorf("substring: %q", sub)
	}
	word, _ := Mode{Word: true}.Terms("TS 192.0.2.3", 8, 120)
	if len(word) != 2 || word[0] != `(^|[^[:alnum:]_])TS($|[^[:alnum:]_])` || !strings.Contains(word[1], `192\.0\.2\.3`) {
		t.Errorf("whole word: %q", word)
	}
	re, problem := Mode{Regex: true}.Terms(`ESPORT.* SDR\b`, 8, 120)
	if problem != "" || len(re) != 1 || re[0] != `ESPORT.* SDR\y` {
		t.Errorf("regex: %q %q", re, problem)
	}
	if _, problem := (Mode{Regex: true}).Terms(`(ab`, 8, 120); !strings.HasPrefix(problem, "q is not a valid regular expression: ") {
		t.Errorf("bad pattern: %q", problem)
	}
	if _, problem := (Mode{Regex: true}).Terms(`(a)\1`, 8, 120); problem == "" {
		t.Error("a backreference is not accepted")
	}
	if _, problem := (Mode{Regex: true}).Terms(`(?=a)b`, 8, 120); problem == "" {
		t.Error("lookahead is not accepted")
	}
	if _, problem := (Mode{}).Terms(strings.Repeat("é", 121), 8, 120); problem == "" {
		t.Error("too long")
	}
	if terms, problem := (Mode{Regex: true}).Terms("   ", 8, 120); len(terms) != 0 || problem != "" {
		t.Errorf("blank: %q %q", terms, problem)
	}
}

func TestRegexTranslationAndRefusals(t *testing.T) {
	ok := map[string]string{
		`\bts\b`:        `\yts\y`,
		`\Bts`:          `\Yts`,
		`ts\z`:          `ts\Z`,
		`a\\b`:          `a\\b`,    // an escaped backslash followed by b
		`[]x]\b`:        `[\]x]\y`, // "]" first in a class is a member (written escaped)
		`[[:alpha:]]\b`: `[[:alpha:]]\y`,
		`[^[:digit:]x]`: `[^[:digit:]x]`,
		`(?i)ESPORT`:    `ESPORT`, // matching ignores case anyway
		`(?:ab)+c`:      `(?:ab)+c`,
		`a{2,5}`:        `a{2,5}`,
		`a{255}`:        `a{255}`,
		`a{,3}`:         `a\{,3}`, // no repeat: ordinary characters in both syntaxes
		`x{`:            `x\{`,
		`\d+\s\w`:       `\d+\s\w`,
		`[\d.]`:         `[\d.]`,
		`a.*?b`:         `a.*?b`,
		`ts`:            `ts`,
		`[a[b]`:         `[a\[b]`,
		`\.\*`:          `\.\*`,
	}
	for in, want := range ok {
		got, err := Regex(in)
		if err != nil || got != want {
			t.Errorf("%s: got %q (%v), want %q", in, got, err, want)
		}
	}
	// Valid in Go, but PostgreSQL reads it differently or refuses it: said so, not passed on.
	for _, bad := range []string{
		`a(?i)b`, `(?s).`, `(?m)^a`, `(?U)a+`, `(?i:ab)`, `(?P<n>a)`, // flags and named groups
		`\pL`, `\p{Greek}`, `\PL`, `\Qa.b\E`, `\C`, `\x41`, `\x{41}`, // escapes
		`[[:word:]]`, `[[:^alpha:]]`, `[[:ascii:]]`, `[\D]`, `[\S]`, `[\W]`, // classes
		`a{256}`, `a{1,300}`, // repeats
	} {
		if got, err := Regex(bad); err == nil {
			t.Errorf("%s: accepted as %q", bad, got)
		}
	}
	for _, bad := range []string{`(ab`, `a**`, `(a)\1`, `(?=a)b`, `[z-a]`} {
		if _, err := Regex(bad); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

func TestMatchesEmpty(t *testing.T) {
	for p, want := range map[string]bool{`.*`: true, `a*`: true, `^`: true, `ts|`: true, `(?i)x?`: true, `ts`: false, `^ts$`: false, `a+`: false, `\bts\b`: false} {
		if MatchesEmpty(p) != want {
			t.Errorf("%q: %v, want %v", p, !want, want)
		}
	}
}

func TestSplitQuoted(t *testing.T) {
	cases := []struct {
		in    string
		names []string
		rest  string
	}{
		{`service loss`, nil, `service loss`},
		{`"Service Loss"`, []string{"Service Loss"}, ``},
		{`"Service   Loss"  esport`, []string{"Service Loss"}, `esport`},
		{`input "TS Loss" esport "CC Error"`, []string{"TS Loss", "CC Error"}, `input esport`},
		{`pre"Service Loss"post`, []string{"Service Loss"}, `pre post`},
		{`""`, nil, ``},
		{`" "  x`, nil, `x`},
		{`"unclosed name`, nil, `"unclosed name`},
		{`"Service Loss" "open`, []string{"Service Loss"}, `"open`},
	}
	for _, c := range cases {
		names, rest := SplitQuoted(c.in)
		if strings.Join(names, "|") != strings.Join(c.names, "|") || rest != c.rest {
			t.Errorf("%q: %q %q, want %q %q", c.in, names, rest, c.names, c.rest)
		}
	}
}
