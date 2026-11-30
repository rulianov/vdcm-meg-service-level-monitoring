package vdcm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseMeasureDetail(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want map[string][]string
	}{
		{"", map[string][]string{}},
		{"TS=0.0.0.0:25004=;Port IP=127.0.0.1=;Source IP=127.0.0.1=;PID=94=;",
			map[string][]string{"TS": {"0.0.0.0:25004"}, "Port IP": {"127.0.0.1"}, "Source IP": {"127.0.0.1"}, "PID": {"94"}}},
		{"TS=232.2.1.2:49410=;Cause=UDP Stream Loss=;Cause=Service Loss=;",
			map[string][]string{"TS": {"232.2.1.2:49410"}, "Cause": {"UDP Stream Loss", "Service Loss"}}},
		{"Alarm 8=Communication Failure=;", map[string][]string{"Alarm 8": {"Communication Failure"}}},
		{"Input Service=Board 1, Port 1, TS 232.2.1.1:49410, Service 6=;Reason=UDP Stream Loss=;",
			map[string][]string{"Input Service": {"Board 1, Port 1, TS 232.2.1.1:49410, Service 6"}, "Reason": {"UDP Stream Loss"}}},
		{"empty==;noequals=;=novalue=;", map[string][]string{"empty": {""}}},
		{"url=http://x/?a=b=;", map[string][]string{"url": {"http://x/?a=b"}}},
	} {
		if got := ParseMeasureDetail(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q:\n got %v\nwant %v", tc.in, got, tc.want)
		}
	}
}

func TestSwRefAndIdentity(t *testing.T) {
	for _, tc := range []struct {
		a    RawAlarm
		want string
	}{
		{RawAlarm{Board: 1, Port: 65532, TSRef: 6, Sub1: 65535}, "1-65532-6--"},
		{RawAlarm{Board: 1, Port: 0, TSRef: 18, Sub1: 65535}, "1-0-18--"},
		{RawAlarm{Board: 2, Port: 65534, TSRef: 21, Sub1: 1, Sub2: 201}, "2-65534-21-1-"},
		{RawAlarm{Board: 1, Port: 0, TSRef: 0, Sub1: 6}, "1-0-0-6-"},
		{RawAlarm{Board: 0, Port: 65535, TSRef: 4294967295, Sub1: 65535}, "0----"},
	} {
		if got := tc.a.SwRef(); got != tc.want {
			t.Errorf("%+v: sw_ref %q, want %q", tc.a, got, tc.want)
		}
	}
	raise := RawAlarm{App: "VMFP", TypeID: 800, Board: 2, Port: 65534, TSRef: 21, Sub1: 1, Sub2: 201, Status: "Open", Severity: "Warning"}
	clear := raise
	clear.Status, clear.Severity = "Closed", "Cleared"
	if raise.IdentityKey() != clear.IdentityKey() {
		t.Fatal("raise and clear must share an identity key")
	}
	if raise.IsClear() || !clear.IsClear() {
		t.Fatal("IsClear wrong")
	}
	other := raise
	other.Sub2 = 202
	if raise.IdentityKey() == other.IdentityKey() {
		t.Fatal("different PIDs must have different identities")
	}
}

func TestNextLink(t *testing.T) {
	hdr := `<https://192.0.2.103:8443/api/v2/AlarmHistory?type=all&sort=oldest_first&count=2&start=1>; rel="First",` +
		`<https://192.0.2.103:8443/api/v2/AlarmHistory?type=all&sort=oldest_first&count=2&start=3>; rel="Next",` +
		`<https://192.0.2.103:8443/api/v2/AlarmHistory?type=all&sort=oldest_first&count=2&start=28107>; rel="Last"`
	got, ok := nextLink([]string{hdr})
	if !ok || got != "/api/v2/AlarmHistory?type=all&sort=oldest_first&count=2&start=3" {
		t.Fatalf("got %q, %v", got, ok)
	}
	if _, ok := nextLink([]string{`<https://h/api/v2/AlarmHistory?start=1>; rel="First"`}); ok {
		t.Fatal("no Next relation present")
	}
	// A link to another host must be reduced to its path: no redirection.
	got, _ = nextLink([]string{`<https://evil.example/api/v2/AlarmHistory?start=3>; rel="next"`})
	if got != "/api/v2/AlarmHistory?start=3" {
		t.Fatalf("host must be dropped, got %q", got)
	}
}

