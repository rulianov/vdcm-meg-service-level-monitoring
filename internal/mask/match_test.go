package mask

import (
	"context"
	"reflect"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/servicegroup"
)

func ip(n int) *int { return &n }

// pidError is the PID Error the lab devices report: the PID is in the measure
// detail, the identity carries no PID (sub ID 2 is not applicable).
func pidError(pid string, tsPort string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "PID Error", TypeID: 9, Board: 1, Port: 65532, TSRef: 10, Sub1: 65535, Sub2: 65535,
		Severity: "Major", Status: "Open",
		Detail: map[string][]string{"TS": {"0.0.0.0:" + tsPort}, "PID": {pid}, "Source IP": {"127.0.0.1"}}}
}

func TestSelectorMatches(t *testing.T) {
	pe := FromRaw("v1", "e1", pidError("4001", "25007"))
	tests := []struct {
		name string
		sel  Selector
		obs  Observation
		want bool
	}{
		{"by alarm id", Selector{AlarmID: ip(9)}, pe, true},
		{"other alarm id", Selector{AlarmID: ip(55)}, pe, false},
		{"by name, case-insensitive", Selector{Name: "pid error"}, pe, true},
		{"other name", Selector{Name: "TS Loss"}, pe, false},
		{"id and name must both match", Selector{AlarmID: ip(9), Name: "TS Loss"}, pe, false},
		{"pid from the detail", Selector{AlarmID: ip(9), PID: ip(4001)}, pe, true},
		{"other pid", Selector{AlarmID: ip(9), PID: ip(94)}, pe, false},
		{"port of the TS address", Selector{AlarmID: ip(9), Port: ip(25007)}, pe, true},
		{"other port", Selector{AlarmID: ip(9), Port: ip(25008)}, pe, false},
		{"the pseudo port 65532 is no port", Selector{AlarmID: ip(9), Port: ip(65532)}, pe, false},
		{"detail value", Selector{AlarmID: ip(9), Detail: map[string]string{"source ip": "127.0.0.1"}}, pe, true},
		{"detail value differs", Selector{AlarmID: ip(9), Detail: map[string]string{"Source IP": "10.0.0.1"}}, pe, false},
		{"detail key missing", Selector{AlarmID: ip(9), Detail: map[string]string{"Nope": "x"}}, pe, false},
		{"all narrowing at once", Selector{AlarmID: ip(9), PID: ip(4001), Port: ip(25007), Detail: map[string]string{"Source IP": "127.0.0.1"}}, pe, true},
		{"identity pid", Selector{AlarmID: ip(7), PID: ip(256)},
			FromRaw("v1", "e1", vdcm.RawAlarm{TypeID: 7, Text: "X", Port: 65535, Sub1: 65535, Sub2: 256}), true},
		{"identity port", Selector{Name: "X", Port: ip(3)},
			FromRaw("v1", "e1", vdcm.RawAlarm{TypeID: 7, Text: "X", Port: 3, Sub1: 65535, Sub2: 65535}), true},
		{"monitor alarm by name", Selector{Name: "vdcm_unreachable"},
			FromCondition("v1", "", "vdcm_unreachable", nil), true},
		{"status-derived ts_loss is the device's alarm 55", Selector{AlarmID: ip(55)},
			FromCondition("v1", "e1", "ts_loss", map[string]any{"ts": ":25004"}), true},
		{"status-derived ts_loss is also named TS Loss", Selector{Name: "TS Loss"},
			FromCondition("v1", "e1", "ts_loss", nil), true},
		{"service_loss has no alias", Selector{AlarmID: ip(55)},
			FromCondition("v1", "e1", "service_loss", nil), false},
		{"stored row, device alarm", Selector{AlarmID: ip(9), PID: ip(4001)},
			FromRow("v1", "e1", "vdcm", "XGRESS|9|1|65532|10|65535|65535", "PID Error", ip(9),
				[]byte(`{"measureDetail":{"PID":["4001"],"TS":["0.0.0.0:25007"]},"swRef":"1-65532-10--"}`)), true},
		{"stored row, monitor alarm", Selector{AlarmID: ip(55)},
			FromRow("v1", "e1", "monitor", "status|ts_loss|in|:25004|", "ts_loss", nil, []byte(`{"gauge":"Input_TSLoss","ts":":25004"}`)), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.sel.Matches(tt.obs); got != tt.want {
				t.Errorf("Matches = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestScopeMatching(t *testing.T) {
	sel := Selector{AlarmID: ip(9)}
	at := func(vdcmID, entityID string) Observation {
		return FromRaw(vdcmID, entityID, pidError("94", "25007"))
	}
	mk := func(t Target, entities ...string) *Compiled {
		c := &Compiled{Rule: Rule{Selector: sel, Scope: t, Enabled: true}, Entities: map[string]struct{}{}}
		for _, e := range entities {
			c.Entities[e] = struct{}{}
		}
		return c
	}
	tests := []struct {
		name string
		c    *Compiled
		obs  Observation
		want bool
	}{
		{"vdcm: same vDCM, any entity", mk(Target{Kind: ScopeVDCM, VDCMID: "A"}), at("A", "e9"), true},
		{"vdcm: same vDCM, unbound alarm", mk(Target{Kind: ScopeVDCM, VDCMID: "A"}), at("A", ""), true},
		{"vdcm: other vDCM", mk(Target{Kind: ScopeVDCM, VDCMID: "A"}), at("B", "e1"), false},
		{"vdcm+entity: that entity", mk(Target{Kind: ScopeVDCM, VDCMID: "A", EntityID: "e1"}), at("A", "e1"), true},
		{"vdcm+entity: another entity of the vDCM", mk(Target{Kind: ScopeVDCM, VDCMID: "A", EntityID: "e1"}), at("A", "e2"), false},
		{"vdcm+entity: unbound alarm is not that entity", mk(Target{Kind: ScopeVDCM, VDCMID: "A", EntityID: "e1"}), at("A", ""), false},
		{"source: the source itself", mk(Target{Kind: ScopeSource, EntityID: "s1"}, "s1", "i2"), at("A", "s1"), true},
		{"source: a correlated entity on another vDCM", mk(Target{Kind: ScopeSource, EntityID: "s1"}, "s1", "i2"), at("B", "i2"), true},
		{"source: an uncorrelated entity", mk(Target{Kind: ScopeSource, EntityID: "s1"}, "s1", "i2"), at("B", "x9"), false},
		{"source: an unbound alarm never matches", mk(Target{Kind: ScopeSource, EntityID: "s1"}, "s1", "i2"), at("A", ""), false},
		{"service: a member", mk(Target{Kind: ScopeService, ServiceID: "svc"}, "m1", "m2"), at("C", "m2"), true},
		{"service: not a member", mk(Target{Kind: ScopeService, ServiceID: "svc"}, "m1", "m2"), at("C", "m3"), false},
		{"selector still applies in scope", &Compiled{Rule: Rule{Selector: Selector{AlarmID: ip(55)}, Scope: Target{Kind: ScopeVDCM, VDCMID: "A"}}}, at("A", "e1"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Matches(tt.obs); got != tt.want {
				t.Errorf("Matches = %v, want %v", got, tt.want)
			}
		})
	}
}

// A-src -> A-out ~link~> B-in -> B-out ~link~> C-in -> C-out. The correlation
// stitched the chain into the service s1; s2 is an unrelated service on B;
// s3 is a service on C that the correlation did not join to the chain.
func chainGraph() MemGraph {
	return MemGraph{
		Links: [][2]string{{"A-out", "B-in"}, {"B-out", "C-in"}},
		Services: map[string][]string{
			"s1": {"A-src", "A-out", "B-in", "B-out", "C-in", "C-out"},
			"s2": {"B-other-in", "B-other-out"},
			"s3": {"C-in", "C-out", "C-extra"},
		},
	}
}

func TestExpandSource(t *testing.T) {
	g := chainGraph()
	tests := []struct {
		name   string
		entity string
		want   []string
	}{
		{"from the origin: the chain's service, across all three vDCMs", "A-src",
			[]string{"A-out", "A-src", "B-in", "B-out", "C-in", "C-out"}},
		{"from the middle: the same, reached over the link as well", "B-in",
			[]string{"A-out", "A-src", "B-in", "B-out", "C-in", "C-out"}},
		{"from the end: C-out is also in s3, whose other member joins", "C-out",
			[]string{"A-out", "A-src", "B-in", "B-out", "C-extra", "C-in", "C-out"}},
		{"an entity in no service and no link: itself only", "lonely", []string{"lonely"}},
		{"an unrelated service stays out", "B-other-in", []string{"B-other-in", "B-other-out"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex, err := ExpandSource(context.Background(), g, tt.entity)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(ex.Entities, tt.want) {
				t.Errorf("got %v, want %v", ex.Entities, tt.want)
			}
		})
	}
}

func TestExpandSourceUnstitchedChain(t *testing.T) {
	// The links exist but the correlation did not join the devices into one
	// service: the walk follows the links from the source; the services of the
	// entities it reaches add their members once, so C is reached only through
	// the link B-out -> C-in when B-out is itself reached.
	g := MemGraph{
		Links:    [][2]string{{"A-out", "B-in"}, {"B-out", "C-in"}},
		Services: map[string][]string{"sA": {"A-src", "A-out"}, "sB": {"B-in", "B-out"}, "sC": {"C-in", "C-out"}},
	}
	ex, _ := ExpandSource(context.Background(), g, "A-out") // A-out ~ B-in by link; sA and sB add their members
	if want := []string{"A-out", "A-src", "B-in", "B-out"}; !reflect.DeepEqual(ex.Entities, want) {
		t.Errorf("got %v, want %v (membership is applied once, after the link walk)", ex.Entities, want)
	}
}

func TestExpandSourceLinkWithoutService(t *testing.T) {
	// An input linked to an output but in no service (the link was not stitched into one).
	g := MemGraph{Links: [][2]string{{"A-out", "B-in"}}}
	ex, _ := ExpandSource(context.Background(), g, "B-in")
	if want := []string{"A-out", "B-in"}; !reflect.DeepEqual(ex.Entities, want) {
		t.Errorf("got %v, want %v", ex.Entities, want)
	}
}

func TestExpandSourceIsBounded(t *testing.T) {
	g := MemGraph{Services: map[string][]string{"big": {}}}
	for i := 0; i < MaxScopeEntities+50; i++ {
		g.Services["big"] = append(g.Services["big"], "e"+time.Duration(i).String())
	}
	g.Services["big"] = append(g.Services["big"], "src")
	ex, err := ExpandSource(context.Background(), g, "src")
	if err != nil {
		t.Fatal(err)
	}
	if !ex.Truncated || len(ex.Entities) != MaxScopeEntities {
		t.Errorf("truncated=%v len=%d, want truncated at %d", ex.Truncated, len(ex.Entities), MaxScopeEntities)
	}
}

func TestExpandService(t *testing.T) {
	ex, err := ExpandService(context.Background(), chainGraph(), "s3")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"C-extra", "C-in", "C-out"}; !reflect.DeepEqual(ex.Entities, want) {
		t.Errorf("got %v, want %v", ex.Entities, want)
	}
}

func TestCompileSourceAndMatch(t *testing.T) {
	r := Rule{Selector: Selector{AlarmID: ip(9)}, Scope: Target{Kind: ScopeSource, EntityID: "A-src"}, Enabled: true}
	c, err := Compile(context.Background(), chainGraph(), r)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Matches(FromRaw("vC", "C-in", pidError("1", "1"))) {
		t.Error("the same alarm on the last vDCM of the chain must match")
	}
	if c.Matches(FromRaw("vB", "B-other-in", pidError("1", "1"))) {
		t.Error("an unrelated service on a vDCM of the chain must not match")
	}
}

func TestRuleStatus(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	tests := []struct {
		name string
		r    Rule
		want string
	}{
		{"enabled, no expiry", Rule{Enabled: true}, StatusActive},
		{"enabled, expires later", Rule{Enabled: true, ExpiresAt: &future}, StatusActive},
		{"enabled, expired", Rule{Enabled: true, ExpiresAt: &past}, StatusExpired},
		{"disabled", Rule{Enabled: false}, StatusDisabled},
		{"disabled and expired is disabled", Rule{ExpiresAt: &past}, StatusDisabled},
	}
	for _, tt := range tests {
		if got := tt.r.Status(now); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestInputValidation(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	const id = "0a1b2c3d-0000-4000-8000-000000000001"
	past := now.Add(-time.Minute)
	ok := Input{Selector: Selector{AlarmID: ip(9)}, Scope: Target{Kind: ScopeVDCM, VDCMID: id}, Reason: "known"}
	tests := []struct {
		name   string
		mod    func(*Input)
		fields []string
	}{
		{"valid", func(*Input) {}, nil},
		{"no selector", func(in *Input) { in.Selector = Selector{} }, []string{"selector"}},
		{"no reason", func(in *Input) { in.Reason = "  " }, []string{"reason"}},
		{"reason too long", func(in *Input) {
			b := make([]byte, MaxReasonLen+1)
			for i := range b {
				b[i] = 'x'
			}
			in.Reason = string(b)
		}, []string{"reason"}},
		{"bad scope kind", func(in *Input) { in.Scope.Kind = "galaxy" }, []string{"scope.kind"}},
		{"source needs an entity", func(in *Input) { in.Scope = Target{Kind: ScopeSource} }, []string{"scope.entityId"}},
		{"service needs a service", func(in *Input) { in.Scope = Target{Kind: ScopeService, ServiceID: "nope"} }, []string{"scope.serviceId"}},
		{"vdcm needs a vdcm", func(in *Input) { in.Scope = Target{Kind: ScopeVDCM} }, []string{"scope.vdcmId"}},
		{"expiry in the past", func(in *Input) { in.ExpiresAt = &past }, []string{"expiresAt"}},
		{"pid out of range", func(in *Input) { in.Selector.PID = ip(9000) }, []string{"selector.pid"}},
		{"port out of range", func(in *Input) { in.Selector.Port = ip(70000) }, []string{"selector.port"}},
		{"too many detail keys", func(in *Input) {
			in.Selector.Detail = map[string]string{}
			for i := 0; i < MaxDetailKV+1; i++ {
				in.Selector.Detail[time.Duration(i).String()] = "x"
			}
		}, []string{"selector.detail"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := ok
			tt.mod(&in)
			in.Normalise()
			ve := in.Validate(now)
			var got []string
			if ve != nil {
				for _, f := range ve.Fields {
					got = append(got, f.Field)
				}
			}
			if !reflect.DeepEqual(got, tt.fields) {
				t.Errorf("invalid fields = %v, want %v", got, tt.fields)
			}
		})
	}
}

func TestCacheMaskedCountsHitsAndHonoursExpiry(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	exp := clk.Now().Add(time.Hour)
	c := &Cache{Clock: clk}
	c.snap.Store(&snapshot{rules: []*Compiled{
		{Rule: Rule{ID: "m1", Selector: Selector{AlarmID: ip(9)}, Scope: Target{Kind: ScopeVDCM, VDCMID: "A"}, Enabled: true, ExpiresAt: &exp}},
	}})
	obs := FromRaw("A", "e1", pidError("1", "1"))
	if id, ok := c.Masked(obs); !ok || id != "m1" {
		t.Fatalf("Masked = %q, %v", id, ok)
	}
	if _, ok := c.Masked(FromRaw("B", "e1", pidError("1", "1"))); ok {
		t.Error("another vDCM was masked")
	}
	c.Masked(obs)
	clk.Advance(2 * time.Hour) // the mask expires without a refresh
	if _, ok := c.Masked(obs); ok {
		t.Error("an expired mask still masks")
	}
	c.hitMu.Lock()
	var total int64
	for _, h := range c.hits {
		total += h.n
	}
	c.hitMu.Unlock()
	if total != 2 {
		t.Errorf("counted %d hits, want 2 (the miss and the expired call do not count)", total)
	}
}

func TestEmptyCacheMasksNothing(t *testing.T) {
	var c Cache
	if _, ok := c.Masked(FromRaw("A", "e", pidError("1", "1"))); ok {
		t.Error("an empty cache masked something")
	}
}

// A service scope covers every member of the merged service, not one member.
func TestExpandServiceCoversTheMergedService(t *testing.T) {
	g := MemGraph{
		Services: map[string][]string{"m1": {"in", "out1"}, "m2": {"in", "out2"}, "other": {"o1"}},
		Groups:   servicegroup.Build([][]string{{"m1", "m2"}}),
	}
	for _, id := range []string{"m1", "m2"} { // either member id: the same merged service
		ex, err := ExpandService(context.Background(), g, id)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"in", "out1", "out2"}; !reflect.DeepEqual(ex.Entities, want) {
			t.Errorf("%s: got %v, want %v", id, ex.Entities, want)
		}
	}
	ex, _ := ExpandService(context.Background(), g, "other")
	if want := []string{"o1"}; !reflect.DeepEqual(ex.Entities, want) {
		t.Errorf("a service outside the group: %v", ex.Entities)
	}
	// The group changed (m2 left): the same stored id covers only what is in its group now.
	g.Groups = servicegroup.Empty()
	ex, _ = ExpandService(context.Background(), g, "m1")
	if want := []string{"in", "out1"}; !reflect.DeepEqual(ex.Entities, want) {
		t.Errorf("after the split: %v", ex.Entities)
	}
	// The rule matches an alarm on an entity of the other member.
	g.Groups = servicegroup.Build([][]string{{"m1", "m2"}})
	c, err := Compile(context.Background(), g, Rule{Selector: Selector{AlarmID: ip(9)}, Scope: Target{Kind: ScopeService, ServiceID: "m1"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Matches(FromRaw("v", "out2", pidError("1", "1"))) {
		t.Error("an alarm on an entity of the other member must match")
	}
	if c.Matches(FromRaw("v", "o1", pidError("1", "1"))) {
		t.Error("an alarm on a service outside the group must not match")
	}
}
