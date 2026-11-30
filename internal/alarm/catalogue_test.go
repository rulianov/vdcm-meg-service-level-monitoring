package alarm

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// v2On switches the catalogue v2 on for one test.
func v2On(t *testing.T) {
	t.Helper()
	UseCatalogueV2.Store(true)
	t.Cleanup(func() { UseCatalogueV2.Store(false) })
}

func raw(app string, id int, name, sev string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: app, TypeID: id, Text: name, Severity: sev}
}

// ---- the switch -------------------------------------------------------------------------------------------------

// With the switch off (the default) Classify is the v1 classification for every pair of the lab and for every id of
// the v1 table in every app, whatever the app says.
func TestSwitchOffIsV1(t *testing.T) {
	if UseCatalogueV2.Load() {
		t.Fatal("UseCatalogueV2 must default to false")
	}
	for _, p := range labCatalogue(t) {
		if got, want := Classify(p.raw()), classifyV1(p.raw()); got != want {
			t.Errorf("%s %d: Classify = %+v, v1 = %+v", p.App, p.ID, got, want)
		}
	}
	// 994 in v1: ca, minor, not service-affecting, in either app (the collision this package fixes in v2).
	for _, app := range []string{"Node", "XGRESS", ""} {
		got := Classify(raw(app, 994, "ECT Timeout", "Major"))
		if got.Category != CatCA || got.Severity != SevMinor || got.ServiceAffecting {
			t.Errorf("v1 %q 994 = %+v", app, got)
		}
	}
	if got := Classify(raw("XGRESS", 970, "Packager Key Server did not provide IV", "Warning")); got.Category != CatPackager ||
		got.Severity != SevMajor || !got.ServiceAffecting {
		t.Errorf("v1 packager prefix rule moved: %+v", got)
	}
	if got := Classify(raw("XGRESS", 6, "Bandwidth Exceeded", "Major")); got.Category != CatOther || got.ServiceAffecting {
		t.Errorf("v1 must not know the v2 table: %+v", got)
	}
}

// Every id of the v1 table keeps its result in v2, in each app (the one exception is the collision 994): a snapshot
// of what v1 says today, taken independently of the code under test.
func TestV2KeepsEveryV1ID(t *testing.T) {
	type res struct {
		cat Category
		sev Severity
		svc bool
	}
	snapshot := map[int]res{ // docs/ARCHITECTURE.md 8.2 as built (policy.go byTypeID with severityByCategory)
		55: {CatLoss, SevCritical, true}, 7: {CatLoss, SevCritical, true}, 28: {CatLoss, SevCritical, true}, 899: {CatLoss, SevCritical, true},
		73: {CatLoss, SevCritical, true}, 131: {CatLoss, SevCritical, true}, 844: {CatLoss, SevCritical, true}, 945: {CatLoss, SevCritical, true},
		946: {CatLoss, SevCritical, true},
		2:   {CatETR290P1, SevMajor, true}, 3: {CatETR290P1, SevMajor, true}, 34: {CatETR290P1, SevMajor, true}, 35: {CatETR290P1, SevMajor, true},
		9:   {CatETR290P1, SevMajor, true},
		929: {CatETR290P2, SevMinor, false}, 933: {CatETR290P2, SevMinor, false}, 934: {CatETR290P2, SevMinor, false}, 800: {CatETR290P2, SevMinor, false},
		75: {CatETR290P2, SevMinor, false}, 32: {CatETR290P3, SevWarning, false},
		558: {CatAV, SevMajor, true}, 924: {CatAV, SevMajor, true}, 561: {CatAV, SevMajor, true}, 110: {CatAV, SevMajor, true}, 94: {CatAV, SevMajor, true},
		37: {CatAV, SevMajor, true},
		74: {CatRedundancy, SevWarning, false}, 77: {CatRedundancy, SevWarning, false}, 117: {CatRedundancy, SevWarning, false},
		135: {CatRedundancy, SevWarning, false}, 971: {CatRedundancy, SevWarning, false}, 972: {CatRedundancy, SevWarning, false},
		84: {CatRedundancy, SevWarning, false}, 993: {CatRedundancy, SevWarning, false},
		4: {CatEquipment, SevMajor, true}, 938: {CatEquipment, SevMajor, true}, 39: {CatEquipment, SevMajor, true}, 40: {CatEquipment, SevMajor, true},
		32777: {CatEquipment, SevMajor, false},
		26:    {CatCA, SevMinor, false}, 17: {CatCA, SevMinor, false}, 994: {CatCA, SevMinor, false}, 822: {CatCA, SevMinor, false},
		871: {CatPackager, SevMajor, true}, 866: {CatPackager, SevMajor, true}, 889: {CatPackager, SevMajor, true}, 864: {CatPackager, SevMajor, true},
		858: {CatTiming, SevMajor, true}, 859: {CatTiming, SevMajor, true}, 779: {CatTiming, SevMajor, true},
		847: {CatLicence, SevWarning, false}, 846: {CatLicence, SevWarning, false},
	}
	if len(snapshot) != len(byTypeID) {
		t.Fatalf("the v1 table has %d ids, the snapshot %d: update the snapshot knowingly", len(byTypeID), len(snapshot))
	}
	for id, want := range snapshot {
		if id == 994 {
			continue
		}
		for _, app := range []string{"Node", "XGRESS", "VMFP", "", "xgress", "unknown app"} {
			for _, sev := range []string{"Major", "Warning", "Information", ""} { // the device severity does not move a v1 id
				got, src := classifyV2(raw(app, id, "whatever", sev))
				if got.Category != want.cat || got.Severity != want.sev || got.ServiceAffecting != want.svc {
					t.Errorf("v2 %q %d (%s): %+v, v1 says %+v", app, id, src, got, want)
				}
				if v1 := classifyV1(raw(app, id, "whatever", sev)); v1 != got {
					t.Errorf("v2 %q %d differs from v1: %+v / %+v", app, id, got, v1)
				}
			}
		}
	}
}

