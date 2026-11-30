package correlation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// What a rule's keys are used for.
const (
	UseChain = "chain" // matches an output of one device to an input of another
	UseTwin  = "twin"  // identifies the same service on redundant devices
	UseBoth  = "both"
)

// Defaults of rule parameters.
const (
	// DefaultMaxEndpoints: a key found on more entities than this is
	// non-identifying (docs/ARCHITECTURE.md §7.3 guard rails).
	DefaultMaxEndpoints = 8
	// weakConfidence is the base confidence of a key that names a stream
	// without saying where it is: a Zixi stream name without broadcaster
	// address, a bare RTMP stream key.
	weakConfidence = 0.70
	maxRules       = 100
)

// Normalisation says how a key value is cleaned before it is compared.
type Normalisation struct {
	// Case is "fold" (lower case), "upper" or "keep" (default).
	Case string `json:"case,omitempty"`
	// Regex extracts the value: its first capture group, or the whole match
	// when it has none. A value it does not match produces no key. The steps
	// run in the order trim, case, regex, placeholder check.
	Regex string `json:"regex,omitempty"`
	// Source is where the value comes from: "key" (the stored keys of the
	// rule's type, default), "name" (the entity name, ignored when discovery
	// generated it) or "channelId" (the raw channelId attribute).
	Source string `json:"source,omitempty"`
}

// RuleParams tunes a rule.
type RuleParams struct {
	// Use is "chain", "twin" or "both" (default "chain").
	Use string `json:"use,omitempty"`
	// Confidence overrides the base confidence of the rule (0.90 by default,
	// 0.95 for channel_id).
	Confidence float64 `json:"confidence,omitempty"`
	// Placeholders are values (compared case-insensitively) that carry no
	// identity and produce no key.
	Placeholders []string `json:"placeholders,omitempty"`
	// MaxEndpoints is the number of entities above which a key value is
	// non-identifying (default DefaultMaxEndpoints).
	MaxEndpoints int `json:"maxEndpoints,omitempty"`
}

// Rule is one row of correlation_rule. Rules are ordered by Priority (lower
// first); the default order is Channel ID, Sync ID, then the protocol keys.
type Rule struct {
	ID            string        `json:"id,omitempty"`
	Priority      int           `json:"priority"`
	KeyType       string        `json:"keyType"`
	Enabled       bool          `json:"enabled"`
	Normalisation Normalisation `json:"normalisation"`
	Params        RuleParams    `json:"params"`
}

func (r Rule) use() string {
	if r.Params.Use == "" {
		return UseChain
	}
	return r.Params.Use
}

func (r Rule) maxEndpoints() int {
	if r.Params.MaxEndpoints > 0 {
		return r.Params.MaxEndpoints
	}
	return DefaultMaxEndpoints
}

func (r Rule) baseConfidence() float64 {
	if r.Params.Confidence > 0 {
		return r.Params.Confidence
	}
	if r.KeyType == string(vdcm.KeyChannelID) {
		return 0.95
	}
	return 0.90
}

// DefaultRules is the rule list used until an engineer stores another:
// Channel ID, Sync ID, then the protocol keys, in that order.
func DefaultRules() []Rule {
	chain := func(prio int, t vdcm.KeyType) Rule {
		return Rule{ID: "default-" + string(t), Priority: prio, KeyType: string(t), Enabled: true, Params: RuleParams{Use: UseChain}}
	}
	return []Rule{
		{ID: "default-channel_id", Priority: 10, KeyType: string(vdcm.KeyChannelID), Enabled: true,
			Normalisation: Normalisation{Case: "fold"},
			Params:        RuleParams{Use: UseBoth, Placeholders: vdcm.DefaultPlaceholderChannelIDs()}},
		{ID: "default-sync_id", Priority: 20, KeyType: string(vdcm.KeySyncID), Enabled: true, Params: RuleParams{Use: UseTwin}},
		chain(30, vdcm.KeyUDP),
		chain(40, vdcm.KeySRT),
		chain(50, vdcm.KeyRIST),
		chain(60, vdcm.KeyZixi),
		chain(70, vdcm.KeyRTMP),
		chain(80, vdcm.KeyHTTPTS),
		chain(90, vdcm.KeyABRURL),
	}
}

