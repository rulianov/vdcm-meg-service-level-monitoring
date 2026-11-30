//go:build integration

package search

import (
	"context"
	"strings"
	"testing"
	"unicode/utf16"
)

// Whole word and regular expression in the top-bar search (internal/textmatch): the hits, the marks the page draws and
// the errors.

func slice16(s string, r [2]int) string {
	u := utf16.Encode([]rune(s))
	return string(utf16.Decode(u[r[0]:r[1]]))
}

func TestSearchModesIntegration(t *testing.T) {
	e := setup(t)
	var v1, s1, s2, eSrc, eOrphan, longAlarm string
	row := func(dst *string, sql string, args ...any) {
		t.Helper()
		if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	row(&v1, `INSERT INTO vdcm (name, mgmt_host, health) VALUES ('Rack-Alpha','10.1.1.5','OK') RETURNING id::text`)
	row(&s1, `INSERT INTO service (name, channel_id, health) VALUES ('TS Gateway','CH-1','OK') RETURNING id::text`)
	row(&s2, `INSERT INTO service (name, channel_id, health) VALUES ('Events Hub','ev-1','OK') RETURNING id::text`)
	row(&eSrc, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'source','src1','', '{"metricTS":"233.5.5.5:50000"}') RETURNING id::text`, v1)
	row(&eOrphan, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'input_service','orph','Дом 🙂 ts feed','{}') RETURNING id::text`, v1)
	e.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1,$2)`, s1, eSrc)
	e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, subject, detail, opened_at, state)
		VALUES ($1,'vdcm','k1','Signal lost','major','TS 233.5.5.5:50000','{}', now(), 'open'),
		       ($1,'vdcm','k2','Events dropped','minor','x','{}', now(), 'open')`, v1)
	long := strings.Repeat("ж", 150) + " 🙂 ts " + strings.Repeat("y", 150)
	row(&longAlarm, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, subject, detail, opened_at, state)
		VALUES ($1,'vdcm','k3','Long note','minor','','{"note": "`+long+`"}', now(), 'open') RETURNING id::text`, v1)

	names := func(g *Group) []string {
		out := []string{}
		if g != nil {
			for _, it := range g.Items {
				out = append(out, it.Title)
			}
		}
		return out
	}

	t.Run("a substring finds ts everywhere, a whole word only the word", func(t *testing.T) {
		var r Response
		e.get("ts", "", &r)
		if got := names(group(r, "service")); len(got) != 2 {
			t.Fatalf("plain: %v", got)
		}
		if r.Mode != "" || group(r, "alarm").Items[0].Marks != nil {
			t.Fatalf("a plain search has no mode and no marks: %+v", r)
		}
		r = Response{}
		e.get("TS", "&qWord=true", &r)
		if got := names(group(r, "service")); len(got) != 1 || got[0] != "TS Gateway" {
			t.Fatalf("whole word: %v", got)
		}
		al := group(r, "alarm")
		if al == nil || al.Total != 2 { // "TS 233..." and the long note, which has " ts "; not "Events dropped"
			t.Fatalf("alarms: %+v", al)
		}
		if r.Mode != "word" {
			t.Fatalf("mode %q", r.Mode)
		}
		it := group(r, "service").Items[0]
		if it.Marks == nil || len(it.Marks.Title) != 1 || slice16(it.Title, it.Marks.Title[0]) != "TS" {
			t.Fatalf("the word is marked in the title: %+v", it.Marks)
		}
	})

	t.Run("a regular expression: anchors, classes and the marks it draws", func(t *testing.T) {
		var r Response
		if c := e.get(`^ts gateway$`, "&qRegex=true", &r); c != 200 {
			t.Fatal(c)
		}
		sv := group(r, "service")
		if sv == nil || len(sv.Items) != 1 || sv.Items[0].Title != "TS Gateway" || r.Mode != "regex" {
			t.Fatalf("%+v", r)
		}
		if m := sv.Items[0].Marks; m == nil || len(m.Title) != 1 || m.Title[0] != [2]int{0, 10} {
			t.Fatalf("%+v", sv.Items[0].Marks)
		}
		// "^" on an attribute: the pre-filter (a substring test) must not stand in the way.
		r = Response{}
		e.get(`^233\.5\.5\.\d:5`, "&qRegex=true", &r)
		ad := group(r, "address")
		if ad == nil || len(ad.Items) != 1 || ad.Items[0].EntityID != eSrc || ad.Items[0].MatchedOn != "TS address" {
			t.Fatalf("%+v", ad)
		}
		if m := ad.Items[0].Marks; m == nil || len(m.Matched) != 1 || slice16(ad.Items[0].Matched, m.Matched[0]) != "233.5.5.5:5" {
			t.Fatalf("%+v", ad.Items[0].Marks)
		}
		// A backslash in the text: JSON would escape it in the pre-filter's rendering.
		r = Response{}
		if c := e.get(`\bts\b`, "&qRegex=true", &r); c != 200 || group(r, "service") == nil {
			t.Fatalf("%d %+v", c, r)
		}
	})

	t.Run("marks count UTF-16 code units: Cyrillic and an emoji before the match", func(t *testing.T) {
		var r Response
		e.get("ts", "&qWord=true", &r)
		ad := group(r, "address")
		if ad == nil || len(ad.Items) != 1 || ad.Items[0].EntityID != eOrphan {
			t.Fatalf("%+v", ad)
		}
		it := ad.Items[0]
		if it.Marks == nil || len(it.Marks.Title) != 1 || it.Marks.Title[0] != [2]int{7, 9} || slice16(it.Title, it.Marks.Title[0]) != "ts" {
			t.Fatalf("Д о м space = 4, the emoji = 2, space = 1: %+v", it.Marks)
		}
	})

	t.Run("a long value is cut around the match and the marks follow the cut", func(t *testing.T) {
		var r Response
		e.get(`\bts\b`, "&qRegex=true", &r)
		var found bool
		for _, it := range group(r, "alarm").Items {
			if it.ID != longAlarm {
				continue
			}
			found = true
			if !strings.HasPrefix(it.Matched, "…") || !strings.HasSuffix(it.Matched, "…") || it.Marks == nil || len(it.Marks.Matched) != 1 || slice16(it.Matched, it.Marks.Matched[0]) != "ts" {
				t.Fatalf("%q %+v", it.Matched, it.Marks)
			}
		}
		if !found {
			t.Fatalf("the long alarm is not listed: %+v", group(r, "alarm"))
		}
	})

	t.Run("a pattern that is not accepted is a 400 with a reason", func(t *testing.T) {
		for _, bad := range []string{`(ab`, `a**`, `(?P<n>a)`, `\pL`, `.*`, `ts|`, `a{300}`} {
			if c := e.get(bad, "&qRegex=true", nil); c != 400 {
				t.Errorf("%q: %d, want 400", bad, c)
			}
		}
		// Too short is still just empty, whatever the mode.
		var r Response
		if c := e.get("(", "&qRegex=true", &r); c != 200 || len(r.Groups) != 0 {
			t.Errorf("one character: %d %+v", c, r)
		}
	})
}
