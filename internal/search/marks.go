package search

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"vdcm-monitor/internal/textmatch"
)

// query is one search as the finders see it.
type query struct {
	// param is $1: the text, or, for whole word and regular expression, the pattern PostgreSQL tests with `~*`.
	param string
	// raw is what was typed: the substring that every whole-word hit contains (the entity pre-filter reads it).
	raw string
	// regex is the pattern of a regular-expression search: no substring is a superset of its hits, so the pre-filter is off.
	regex bool
	// pattern is set for whole word and regular expression.
	pattern bool
	// marker finds what to highlight; nil in a plain search, where the page marks the typed text itself.
	marker *marker
}

// args are the parameters of a query whose first ones are the finder's own ($2, ...); the typed text follows for the
// pattern variants, which read it as $5 (or not at all: extra parameters are an error, so only where it is used).
func (q query) args(rest ...any) []any {
	return append([]any{q.param}, rest...)
}

// unsafeJSON is the $3 of the entity queries: the pre-filter is switched off.
func (q query) unsafeJSON() bool { return q.regex || jsonUnsafe(q.raw) }

// withRaw appends the typed text ($5) for the entity queries of the pattern variants.
func (q query) withRaw(args []any) []any {
	if q.pattern {
		return append(args, q.raw)
	}
	return args
}

// finish sets what the hit matched on: the value, shortened around the first match, and for a pattern search the ranges
// to mark in the title, the subtitle and that value (the server decides what matched: the page cannot, because the
// pattern syntax of the database and of the browser differ).
func (q query) finish(it *Item, val string) {
	if q.marker == nil {
		it.Matched = snippet(val, q.raw)
		return
	}
	text, marks := q.marker.item(it.Title, it.Subtitle, val)
	it.Matched, it.Marks = text, marks
}

// Marks are the parts of a hit's texts that matched, as [start, end) offsets in UTF-16 code units (what JavaScript
// string indexes count). Only present for a whole-word or regular-expression search.
type Marks struct {
	Title    [][2]int `json:"title,omitempty"`
	Subtitle [][2]int `json:"subtitle,omitempty"`
	Matched  [][2]int `json:"matched,omitempty"`
}

func (m Marks) empty() bool { return len(m.Title) == 0 && len(m.Subtitle) == 0 && len(m.Matched) == 0 }

const maxMarks = 10

// marker finds the matches of the user's text in the strings of a hit.
type marker struct {
	re   *regexp.Regexp
	word bool
}

// newMarker prepares the marks of a search; nil when the text does not compile (the database still decides the rows;
// there is just nothing to mark).
func newMarker(mode textmatch.Mode, text string) *marker {
	switch {
	case mode.Regex:
		re, err := regexp.Compile("(?i)" + strings.TrimPrefix(text, "(?i)"))
		if err != nil {
			return &marker{}
		}
		return &marker{re: re}
	case mode.Word:
		return &marker{re: regexp.MustCompile("(?i)" + regexp.QuoteMeta(text)), word: true}
	}
	return nil
}

var wordChar = func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// find lists the matches in s as rune ranges: no empty ones, whole words only for a whole-word search, at most maxMarks.
func (m *marker) find(s string) [][2]int {
	if m == nil || m.re == nil || s == "" {
		return nil
	}
	var out [][2]int
	for _, loc := range m.re.FindAllStringIndex(s, -1) {
		if loc[0] == loc[1] {
			continue
		}
		if m.word {
			if r, _ := utf8.DecodeLastRuneInString(s[:loc[0]]); loc[0] > 0 && wordChar(r) {
				continue
			}
			if r, _ := utf8.DecodeRuneInString(s[loc[1]:]); loc[1] < len(s) && wordChar(r) {
				continue
			}
		}
		out = append(out, [2]int{utf8.RuneCountInString(s[:loc[0]]), utf8.RuneCountInString(s[:loc[1]])})
		if len(out) == maxMarks {
			break
		}
	}
	return out
}

// utf16Ranges turns rune ranges of s into UTF-16 code unit ranges.
func utf16Ranges(s string, rr [][2]int) [][2]int {
	if len(rr) == 0 {
		return nil
	}
	units := make([]int, 0, len(s)+1) // units[i] = code units before rune i
	n := 0
	for _, r := range s {
		units = append(units, n)
		n += utf16.RuneLen(r)
	}
	units = append(units, n)
	out := make([][2]int, 0, len(rr))
	for _, r := range rr {
		if r[0] < len(units) && r[1] < len(units) {
			out = append(out, [2]int{units[r[0]], units[r[1]]})
		}
	}
	return out
}

// item returns val shortened around its first match, with the marks of the title, the subtitle and that text.
func (m *marker) item(title, subtitle, val string) (string, *Marks) {
	var marks Marks
	marks.Title = utf16Ranges(title, m.find(title))
	marks.Subtitle = utf16Ranges(subtitle, m.find(subtitle))
	text, rr := m.snippet(val)
	marks.Matched = utf16Ranges(text, rr)
	if marks.empty() {
		return text, nil
	}
	return text, &marks
}

// snippet shortens val to about snippetRunes runes around its first match, like the plain snippet, and returns the
// match ranges (in runes) of the text it returns. Ranges are found in the whole value and then moved and cut: matching
// the shortened text instead would let "^" and "$" match at the cut.
func (m *marker) snippet(val string) (string, [][2]int) {
	rr := m.find(val)
	r := []rune(val)
	if len(r) <= snippetRunes {
		return val, rr
	}
	at := 0
	if len(rr) > 0 {
		at = rr[0][0]
	}
	from := max(0, at-snippetRunes/3)
	to := min(len(r), from+snippetRunes)
	text := string(r[from:to])
	shift := -from
	if from > 0 {
		text = "…" + text
		shift++
	}
	if to < len(r) {
		text += "…"
	}
	kept := make([][2]int, 0, len(rr))
	for _, x := range rr {
		s, e := max(x[0], from), min(x[1], to)
		if s < e {
			kept = append(kept, [2]int{s + shift, e + shift})
		}
	}
	return text, kept
}