// ---- 994 --------------------------------------------------------------------------------------------------------

func TestId994IsTwoAlarms(t *testing.T) {
	node, srcN := classifyV2(raw("Node", 994, "No EMMG Connection Available", "Major"))
	xg, srcX := classifyV2(raw("XGRESS", 994, "ECT Timeout", "Major"))
	if node.Category != CatCA || node.ServiceAffecting || node.Severity != SevMajor || srcN != srcKey {
		t.Errorf("Node 994 = %+v (%s)", node, srcN)
	}
	if xg.Category != CatOther || xg.ServiceAffecting || xg.Severity != SevMajor || srcX != srcKey {
		t.Errorf("XGRESS 994 = %+v (%s)", xg, srcX)
	}
	if node == xg {
		t.Error("994 must give two different results for Node and XGRESS")
	}
	// ECT Timeout takes the device severity.
	if got := ClassifyV2(raw("xgress", 994, "ECT Timeout", "Minor")); got.Severity != SevMinor || got.Category != CatOther {
		t.Errorf("ECT Timeout Minor = %+v", got)
	}
	// Without an app the id is ambiguous: it is never looked up by id alone, so the name and the device decide.
	if _, ok := CatalogueV2Entry("", 994); ok {
		t.Error("994 without an app must not resolve")
	}
	if got, src := classifyV2(raw("", 994, "ECT Timeout", "Major")); got.Category != CatOther || src != srcDevice {
		t.Errorf("994 without app = %+v (%s)", got, src)
	}
	if ambiguousIDs[994] != true || len(ambiguousIDs) != 1 {
		t.Errorf("ambiguousIDs = %v", ambiguousIDs)
	}
}

// byID holds exactly the ids on which every app agrees: all but the ambiguous ones.
func TestByIDExcludesOnlyDisagreeingIDs(t *testing.T) {
	all := map[int]bool{}
	for k := range byKey {
		all[k.id] = true
	}
	for id := range all {
		if _, ok := byID[id]; !ok && !ambiguousIDs[id] {
			t.Errorf("id %d is in the table but not in the app-less index although its apps agree", id)
		}
	}
	for id := range ambiguousIDs {
		if _, ok := byID[id]; ok {
			t.Errorf("ambiguous id %d is in the app-less index", id)
		}
	}
}

