package notify

import (
	"strings"
	"testing"
	"time"
)

func berlin(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata: ", err)
	}
	return loc
}

// singleAt builds a message about one alarm, opened (and cleared) at the given UTC times, sent at sent.
func singleAt(opened time.Time, cleared *time.Time, sent time.Time) Message {
	a := goldenAlarm(1, "SRT input link lost", "major")
	a.OpenedAt, a.ClearedAt = opened, cleared
	ev := EventOpen
	if cleared != nil {
		ev = EventCleared
	}
	return BuildMessage("d-tz", DeliveryPayload{Rule: "NOC", Event: ev, Alarms: []AlarmFacts{a}, Total: 1}, "https://monitor.example.com", sent)
}

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// Times are UTC without a zone, and local with the zone's abbreviation and UTC with one.
func TestWideEmailTimeZoneUTCAndBerlin(t *testing.T) {
	loc := berlin(t)
	winter := singleAt(time.Date(2026, 1, 15, 11, 53, 0, 0, time.UTC), nil, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC))
	summer := singleAt(time.Date(2026, 7, 15, 11, 53, 0, 0, time.UTC), nil, time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC))
	o := wideOpts()

	// UTC: nil, and the UTC location, are the same and show no other zone.
	for _, l := range []*time.Location{nil, time.UTC} {
		o.TimeZone = l
		h, s := winter.wideHTML(o), winter.emailText(o)
		for _, part := range []string{h, s} {
			if !strings.Contains(part, "11:53 UTC") || strings.Contains(part, "CET") || strings.Contains(part, "CEST") {
				t.Errorf("UTC %v:\n%s", l, part)
			}
		}
		if !strings.Contains(h, "Times are UTC") || !strings.Contains(flat(s), "Sent 12:00 UTC (times are UTC)") {
			t.Errorf("UTC footer: %v", l)
		}
	}
	o.TimeZone = loc
	for _, tc := range []struct {
		m           Message
		abbr, local string
		sent        string
	}{
		{winter, "CET", "12:53", "Sent 13:00 CET (12:00 UTC)"},
		{summer, "CEST", "13:53", "Sent 14:00 CEST (12:00 UTC)"},
	} {
		h, s := tc.m.wideHTML(o), flat(tc.m.emailText(o))
		want := tc.local + " " + tc.abbr + " · 11:53 UTC"
		if !strings.Contains(h, want) || !strings.Contains(s, strings.ReplaceAll(want, " · ", " / ")) {
			t.Errorf("%s: want %q\n%s", tc.abbr, want, s)
		}
		if !strings.Contains(h, tc.sent) || !strings.Contains(s, tc.sent) {
			t.Errorf("%s: want footer %q\n%s", tc.abbr, tc.sent, s)
		}
		if !strings.Contains(h, "Times are in Europe/Berlin and UTC") || !strings.Contains(s, "Times are in Europe/Berlin and UTC") {
			t.Errorf("%s: zone note", tc.abbr)
		}
	}
	// The relative age and the subject do not depend on the zone; the shared TimeText is untouched.
	if winter.Alarms[0].TimeText != "2026-01-15 11:53 UTC · 7 min ago"[len("2026-01-15 "):] || winter.Subject != "MAJOR · SRT input link lost" {
		t.Errorf("shared fields changed: %q %q", winter.Alarms[0].TimeText, winter.Subject)
	}
}

// Around the end of summer time (Sunday 25 October 2026, 01:00 UTC): the local clock runs backwards, so a span names both
// zones; and around its start (29 March 2026, 01:00 UTC) the local time jumps an hour.
func TestWideEmailTimeZoneAcrossDST(t *testing.T) {
	loc := berlin(t)
	o := wideOpts()
	o.TimeZone = loc

	// Opened 00:30 UTC (02:30 CEST), cleared 01:10 UTC (02:10 CET): 40 minutes, and 02:10 comes after 02:30 on the wall clock.
	end := time.Date(2026, 10, 25, 1, 10, 0, 0, time.UTC)
	m := singleAt(time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC), &end, time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC))
	h, s := m.wideHTML(o), flat(m.emailText(o))
	for _, want := range []string{"02:30 CEST to 02:10 CET (00:30 to 01:10 UTC)", "Resolved after 40 min.", "Sent 02:30 CET (01:30 UTC)"} {
		if !strings.Contains(h, want) || !strings.Contains(s, want) {
			t.Errorf("end of DST: want %q\nhtml:\n%s\ntext:\n%s", want, h, s)
		}
	}
	if !strings.Contains(h, "02:30 CEST · 00:30 UTC") || !strings.Contains(h, "02:10 CET · 01:10 UTC") {
		t.Errorf("end of DST: the two ends:\n%s", h)
	}

	// Opened 23:30 UTC the evening before: the UTC date differs from the day of sending, the Berlin date does not.
	m = singleAt(time.Date(2026, 10, 24, 23, 30, 0, 0, time.UTC), nil, time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC))
	if want := "01:30 CEST · 2026-10-24 23:30 UTC"; !strings.Contains(m.wideHTML(o), want) || !strings.Contains(flat(m.emailText(o)), strings.ReplaceAll(want, " · ", " / ")) {
		t.Errorf("date in UTC only: want %q\n%s", want, m.emailText(o))
	}
	// Opened two days before: the date appears in both.
	m = singleAt(time.Date(2026, 10, 23, 22, 30, 0, 0, time.UTC), nil, time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC))
	if want := "2026-10-24 00:30 CEST · 2026-10-23 22:30 UTC"; !strings.Contains(m.wideHTML(o), want) {
		t.Errorf("date in both: want %q\n%s", want, m.wideHTML(o))
	}

	// Start of summer time: 00:30 UTC is 01:30 CET, 02:00 UTC is 04:00 CEST (03:00 to 03:59 does not exist).
	end = time.Date(2026, 3, 29, 2, 0, 0, 0, time.UTC)
	m = singleAt(time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC), &end, time.Date(2026, 3, 29, 2, 30, 0, 0, time.UTC))
	h, s = m.wideHTML(o), flat(m.emailText(o))
	for _, want := range []string{"01:30 CET to 04:00 CEST (00:30 to 02:00 UTC)", "Sent 04:30 CEST (02:30 UTC)"} {
		if !strings.Contains(h, want) || !strings.Contains(s, want) {
			t.Errorf("start of DST: want %q\n%s", want, s)
		}
	}

	// A group table: the Since column shows both clocks, one under the other.
	p := manyPayload(EventOpen, 3)
	for i := range p.Alarms {
		p.Alarms[i].OpenedAt = time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)
	}
	g := BuildMessage("d", p, "https://monitor.example.com", time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC))
	if gh := g.wideHTML(o); !strings.Contains(gh, "02:30 CEST<br>00:30 UTC") {
		t.Errorf("group since column:\n%s", gh)
	}
}
