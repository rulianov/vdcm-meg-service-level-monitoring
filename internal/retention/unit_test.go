package retention

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestParseVMRetention(t *testing.T) {
	tests := []struct {
		in   string
		days float64
		bad  bool
	}{
		{"90d", 90, false},
		{"1", 31, false}, // a bare number is months, 31 days each
		{"12", 372, false},
		{"1y", 365, false},
		{"26w", 182, false},
		{"48h", 2, false},
		{"", 0, true},
		{"0", 0, true},
		{"abc", 0, true},
		{"-3d", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseVMRetention(tt.in)
		if (err != nil) != tt.bad || (!tt.bad && got != tt.days) {
			t.Errorf("ParseVMRetention(%q) = %v, %v; want %v (bad=%v)", tt.in, got, err, tt.days, tt.bad)
		}
	}
}

func TestParseVMFlags(t *testing.T) {
	page := "-httpListenAddr=\":8428\"\n-retentionPeriod=\"90d\"\n-storageDataPath=\"/storage\"\n"
	if v, ok := ParseVMFlags(strings.NewReader(page)); !ok || v != "90d" {
		t.Errorf("got %q, %v", v, ok)
	}
	if _, ok := ParseVMFlags(strings.NewReader("-httpListenAddr=\":8428\"\n")); ok {
		t.Error("found a retention in a page without one")
	}
	// An unquoted value, as some versions print numbers.
	if v, ok := ParseVMFlags(strings.NewReader("-retentionPeriod=12\n")); !ok || v != "12" {
		t.Errorf("got %q, %v", v, ok)
	}
}

func TestFetchVMInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/flags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("-retentionPeriod=\"26w\"\n"))
	}))
	defer srv.Close()
	got := FetchVMInfo(context.Background(), nil, srv.URL)
	if !got.Configured || !got.Reachable || got.Retention != "26w" || got.Days != 182 {
		t.Errorf("%+v", got)
	}
	if got := FetchVMInfo(context.Background(), nil, ""); got.Configured {
		t.Errorf("no URL must report not configured: %+v", got)
	}
	srv.Close()
	if got := FetchVMInfo(context.Background(), nil, srv.URL); !got.Configured || got.Reachable || got.Error == "" {
		t.Errorf("a store that is down: %+v", got)
	}
}

func TestSeriesSelectors(t *testing.T) {
	members := []SeriesMember{
		{VDCM: "v1", Kind: "source", TS: ":25004"},
		{VDCM: "v1", Kind: "input_service", TS: ":25004", SID: "1"},
		{VDCM: "v1", Kind: "input_service", TS: ":25004", SID: "2"},
		{VDCM: "v1", Kind: "processing_service", Usertag: "news hd"},
		{VDCM: "v1", Kind: "packager", Group: "pkg.1"},
		{VDCM: "v2", Kind: "output_ts", TS: "10.0.0.1:5000"},
		{VDCM: "v3", Kind: "profile"}, // no label to select by
	}
	want := []string{
		`{vdcm_id="v1",TS=~":25004",service_id=""}`,
		`{vdcm_id="v1",TS=":25004",service_id=~"1|2"}`,
		`{vdcm_id="v1",usertag=~"news hd"}`,
		`{vdcm_id="v1",group_id=~"pkg\\.1"}`,
		`{vdcm_id="v2",TS=~"10\\.0\\.0\\.1:5000",service_id=""}`,
	}
	if got := SeriesSelectors(members); !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := SeriesSelectors(nil); len(got) != 0 {
		t.Errorf("no members: %v", got)
	}
	// A value that tries to leave its quotes stays inside them.
	evil := SeriesSelectors([]SeriesMember{{VDCM: `v"},{x="1`, TS: ":1"}})
	if len(evil) == 0 || strings.Count(evil[0], `"`)-strings.Count(evil[0], `\"`) != 6 {
		t.Errorf("unescaped quotes in %v", evil)
	}
}

func TestConfirmWith(t *testing.T) {
	one := Resolved{Kind: ScopeServices, Services: []ServiceRef{{ID: "a", Name: "News HD"}}}
	two := Resolved{Kind: ScopeFilter, Services: []ServiceRef{{ID: "a"}, {ID: "b"}}}
	all := Resolved{Kind: ScopeAll}
	if one.ConfirmWith() != "News HD" || two.ConfirmWith() != "purge 2 services" || all.ConfirmWith() != "purge all data" {
		t.Errorf("%q %q %q", one.ConfirmWith(), two.ConfirmWith(), all.ConfirmWith())
	}
}

