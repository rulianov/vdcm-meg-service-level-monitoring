package vdcm

import (
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// The status-alarm recovery (WP11) on the real lab captures: the same Status calls carry the query, their alarms are
// kept for the alarm loop, and with the switch off nothing changes.

var statusPaths = []string{"/api/v2/Node/Status", "/api/v2/Xgress/Status", "/api/v2/vMFP/Status", "/api/v2/Proxies/Status"}

// statusLoopTick does what the 30 s status loop does: Node/Status, then the application status.
func statusLoopTick(t *testing.T, c *Client) (NodeStatus, AppStatus) {
	t.Helper()
	ns, err := c.NodeStatus(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	as, err := c.AppStatus(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	return ns, as
}

func clientWithClock(t *testing.T, r *replay, clk clock.Clock) *Client {
	t.Helper()
	cfg := r.fakeVDCM.cfg(t)
	cfg.Clock = clk
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func keys(as []RawAlarm) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.IdentityKey())
	}
	sort.Strings(out)
	return out
}

// historyOpen reads AlarmHistory?type=open of a capture the way OpenAlarms does.
func historyOpen(t *testing.T, ip string) []RawAlarm {
	t.Helper()
	r := newReplay(t, ip)
	resp, err := r.client(t).Get(testCtx(t), "/api/v2/AlarmHistory?type=open")
	if err != nil {
		t.Fatal(err)
	}
	as, _, err := parseHistory(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return as
}

func TestStatusAlarmsOffLeavesTheCallsAlone(t *testing.T) {
	for _, ip := range []string{"203.0.113.103", "192.0.2.101"} {
		t.Run(ip, func(t *testing.T) {
			r := newReplay(t, ip)
			c := r.client(t)
			statusLoopTick(t, c)
			if got := r.requested(); !reflect.DeepEqual(got, statusPaths) {
				t.Fatalf("setting off: requests %v, want exactly %v (no query, no extra call)", got, statusPaths)
			}
			as, info, err := c.StatusAlarms(testCtx(t))
			if err != nil || len(as) != 0 || info != (StatusAlarmsInfo{}) {
				t.Errorf("setting off returned %v %+v %v", as, info, err)
			}
			if c.StatusAlarmsEnabled() {
				t.Error("enabled by default")
			}
			// Switched on and off again: the calls are plain again and what was read is gone.
			c.SetStatusAlarms(true)
			statusLoopTick(t, c)
			c.SetStatusAlarms(false)
			n := len(r.requested())
			statusLoopTick(t, c)
			if got := r.requested()[n:]; !reflect.DeepEqual(got, statusPaths) {
				t.Fatalf("after switching off: %v", got)
			}
			if as, info, _ := c.StatusAlarms(testCtx(t)); len(as) != 0 || info.Enabled {
				t.Errorf("a switched-off client still has %d alarms (%+v)", len(as), info)
			}
		})
	}
}

// What each lab device lists on its Status pages against its open set: alarms in both, and only on the Status pages.
func TestStatusAlarmsRealCaptures(t *testing.T) {
	want := map[string]struct{ both, only int }{
		"192.0.2.100":   {0, 0},
		"192.0.2.101":   {6, 0},
		"192.0.2.103":   {1, 0},
		"203.0.113.103": {12, 9},
		"203.0.113.104": {19, 5},
	}
	onlyNames := map[string][]string{}
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			open := historyOpen(t, ip)
			r := newReplay(t, ip)
			c := r.client(t)
			c.SetStatusAlarms(true)
			_, as := statusLoopTick(t, c)
			wantURIs := []string{
				"/api/v2/Node/Status?openAlarms=FromLevel", "/api/v2/Xgress/Status?openAlarms=FromLevel",
				"/api/v2/vMFP/Status?openAlarms=FromLevel", "/api/v2/Proxies/Status"}
			if got := r.requested(); !reflect.DeepEqual(got, wantURIs) {
				t.Fatalf("requests %v, want %v: the same four calls, three of them with the parameter", got, wantURIs)
			}
			sa, info, err := c.StatusAlarms(testCtx(t))
			if err != nil || !info.Enabled || info.Incomplete {
				t.Fatalf("info %+v %v", info, err)
			}
			inOpen := map[string]bool{}
			for _, a := range open {
				inOpen[a.IdentityKey()] = true
			}
			both, only := 0, 0
			for _, a := range sa {
				if a.Status != "" || a.Number != 0 || a.Class != "" {
					t.Errorf("%s: Status %q Number %d Class %q, want empty", a.Text, a.Status, a.Number, a.Class)
				}
				if a.Text == "" || a.Severity == "" || a.Raw == nil || a.DeviceTime == "" {
					t.Errorf("incomplete alarm %+v", a)
				}
				if inOpen[a.IdentityKey()] {
					both++
				} else {
					only++
					onlyNames[ip] = append(onlyNames[ip], a.Text)
				}
			}
			if w := want[ip]; both != w.both || only != w.only {
				t.Errorf("both %d only %d, want %+v", both, only, w)
			}
			// Everything the open set has, the Status pages have as well: the union loses nothing and the keys agree.
			if both != len(open) {
				t.Errorf("%d of %d open alarms are on the Status pages", both, len(open))
			}
			// The status itself is what it is without the parameter.
			r2 := newReplay(t, ip)
			_, plain := statusLoopTick(t, r2.client(t))
			if !reflect.DeepEqual(as, plain) {
				t.Errorf("AppStatus differs with the parameter:\n%+v\n%+v", as, plain)
			}
		})
	}
	// The alarms the brief names: TS Loss, PTS Error and the unreachable destinations.
	has := func(ip, name string, n int) {
		c := 0
		for _, x := range onlyNames[ip] {
			if x == name {
				c++
			}
		}
		if c != n {
			t.Errorf("%s: %d status-only %q, want %d (have %v)", ip, c, name, n, onlyNames[ip])
		}
	}
	if len(onlyNames["203.0.113.103"]) > 0 {
		has("203.0.113.103", "TS Loss", 1)
		has("203.0.113.103", "Destination IP Not Reachable Through ICMP", 8)
	}
	if len(onlyNames["203.0.113.104"]) > 0 {
		pts := 0
		for _, n := range onlyNames["203.0.113.104"] {
			if n == "PTS Error" {
				pts++
			}
		}
		if pts == 0 {
			t.Errorf("203.0.113.104: no status-only PTS Error in %v", onlyNames["203.0.113.104"])
		}
	}
}

