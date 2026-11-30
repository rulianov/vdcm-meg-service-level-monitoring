package search

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/textmatch"
)

func TestMarkerWholeWordChecksNeighbours(t *testing.T) {
	m := newMarker(textmatch.Mode{Word: true}, "ts")
	got := m.find("Events ts, TS233 x-ts_ (TS) its")
	// "ts" and "TS" in parentheses and the one after a comma; "TS233", "ts_" and "its" are parts of longer words.
	want := [][2]int{{7, 9}, {24, 26}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestMarkerRegexDropsEmptyMatchesAndCaps(t *testing.T) {
	m := newMarker(textmatch.Mode{Regex: true}, `x*`)
	if got := m.find("abc"); len(got) != 0 {
		t.Fatalf("empty matches are not marks: %v", got)
	}
	m = newMarker(textmatch.Mode{Regex: true}, `a`)
	if got := m.find(strings.Repeat("a", 50)); len(got) != maxMarks {
		t.Fatalf("at most %d marks: %d", maxMarks, len(got))
	}
	if newMarker(textmatch.Mode{Regex: true}, `(ab`).find("ab") != nil {
		t.Fatal("a pattern that does not compile marks nothing")
	}
	if newMarker(textmatch.Mode{}, "x") != nil {
		t.Fatal("a plain search has no marker: the page marks the text itself")
	}
}

func TestUTF16Ranges(t *testing.T) {
	s := "Дом 🙂 ts"
	m := newMarker(textmatch.Mode{Regex: true}, `ts`)
	rr := m.find(s)
	if len(rr) != 1 || rr[0] != [2]int{6, 8} { // runes: Д о м space emoji space t s
		t.Fatalf("runes %v", rr)
	}
	if got := utf16Ranges(s, rr); len(got) != 1 || got[0] != [2]int{7, 9} {
		t.Fatalf("code units %v: the emoji is two", got)
	}
}

func TestSnippetMarksDoNotAnchorAtTheCut(t *testing.T) {
	val := strings.Repeat("a", 200) + "ts" + strings.Repeat("b", 200)
	m := newMarker(textmatch.Mode{Regex: true}, `^ts`) // matches nowhere in the value
	text, rr := m.snippet(val)
	if len(rr) != 0 {
		t.Fatalf("the cut must not make ^ match: %q %v", text, rr)
	}
	m = newMarker(textmatch.Mode{Regex: true}, `ts`)
	text, rr = m.snippet(val)
	if len(rr) != 1 || string([]rune(text)[rr[0][0]:rr[0][1]]) != "ts" || !strings.HasPrefix(text, "…") {
		t.Fatalf("%q %v", text, rr)
	}
}
