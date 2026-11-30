package alarmtimeline

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

var t0 = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
func atp(min int) *time.Time {
	t := at(min)
	return &t
}

func TestOverlaps(t *testing.T) {
	from, to := at(0), at(60)
	for _, c := range []struct {
		name  string
		start time.Time
		end   *time.Time
		want  bool
	}{
		{"inside", at(10), atp(20), true},
		{"starts before, ends inside", at(-30), atp(5), true},
		{"starts inside, ends after", at(50), atp(90), true},
		{"covers the range", at(-30), atp(90), true},
		{"open and started before", at(-300), nil, true},
		{"open and started inside", at(30), nil, true},
		{"ended before", at(-30), atp(-1), false},
		{"ended exactly at from", at(-30), atp(0), false},
		{"started exactly at to", at(60), nil, false},
		{"started after", at(61), atp(70), false},
		{"open and started after", at(120), nil, false},
		{"zero length inside", at(10), atp(10), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Overlaps(c.start, c.end, from, to); got != c.want {
				t.Fatalf("Overlaps = %v, want %v", got, c.want)
			}
		})
	}
}

func TestClipSeconds(t *testing.T) {
	from, to, now := at(0), at(60), at(45)
	for _, c := range []struct {
		name  string
		start time.Time
		end   *time.Time
		want  int64
	}{
		{"inside", at(10), atp(20), 600},
		{"clipped at the start", at(-30), atp(5), 300},
		{"clipped at the end", at(50), atp(90), 600},
		{"covers the range", at(-30), atp(90), 3600},
		{"open runs to now", at(30), nil, 900},
		{"open and started before the range", at(-300), nil, 2700},
		{"outside", at(70), atp(80), 0},
		{"zero length", at(10), atp(10), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ClipSeconds(c.start, c.end, from, to, now); got != c.want {
				t.Fatalf("ClipSeconds = %d, want %d", got, c.want)
			}
		})
	}
	// A range that ends before now counts an open alarm only up to the range end.
	if got := ClipSeconds(at(0), nil, at(0), at(10), at(120)); got != 600 {
		t.Fatalf("open alarm in a past range = %d", got)
	}
}

func TestCatalogueIsTheEtr290Ten(t *testing.T) {
	ids := map[string][]int{}
	for _, g := range Catalogue() {
		for _, a := range g.Alarms {
			if a.Priority != g.Key {
				t.Errorf("%s listed in %s", a.Priority, g.Key)
			}
			if !a.Required {
				if a.AlarmID != 800 {
					t.Errorf("unexpected non-required alarm %d in %s", a.AlarmID, g.Key)
				}
				continue
			}
			ids[g.Key] = append(ids[g.Key], a.AlarmID)
		}
	}
	for k := range ids {
		sort.Ints(ids[k])
	}
	want := map[string][]int{"p1": {2, 3, 9, 34, 35, 55}, "p2": {929, 933, 934}, "p3": {32}}
	for k, w := range want {
		if len(ids[k]) != len(w) {
			t.Fatalf("%s = %v, want %v", k, ids[k], w)
		}
		for i := range w {
			if ids[k][i] != w[i] {
				t.Fatalf("%s = %v, want %v", k, ids[k], w)
			}
		}
	}
	// Every alarm of the audit baseline has a group: the two mappings cannot drift apart.
	n := 0
	for _, it := range auditcfg.Baseline().Items {
		if _, ok := alarm.ETR290PriorityOfType(it.AlarmID); !ok {
			t.Errorf("baseline alarm %d (%s) has no ETR 290 priority", it.AlarmID, it.Name)
		}
		n++
	}
	if n != 10 {
		t.Fatalf("baseline has %d alarms", n)
	}
}

func TestPriorityKey(t *testing.T) {
	id := func(n int) *int { return &n }
	for _, c := range []struct {
		name     string
		category string
		typeID   *int
		want     string
	}{
		{"p1 by category", "etr290_p1", id(2), "p1"},
		{"ts loss is classified as loss but is a P1", "loss", id(55), "p1"},
		{"p2 by type when the category is other", "other", id(929), "p2"},
		{"p3 by category", "etr290_p3", id(32), "p3"},
		{"an operator can move an alarm by category", "etr290_p2", id(2), "p2"},
		{"no type, no group", "other", nil, ""},
		{"licence", "licence", id(847), ""},
		{"no type but an ETR category", "etr290_p1", nil, "p1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := priorityKey(c.category, c.typeID); got != c.want {
				t.Fatalf("priorityKey = %q, want %q", got, c.want)
			}
		})
	}
}