func TestStatusAlarmsAppStrings(t *testing.T) {
	r := newReplay(t, "203.0.113.104")
	c := r.client(t)
	c.SetStatusAlarms(true)
	statusLoopTick(t, c)
	sa, _, _ := c.StatusAlarms(testCtx(t))
	apps := map[string]int{}
	for _, a := range sa {
		apps[a.App]++
	}
	if apps["XGRESS"] == 0 || apps["VMFP"] == 0 || apps["Node"] == 0 || len(apps) != 3 {
		t.Errorf("apps %v, want XGRESS, VMFP and Node", apps)
	}
	for _, a := range sa {
		if !strings.HasPrefix(a.IdentityKey(), a.App+"|") {
			t.Errorf("identity key %q does not lead with the app", a.IdentityKey())
		}
	}
}

func TestStatusAlarmsFailedReadIsIncompleteAndKeepsWhatWasRead(t *testing.T) {
	r := newReplay(t, "203.0.113.103")
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	c := clientWithClock(t, r, clk)
	c.SetStatusAlarms(true)
	statusLoopTick(t, c)
	good, info, _ := c.StatusAlarms(testCtx(t))
	if info.Incomplete || len(good) != 21 {
		t.Fatalf("first read: %d alarms %+v", len(good), info)
	}
	seq := info.Seq

	// Xgress/Status fails (a device-side 500): the status call is a warning, not an error, and nothing is forgotten.
	r.setStatus("/api/v2/Xgress/Status", 500)
	clk.Advance(30 * time.Second)
	_, as := statusLoopTick(t, c)
	if as.Xgress != nil || len(as.Warnings) != 1 {
		t.Fatalf("status %+v", as)
	}
	again, info, _ := c.StatusAlarms(testCtx(t))
	if !info.Incomplete || !strings.Contains(info.Reason, "Xgress") {
		t.Errorf("failed read: %+v", info)
	}
	if !reflect.DeepEqual(keys(again), keys(good)) {
		t.Errorf("a failed read changed the set: %d alarms, was %d", len(again), len(good))
	}
	if info.Seq == seq {
		t.Error("the Node and vMFP reads of the same tick were new reads")
	}

	// It stays failed past the age limit: the stale alarms are no longer offered, and the set says why.
	clk.Advance(StatusAlarmsMaxAge)
	_, _ = statusLoopTick(t, c)
	stale, info, _ := c.StatusAlarms(testCtx(t))
	if !info.Incomplete {
		t.Errorf("stale: %+v", info)
	}
	for _, a := range stale {
		if a.App == "XGRESS" {
			t.Fatalf("a read from over %v ago is still offered: %s", StatusAlarmsMaxAge, a.Text)
		}
	}

	// It recovers: complete again with the full set.
	r.mu.Lock()
	delete(r.over, "/api/v2/Xgress/Status")
	r.mu.Unlock()
	_, as = statusLoopTick(t, c)
	if as.Xgress == nil {
		t.Fatal("no recovery")
	}
	back, info, _ := c.StatusAlarms(testCtx(t))
	if info.Incomplete || !reflect.DeepEqual(keys(back), keys(good)) {
		t.Errorf("after recovery: %d alarms %+v", len(back), info)
	}
}

