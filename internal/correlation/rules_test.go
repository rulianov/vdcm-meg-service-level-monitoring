package correlation

import (
	"fmt"
	"reflect"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestEffectiveKeys(t *testing.T) {
	ent := func(kind vdcm.Kind, name string, attrs map[string]any, keys ...Key) Entity {
		return Entity{ID: "e", Kind: kind, Name: name, Attrs: attrs, Keys: keys}
	}
	rule := func(typ string, n Normalisation, p RuleParams) *RuleSet {
		return NewRuleSet([]Rule{{ID: "r1", Priority: 1, KeyType: typ, Enabled: true, Normalisation: n, Params: p}})
	}
	tests := []struct {
		name string
		rs   *RuleSet
		e    Entity
		want []string // type|value|dir
	}{
		{"trim and fold", rule("channel_id", Normalisation{Case: "fold"}, RuleParams{}),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "  ULTRA-CL ")), []string{"channel_id|ultra-cl|in"}},
		{"upper", rule("channel_id", Normalisation{Case: "upper"}, RuleParams{}),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "ultra")), []string{"channel_id|ULTRA|in"}},
		{"placeholder dropped", rule("channel_id", Normalisation{Case: "fold"}, RuleParams{Placeholders: []string{"content_name"}}),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "Content_Name")), nil},
		{"content_name is ignored by the defaults", NewRuleSet(nil),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "content_name"), udpIn("233.1.1.1", 1, "")), []string{"udp|udp:233.1.1.1:1|in"}},
		{"regex on the key value", rule("channel_id", Normalisation{Case: "fold", Regex: `^([a-z]+)-hd$`}, RuleParams{}),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "ULTRA-HD")), []string{"channel_id|ultra|in"}},
		{"regex that does not match drops the key", rule("channel_id", Normalisation{Regex: `^x(\d+)$`}, RuleParams{}),
			ent(vdcm.KindSource, "", nil, chanKey(DirIn, "y12")), nil},
		{"channel code from a name", rule("channel_id", Normalisation{Case: "fold", Source: "name", Regex: `^([a-z]{3}\d+)_`}, RuleParams{}),
			ent(vdcm.KindOutputTS, "ABC12_HD_main", nil), []string{"channel_id|abc12|out"}},
		{"generated names carry no code", rule("channel_id", Normalisation{Case: "fold", Source: "name", Regex: `^(\w+) `}, RuleParams{}),
			ent(vdcm.KindOutputTS, "UDP 233.1.1.1:5000", map[string]any{"nameSource": "generated"}), nil},
		{"content_name is ignored from the channelId attribute", rule("channel_id", Normalisation{Case: "fold", Source: "channelId"}, RuleParams{Placeholders: []string{"content_name"}}),
			ent(vdcm.KindSource, "x", map[string]any{"channelId": "content_name"}), nil},
		{"a disabled key type yields nothing", NewRuleSet([]Rule{{Priority: 1, KeyType: "udp", Enabled: false}}),
			ent(vdcm.KindSource, "", nil, udpIn("233.1.1.1", 1, "")), nil},
		{"a type without a rule yields nothing", NewRuleSet([]Rule{{Priority: 1, KeyType: "srt", Enabled: true}}),
			ent(vdcm.KindSource, "", nil, udpIn("233.1.1.1", 1, "")), nil},
		{"content_name is not a name", NewRuleSet(nil), ent(vdcm.KindSource, "content_name", nil), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, k := range tc.rs.Effective(tc.e) {
				got = append(got, k.Type+"|"+k.Value+"|"+k.Direction)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestContentNameIsIgnoredEverywhere(t *testing.T) {
	// "content_name" is a metrics-side placeholder; the name of an entity is
	// never a key source unless a rule says so.
	rs := NewRuleSet(nil)
	e := Entity{Kind: vdcm.KindSource, Name: "content_name", Attrs: map[string]any{"channelId": "content_name"}}
	if keys := rs.Effective(e); len(keys) != 0 {
		t.Errorf("keys from content_name: %v", keys)
	}
}

func TestRuleValidation(t *testing.T) {
	bad := []Rule{
		{Priority: 1, KeyType: "", Enabled: true},
		{Priority: 0, KeyType: "udp"},
		{Priority: 1, KeyType: "udp", Normalisation: Normalisation{Regex: "("}},
		{Priority: 1, KeyType: "udp", Normalisation: Normalisation{Case: "title"}},
		{Priority: 1, KeyType: "udp", Normalisation: Normalisation{Source: "raw"}},
		{Priority: 1, KeyType: "udp", Params: RuleParams{Use: "sometimes"}},
		{Priority: 1, KeyType: "udp", Params: RuleParams{Confidence: 1.5}},
	}
	for i, r := range bad {
		if err := ValidateRules([]Rule{r}); err == nil {
			t.Errorf("rule %d accepted: %+v", i, r)
		}
	}
	if err := ValidateRules(DefaultRules()); err != nil {
		t.Errorf("defaults rejected: %v", err)
	}
	a, b := DefaultRules(), DefaultRules()
	b[0].Params.Confidence = 0.5
	if ETag(a) == ETag(b) || ETag(a) != ETag(DefaultRules()) {
		t.Errorf("ETag does not follow the content")
	}
}

func TestDefaultRuleOrder(t *testing.T) {
	var order []string
	for _, r := range DefaultRules() {
		order = append(order, r.KeyType)
	}
	if order[0] != "channel_id" || order[1] != "sync_id" || order[2] != "udp" {
		t.Errorf("default order %v: Channel ID, Sync ID, protocol keys", order)
	}
}

func TestRegexRuleLinksOnExtractedChannelCode(t *testing.T) {
	// Two sites name their streams "<code>_<suffix>"; a regex rule extracts the
	// code, which then links the output TS to the source.
	build := func(rules []Rule) (*scenario, chainIDs, chainIDs) {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
		a := s.chain("A", "c", 1, nil, nil)
		b := s.chain("B", "c", 1, nil, nil)
		s.byID(a.ots.ID).Name = "ABC12_main_out"
		s.byID(b.src.ID).Name = "ABC12 backup feed"
		s.rules = rules
		return s, a, b
	}
	rules := append(DefaultRules(), Rule{ID: "name-code", Priority: 15, KeyType: "channel_id", Enabled: true,
		Normalisation: Normalisation{Case: "fold", Source: "name", Regex: `^([A-Za-z]{3}\d+)`}, Params: RuleParams{Use: UseBoth}})
	s, a, b := build(rules)
	out := s.run()
	checkLinks(t, out, want{from: a.ots, to: b.src, minConf: 0.95})
	if len(out.Derived) != 2 {
		t.Errorf("derived rows: %+v", out.Derived)
	}
	for _, d := range out.Derived {
		if d.Attrs["rule"] != "name-code" || d.Type != "channel_id" || d.Value != "abc12" {
			t.Errorf("derived row %+v", d)
		}
	}
	// Without the rule there is no link and no derived key.
	s, _, _ = build(nil)
	if out := s.run(); len(out.Links) != 0 || len(out.Derived) != 0 {
		t.Errorf("default rules: %v %v", linkNames(out), out.Derived)
	}
}

func TestChangingARuleRekeysOnlyAffectedEntities(t *testing.T) {
	derivedOf := func(rules []Rule) map[string]bool {
		s := newScenario().device("A", "10.0.0.1")
		for i := 0; i < 10; i++ {
			name := fmt.Sprintf("XYZ%d_out", i)
			if i%2 == 1 {
				name = fmt.Sprintf("plain%d", i)
			}
			s.add("A", vdcm.KindOutputTS, name, nil, udpOut("233.1.1.1", 1000+i, "10.0.0.1"))
		}
		s.rules = rules
		got := map[string]bool{}
		for _, d := range s.run().Derived {
			got[d.id()] = true
		}
		return got
	}
	r1 := append(DefaultRules(), Rule{ID: "n", Priority: 15, KeyType: "channel_id", Enabled: true,
		Normalisation: Normalisation{Case: "fold", Source: "name", Regex: `^((?i)xyz\d+)_`}})
	r2 := append(DefaultRules(), Rule{ID: "n", Priority: 15, KeyType: "channel_id", Enabled: true,
		Normalisation: Normalisation{Case: "upper", Source: "name", Regex: `^((?i)xyz\d+)_`}})
	a, b := derivedOf(r1), derivedOf(r1)
	if !reflect.DeepEqual(a, b) || len(a) != 5 {
		t.Fatalf("derived rows are not deterministic: %d", len(a))
	}
	if c := derivedOf(r2); len(c) != 5 || reflect.DeepEqual(a, c) {
		t.Errorf("a changed rule must change the rows")
	}
	if n := len(derivedOf(DefaultRules())); n != 0 {
		t.Errorf("defaults derive %d rows", n)
	}
}