var validCase = map[string]bool{"": true, "keep": true, "fold": true, "upper": true}
var validSource = map[string]bool{"": true, "key": true, "name": true, "channelId": true}
var validUse = map[string]bool{"": true, UseChain: true, UseTwin: true, UseBoth: true}

// ValidateRules checks a rule list before it is stored.
func ValidateRules(rules []Rule) error {
	if len(rules) > maxRules {
		return fmt.Errorf("at most %d rules", maxRules)
	}
	for i, r := range rules {
		at := fmt.Sprintf("rule %d", i+1)
		switch {
		case strings.TrimSpace(r.KeyType) == "":
			return fmt.Errorf("%s: keyType is required", at)
		case r.Priority <= 0:
			return fmt.Errorf("%s: priority must be positive", at)
		case !validCase[r.Normalisation.Case]:
			return fmt.Errorf("%s: case must be fold, upper or keep", at)
		case !validSource[r.Normalisation.Source]:
			return fmt.Errorf("%s: source must be key, name or channelId", at)
		case !validUse[r.Params.Use]:
			return fmt.Errorf("%s: use must be chain, twin or both", at)
		case r.Params.Confidence < 0 || r.Params.Confidence > 1:
			return fmt.Errorf("%s: confidence must be between 0 and 1", at)
		case r.Params.MaxEndpoints < 0:
			return fmt.Errorf("%s: maxEndpoints must not be negative", at)
		}
		if r.Normalisation.Regex != "" {
			if _, err := regexp.Compile(r.Normalisation.Regex); err != nil {
				return fmt.Errorf("%s: regex: %v", at, err)
			}
		}
	}
	return nil
}