func TestAppSpellings(t *testing.T) {
	for in, want := range map[string]string{"XGRESS": "XGRESS", "Xgress": "XGRESS", "xgress": "XGRESS", " XGRESS ": "XGRESS",
		"VMFP": "VMFP", "vMFP": "VMFP", "Node": "Node", "NODE": "Node", "": "", "Other": ""} {
		got := NormaliseApp(in)
		if got != want {
			t.Errorf("NormaliseApp(%q) = %q, want %q", in, got, want)
		}
	}
	a := ClassifyV2(raw("xgress", 6, "Bandwidth Exceeded", "Major"))
	b := ClassifyV2(raw("XGRESS", 6, "Bandwidth Exceeded", "Major"))
	if a != b || a.Category != CatEquipment {
		t.Errorf("spelling changed the result: %+v %+v", a, b)
	}
}

// ---- the packager prefix rule ------------------------------------------------------------------------------------

func TestPackagerPrefixIsCappedAtTheDeviceSeverity(t *testing.T) {
	for _, tc := range []struct {
		id   int
		name string
		sev  string
		cat  Category
		want Severity
		svc  bool
	}{
		{970, "Packager Key Server did not provide IV", "Warning", CatPackager, SevWarning, false}, // the guide calls it a warning (p.1067)
		{995, "Packager HLS TS Mediaplaylists Sequence Nbrs are different", "Minor", CatPackager, SevMinor, false},
		{1015, "Packager CMAF Sequence Nbrs are different", "Minor", CatPackager, SevMinor, false},
		{962, "Packager output HLS TS PMT size exceeds 1 MPEG packet", "Information", CatPackager, SevInfo, false},
		{865, "Packager Origin Server Not Connected", "Major", CatPackager, SevMajor, true},
		{869, "Packager Internal Error", "Major", CatPackager, SevMajor, true},
		{99999, "Packager Brand New Alarm", "Critical", CatPackager, SevCritical, true},
		{99999, "Packager Brand New Alarm", "Indeterminate", CatPackager, SevWarning, false},
		{99999, "Packager Brand New Alarm", "", CatPackager, SevMajor, true},        // no device severity: v1's answer
		{99999, "Packager Brand New Alarm", "Cleared", CatPackager, SevMajor, true}, // a clear message carries none
	} {
		got, src := classifyV2(raw("XGRESS", tc.id, tc.name, tc.sev))
		if got.Category != tc.cat || got.Severity != tc.want || got.ServiceAffecting != tc.svc {
			t.Errorf("%d %q %s: %+v (%s), want %s %s svc=%v", tc.id, tc.name, tc.sev, got, src, tc.cat, tc.want, tc.svc)
		}
	}
	// The four exact ids stay as today whatever the device says (they are in the v1 table).
	for _, id := range []int{871, 866, 889, 864} {
		got := ClassifyV2(raw("XGRESS", id, "Packager something", "Warning"))
		if got.Category != CatPackager || got.Severity != SevMajor || !got.ServiceAffecting {
			t.Errorf("exact packager id %d = %+v", id, got)
		}
	}
	// The prefix is for names, case-insensitively; a name that only contains the word is not a packager alarm.
	if got := ClassifyV2(raw("XGRESS", 99998, "PACKAGER lower case", "Minor")); got.Category != CatPackager || got.ServiceAffecting {
		t.Errorf("prefix is case-insensitive: %+v", got)
	}
	if got := ClassifyV2(raw("XGRESS", 99998, "The packager had a problem", "Major")); got.Category != CatOther {
		t.Errorf("only a prefix counts: %+v", got)
	}
	// The same pairs through the switch: 970 Warning is Warning, and v1 still makes it major.
	if got := Classify(raw("XGRESS", 970, "Packager Key Server did not provide IV", "Warning")); got.Severity != SevMajor {
		t.Fatalf("switch off: %+v", got)
	}
	v2On(t)
	if got := Classify(raw("XGRESS", 970, "Packager Key Server did not provide IV", "Warning")); got.Severity != SevWarning || got.ServiceAffecting {
		t.Fatalf("switch on: %+v", got)
	}
}

// ---- the table: every row of docs/REDUNDANCY_DELTAS.md 4.1 ---------------------------------------------------------

// briefRow is a row of the brief's table, written out here from the document, not from catalogue_table.go.
type briefRow struct {
	group string
	apps  []string
	ids   []int
	cat   Category
	svc   bool
}

var xg, vm, nd = []string{"XGRESS"}, []string{"VMFP"}, []string{"Node"}

