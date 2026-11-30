//go:build integration

package query

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// Time range, text filter and PIDs of the alarm and incident lists (listfilter.go).

type alarmRows struct {
	Items []struct {
		ID, Name, State string
		PIDs            []string `json:"pids"`
	}
	Total      int
	NextCursor string
}

func (a alarmRows) names() []string {
	out := []string{}
	for _, it := range a.Items {
		out = append(out, it.Name)
	}
	slices.Sort(out)
	return out
}

// insertAlarm adds one alarm row of the test vDCM; cleared is the zero time for an alarm that is still open.
func (e *env) insertAlarm(name, subject string, detail string, opened, cleared time.Time, entityID string) string {
	e.t.Helper()
	state := "open"
	var clearedAt any
	if !cleared.IsZero() {
		state, clearedAt = "cleared", cleared
	}
	var entity any
	if entityID != "" {
		entity = entityID
	}
	var id string
	err := e.pool.QueryRow(context.Background(), `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, subject, detail, opened_at, cleared_at, state, entity_id)
		VALUES ($1::uuid,'vdcm',$2,$3,'major','loss',$4,$5::jsonb,$6,$7,$8,$9::uuid) RETURNING id::text`,
		e.id, "TEST|"+e.tag+"|"+name, name, subject, detail, opened, clearedAt, state, entity).Scan(&id)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) alarmList(query string) alarmRows {
	e.t.Helper()
	var out alarmRows
	if code := e.get("/api/v1/alarms?vdcmId="+e.id+"&"+query, &out); code != 200 {
		e.t.Fatalf("GET /alarms?%s: %d", query, code)
	}
	return out
}

func rfc(t time.Time) string { return url.QueryEscape(t.UTC().Format(time.RFC3339)) }

func TestAlarmsTimeRange(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC().Truncate(time.Second)
	h := func(n float64) time.Time { return now.Add(-time.Duration(n * float64(time.Hour))) }
	p := "rng-" + e.tag + "-"
	e.insertAlarm(p+"old", "", "{}", h(10), h(9), "")         // ended long before the window
	e.insertAlarm(p+"through", "", "{}", h(3), h(2), "")      // spans the window start
	e.insertAlarm(p+"still", "", "{}", h(5), time.Time{}, "") // opened before, never cleared
	e.insertAlarm(p+"after", "", "{}", h(0.5), h(0.3), "")    // begins after the window
	e.insertAlarm(p+"inside", "", "{}", h(2.2), h(1.8), "")
	pick := func(q string) []string { return e.alarmList("state=all&name=" + p + "&" + q).names() }
	name := func(s ...string) []string {
		out := []string{}
		for _, x := range s {
			out = append(out, p+x)
		}
		slices.Sort(out)
		return out
	}

	// Window [3h ago, 1.5h ago]: what was open at any time in it. "old" ended before, "after" began after.
	if got, want := pick("from="+rfc(h(2.5))+"&to="+rfc(h(1.5))), name("through", "still", "inside"); !slices.Equal(got, want) {
		t.Fatalf("window: %v want %v", got, want)
	}
	// An alarm that ended exactly at `from` or began exactly at `to` is in the range (the bounds are inclusive).
	if got, want := pick("from="+rfc(h(2))+"&to="+rfc(h(2))), name("through", "still", "inside"); !slices.Equal(got, want) {
		t.Fatalf("a single instant: %v want %v", got, want)
	}
	// Only `from`: everything not ended before it; only `to`: everything begun by then.
	if got, want := pick("from="+rfc(h(1))), name("still", "after"); !slices.Equal(got, want) {
		t.Fatalf("from only: %v want %v", got, want)
	}
	if got, want := pick("to="+rfc(h(4))), name("old", "still"); !slices.Equal(got, want) {
		t.Fatalf("to only: %v want %v", got, want)
	}
	// The total follows the range, so the page can say "N of M".
	if tot := e.alarmList("state=all&name=" + p + "&from=" + rfc(h(2.5)) + "&to=" + rfc(h(1.5))).Total; tot != 3 {
		t.Fatalf("total %d", tot)
	}
	// With the default state (open) an open alarm still has to overlap the range.
	if got, want := e.alarmList("state=open&name="+p+"&to="+rfc(h(4))).names(), name("still"); !slices.Equal(got, want) {
		t.Fatalf("open in the past: %v want %v", got, want)
	}

	for _, bad := range []string{"from=yesterday", "to=2026-13-01", "from=" + rfc(h(1)) + "&to=" + rfc(h(2))} {
		if code := e.get("/api/v1/alarms?"+bad, nil); code != 400 {
			t.Fatalf("%s: %d, want 400", bad, code)
		}
	}
}