// ETag fingerprints the content of a rule list (IDs excluded) for If-Match.
func ETag(rules []Rule) string {
	cp := make([]Rule, len(rules))
	for i, r := range rules {
		r.ID = ""
		cp[i] = r
	}
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// RuleSet is a compiled rule list.
type RuleSet struct {
	rules []compiled // by priority, enabled only
	all   []Rule
	// disabled key types are not matched at all.
	byType map[string][]int
}

type compiled struct {
	Rule
	re           *regexp.Regexp
	placeholders map[string]bool
}

// NewRuleSet compiles rules. Rules that do not compile are skipped (they were
// validated when stored); nil rules mean DefaultRules.
func NewRuleSet(rules []Rule) *RuleSet {
	if rules == nil {
		rules = DefaultRules()
	}
	rs := &RuleSet{all: append([]Rule(nil), rules...), byType: map[string][]int{}}
	sort.SliceStable(rs.all, func(i, j int) bool { return rs.all[i].Priority < rs.all[j].Priority })
	for _, r := range rs.all {
		if !r.Enabled {
			continue
		}
		c := compiled{Rule: r, placeholders: map[string]bool{}}
		if r.Normalisation.Regex != "" {
			re, err := regexp.Compile(r.Normalisation.Regex)
			if err != nil {
				continue
			}
			c.re = re
		}
		for _, p := range r.Params.Placeholders {
			c.placeholders[strings.ToLower(strings.TrimSpace(p))] = true
		}
		rs.byType[r.KeyType] = append(rs.byType[r.KeyType], len(rs.rules))
		rs.rules = append(rs.rules, c)
	}
	return rs
}

// Rules returns the ordered list the set was built from.
func (rs *RuleSet) Rules() []Rule { return rs.all }

// Enabled reports whether any enabled rule produces keys of the type.
func (rs *RuleSet) Enabled(keyType string) bool { return len(rs.byType[keyType]) > 0 }

// maxEndpoints is the non-identifying threshold of a key type: the smallest
// of its enabled rules.
func (rs *RuleSet) maxEndpoints(keyType string) int {
	m := 0
	for _, i := range rs.byType[keyType] {
		if v := rs.rules[i].maxEndpoints(); m == 0 || v < m {
			m = v
		}
	}
	if m == 0 {
		return DefaultMaxEndpoints
	}
	return m
}

// EKey is an effective key: a stored or derived key after the rules have
// normalised it.
type EKey struct {
	Key
	RuleID     string
	Priority   int
	Use        string
	Confidence float64
	// FromRule is true when no stored key of the adapter has this value: a
	// rule produced it, and the engine writes it as a derived row.
	FromRule bool
}

func (c compiled) normalise(v string) string {
	v = strings.TrimSpace(v)
	switch c.Normalisation.Case {
	case "fold":
		v = strings.ToLower(v)
	case "upper":
		v = strings.ToUpper(v)
	}
	if c.re != nil {
		m := c.re.FindStringSubmatch(v)
		switch {
		case m == nil:
			return ""
		case len(m) > 1:
			v = m[1]
		default:
			v = m[0]
		}
		v = strings.TrimSpace(v)
	}
	if v == "" || c.placeholders[strings.ToLower(v)] {
		return ""
	}
	return v
}

// dirOfKind says on which side of the device an entity kind sits.
func dirOfKind(k vdcm.Kind) string {
	switch k {
	case vdcm.KindSource, vdcm.KindInputService:
		return DirIn
	case vdcm.KindOutputTS, vdcm.KindOutputLTTS, vdcm.KindOutputService, vdcm.KindPackager,
		vdcm.KindPackagerFormat, vdcm.KindDecodeOutput:
		return DirOut
	}
	return ""
}

// weak reports whether a key names a stream without saying where it is.
func weak(k Key) bool {
	if k.Attrs["form"] == "stream_key" {
		return true
	}
	return k.Type == string(vdcm.KeyZixi) && !strings.Contains(k.Value, "/")
}

// Effective returns the keys of the entity after the rules: stored keys of
// every enabled rule's type, normalised (placeholders dropped, regex applied),
// plus keys the rules extract from the name or channel ID. A key type with no
// enabled rule yields nothing. Keys appear once per (type, value, direction),
// from the rule of highest priority.
func (rs *RuleSet) Effective(e Entity) []EKey {
	var out []EKey
	seen := map[string]bool{}
	add := func(c compiled, k Key, fromRule bool) {
		id := k.Type + "\x00" + k.Value + "\x00" + k.Direction
		if seen[id] {
			return
		}
		seen[id] = true
		conf := c.baseConfidence()
		if weak(k) && c.Params.Confidence == 0 {
			conf = weakConfidence
		}
		out = append(out, EKey{Key: k, RuleID: c.ID, Priority: c.Priority, Use: c.use(), Confidence: conf, FromRule: fromRule})
	}
	stored := make(map[string]bool, len(e.Keys))
	for _, k := range e.Keys {
		stored[k.Type+"\x00"+k.Value+"\x00"+k.Direction] = true
	}
	for _, c := range rs.rules {
		src := c.Normalisation.Source
		if src == "" || src == "key" {
			for _, k := range e.Keys {
				if k.Type != c.KeyType {
					continue
				}
				v := c.normalise(k.Value)
				if v == "" {
					continue
				}
				nk := Key{Type: k.Type, Value: v, Direction: k.Direction, Attrs: k.Attrs}
				add(c, nk, !stored[nk.Type+"\x00"+nk.Value+"\x00"+nk.Direction])
			}
			continue
		}
		dir := dirOfKind(e.Kind)
		if dir == "" {
			continue
		}
		var raw string
		switch src {
		case "name":
			if e.attr("nameSource") == "generated" {
				continue
			}
			raw = e.Name
		case "channelId":
			raw = e.attr("channelId")
		}
		v := c.normalise(raw)
		if v == "" {
			continue
		}
		nk := Key{Type: c.KeyType, Value: v, Direction: dir, Attrs: map[string]string{"scope": "stream"}}
		add(c, nk, !stored[nk.Type+"\x00"+nk.Value+"\x00"+nk.Direction])
	}
	return out
}

// DerivedRow is a correlation_key row written for a rule.
type DerivedRow struct {
	EntityID string
	Key
}

func (d DerivedRow) id() string {
	return d.EntityID + "\x00" + d.Type + "\x00" + d.Value + "\x00" + d.Direction
}

// withRule returns the attributes of a derived row.
func withRule(k Key, ruleID string) map[string]string {
	attrs := map[string]string{}
	for n, v := range k.Attrs {
		attrs[n] = v
	}
	attrs["rule"] = ruleID
	return attrs
}