func msg(n int, status, sev string) map[string]any {
	return map[string]any{
		"number": n, "app": "XGRESS", "text": "CC Error", "subject": "Board 1, Port 1, TS 233.1.1.1:50000",
		"generationTime": "2026/11/05 21:00:00", "status": status, "severity": sev, "behaviour": "ClearedBySystem",
		"measureDetail":  "TS=233.1.1.1:50000=;",
		"identification": map[string]any{"typeID": 3, "boardNr": 1, "portNr": 0, "tsRef": 4, "subID1": 65535, "subID2": 65535},
	}
}

// historyServer serves a growing alarm history with Link-based paging.
func historyServer(t *testing.T, f *fakeVDCM, total *int, pageSize int, nextRel string) {
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v2/AlarmHistory" {
			return false
		}
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		if q.Get("type") == "open" {
			_ = json.NewEncoder(w).Encode(map[string]any{"latestNumber": *total, "messages": []any{msg(0, "Open", "Major")}})
			return true
		}
		if q.Get("count") == "0" {
			if l := q.Get("latest"); l != "" {
				var n int
				_, _ = fmt.Sscan(l, &n)
				if n != *total {
					w.Header().Set("Link", fmt.Sprintf(`<https://x/api/v2/AlarmHistory?start=%d&count=%d>; rel="%s"`, n+1, pageSize, nextRel))
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"latestNumber": *total, "messages": []any{}})
			return true
		}
		var start, count int
		_, _ = fmt.Sscan(q.Get("start"), &start)
		_, _ = fmt.Sscan(q.Get("count"), &count)
		var msgs []any
		for n := start; n < start+count && n <= *total; n++ {
			msgs = append(msgs, msg(n, "Open", "Major"))
		}
		if start+count <= *total {
			w.Header().Set("Link", fmt.Sprintf(`<https://x/api/v2/AlarmHistory?start=%d&count=%d>; rel="%s"`, start+count, count, nextRel))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"latestNumber": *total, "messages": msgs})
		return true
	}
}

func TestAlarmsSinceSeedsWithoutReplayingHistory(t *testing.T) {
	f := newFake(t)
	total := 28108
	historyServer(t, f, &total, 500, "Next")
	c := f.client(t)

	page, err := c.AlarmsSince(context.Background(), AlarmCursor{})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Seeded || len(page.Alarms) != 0 || page.Next.LatestNumber != 28108 || !page.Next.Started {
		t.Fatalf("seed call must return no alarms: %+v", page)
	}
	// Polling again with nothing new must stay empty and not move the cursor.
	page, _ = c.AlarmsSince(context.Background(), page.Next)
	if len(page.Alarms) != 0 || page.Gap || page.Next.LatestNumber != 28108 {
		t.Fatalf("unchanged history: %+v", page)
	}
}

func TestAlarmsSinceFollowsNextLinksAcrossPages(t *testing.T) {
	f := newFake(t)
	total := 100
	historyServer(t, f, &total, 7, "Next") // capitalised relation, as the device sends
	c := f.client(t)
	cur := AlarmCursor{LatestNumber: 100, Started: true}
	total = 125
	page, err := c.AlarmsSince(context.Background(), cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Alarms) != 25 || page.Gap || page.Next.LatestNumber != 125 {
		t.Fatalf("got %d alarms gap=%v next=%d", len(page.Alarms), page.Gap, page.Next.LatestNumber)
	}
	if page.Alarms[0].Number != 101 || page.Alarms[24].Number != 125 {
		t.Fatalf("order wrong: %d..%d", page.Alarms[0].Number, page.Alarms[24].Number)
	}
}

func TestAlarmsSinceDetectsGapWhenCursorRotatedOut(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/AlarmHistory" {
			// Number changed, but the device offers no Next link.
			_, _ = w.Write([]byte(`{"latestNumber": 900, "messages": []}`))
			return true
		}
		return false
	}
	page, err := f.client(t).AlarmsSince(context.Background(), AlarmCursor{LatestNumber: 5, Started: true})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Gap || page.Next.LatestNumber != 900 {
		t.Fatalf("want a gap and the new cursor: %+v", page)
	}
}

func TestAlarmsSinceHandlesNumberWrapAround(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/v2/AlarmHistory" {
			return false
		}
		q := r.URL.Query()
		if q.Get("count") == "0" {
			w.Header().Set("Link", `<https://x/api/v2/AlarmHistory?start=32766&count=500>; rel="Next"`)
			_, _ = w.Write([]byte(`{"latestNumber": 3, "messages": []}`)) // wrapped: 3 < 32765
			return true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"latestNumber": 3, "messages": []any{msg(32767, "Open", "Major"), msg(1, "Closed", "Cleared"), msg(2, "Open", "Major"), msg(3, "Closed", "Cleared")}})
		return true
	}
	page, err := f.client(t).AlarmsSince(context.Background(), AlarmCursor{LatestNumber: 32765, Started: true})
	if err != nil {
		t.Fatal(err)
	}
	if page.Gap || len(page.Alarms) != 4 || page.Next.LatestNumber != 3 {
		t.Fatalf("wrap-around must not be a gap: %+v", page)
	}
}