// ---- service with a fake store ---------------------------------------------------

type fakeAlarm struct {
	Interval
	service string // service ids the alarm's entity belongs to, "" for none
}

// fakeStore applies the same scope and overlap rules as the SQL: the service
// scope by membership of the alarm's entity, the vDCM scope by the vDCM.
type fakeStore struct {
	services map[string]ScopeInfo // service id -> name and vDCMs
	vdcms    map[string]VDCMRef
	alarms   []fakeAlarm
	facts    map[string][]EntityFact // service id -> member entities
	factsErr error
}

func (f *fakeStore) Entities(_ context.Context, kind ScopeKind, id string) ([]EntityFact, error) {
	if kind != ScopeService {
		return nil, nil
	}
	return f.facts[id], f.factsErr
}

func (f *fakeStore) Scope(_ context.Context, kind ScopeKind, id string) (ScopeInfo, error) {
	switch kind {
	case ScopeService:
		if s, ok := f.services[id]; ok {
			return s, nil
		}
	case ScopeVDCM:
		if v, ok := f.vdcms[id]; ok {
			return ScopeInfo{Name: v.Name, VDCMs: []VDCMRef{v}}, nil
		}
	}
	return ScopeInfo{}, ErrNotFound
}

func (f *fakeStore) Intervals(_ context.Context, kind ScopeKind, id string, from, to time.Time, limit int) ([]Interval, int, error) {
	var out []Interval
	for _, a := range f.alarms {
		in := (kind == ScopeService && a.service == id) || (kind == ScopeVDCM && a.VDCMID == id)
		if in && Overlaps(a.Start, a.End, from, to) {
			out = append(out, a.Interval)
		}
	}
	total := len(out)
	sort.SliceStable(out, func(i, j int) bool {
		oi, oj := out[i].End == nil, out[j].End == nil
		if oi != oj {
			return oi
		}
		return out[i].Start.After(out[j].Start)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, total, nil
}

func ip(n int) *int { return &n }

func iv(id, name, vdcm string, typeID *int, category string, start time.Time, end *time.Time) Interval {
	return Interval{AlarmID: id, Identity: name + "|" + vdcm, Name: name, Severity: "major", Category: category, TypeID: typeID,
		VDCMID: vdcm, VDCMName: "vdcm-" + vdcm, EntityID: "e-" + id, EntityKind: "source", EntityLabel: "label " + id,
		Start: start, End: end, State: map[bool]string{true: "open", false: "cleared"}[end == nil]}
}

type fakeAudit struct {
	profile *auditcfg.Profile
	results map[string]*auditcfg.Stored
	err     error
}

func (f fakeAudit) Profile(context.Context, string) (*auditcfg.Profile, error) {
	if f.profile == nil {
		return nil, auditcfg.ErrNotFound
	}
	return f.profile, nil
}

func (f fakeAudit) Latest(_ context.Context, vdcmID, _ string) (*auditcfg.Stored, error) {
	if f.err != nil {
		return nil, f.err
	}
	if r, ok := f.results[vdcmID]; ok {
		return r, nil
	}
	return nil, auditcfg.ErrNotFound
}

func newFixture() (*Service, *fakeStore) {
	st := &fakeStore{
		services: map[string]ScopeInfo{
			// One service across two vDCMs (a 1:2 path), another that lives on one.
			"svc-1": {Name: "Skiff Action HD", VDCMs: []VDCMRef{{"a", "vdcm-a"}, {"b", "vdcm-b"}}},
			"svc-2": {Name: "Solo", VDCMs: []VDCMRef{{"a", "vdcm-a"}}},
		},
		vdcms: map[string]VDCMRef{"a": {"a", "vdcm-a"}, "b": {"b", "vdcm-b"}},
		alarms: []fakeAlarm{
			{iv("1", "CC Error", "a", ip(3), "etr290_p1", at(5), atp(10)), "svc-1"},
			{iv("2", "TS Loss", "a", ip(55), "loss", at(20), nil), "svc-1"},
			{iv("3", "PTS Error", "b", ip(933), "etr290_p2", at(-120), atp(-60)), "svc-1"},   // before the range
			{iv("4", "Packager error", "b", ip(871), "packager", at(-30), atp(15)), "svc-1"}, // starts before
			{iv("5", "CC Error", "a", ip(3), "etr290_p1", at(30), atp(31)), "svc-2"},
			{iv("6", "Licensing Warning", "a", ip(847), "licence", at(0), nil), ""}, // node alarm: no service, but on vDCM a
		},
	}
	// The node alarm has no entity.
	st.alarms[5].EntityID, st.alarms[5].EntityKind = "", ""
	return &Service{Store: st, Clock: clock.NewFake(at(45))}, st
}

func TestTimelineAcrossVDCMs(t *testing.T) {
	svc, _ := newFixture()
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	byID := map[string]Interval{}
	for _, it := range resp.Intervals {
		ids = append(ids, it.AlarmID)
		byID[it.AlarmID] = it
	}
	// Alarm 3 ended before the range, 5 belongs to another service, 6 is not bound to the service.
	if len(ids) != 3 || ids[0] != "4" || ids[1] != "1" || ids[2] != "2" {
		t.Fatalf("intervals = %v, want 4 1 2 in start order", ids)
	}
	if resp.Scope.Name != "Skiff Action HD" || resp.Scope.Kind != ScopeService || resp.Total != 3 || resp.Truncated {
		t.Fatalf("%+v", resp)
	}
	// Both vDCMs the service passes through are in the answer, with their names.
	if byID["1"].VDCMName != "vdcm-a" || byID["4"].VDCMID != "b" || byID["4"].VDCMName != "vdcm-b" {
		t.Fatalf("vDCM identity: %+v %+v", byID["1"], byID["4"])
	}
	if byID["4"].ActiveSeconds != 15*60 { // clipped at the range start
		t.Fatalf("clipped seconds = %d", byID["4"].ActiveSeconds)
	}
	if byID["2"].ActiveSeconds != 25*60 || byID["2"].End != nil { // open: runs to now (minute 45)
		t.Fatalf("open interval: %+v", byID["2"])
	}
	if byID["2"].Priority != "p1" || byID["1"].Priority != "p1" || byID["4"].Priority != "" {
		t.Fatalf("priorities: %q %q %q", byID["2"].Priority, byID["1"].Priority, byID["4"].Priority)
	}
	if len(resp.ETR290) != 3 || resp.ETR290[0].Key != "p1" || len(resp.ETR290[0].Alarms) != 6 {
		t.Fatalf("catalogue: %+v", resp.ETR290)
	}
}

func TestTimelineOfAVDCMHoldsNodeAlarms(t *testing.T) {
	svc, _ := newFixture()
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeVDCM, ID: "a", From: at(0), To: at(60)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range resp.Intervals {
		ids = append(ids, it.AlarmID)
	}
	if len(ids) != 4 { // 1, 2, 5 and the node alarm 6; nothing of vDCM b
		t.Fatalf("intervals = %v", ids)
	}
	for _, it := range resp.Intervals {
		if it.VDCMID != "a" {
			t.Fatalf("alarm of another vDCM: %+v", it)
		}
	}
	if resp.Scope.Kind != ScopeVDCM || resp.Scope.Name != "vdcm-a" {
		t.Fatalf("%+v", resp.Scope)
	}
}

func TestTimelineRangeSelectsOverlappingOnly(t *testing.T) {
	svc, _ := newFixture()
	// A range inside the hour: only what overlaps it.
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(11), To: at(18)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range resp.Intervals {
		ids = append(ids, it.AlarmID)
	}
	if len(ids) != 1 || ids[0] != "4" { // CC Error ended at 10; TS Loss starts at 20
		t.Fatalf("intervals = %v", ids)
	}
	// A range before everything.
	resp, _ = svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(-600), To: at(-300)})
	if resp.Intervals == nil || len(resp.Intervals) != 0 {
		t.Fatalf("an empty answer must be an empty list, got %#v", resp.Intervals)
	}
	if b, _ := json.Marshal(resp); !strings.Contains(string(b), `"intervals":[]`) {
		t.Fatalf("json: %s", b)
	}
}

