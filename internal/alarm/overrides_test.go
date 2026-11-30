package alarm

import (
	"context"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

func ip(n int) *int { return &n }

func sev(s Severity) *Severity { return &s }

func cat(c Category) *Category { return &c }

func TestOverrideSetLookupOrder(t *testing.T) {
	ctx := context.Background()
	set := NewOverrideSet([]Override{
		{TypeID: ip(55), Name: "TS Loss", Severity: sev(SevMajor), Enabled: true},
		{Name: "Link Flap", Severity: sev(SevMinor), Enabled: true},
		{Name: "Off", Severity: sev(SevInfo), Enabled: false},
	})
	if o, ok := set.Lookup(ctx, 55, "anything"); !ok || *o.Severity != SevMajor {
		t.Fatalf("by ID: %+v %v", o, ok)
	}
	if o, ok := set.Lookup(ctx, 0, "LINK flap"); !ok || *o.Severity != SevMinor {
		t.Fatalf("by name, case-insensitive: %+v %v", o, ok)
	}
	// An alarm with an ID that has no ID override still matches a name override.
	if _, ok := set.Lookup(ctx, 999, "link flap"); !ok {
		t.Fatal("a name override reaches an alarm that has an ID but no override of its own")
	}
	if _, ok := set.Lookup(ctx, 0, "off"); ok {
		t.Fatal("a disabled override is not applied")
	}
	if _, ok := set.Lookup(ctx, 0, "unknown"); ok {
		t.Fatal("no override")
	}
	var nilSet *OverrideSet
	if _, ok := nilSet.Lookup(ctx, 55, "x"); ok {
		t.Fatal("nil set")
	}
}

func TestClassifyWithLaysOverrideOverDefault(t *testing.T) {
	ctx := context.Background()
	raw := vdcm.RawAlarm{TypeID: 933, Text: "PTS Error", Severity: "Warning"}
	if cl := Classify(raw); cl.Category != CatETR290P2 || cl.Severity != SevMinor {
		t.Fatalf("default: %+v", cl)
	}
	set := NewOverrideSet([]Override{{TypeID: ip(933), Name: "PTS Error", Severity: sev(SevCritical), Category: cat(CatLoss), Enabled: true}})
	cl := ClassifyWith(ctx, set, raw)
	if cl.Category != CatLoss || cl.Severity != SevCritical {
		t.Fatalf("override: %+v", cl)
	}
	// A column that is not set inherits.
	set = NewOverrideSet([]Override{{TypeID: ip(933), Name: "PTS Error", Severity: sev(SevMajor), Enabled: true}})
	if cl := ClassifyWith(ctx, set, raw); cl.Category != CatETR290P2 || cl.Severity != SevMajor {
		t.Fatalf("partial: %+v", cl)
	}
	if cl := ClassifyWith(ctx, nil, raw); cl.Severity != SevMinor {
		t.Fatalf("no source: %+v", cl)
	}
}

func TestOverrideParamsLayersTimingOverClassPolicy(t *testing.T) {
	ctx := context.Background()
	set := NewOverrideSet([]Override{{TypeID: ip(933), Name: "PTS Error", RaiseSoakS: ip(2), FlapCount: ip(9), Enabled: true}})
	src := OverrideParams{Inner: BuiltinParams{}, Overrides: set}
	p := src.For(ctx, CatETR290P2, 933, "PTS Error")
	if p.RaiseSoak != 2*time.Second || p.FlapCount != 9 {
		t.Fatalf("%+v", p)
	}
	if p.ClearSoak != DefaultParams(CatETR290P2).ClearSoak || p.FlapWindow != DefaultParams(CatETR290P2).FlapWindow {
		t.Fatalf("the columns that are not set keep the class policy: %+v", p)
	}
	if q := src.For(ctx, CatETR290P2, 934, "CAT Error"); q != DefaultParams(CatETR290P2) {
		t.Fatalf("other alarms are untouched: %+v", q)
	}
	if q := (OverrideParams{}).For(ctx, CatLoss, 55, "TS Loss"); q != DefaultParams(CatLoss) {
		t.Fatalf("no inner source: %+v", q)
	}
}

func TestDefaultCatalogueNamesEveryKnownID(t *testing.T) {
	cat := DefaultCatalogue()
	if len(cat) != len(byTypeID) {
		t.Fatalf("%d entries for %d IDs", len(cat), len(byTypeID))
	}
	for _, e := range cat {
		if e.Name == "" {
			t.Errorf("alarm ID %d has no name", e.TypeID)
		}
		if !KnownType(e.TypeID) {
			t.Errorf("alarm ID %d is not known", e.TypeID)
		}
	}
	if !ValidCategory("loss") || ValidCategory("bogus") || !ValidSeverity("info") || ValidSeverity("fatal") {
		t.Fatal("category and severity words")
	}
}