var briefRows = []briefRow{
	{"Bandwidth and bitrate", xg, []int{6, 38, 913, 544}, CatEquipment, true},
	{"Bandwidth and bitrate", xg, []int{48, 78}, CatLoss, true},
	{"Output cannot stream", []string{"Node", "XGRESS"}, []int{969}, CatEquipment, true},
	{"Output cannot stream", xg, []int{918, 893}, CatEquipment, true},
	{"Output cannot stream", nd, []int{114}, CatEquipment, true},
	{"A/V processing failure", vm, []int{996, 997, 843, 857, 998, 95, 92, 564}, CatAV, true},
	{"A/V processing failure", vm, []int{90}, CatTiming, true},
	{"SDI and essence input loss", vm, []int{816, 1, 888, 1004}, CatLoss, true},
	{"Input connection loss", xg, []int{1025, 1027, 1017, 1019, 1007, 992, 984}, CatLoss, true},
	{"RTMP", xg, []int{937}, CatLoss, true},
	{"RTMP", xg, []int{897}, CatAV, true},
	{"CA that stops content", xg, []int{524, 990, 545, 991, 19}, CatCA, true},
	{"CA that stops content", []string{"Node", "XGRESS"}, []int{898}, CatCA, true},
	{"ECMG, EMMG ...", nd, []int{18, 21, 22, 23, 24, 30, 529, 530, 896, 916, 994}, CatCA, false},
	{"Output control", xg, []int{1021, 1022, 1023, 1024}, CatEquipment, true},
	{"Output control", vm, []int{1023, 1024}, CatEquipment, true},
	{"Redundancy and HA", xg, []int{134, 136, 116, 135, 117, 74, 77, 971, 972, 993}, CatRedundancy, false},
	{"Redundancy and HA", vm, []int{116, 117, 74, 77, 887}, CatRedundancy, false},
	{"Redundancy and HA", nd, []int{84, 551, 65, 941, 1008, 971, 972, 993}, CatRedundancy, false},
	{"Hitless merge", xg, []int{795, 1026, 1028}, CatRedundancy, false},
	{"Hitless merge", vm, []int{795}, CatRedundancy, false},
	{"Hitless merge", vm, []int{791, 792, 794}, CatOther, false},
	{"Switching", xg, []int{115}, CatLoss, true},
	{"Splice and SCTE", xg, []int{137, 256, 547, 910, 838, 57}, CatOther, false},
	{"Splice and SCTE", vm, []int{940, 978, 979}, CatOther, false},
	{"Splice and SCTE", nd, []int{806}, CatOther, false},
	{"Packager HA", xg, []int{890, 912}, CatRedundancy, false},
	{"Hardware", nd, []int{32788, 32789}, CatEquipment, false},
	{"Statmux and URC", xg, []int{534, 535, 536, 537, 770, 771, 772, 773, 774, 777, 778, 785, 786, 960, 961}, CatOther, false},
	{"Statmux and URC", vm, []int{775, 830, 831, 832, 964, 965, 986, 988}, CatOther, false},
	{"Watermarking", xg, []int{900, 901, 902, 903, 904, 905}, CatOther, false},
	{"Everything else", xg, []int{943, 944, 982}, CatOther, false},
}

func TestEveryRowOfTheBriefsTable(t *testing.T) {
	for _, r := range briefRows {
		for _, app := range r.apps {
			for _, id := range r.ids {
				for _, sev := range []string{"Major", "Warning", "Information", ""} {
					got := ClassifyV2(raw(app, id, "x", sev))
					if got.Category != r.cat || got.ServiceAffecting != r.svc {
						t.Errorf("%s: %s %d (device %q) = %+v, want %s svc=%v", r.group, app, id, sev, got, r.cat, r.svc)
					}
				}
			}
		}
	}
}