func TestTimelineTruncatesKeepingOpenAndNewest(t *testing.T) {
	svc, st := newFixture()
	for i := 0; i < 10; i++ {
		st.alarms = append(st.alarms, fakeAlarm{iv("x"+string(rune('a'+i)), "Flap", "a", ip(3), "etr290_p1", at(i), atp(i+1)), "svc-1"})
	}
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60), Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Intervals) != 5 || resp.Total != 13 || !resp.Truncated || len(resp.Warnings) != 0 {
		t.Fatalf("len=%d total=%d truncated=%v warnings=%v", len(resp.Intervals), resp.Total, resp.Truncated, resp.Warnings)
	}
	open := false
	for _, it := range resp.Intervals {
		open = open || it.AlarmID == "2"
	}
	if !open {
		t.Fatal("the open alarm was cut")
	}
	// The limit is capped.
	if resp, _ := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60), Limit: 1_000_000}); resp == nil {
		t.Fatal("no response")
	}
}

func TestTimelineNotFound(t *testing.T) {
	svc, _ := newFixture()
	if _, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "nope", From: at(0), To: at(1)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := svc.Timeline(context.Background(), Request{Kind: ScopeVDCM, ID: "svc-1", From: at(0), To: at(1)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a service id is not a vDCM: %v", err)
	}
}

func TestWindow(t *testing.T) {
	svc, _ := newFixture()
	f, to, err := svc.Window(nil, nil)
	if err != nil || !to.Equal(at(45)) || !f.Equal(at(-15)) {
		t.Fatalf("%v %v %v", f, to, err)
	}
	for name, c := range map[string][2]*time.Time{
		"reversed":  {atp(10), atp(5)},
		"equal":     {atp(5), atp(5)},
		"too long":  {atp(-60 * 24 * 400), atp(0)},
		"from only": {atp(60), nil},
	} {
		if _, _, err := svc.Window(c[0], c[1]); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAuditNotes(t *testing.T) {
	svc, _ := newFixture()
	finding := func(id int, name string, st auditcfg.Status, problems ...string) auditcfg.Finding {
		return auditcfg.Finding{Scope: auditcfg.ScopeXgress, AlarmID: id, Name: name, Status: st, Problems: problems}
	}
	checked := at(-5)
	svc.Audit = fakeAudit{
		profile: &auditcfg.Profile{ID: "p", Name: "ETR 290 baseline"},
		results: map[string]*auditcfg.Stored{
			"a": {Status: auditcfg.RunOK, CheckedAt: &checked, Findings: []auditcfg.Finding{
				finding(55, "TS Loss", auditcfg.StatusNorthboundOff, "northbound_off"),
				finding(3, "CC Error", auditcfg.StatusCompliant),
				finding(934, "CAT Error", auditcfg.StatusDisabled, "disabled", "northbound_off"),
				finding(2, "Sync Byte Error", auditcfg.StatusSeverityLow, "severity_low"), // still sent: no note
				{Scope: auditcfg.ScopeOptions, AlarmID: 0, Name: "options", Status: auditcfg.StatusMismatch},
				finding(32, "Unreferenced Pid Error", auditcfg.StatusUnknown),
			}},
			// vDCM b was never audited.
		},
	}
	resp, err := svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60)})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Audit.Available || resp.Audit.ProfileName != "ETR 290 baseline" || len(resp.Audit.VDCMs) != 2 {
		t.Fatalf("%+v", resp.Audit)
	}
	a, b := resp.Audit.VDCMs[0], resp.Audit.VDCMs[1]
	if a.VDCMID != "a" || a.Status != "ok" || a.CheckedAt == nil || len(a.Notes) != 3 {
		t.Fatalf("vdcm a: %+v", a)
	}
	got := map[int]AuditNote{}
	for _, n := range a.Notes {
		got[n.AlarmID] = n
	}
	if got[55].Priority != "p1" || got[55].Status != "northbound_off" || got[934].Priority != "p2" || got[32].Priority != "p3" || got[32].Status != "unknown" {
		t.Fatalf("notes: %+v", got)
	}
	if b.VDCMID != "b" || b.Status != "never" || len(b.Notes) != 0 {
		t.Fatalf("vdcm b: %+v", b)
	}

	// No default profile: the answer says the audit is not available.
	svc.Audit = fakeAudit{}
	resp, _ = svc.Timeline(context.Background(), Request{Kind: ScopeService, ID: "svc-1", From: at(0), To: at(60)})
	if resp.Audit.Available || len(resp.Audit.VDCMs) != 0 {
		t.Fatalf("%+v", resp.Audit)
	}
	// A failing audit store does not fail the timeline.
	svc.Audit = fakeAudit{profile: &auditcfg.Profile{ID: "p", Name: "x"}, err: errors.New("db down")}
	resp, err = svc.Timeline(context.Background(), Request{Kind: ScopeVDCM, ID: "a", From: at(0), To: at(60)})
	if err != nil || len(resp.Audit.VDCMs) != 1 || resp.Audit.VDCMs[0].Status != "unavailable" {
		t.Fatalf("%v %+v", err, resp.Audit)
	}
}