func TestAlarmsTextFilterAndPIDs(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	p := "txt" + e.tag
	// An entity of the test vDCM and the service it belongs to give the alarm its entity label and service name.
	var entityID, serviceID string
	if err := e.pool.QueryRow(context.Background(), `SELECT e.id::text, s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.name='Channel 4' AND e.vdcm_id=$1::uuid LIMIT 1`, e.id).Scan(&entityID, &serviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE service SET channel_id=$2 WHERE id=$1::uuid`, serviceID, "AP-Bot-"+e.tag); err != nil {
		t.Fatal(err)
	}
	pid := e.insertAlarm("PTS Error "+p, "xCoder 01", `{"measureDetail":{"PID":["481","482"],"channel_id":["CH-77"],"Source IP":["10.9.8.7"]}}`, now.Add(-time.Hour), now.Add(-time.Hour+time.Second), "")
	e.insertAlarm("Bound "+p, "", `{"measureDetail":{}}`, now.Add(-time.Hour), time.Time{}, entityID)
	e.insertAlarm("Subject PID "+p, "Board 2, UserTag novax, Service 153, PID 503", `{}`, now.Add(-time.Hour), now.Add(-time.Minute), "")

	all := func(q string) []string { return e.alarmList("state=all&q=" + url.QueryEscape(q)).names() }
	only := func(q string, names ...string) {
		t.Helper()
		slices.Sort(names)
		if got := all(q); !slices.Equal(got, names) {
			t.Fatalf("q=%q: %v, want %v", q, got, names)
		}
	}
	pidName, boundName, subName := "PTS Error "+p, "Bound "+p, "Subject PID "+p

	only("pts error "+p, pidName)                  // name, case-insensitive, two words that must both match
	only("PTS ERROR "+strings.ToUpper(p), pidName) // upper case
	only("481", pidName)                           // PID in the measure detail
	only("CH-77", pidName)                         // channel id in the measure detail
	only("10.9.8.7", pidName)                      // source IP in the measure detail
	only("xcoder", pidName)                        // subject
	only("503 "+p, subName)                        // PID that only the subject text carries
	only("AP-Bot-"+e.tag+" "+p, boundName)         // channel id of a service the bound entity belongs to
	only("channel 4 "+p, boundName)                // service name
	only("TEST|"+e.tag+"|Bound", boundName)        // identity key
	only("481 nonsense")                           // every word has to match
	only("%")                                      // not a wildcard
	only("_")                                      // not a wildcard
	if got := all("q-" + e.tag); len(got) < 6 {    // the vDCM's name matches all its alarms
		t.Fatalf("vDCM name: %v", got)
	}

	// The PIDs are on the list object and on the single alarm; none is [] and not null.
	list := e.alarmList("state=all&q=" + url.QueryEscape(p))
	byName := map[string][]string{}
	for _, it := range list.Items {
		if it.PIDs == nil {
			t.Fatalf("pids must be an array: %+v", it)
		}
		byName[it.Name] = it.PIDs
	}
	if !slices.Equal(byName[pidName], []string{"481", "482"}) || !slices.Equal(byName[subName], []string{"503"}) || len(byName[boundName]) != 0 {
		t.Fatalf("pids %v", byName)
	}
	var one struct{ Alarm struct{ PIDs []string } }
	if e.get("/api/v1/alarms/"+pid, &one) != 200 || !slices.Equal(one.Alarm.PIDs, []string{"481", "482"}) {
		t.Fatalf("single alarm: %+v", one)
	}

	// The count and the paging follow the filter.
	page := e.alarmList("state=all&limit=1&q=" + url.QueryEscape(p))
	if page.Total != 3 || len(page.Items) != 1 || page.NextCursor != "1" {
		t.Fatalf("paging: %+v", page)
	}
	if code := e.get("/api/v1/alarms?q="+strings.Repeat("x", 121), nil); code != 400 {
		t.Fatalf("a too long q is a 400, got %d", code)
	}
	// Combined with the time range and the other filters.
	if got := e.alarmList("state=all&severity=minor&q=" + url.QueryEscape(p)); got.Total != 0 {
		t.Fatalf("q and severity: %+v", got)
	}
	// An empty or blank q is no filter.
	if e.alarmList("state=all&q=%20%20").Total < 6 {
		t.Fatal("blank q filters nothing")
	}
}

func TestAlarmsAckMatchingTakesTheNewFilters(t *testing.T) {
	e := setup(t)
	var out struct {
		Matching int
	}
	body := map[string]any{"dryRun": true, "filter": map[string][]string{"vdcmId": {e.id}, "q": {"ts loss"}, "to": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}}
	if code := e.send("POST", "/api/v1/alarms/ack-matching", "operator", body, &out); code != 200 || out.Matching != 1 {
		t.Fatalf("%d %+v", code, out)
	}
	body["filter"] = map[string][]string{"vdcmId": {e.id}, "q": {"ts loss"}, "to": {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}}
	if code := e.send("POST", "/api/v1/alarms/ack-matching", "operator", body, &out); code != 200 || out.Matching != 0 {
		t.Fatalf("an alarm opened after the range is not matched: %d %+v", code, out)
	}
}

func TestIncidentsTextFilterAndTimeRange(t *testing.T) {
	e := setup(t)
	runEngine(t)
	var all incList
	if e.get("/api/v1/incidents?vdcmId="+e.id, &all) != 200 || all.Total < 2 {
		t.Fatalf("%+v", all)
	}
	// The service the TS Loss incident affects has a channel id of its own to search for.
	if _, err := e.pool.Exec(context.Background(), `UPDATE service SET channel_id=$2 WHERE name='Channel 1' AND anchor_key LIKE $1`, e.id+":%", "CHID-"+e.tag); err != nil {
		t.Fatal(err)
	}
	count := func(query string) int {
		t.Helper()
		var l incList
		if code := e.get("/api/v1/incidents?vdcmId="+e.id+"&"+query, &l); code != 200 {
			t.Fatalf("%s: %d", query, code)
		}
		return l.Total
	}
	// The title, the root cause, the vDCM, the service and the root cause's own TS address.
	for q, want := range map[string]int{
		"ts+loss": 1, "TS+LOSS": 1, "chid-" + e.tag: 1, "233.1.1.1": 1, "q-" + e.tag: all.Total, "nonsense": 0, "%25": 0, "ts+loss+nonsense": 0,
	} {
		if got := count("q=" + q); got != want {
			t.Fatalf("q=%s: %d, want %d", q, got, want)
		}
	}
	if e.get("/api/v1/incidents?q="+strings.Repeat("x", 121), nil) != 400 {
		t.Fatal("a too long q is a 400")
	}

	// An open incident is in every range that does not end before it began.
	now := time.Now().UTC()
	if count("to="+rfc(now.Add(-24*time.Hour))) != 0 {
		t.Fatal("an incident that began after the range is not in it")
	}
	if count("from="+rfc(now.Add(24*time.Hour))) != all.Total {
		t.Fatal("an open incident has not ended before a later start")
	}
	// A resolved one is only in ranges that overlap [opened, resolved].
	var id string
	if err := e.pool.QueryRow(context.Background(), `SELECT i.id::text FROM incident i JOIN alarm a ON a.id=i.root_alarm_id WHERE a.vdcm_id=$1::uuid ORDER BY i.opened_at LIMIT 1`, e.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE incident SET state='resolved', opened_at=$2, resolved_at=$3 WHERE id=$1::uuid`, id, now.Add(-10*time.Hour), now.Add(-9*time.Hour)); err != nil {
		t.Fatal(err)
	}
	inRange := func(from, to time.Time) bool {
		var l incList
		e.get(fmt.Sprintf("/api/v1/incidents?state=resolved&vdcmId=%s&from=%s&to=%s", e.id, rfc(from), rfc(to)), &l)
		for _, it := range l.Items {
			if it.ID == id {
				return true
			}
		}
		return false
	}
	if !inRange(now.Add(-9*time.Hour-30*time.Minute), now.Add(-8*time.Hour)) || inRange(now.Add(-8*time.Hour), now) || inRange(now.Add(-12*time.Hour), now.Add(-11*time.Hour)) {
		t.Fatal("resolved incident and the range")
	}
	if e.get("/api/v1/incidents?from="+rfc(now)+"&to="+rfc(now.Add(-time.Hour)), nil) != 400 {
		t.Fatal("from after to is a 400")
	}
}