// The device severity, not the category default, is the severity of a v2 entry.
func TestV2EntriesTakeTheDeviceSeverity(t *testing.T) {
	for _, tc := range []struct {
		app  string
		id   int
		sev  string
		want Severity
	}{
		{"XGRESS", 6, "Major", SevMajor}, // the category default of equipment is major as well, so ask for another one
		{"XGRESS", 6, "Warning", SevWarning},
		{"XGRESS", 48, "Major", SevMajor}, // loss defaults to critical in v1
		{"XGRESS", 48, "Minor", SevMinor},
		{"XGRESS", 115, "Major", SevMajor},
		{"VMFP", 996, "Critical", SevCritical},
		{"Node", 18, "Major", SevMajor}, // ca defaults to minor in v1
		{"Node", 551, "Minor", SevMinor},
		{"XGRESS", 134, "Information", SevInfo},
		{"XGRESS", 136, "Warning", SevWarning},
		{"XGRESS", 795, "Major", SevMajor},
		{"XGRESS", 137, "Major", SevMajor},
		{"Node", 32788, "Major", SevMajor},
	} {
		if got := ClassifyV2(raw(tc.app, tc.id, "x", tc.sev)); got.Severity != tc.want {
			t.Errorf("%s %d %s: severity %s, want %s", tc.app, tc.id, tc.sev, got.Severity, tc.want)
		}
	}
	// No usable device severity: a service-affecting entry is major, the others keep the v1 fallbacks.
	for _, sev := range []string{"", "Cleared"} {
		if got := ClassifyV2(raw("XGRESS", 48, "x", sev)); got.Severity != SevMajor || !got.ServiceAffecting {
			t.Errorf("48 without severity %q: %+v", sev, got)
		}
		if got := ClassifyV2(raw("XGRESS", 134, "x", sev)); got.Severity != SevWarning || got.ServiceAffecting {
			t.Errorf("134 without severity %q: %+v", sev, got)
		}
		if got := ClassifyV2(raw("XGRESS", 137, "x", sev)); got.Severity != SevInfo || got.Category != CatOther {
			t.Errorf("137 without severity %q: %+v", sev, got)
		}
	}
}

// A pair the table does not list in the app of the alarm is not found by id in another app, but a v1 id is.
func TestLookupOrder(t *testing.T) {
	// XGRESS 6 is in the table; the same id of an unknown app (no app) resolves by id, a known app without the row does not.
	if _, ok := CatalogueV2Entry("VMFP", 6); ok {
		t.Error("(VMFP, 6) is not in the table")
	}
	if got, src := classifyV2(raw("VMFP", 6, "Something", "Major")); got.Category != CatOther || src != srcDevice {
		t.Errorf("(VMFP, 6) = %+v (%s)", got, src)
	}
	if c, ok := CatalogueV2Entry("", 6); !ok || c.Category != CatEquipment || !c.ServiceAffecting {
		t.Errorf("(no app, 6) = %+v %v", c, ok)
	}
	// Order: table, v1 id, packager, name rules, device severity.
	for _, tc := range []struct {
		a   vdcm.RawAlarm
		src v2Source
	}{
		{raw("XGRESS", 6, "Bandwidth Exceeded", "Major"), srcKey},
		{raw("XGRESS", 55, "TS Loss", "Major"), srcV1ID},
		{raw("XGRESS", 99999, "Packager X", "Major"), srcPackager},
		{raw("VMFP", 99999, "No PCR Present", "Major"), srcName},
		{raw("XGRESS", 99999, "Some TS Loss", "Major"), srcName},
		{raw("XGRESS", 99999, "Nobody Knows", "Minor"), srcDevice},
	} {
		if _, src := classifyV2(tc.a); src != tc.src {
			t.Errorf("%+v decided by %s, want %s", tc.a, src, tc.src)
		}
	}
	// The name rules of v1 still serve an id the table does not know.
	if got := ClassifyV2(raw("VMFP", 99999, "No PCR Present", "Major")); got.Category != CatTiming || !got.ServiceAffecting {
		t.Errorf("no pcr: %+v", got)
	}
	if got := ClassifyV2(raw("VMFP", 99999, "Nobody Knows", "Minor")); got.Category != CatOther || got.Severity != SevMinor || got.ServiceAffecting {
		t.Errorf("unknown: %+v", got)
	}
}

// ---- the blanket rule -------------------------------------------------------------------------------------------

func TestOtherIsNotServiceAffectingByDefault(t *testing.T) {
	if OtherMajorIsServiceAffecting {
		t.Fatal("the default of OtherMajorIsServiceAffecting is false (owner decision Q4)")
	}
	for _, sev := range []string{"Major", "Critical"} {
		if got := ClassifyV2(raw("VMFP", 99999, "Brand New", sev)); got.ServiceAffecting {
			t.Errorf("a %s alarm of category other became service-affecting: %+v", sev, got)
		}
	}
}