func TestStatusAlarmsNeverReadAndStaleAreIncomplete(t *testing.T) {
	r := newReplay(t, "203.0.113.103")
	c := r.client(t)
	c.SetStatusAlarms(true)
	sa, info, _ := c.StatusAlarms(testCtx(t))
	if len(sa) != 0 || !info.Enabled || !info.Incomplete {
		t.Errorf("nothing read yet is not a statement that nothing is open: %d %+v", len(sa), info)
	}
}

func TestStatusAlarmsNotOfferedIsSilent(t *testing.T) {
	for _, status := range []int{403, 404, 410} {
		r := newReplay(t, "203.0.113.103")
		c := r.client(t)
		c.SetStatusAlarms(true)
		r.setStatus("/api/v2/Node/Status", status)
		r.setStatus("/api/v2/vMFP/Status", status)
		ns, err := c.NodeStatus(testCtx(t))
		if err == nil {
			t.Fatalf("HTTP %d: node status %+v without an error", status, ns)
		}
		as, err := c.AppStatus(testCtx(t))
		if err != nil || len(as.Warnings) != 1 || as.Xgress == nil {
			t.Fatalf("HTTP %d: %+v %v", status, as, err)
		}
		sa, info, _ := c.StatusAlarms(testCtx(t))
		if info.Incomplete || len(sa) != 19 {
			t.Errorf("HTTP %d: %d alarms, %+v: a resource the account does not offer is skipped silently", status, len(sa), info)
		}
	}
}

func TestStatusAlarmsReleaseThatIgnoresTheParameter(t *testing.T) {
	r := newReplay(t, "203.0.113.103")
	// An older release answers without alarms (it does not know the parameter): the status is the same, the set empty.
	for _, p := range []string{"/api/v2/Xgress/Status", "/api/v2/vMFP/Status", "/api/v2/Node/Status"} {
		r.editBody(p, func(b json.RawMessage) json.RawMessage {
			var m map[string]json.RawMessage
			_ = json.Unmarshal(b, &m)
			delete(m, "alarms")
			out, _ := json.Marshal(m)
			return out
		})
	}
	c := r.client(t)
	c.SetStatusAlarms(true)
	_, as := statusLoopTick(t, c)
	if as.Xgress == nil || as.VMFP == nil || len(as.Xgress.Ports) == 0 || len(as.Warnings) != 0 {
		t.Fatalf("status %+v", as)
	}
	sa, info, _ := c.StatusAlarms(testCtx(t))
	if len(sa) != 0 || info.Incomplete || !info.Enabled {
		t.Errorf("%d alarms %+v", len(sa), info)
	}
}