func TestOpenAlarms(t *testing.T) {
	f := newFake(t)
	total := 10
	historyServer(t, f, &total, 5, "Next")
	alarms, err := f.client(t).OpenAlarms(context.Background())
	if err != nil || len(alarms) != 1 || alarms[0].Number != 0 || alarms[0].Text != "CC Error" {
		t.Fatalf("%+v, %v", alarms, err)
	}
	if alarms[0].SwRef() != "1-0-4--" {
		t.Fatalf("sw_ref = %q", alarms[0].SwRef())
	}
	if len(alarms[0].Raw) == 0 {
		t.Fatal("raw JSON must be kept")
	}
}

// capturePath finds a file in the real lab captures; tests that need it skip
// when the captures are not present (they are not committed).
func capturePath(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(append([]string{"..", "..", "..", "reference", "captures"}, parts...)...)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("lab capture not available: %s", p)
	}
	return p
}

func TestRealCapturedOpenAlarmsBindToSwRef(t *testing.T) {
	// 192.0.2.101: every open alarm must map onto an entity's sw_ref, which is
	// what makes alarm binding exact (docs/OPEN_QUESTIONS.md V-7).
	dir := capturePath(t, "192.0.2.101")
	body, err := os.ReadFile(filepath.Join(dir, "api_v2_AlarmHistory_type_open.json"))
	if err != nil {
		t.Skip(err)
	}
	alarms, _, err := parseHistory(body)
	if err != nil || len(alarms) == 0 {
		t.Fatalf("%d alarms, %v", len(alarms), err)
	}
	swrefs := map[string]string{}
	collect := func(file, key string) {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return
		}
		var m map[string]json.RawMessage // the body also has a "count" field
		if json.Unmarshal(b, &m) != nil {
			return
		}
		var list []struct {
			SwRef string `json:"sw_ref"`
		}
		if json.Unmarshal(m[key], &list) == nil {
			for _, e := range list {
				swrefs[e.SwRef] = key
			}
		}
	}
	collect("api_v2_Sources.json", "Sources")
	if b, err := os.ReadFile(filepath.Join(dir, "api_v2_OutputTSRoutings.json")); err == nil {
		var m struct {
			R []struct {
				LT struct {
					SwRef string `json:"sw_ref"`
				} `json:"outputLTTS"`
			} `json:"OutputTSRoutings"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		for _, r := range m.R {
			swrefs[r.LT.SwRef] = "OutputLTTS"
		}
	}
	bound, vdcmLevel := 0, 0
	for _, a := range alarms {
		if a.Board == 0 || (a.Port == 0 && a.TSRef == 0 && a.Text == "Throughput mode problem") {
			vdcmLevel++ // node- or port-level alarms belong to the vDCM, not to a stream
			continue
		}
		if _, ok := swrefs[a.SwRef()]; ok {
			bound++
		} else {
			t.Logf("alarm %q %s sw_ref %s has no matching entity", a.Text, a.Subject, a.SwRef())
		}
	}
	t.Logf("%d alarms: %d bound by sw_ref, %d vDCM-level", len(alarms), bound, vdcmLevel)
	if bound < 4 {
		t.Fatalf("only %d alarms bound by sw_ref; expected the PID Error and Streaming Error alarms to bind", bound)
	}
}

func TestRealCapturedHistoryPairsRaiseAndClear(t *testing.T) {
	dir := capturePath(t, "192.0.2.103")
	body, err := os.ReadFile(filepath.Join(dir, "api_v2_AlarmHistory_count_50_sort_newest_first.json"))
	if err != nil {
		t.Skip(err)
	}
	alarms, latest, err := parseHistory(body)
	if err != nil || len(alarms) != 50 || latest == 0 {
		t.Fatalf("%d alarms latest %d err %v", len(alarms), latest, err)
	}
	open, closed := map[string]int{}, map[string]int{}
	for _, a := range alarms {
		if a.IsClear() {
			closed[a.IdentityKey()]++
		} else {
			open[a.IdentityKey()]++
		}
	}
	paired := 0
	for k := range closed {
		if open[k] > 0 {
			paired++
		}
	}
	if paired == 0 {
		t.Fatal("no clear shares an identity key with a raise: pairing by identity is broken")
	}
}