// The switch of the owner, tested while the constant is false: it promotes an unpinned Major or Critical other
// alarm, never a pinned one and never a Minor.
func TestBlanketRuleNeverPromotesAPinnedRow(t *testing.T) {
	major := Classification{Category: CatOther, Severity: SevMajor}
	if got := promoteOther(major, false, true); !got.ServiceAffecting {
		t.Error("the blanket rule must promote an unpinned Major other")
	}
	if got := promoteOther(major, true, true); got.ServiceAffecting {
		t.Error("a pinned row must never be promoted")
	}
	if got := promoteOther(major, false, false); got.ServiceAffecting {
		t.Error("blanket rule off")
	}
	minor := Classification{Category: CatOther, Severity: SevMinor}
	if got := promoteOther(minor, false, true); got.ServiceAffecting {
		t.Error("a Minor is never promoted")
	}
	ca := Classification{Category: CatCA, Severity: SevMajor}
	if got := promoteOther(ca, false, true); got.ServiceAffecting {
		t.Error("only category other is promoted")
	}
	// Every explicit other row is pinned and has a reason.
	for k, e := range byKey {
		if e.cat == CatOther && !e.pin {
			t.Errorf("%v: an other row must be pinned", k)
		}
		if e.reason == "" {
			t.Errorf("%v: no reason line", k)
		}
	}
}

// ---- merge and splice ------------------------------------------------------------------------------------------

func TestMergeAndSpliceAlarms(t *testing.T) {
	for _, tc := range []struct {
		app string
		id  int
	}{{"XGRESS", 795}, {"VMFP", 795}, {"XGRESS", 1026}, {"XGRESS", 1028}, {"xgress", 1026}, {"", 795}, {"", 1028}} {
		if !IsMergeLoss(tc.app, tc.id) {
			t.Errorf("IsMergeLoss(%q, %d) = false", tc.app, tc.id)
		}
		if IsSpliceAlarm(tc.app, tc.id) {
			t.Errorf("IsSpliceAlarm(%q, %d) = true", tc.app, tc.id)
		}
	}
	for _, tc := range []struct {
		app string
		id  int
	}{{"XGRESS", 137}, {"XGRESS", 256}, {"XGRESS", 547}, {"XGRESS", 910}, {"XGRESS", 838}, {"XGRESS", 57}, {"VMFP", 940}, {"VMFP", 978},
		{"VMFP", 979}, {"Node", 806}, {"", 137}} {
		if !IsSpliceAlarm(tc.app, tc.id) {
			t.Errorf("IsSpliceAlarm(%q, %d) = false", tc.app, tc.id)
		}
		if IsMergeLoss(tc.app, tc.id) {
			t.Errorf("IsMergeLoss(%q, %d) = true", tc.app, tc.id)
		}
	}
	for _, tc := range []struct {
		app string
		id  int
	}{{"XGRESS", 791}, {"VMFP", 791}, {"XGRESS", 115}, {"XGRESS", 55}, {"Node", 795}, {"VMFP", 1026}, {"XGRESS", 134}, {"XGRESS", 994}, {"", 994}} {
		if IsMergeLoss(tc.app, tc.id) || IsSpliceAlarm(tc.app, tc.id) {
			t.Errorf("(%q, %d) is neither a merge loss nor a splice alarm", tc.app, tc.id)
		}
	}
	// They name alarms; they do not depend on the switch.
	if UseCatalogueV2.Load() {
		t.Fatal("switch must be off here")
	}
}