func TestStatusAlarmsReleaseThatRejectsTheParameter(t *testing.T) {
	r := newReplay(t, "203.0.113.103")
	orig := r.fakeVDCM.handler
	r.fakeVDCM.handler = func(w http.ResponseWriter, req *http.Request) bool {
		if strings.HasSuffix(req.URL.Path, "/Status") && req.URL.RawQuery != "" {
			r.mu.Lock()
			r.paths = append(r.paths, req.URL.RequestURI())
			r.mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		return orig(w, req)
	}
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	c := clientWithClock(t, r, clk)
	c.SetStatusAlarms(true)
	_, as := statusLoopTick(t, c)
	if as.Xgress == nil || as.VMFP == nil || len(as.Warnings) != 0 {
		t.Fatalf("the status must survive a release that rejects the parameter: %+v", as)
	}
	first := len(r.requested())
	// An hour of leave: the next ticks are plain calls, the same four.
	clk.Advance(30 * time.Second)
	_, as = statusLoopTick(t, c)
	if as.Xgress == nil {
		t.Fatal("no status")
	}
	if got := r.requested()[first:]; !reflect.DeepEqual(got, statusPaths) {
		t.Errorf("second tick %v, want the four plain calls", got)
	}
	sa, info, _ := c.StatusAlarms(testCtx(t))
	if len(sa) != 0 || info.Incomplete {
		t.Errorf("a refused parameter lists nothing and is not an outage: %d %+v", len(sa), info)
	}
}

func TestStatusAlarmsMalformedAlarmsKeepTheStatus(t *testing.T) {
	r := newReplay(t, "203.0.113.103")
	r.setBody("/api/v2/Xgress/Status", `{"appOperationalFailure":false,"portState":[{"interface":"Data1","portNumber":1,"portName":"p","streaming":"Streaming"}],"alarms":[5]}`)
	c := r.client(t)
	c.SetStatusAlarms(true)
	_, as := statusLoopTick(t, c)
	if as.Xgress == nil || len(as.Xgress.Ports) != 1 || len(as.Warnings) != 0 {
		t.Fatalf("the status is still good: %+v", as)
	}
	_, info, _ := c.StatusAlarms(testCtx(t))
	if !info.Incomplete || !strings.Contains(info.Reason, "Xgress") {
		t.Errorf("an alarm list that is not understood is not a statement: %+v", info)
	}
}

func TestParseStatusAlarmsShape(t *testing.T) {
	body := []byte(`{"appOperationalFailure":false,"alarms":[
	 {"text":"TS Loss","subject":"Board 1, Port 65532, TS 0.0.0.0:25004","generationTime":"2026/11/06 01:17:05","behaviour":"ClearedBySystem","detailPresent":true,"severity":"Critical",
	  "measureDetail":"TS=0.0.0.0:25004=;","identification":{"typeID":55,"boardNr":1,"portNr":65532,"tsRef":6,"subID1":65535,"subID2":65535}},
	 {"text":"TS Loss","severity":"Critical","identification":{"typeID":55,"boardNr":1,"portNr":65532,"tsRef":6,"subID1":65535,"subID2":65535}},
	 {"text":"Gone","severity":"Cleared","identification":{"typeID":9,"boardNr":1,"portNr":1,"tsRef":1,"subID1":1,"subID2":1}}]}`)
	got, err := ParseStatusAlarms(body, "XGRESS")
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	a := got[0]
	if a.App != "XGRESS" || a.TypeID != 55 || a.Board != 1 || a.Port != 65532 || a.TSRef != 6 || a.Sub1 != 65535 || a.Sub2 != 65535 ||
		a.Behaviour != "ClearedBySystem" || a.DeviceTime != "2026/11/06 01:17:05" || a.Status != "" || a.Class != "" || a.Number != 0 ||
		a.First("TS") != "0.0.0.0:25004" {
		t.Errorf("%+v", a)
	}
	if got, err := ParseStatusAlarms([]byte(`{"nodeActiveState":"Active"}`), "Node"); err != nil || len(got) != 0 {
		t.Errorf("no alarms key: %v %v", got, err)
	}
	if _, err := ParseStatusAlarms([]byte(`[1]`), "Node"); err == nil {
		t.Error("a body that is not an object")
	}
}