// ---- HTTP ------------------------------------------------------------------------

type guard struct{}

func (guard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

func serve(t *testing.T, role, path string) *httptest.ResponseRecorder {
	t.Helper()
	svc, _ := newFixture()
	mux := http.NewServeMux()
	(&Handlers{Service: svc, Auth: guard{}}).Register(mux)
	req := httptest.NewRequest("GET", path, nil)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHandlers(t *testing.T) {
	from, to := at(0).Unix(), at(60).Unix()
	q := "?from=" + itoa(from) + "&to=" + itoa(to)
	if c := serve(t, "", "/api/v1/services/svc-1/alarm-timeline"+q).Code; c != 401 {
		t.Fatalf("anonymous = %d", c)
	}
	rec := serve(t, "viewer", "/api/v1/services/svc-1/alarm-timeline"+q)
	if rec.Code != 200 {
		t.Fatalf("viewer = %d %s", rec.Code, rec.Body)
	}
	var body struct {
		Scope     ScopeRef   `json:"scope"`
		Intervals []Interval `json:"intervals"`
		ETR290    []struct {
			Key    string `json:"key"`
			Alarms []struct {
				AlarmID int `json:"alarmId"`
			} `json:"alarms"`
		} `json:"etr290"`
		Audit struct {
			Available bool `json:"available"`
		} `json:"audit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Scope.ID != "svc-1" || len(body.Intervals) != 3 || len(body.ETR290) != 3 {
		t.Fatalf("%s", rec.Body)
	}
	// The new fields are on the wire: applicability (always an array) and required on every catalogue alarm.
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	if !strings.HasPrefix(string(raw["applicability"]), "[") || !strings.Contains(string(raw["etr290"]), `"required":true`) {
		t.Fatalf("applicability %s", raw["applicability"])
	}
	// RFC 3339 times work as well.
	if c := serve(t, "viewer", "/api/v1/vdcms/a/alarm-timeline?from="+at(0).Format(time.RFC3339)+"&to="+at(60).Format(time.RFC3339)).Code; c != 200 {
		t.Fatalf("vdcm = %d", c)
	}
	for path, want := range map[string]int{
		"/api/v1/services/unknown/alarm-timeline" + q:                                  404,
		"/api/v1/vdcms/unknown/alarm-timeline" + q:                                     404,
		"/api/v1/services/svc-1/alarm-timeline?from=x":                                 400,
		"/api/v1/services/svc-1/alarm-timeline?limit=0":                                400,
		"/api/v1/services/svc-1/alarm-timeline?from=" + itoa(to) + "&to=" + itoa(from): 400,
	} {
		if c := serve(t, "viewer", path).Code; c != want {
			t.Errorf("%s = %d, want %d", path, c, want)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