// The alarm ids of review A (an internal note that is not part of this repository gap 11) are all classified, each in the app(s) of the lab.
func TestReviewAAlarmIDsAreClassified(t *testing.T) {
	for _, tc := range []struct {
		id   int
		apps []string
		cat  Category
		svc  bool
	}{
		{134, []string{"XGRESS"}, CatRedundancy, false}, {136, []string{"XGRESS"}, CatRedundancy, false},
		{116, []string{"XGRESS", "VMFP"}, CatRedundancy, false}, {795, []string{"XGRESS", "VMFP"}, CatRedundancy, false},
		{1026, []string{"XGRESS"}, CatRedundancy, false}, {1028, []string{"XGRESS"}, CatRedundancy, false},
		{551, []string{"Node"}, CatRedundancy, false}, {65, []string{"Node"}, CatRedundancy, false},
		{115, []string{"XGRESS"}, CatLoss, true},
		{137, []string{"XGRESS"}, CatOther, false}, {256, []string{"XGRESS"}, CatOther, false}, {547, []string{"XGRESS"}, CatOther, false},
		{57, []string{"XGRESS"}, CatOther, false}, {910, []string{"XGRESS"}, CatOther, false}, {838, []string{"XGRESS"}, CatOther, false},
		{887, []string{"VMFP"}, CatRedundancy, false},
		{941, []string{"Node"}, CatRedundancy, false}, {1008, []string{"Node"}, CatRedundancy, false},
		{890, []string{"XGRESS"}, CatRedundancy, false},
	} {
		for _, app := range tc.apps {
			_, src := classifyV2(raw(app, tc.id, "x", "Major"))
			got := ClassifyV2(raw(app, tc.id, "x", "Major"))
			if src != srcKey || got.Category != tc.cat || got.ServiceAffecting != tc.svc {
				t.Errorf("%s %d = %+v (%s)", app, tc.id, got, src)
			}
		}
	}
	// 115 is a loss, service-affecting (owner Q4).
	if got := ClassifyV2(raw("XGRESS", 115, "Selected Alternate Service Not Present", "Major")); got.Category != CatLoss || !got.ServiceAffecting {
		t.Errorf("115 = %+v", got)
	}
}

// ---- the table against the lab -------------------------------------------------------------------------------

// Every Major or Critical alarm of the lab catalogue is explicit in v2: a row of the table, an id of the v1 table or
// the packager name rule. Nothing falls through to a name rule or to the device severity by accident.
func TestCoverageOfTheLabCatalogue(t *testing.T) {
	var uncovered []string
	major := 0
	for _, p := range labCatalogue(t) {
		if p.Severity != "Major" && p.Severity != "Critical" {
			continue
		}
		major++
		if _, src := classifyV2(p.raw()); src != srcKey && src != srcV1ID && src != srcPackager {
			uncovered = append(uncovered, fmt.Sprintf("%s %d %s (%s)", p.App, p.ID, p.Name, src))
		}
	}
	if len(uncovered) > 0 {
		t.Errorf("%d of %d Major or Critical pairs are not explicit:\n%s", len(uncovered), major, strings.Join(uncovered, "\n"))
	}
	t.Logf("%d Major or Critical pairs, all explicit", major)
}

// The table lists nothing the lab does not have, except what the owner's table names for an app the lab lacks.
func TestTableEntriesExistInTheLabOrAreKnownExceptions(t *testing.T) {
	lab := map[alarmKey]bool{}
	for _, p := range labCatalogue(t) {
		lab[alarmKey{p.App, p.ID}] = true
	}
	var missing []string
	for k := range byKey {
		if !lab[k] {
			missing = append(missing, fmt.Sprintf("%s:%d", k.app, k.id))
		}
	}
	sort.Strings(missing)
	// Xgress 898: "Node and XGRESS 898" in the owner's table; the lab has the alarm in Node only.
	if got := strings.Join(missing, ","); got != "XGRESS:898" {
		t.Errorf("table entries without a lab alarm: %s", got)
	}
}

// The table touches the v1 ids only at the collision 994.
func TestTableOverlapsTheV1TableOnlyAt994(t *testing.T) {
	for k := range byKey {
		if _, v1 := byTypeID[k.id]; v1 && k.id != 994 {
			t.Errorf("%s %d is in the v2 table and in the v1 table: v1 ids keep today's result", k.app, k.id)
		}
	}
}

func TestTableRowsAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range catalogueTable {
		if r.group == "" || r.why == "" || len(r.apps) == 0 || len(r.ids) == 0 {
			t.Errorf("incomplete row %+v", r)
		}
		if !ValidCategory(string(r.cat)) {
			t.Errorf("row %q: category %q", r.group, r.cat)
		}
		for _, a := range r.apps {
			if NormaliseApp(a) != a {
				t.Errorf("row %q: app %q is not a canonical spelling", r.group, a)
			}
		}
		seen[r.group] = true
	}
	if len(seen) < 15 {
		t.Errorf("only %d groups", len(seen))
	}
}