func TestSettingsValidate(t *testing.T) {
	reg := NewRegistry()
	noop := func(context.Context, Env) (Batch, error) { return Batch{}, nil }
	reg.Register(Policy{Key: "a", Title: "A", DefaultDays: 100, MinDays: 7, Purge: noop})
	reg.Register(Policy{Key: "b", Title: "B", DefaultDays: 0, Purge: noop})
	s := &SettingsStore{Reg: reg}
	tests := []struct {
		name    string
		changes []Change
		bad     []string
	}{
		{"valid", []Change{{"a", 30}, {"b", 0}}, nil},
		{"forever is always allowed", []Change{{"a", 0}}, nil},
		{"below the minimum", []Change{{"a", 3}}, []string{"items[0].days"}},
		{"negative", []Change{{"b", -1}}, []string{"items[0].days"}},
		{"too large", []Change{{"b", MaxDays + 1}}, []string{"items[0].days"}},
		{"unknown key", []Change{{"zzz", 10}}, []string{"items[0].key"}},
		{"duplicate", []Change{{"a", 10}, {"a", 20}}, []string{"items[1].key"}},
		{"empty", nil, []string{"items"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ve := s.Validate(tt.changes)
			var got []string
			if ve != nil {
				for _, f := range ve.Fields {
					got = append(got, f.Field)
				}
			}
			if !reflect.DeepEqual(got, tt.bad) {
				t.Errorf("invalid = %v, want %v", got, tt.bad)
			}
		})
	}
}

func TestETagChangesWithAnyPeriod(t *testing.T) {
	a := []Setting{{Key: "a", Days: 10}, {Key: "b", Days: 20}}
	b := []Setting{{Key: "b", Days: 20}, {Key: "a", Days: 10}} // order does not matter
	c := []Setting{{Key: "a", Days: 11}, {Key: "b", Days: 20}}
	if ETag(a) != ETag(b) || ETag(a) == ETag(c) {
		t.Errorf("%s %s %s", ETag(a), ETag(b), ETag(c))
	}
}

func TestRegistryPanicsOnBrokenPolicy(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a policy without a purge function was accepted")
		}
	}()
	NewRegistry().Register(Policy{Key: "x", Title: "X"})
}

func TestDefaultRegistryHasTheBuiltIns(t *testing.T) {
	for _, k := range []string{"alarm_history", "incidents", "service_path_versions", "service_health_history",
		"timeline_events", "kpi_daily", "alarm_settings_audit", "alarm_mask_hits"} {
		p, ok := Default.Policy(k)
		if !ok {
			t.Errorf("policy %s is not registered", k)
			continue
		}
		if p.DefaultDays <= 0 || p.MinDays <= 0 || p.DefaultDays < p.MinDays {
			t.Errorf("policy %s has default %d, minimum %d", k, p.DefaultDays, p.MinDays)
		}
	}
	// The purgers that remove rows referring to others run before those they refer to.
	order := map[string]int{}
	for i, p := range Default.Purgers() {
		order[p.Key] = i
	}
	for _, pair := range [][2]string{{"alarm_event", "alarm"}, {"notification_delivery", "incident"}, {"incident", "incident_service"}} {
		if order[pair[0]] >= order[pair[1]] {
			t.Errorf("%s must be purged before %s", pair[0], pair[1])
		}
	}
	// Configuration is never purged.
	for _, p := range Default.Purgers() {
		switch p.Key {
		case "vdcm", "entity", "service", "service_member", "app_user", "alarm_mask", "retention_setting", "link", "correlation_rule", "alarm_settings_profile":
			t.Errorf("purger %s would delete configuration", p.Key)
		}
	}
}

func TestIdentRejectsInjection(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("an identifier with a quote was accepted")
		}
	}()
	ident(`alarm"; DROP TABLE alarm; --`)
}

func TestDigestIdentifiesTheExactServiceSet(t *testing.T) {
	a, b, c := ServiceRef{ID: "00000000-0000-4000-8000-00000000000a", Name: "A"}, ServiceRef{ID: "00000000-0000-4000-8000-00000000000b", Name: "B"}, ServiceRef{ID: "00000000-0000-4000-8000-00000000000c"}
	d := digestOf(ScopeServices, []ServiceRef{a, b})
	if d == "" || len(d) != 32 {
		t.Fatalf("digest %q", d)
	}
	if digestOf(ScopeServices, []ServiceRef{b, a}) != d {
		t.Error("the order of the services must not change the digest")
	}
	// Names and the retired flag are display only: the ids decide.
	if digestOf(ScopeServices, []ServiceRef{{ID: a.ID, Name: "renamed"}, {ID: strings.ToUpper(b.ID), Retired: true}}) != d {
		t.Error("only the ids count, in lower case")
	}
	if digestOf(ScopeServices, []ServiceRef{a}) == d || digestOf(ScopeServices, []ServiceRef{a, b, c}) == d || digestOf(ScopeServices, []ServiceRef{a, c}) == d {
		t.Error("a member more, fewer or different must change the digest")
	}
	if digestOf(ScopeFilter, []ServiceRef{a, b}) == d {
		t.Error("the kind is part of the digest")
	}
	if !needsDigest(ScopeServices) || !needsDigest(ScopeFilter) || needsDigest(ScopeAll) {
		t.Error("a purge of services or a filter must confirm the preview; everything has its own phrase")
	}
}

func TestConfirmWithCountsEveryMemberOfAMergedService(t *testing.T) {
	// One merged service of two member services: the confirmation says 2 services, not the name of the one picked.
	merged := Resolved{Kind: ScopeServices, Services: []ServiceRef{{ID: "a", Name: "Halcyon Channel"}, {ID: "b", Name: "Halcyon Channel"}},
		Requested: []RequestedRef{{ID: "a", Name: "Halcyon Channel", ServiceCount: 2}}}
	if merged.ConfirmWith() != "purge 2 services" {
		t.Errorf("%q", merged.ConfirmWith())
	}
}
