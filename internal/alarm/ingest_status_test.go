package alarm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The merge of the open set and the Status alarms (WP11), pure: no database. The reconcile itself is exercised in
// ingest_status_integration_test.go.

// capture reads the lab capture of a device: its open set (as OpenAlarms parses it: the app is in the message) and
// its Status alarms (the app comes from the resource).
func capture(t *testing.T, ip string) (open, status []vdcm.RawAlarm) {
	t.Helper()
	dir := filepath.Join("..", "..", "reference", "captures", ip)
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("lab capture not available: %s", dir)
	}
	b, err := os.ReadFile(filepath.Join(dir, "api_v2_AlarmHistory_type_open.json"))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Messages []struct {
			App            string `json:"app"`
			Text           string `json:"text"`
			Severity       string `json:"severity"`
			Identification struct {
				TypeID int   `json:"typeID"`
				Board  int   `json:"boardNr"`
				Port   int   `json:"portNr"`
				TSRef  int64 `json:"tsRef"`
				Sub1   int   `json:"subID1"`
				Sub2   int   `json:"subID2"`
			} `json:"identification"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	for _, m := range h.Messages {
		i := m.Identification
		open = append(open, vdcm.RawAlarm{App: m.App, Text: m.Text, Severity: m.Severity, Status: "Open",
			TypeID: i.TypeID, Board: i.Board, Port: i.Port, TSRef: i.TSRef, Sub1: i.Sub1, Sub2: i.Sub2})
	}
	for _, r := range []struct{ file, app string }{{"Xgress", "XGRESS"}, {"vMFP", "VMFP"}, {"Node", "Node"}} {
		b, err := os.ReadFile(filepath.Join(dir, "api_v2_"+r.file+"_Status_openAlarms_FromLevel.json"))
		if err != nil {
			t.Fatal(err)
		}
		as, err := vdcm.ParseStatusAlarms(b, r.app)
		if err != nil {
			t.Fatal(err)
		}
		status = append(status, as...)
	}
	return open, status
}

func keysOf(items []setItem, source string) map[string]bool {
	out := map[string]bool{}
	for _, it := range items {
		if source == "" || it.source == source {
			out[it.a.IdentityKey()] = true
		}
	}
	return out
}

func TestUnionOfOpenSetAndStatusAlarmsOnTheLabCapture(t *testing.T) {
	open, status := capture(t, "203.0.113.103")
	if len(open) != 12 || len(status) != 21 {
		t.Fatalf("capture: %d open, %d status", len(open), len(status))
	}
	u := unionSets(open, status)
	if len(u) != 21 {
		t.Fatalf("union has %d alarms, want 21: the 12 in both are one each, plus the 9 only the Status pages list", len(u))
	}
	if n := len(keysOf(u, "open_set")); n != 12 {
		t.Errorf("%d from the open set, want 12 (the open set's entry wins)", n)
	}
	only := keysOf(u, sourceStatus)
	if len(only) != 9 {
		t.Fatalf("%d status-only alarms, want 9", len(only))
	}
	names := map[string]int{}
	for _, it := range u {
		if it.source == sourceStatus {
			names[it.a.Text]++
		}
	}
	if names["TS Loss"] != 1 || names["Destination IP Not Reachable Through ICMP"] != 8 || len(names) != 2 {
		t.Errorf("status-only alarms %v, want TS Loss and 8 unreachable destinations", names)
	}
	// Identity keys of the shared alarms agree between the sources: no duplicate of a history alarm.
	for _, a := range open {
		if only[a.IdentityKey()] {
			t.Errorf("history alarm %q also taken as status-only", a.Text)
		}
	}
	// Idempotent: the union of the union is itself, and the order does not matter for who is in it.
	var again []vdcm.RawAlarm
	for _, it := range u {
		again = append(again, it.a)
	}
	if u2 := unionSets(again, status); len(u2) != len(u) {
		t.Errorf("union is not stable: %d then %d", len(u), len(u2))
	}
	// The other lab device with extra alarms.
	open, status = capture(t, "203.0.113.104")
	if u := unionSets(open, status); len(u) != 24 || len(keysOf(u, sourceStatus)) != 5 {
		t.Errorf("203.0.113.104: union %d, status-only %d, want 24 and 5", len(u), len(keysOf(u, sourceStatus)))
	}
}

func TestUnionWithoutStatusAlarmsIsTheOpenSetAsItIs(t *testing.T) {
	open, _ := capture(t, "203.0.113.103")
	open = append(open, open[0]) // a duplicate in the open set stays as the reconcile always saw it
	open = append(open, vdcm.RawAlarm{App: "XGRESS", TypeID: 9, Status: "Closed", Severity: "Cleared"})
	u := unionSets(open, nil)
	if len(u) != 13 {
		t.Fatalf("%d items, want 12 + the duplicate; the clear is no alarm", len(u))
	}
	for i, it := range u {
		if it.source != "open_set" || it.a.IdentityKey() != open[i].IdentityKey() {
			t.Errorf("item %d changed: %+v", i, it)
		}
	}
	if len(unionSets(nil, nil)) != 0 {
		t.Error("empty")
	}
}

func TestUnionDropsClearsAndDuplicatesOfTheStatusSet(t *testing.T) {
	a := vdcm.RawAlarm{App: "Node", TypeID: 5, Board: 1, Port: 65535, TSRef: 4294967295, Sub1: 65535, Sub2: 65535, Severity: "Major"}
	cleared := a
	cleared.Severity = "Cleared"
	other := a
	other.TypeID = 6
	u := unionSets(nil, []vdcm.RawAlarm{a, a, cleared, other})
	if len(u) != 2 || u[0].source != sourceStatus {
		t.Errorf("%+v", u)
	}
}

func TestCountsMissMatrix(t *testing.T) {
	cases := []struct {
		src  string
		o    ReconcileOpts
		want bool
	}{
		{"", ReconcileOpts{}, true},
		{sourceStatus, ReconcileOpts{}, true},
		{"", ReconcileOpts{HoldStatus: true}, true}, // a history alarm is judged by the open set
		{sourceStatus, ReconcileOpts{HoldStatus: true}, false},
		{"", ReconcileOpts{NoInfer: true}, false},
		{sourceStatus, ReconcileOpts{NoInfer: true}, false},
		{sourceStatus, ReconcileOpts{NoInfer: true, HoldStatus: true}, false},
	}
	for _, c := range cases {
		if got := countsMiss(c.src, c.o); got != c.want {
			t.Errorf("countsMiss(%q, %+v) = %v, want %v", c.src, c.o, got, c.want)
		}
	}
}

// round is one reconcile of the miss rule, with the real union and the real decision: it returns what it clears.
type simAlarm struct {
	src    string
	missed int
	live   bool
}

func simulate(live map[string]*simAlarm, open, status []vdcm.RawAlarm, o ReconcileOpts) (cleared []string) {
	inSet := map[string]bool{}
	for _, it := range unionSets(open, status) {
		k := it.a.IdentityKey()
		inSet[k] = true
		if l := live[k]; l == nil || !l.live {
			live[k] = &simAlarm{src: map[bool]string{true: sourceStatus, false: ""}[it.source == sourceStatus], live: true}
		} else {
			l.missed = 0
		}
	}
	for k, l := range live {
		if inSet[k] || !l.live || !countsMiss(l.src, o) {
			continue
		}
		if l.missed++; l.missed >= MissedPollsToClear {
			l.live = false
			cleared = append(cleared, k)
		}
	}
	return cleared
}

func TestStatusOnlyAlarmIsRaisedAndClearedByTheStatusSet(t *testing.T) {
	open, status := capture(t, "203.0.113.103")
	live := map[string]*simAlarm{}
	if c := simulate(live, open, status, ReconcileOpts{}); len(c) != 0 || len(live) != 21 {
		t.Fatalf("first: %d alarms, cleared %v", len(live), c)
	}
	// One read without the status-only alarms: a miss, not a clear (no flapping on a momentary absence).
	inBoth := map[string]bool{}
	for _, a := range open {
		inBoth[a.IdentityKey()] = true
	}
	var statusKept []vdcm.RawAlarm
	for _, a := range status {
		if inBoth[a.IdentityKey()] {
			statusKept = append(statusKept, a)
		}
	}
	if c := simulate(live, open, statusKept, ReconcileOpts{}); len(c) != 0 {
		t.Fatalf("one miss cleared %v", c)
	}
	// They come back: the miss is forgotten.
	if c := simulate(live, open, status, ReconcileOpts{}); len(c) != 0 {
		t.Fatalf("%v", c)
	}
	for k, l := range live {
		if l.missed != 0 {
			t.Errorf("%s still counts %d misses", k, l.missed)
		}
	}
	// Two clean reads without them: exactly the nine are cleared, the history alarms stay.
	simulate(live, open, statusKept, ReconcileOpts{})
	c := simulate(live, open, statusKept, ReconcileOpts{})
	if len(c) != 9 {
		t.Fatalf("cleared %d, want the 9 status-only alarms", len(c))
	}
	for _, k := range c {
		if inBoth[k] {
			t.Errorf("history alarm %s cleared by the status set", k)
		}
	}
}

func TestAlarmInBothSourcesSurvivesEitherSourceMissingIt(t *testing.T) {
	open, status := capture(t, "203.0.113.103")
	live := map[string]*simAlarm{}
	simulate(live, open, status, ReconcileOpts{})
	// The Status set momentarily lacks everything: the open set still carries its 12, nothing is cleared, however long.
	for i := 0; i < 5; i++ {
		c := simulate(live, open, nil, ReconcileOpts{HoldStatus: true})
		if len(c) != 0 {
			t.Fatalf("round %d cleared %v", i, c)
		}
	}
	// The open set momentarily lacks them: the Status set keeps the 12 (and the 9) alive.
	for i := 0; i < 5; i++ {
		if c := simulate(live, nil, status, ReconcileOpts{}); len(c) != 0 {
			t.Fatalf("round %d cleared %v", i, c)
		}
	}
	n := 0
	for _, l := range live {
		if l.live {
			n++
		}
	}
	if n != 21 {
		t.Errorf("%d alarms live, want 21", n)
	}
}

func TestFailedOrMissingStatusReadNeverClears(t *testing.T) {
	open, status := capture(t, "203.0.113.103")
	live := map[string]*simAlarm{}
	simulate(live, open, status, ReconcileOpts{})
	// Failed, stale or never made: the Status set is empty and held. Ten reconciles, nothing of the nine is cleared.
	for i := 0; i < 10; i++ {
		if c := simulate(live, open, nil, ReconcileOpts{HoldStatus: true}); len(c) != 0 {
			t.Fatalf("round %d cleared %v", i, c)
		}
	}
	// The history alarms are still judged by the open set during the outage.
	c := simulate(live, nil, nil, ReconcileOpts{HoldStatus: true})
	c = append(c, simulate(live, nil, nil, ReconcileOpts{HoldStatus: true})...)
	if len(c) != 12 {
		t.Errorf("cleared %d, want the 12 history alarms (their open set was read and is empty)", len(c))
	}
	// NoInfer holds everything.
	live = map[string]*simAlarm{}
	simulate(live, open, status, ReconcileOpts{})
	for i := 0; i < 5; i++ {
		if c := simulate(live, nil, nil, ReconcileOpts{NoInfer: true}); len(c) != 0 {
			t.Fatalf("NoInfer round %d cleared %v", i, c)
		}
	}
}
