//go:build integration

package query

import (
	"net/url"
	"slices"
	"testing"
	"time"
)

// The three ways to match the text filter (internal/textmatch): substring, whole word, regular expression. All ignore case.

func TestAlarmsTextFilterModes(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	p := "mode" + e.tag
	a := "Service Loss " + p
	b := "Events dropped " + p
	c := "Alerts " + p
	e.insertAlarm(a, "Board 1, Port 1, TS 233.31.1.8:50000, Service 1", `{}`, now.Add(-time.Hour), time.Time{}, "")
	e.insertAlarm(b, "nothing here", `{}`, now.Add(-time.Hour), time.Time{}, "")
	e.insertAlarm(c, "x", `{}`, now.Add(-time.Hour), time.Time{}, "")

	list := func(extra string, q string) []string {
		return e.alarmList("state=all&name=" + p + "&" + extra + "&q=" + url.QueryEscape(q)).names()
	}
	only := func(extra, q string, want ...string) {
		t.Helper()
		slices.Sort(want)
		if got := list(extra, q); !slices.Equal(got, want) {
			t.Fatalf("%s q=%q: %v, want %v", extra, q, got, want)
		}
	}
	// A substring is anywhere: "ts" is in "TS 233...", "Events" and "Alerts".
	only("", "ts", a, b, c)
	only("", "TS", a, b, c)
	// A whole word is a word of its own, whatever the case.
	only("qWord=true", "ts", a)
	only("qWord=true", "TS", a)
	only("qWord=true", "ev") // part of "Events" only
	only("qWord=true", "events", b)
	only("qWord=true", "service loss", a) // two words, both have to be found
	only("qWord=true", "233.31.1.8", a)   // the dots are dots
	only("qWord=true", "233x31x1x8")      // and not "any character"
	only("qWord=true", "1", a)            // "Board 1": a number is a word as well
	only("qWord=true", "50000", a)        // after ":" is a word start
	// A regular expression is one pattern over the text, spaces and all.
	only("qRegex=true", `^events .*`+p+`$`, b) // the text of an alarm starts with its name
	only("qRegex=true", `\bts\b`, a)           // \b is a word boundary
	only("qRegex=true", `(events|alerts)`, b, c)
	only("qRegex=true", `SERVICE LOSS`, a)     // case does not matter
	only("qRegex=true", `ts 233\.31\.1\.8`, a) // spaces are part of the pattern
	only("qRegex=true", `^zzz`)
	// Both on: the pattern wins.
	only("qRegex=true&qWord=true", `events|alerts`, b, c)
	// A pattern that does not parse is a 400 with a sentence, not a 500.
	for _, bad := range []string{`(oops`, `a**`, `(a)\1`, `(?=a)b`, `[z-a]`} {
		if code := e.get("/api/v1/alarms?vdcmId="+e.id+"&qRegex=true&q="+url.QueryEscape(bad), nil); code != 400 {
			t.Errorf("q=%q: %d, want 400", bad, code)
		}
	}
	// The same text as plain words is no problem.
	if code := e.get("/api/v1/alarms?vdcmId="+e.id+"&q="+url.QueryEscape("(oops"), nil); code != 200 {
		t.Errorf("plain text: %d", code)
	}
}

func TestServicesAndIncidentsTextFilterModes(t *testing.T) {
	e := setup(t)
	names := func(path string) []string {
		var l struct {
			Items []struct{ Name string }
		}
		if code := e.get(path, &l); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		out := []string{}
		for _, it := range l.Items {
			out = append(out, it.Name)
		}
		slices.Sort(out)
		return out
	}
	svc := func(extra, q string) []string {
		return names("/api/v1/services?vdcmId=" + e.id + "&" + extra + "&q=" + url.QueryEscape(q))
	}
	if got := svc("", "chan"); len(got) != 6 {
		t.Fatalf("substring: %v", got)
	}
	if got := svc("qWord=true", "chan"); len(got) != 0 {
		t.Fatalf("not a whole word: %v", got)
	}
	if got := svc("qWord=true", "CHANNEL 3"); !slices.Equal(got, []string{"Channel 3"}) {
		t.Fatalf("whole phrase, any case: %v", got)
	}
	if got := svc("qRegex=true", `^channel [12]$`); !slices.Equal(got, []string{"Channel 1", "Channel 2"}) {
		t.Fatalf("regex: %v", got)
	}
	if got := svc("qRegex=true", `^channel \d$`); len(got) != 6 {
		t.Fatalf(`\d: %v`, got)
	}
	// The address of a member's entity is searched too (the test inventory has 233.1.1.N:50000 sources).
	if got := svc("qWord=true", "233.1.1.4:50000"); len(got) == 0 {
		t.Fatalf("address as a word: %v", got)
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&qRegex=true&q="+url.QueryEscape("(oops"), nil); code != 400 {
		t.Fatalf("bad pattern: %d", code)
	}
	// Incidents share the alarm filter.
	if code := e.get("/api/v1/incidents?vdcmId="+e.id+"&qRegex=true&q="+url.QueryEscape("(oops"), nil); code != 400 {
		t.Fatalf("incidents, bad pattern: %d", code)
	}
	if code := e.get("/api/v1/incidents?vdcmId="+e.id+"&qWord=true&q=ts", nil); code != 200 {
		t.Fatalf("incidents, whole word: %d", code)
	}
	if code := e.get("/api/v1/incidents?vdcmId="+e.id+"&qRegex=true&q="+url.QueryEscape(`\bts\b`), nil); code != 200 {
		t.Fatalf("incidents, regex: %d", code)
	}
}

func TestAlarmsQuotedExactName(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	// The names are the real ones of the lab: the second contains the first.
	e.insertAlarm("Service Loss", "Board 2, UserTag ESPORT, Service 1", `{}`, now.Add(-time.Hour), time.Time{}, "")
	e.insertAlarm("Service loss at output", "Board 2, UserTag ESPORT, Service 1", `{}`, now.Add(-time.Hour), time.Time{}, "")
	e.insertAlarm("TS Loss", "Board 1, TS 233.1.1.1:50000", `{}`, now.Add(-time.Hour), time.Time{}, "")
	list := func(q string, extra string) []string {
		return e.alarmList("state=all&" + extra + "&q=" + url.QueryEscape(q)).names()
	}
	only := func(q, extra string, want ...string) {
		t.Helper()
		slices.Sort(want)
		if got := list(q, extra); !slices.Equal(got, want) {
			t.Fatalf("q=%s %s: %v, want %v", q, extra, got, want)
		}
	}
	only("service loss", "", "Service Loss", "Service loss at output") // words: both
	only(`"service loss"`, "", "Service Loss")                         // quoted: that name, whatever the case
	only(`"SERVICE   LOSS"`, "", "Service Loss")                       // blanks collapse
	only(`"Service loss at output"`, "", "Service loss at output")
	only(`"Service Loss" esport`, "", "Service Loss") // and the other words still have to match
	only(`"Service Loss" zzz`, "")
	only(`"Service Loss" "TS Loss"`, "") // two names: no alarm has both
	only(`"loss"`, "")                   // a part of a name is not the name
	only(`"service loss"`, "qWord=true", "Service Loss")
	only(`"service loss`, "") // not closed: plain text with a quote in it
	// A regular expression keeps its quotes: they are part of the pattern.
	only(`"service loss"`, "qRegex=true")
	// Incidents take the same filter.
	if code := e.get("/api/v1/incidents?vdcmId="+e.id+"&q="+url.QueryEscape(`"Service Loss"`), nil); code != 200 {
		t.Fatalf("incidents: %d", code)
	}
}
