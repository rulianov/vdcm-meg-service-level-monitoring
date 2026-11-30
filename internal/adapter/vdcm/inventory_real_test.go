package vdcm

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func readInventory(t *testing.T, ip string) (Inventory, *replay) {
	t.Helper()
	r := newReplay(t, ip)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inv, err := r.client(t).Inventory(ctx)
	if err != nil {
		t.Fatalf("Inventory(%s): %v", ip, err)
	}
	return inv, r
}

func countKind(inv Inventory, k Kind) int { return len(inv.ByKind(k)) }

// expectedCounts reads the raw lists of a capture and returns the entity
// counts the inventory must reproduce.
func expectedCounts(t *testing.T, ip string) map[Kind]int {
	t.Helper()
	n := func(file, key string) int { return len(rawList(t, ip, file, key)) }
	want := map[Kind]int{
		KindSource:        n("api_v2_Sources", "Sources"),
		KindInputService:  n("api_v2_InputServices", "InputServices"),
		KindOutputService: n("api_v3_OutputServiceRoutings", "OutputServiceRoutings"),
		KindOutputTS:      n("api_v2_OutputTSs", "OutputTSs"),
		KindOutputLTTS:    n("api_v2_OutputTSRoutings", "OutputTSRoutings"),
		KindPackager:      n("api_v2_Packagers", "Packagers"),
	}
	procs := 0
	for _, l := range []struct{ file, key string }{
		{"api_v3_ABRServices", "ABRServices"}, {"api_v3_ABREncodeServices", "ABREncodeServices"},
		{"api_v2_LinearTranscodeServices", "LinearTranscodeServices"}, {"api_v2_LinearEncodeServices", "LinearEncodeServices"},
		{"api_v2_DecodeServices", "DecodeServices"},
	} {
		procs += n(l.file, l.key)
	}
	if procs == 0 { // lists failed: rebuilt from BulkAlternates
		procs = n("api_v2_ProcessingServices_BulkAlternates", "serviceAlternates")
	}
	want[KindProcessingService] = procs
	for _, raw := range rawList(t, ip, "api_v3_ABRServices", "ABRServices") {
		want[KindProfile] += len(jsonPath(raw, "processing", "videoSettings", "profiles"))
	}
	for _, raw := range rawList(t, ip, "api_v3_ABREncodeServices", "ABREncodeServices") {
		want[KindProfile] += len(jsonPath(raw, "processing", "videoSettings", "profiles"))
	}
	for _, raw := range rawList(t, ip, "api_v2_DecodeServices", "DecodeServices") {
		want[KindDecodeOutput] += len(jsonPath(raw, "outputs"))
	}
	for _, raw := range rawList(t, ip, "api_v2_Packagers", "Packagers") {
		want[KindPackagerFormat] += len(jsonPath(raw, "formats"))
	}
	return want
}

func TestRealInventoryCountsEqualRawPayloads(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			want := expectedCounts(t, ip)
			for _, k := range kindOrder() {
				if got := countKind(inv, k); got != want[k] {
					t.Errorf("%s: %d entities, raw payload has %d", k, got, want[k])
				}
			}
			t.Logf("%s: %d entities, %d edges, %d warnings, failed kinds %v", ip, len(inv.Entities), len(inv.Edges), len(inv.Warnings), inv.FailedKinds)
		})
	}
}

func TestRealInventoryIsConsistent(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			seen := map[Ref]bool{}
			for _, e := range inv.Entities {
				if e.NativeID == "" || e.Kind == "" {
					t.Fatalf("entity without identity: %+v", e)
				}
				if seen[e.Ref()] {
					t.Fatalf("duplicate entity %v", e.Ref())
				}
				seen[e.Ref()] = true
				if e.Name == "" {
					t.Errorf("%v has no name", e.Ref())
				}
				if len(e.Raw) == 0 {
					t.Errorf("%v has no raw JSON", e.Ref())
				}
				for _, k := range e.Keys {
					if k.Type == "" || k.Value == "" {
						t.Errorf("%v has an empty key %+v", e.Ref(), k)
					}
				}
			}
			for _, ed := range inv.Edges {
				if !seen[ed.From] || !seen[ed.To] {
					t.Errorf("dangling %s edge %v -> %v", ed.Kind, ed.From, ed.To)
				}
			}
		})
	}
}

func TestRealInventoryIsDeterministic(t *testing.T) {
	a, _ := readInventory(t, "203.0.113.103")
	b, _ := readInventory(t, "203.0.113.103")
	if len(a.Entities) != len(b.Entities) || len(a.Edges) != len(b.Edges) {
		t.Fatalf("sizes differ: %d/%d vs %d/%d", len(a.Entities), len(a.Edges), len(b.Entities), len(b.Edges))
	}
	for i := range a.Entities {
		if a.Entities[i].Ref() != b.Entities[i].Ref() {
			t.Fatalf("entity %d differs: %v vs %v", i, a.Entities[i].Ref(), b.Entities[i].Ref())
		}
	}
	for i := range a.Edges {
		if a.Edges[i].From != b.Edges[i].From || a.Edges[i].To != b.Edges[i].To || a.Edges[i].Kind != b.Edges[i].Kind {
			t.Fatalf("edge %d differs", i)
		}
	}
}

// metricTSLabels collects the TS label values of the given status type in
// vdcm_ts_status_gauge. Paused or idle outputs have no bitrate series but do
// have status series, so the status family is the complete list.
func metricTSLabels(t *testing.T, ip, typ string) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(capturePath(t, ip), "metrics-9123.prom"))
	if err != nil {
		t.Skip(err)
	}
	re := regexp.MustCompile(`(?m)^vdcm_ts_status_gauge\{[^}]*\bTS="([^"]*)"[^}]*\btype="` + typ + `"`)
	re2 := regexp.MustCompile(`(?m)^vdcm_ts_status_gauge\{[^}]*\btype="` + typ + `"[^}]*\bTS="([^"]*)"`)
	out := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = true
	}
	for _, m := range re2.FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = true
	}
	return out
}

// Every input TS and output TS metricTS derived from REST must be a TS label
// that the device's own exporter uses (docs/API_SPEC.md section 8.1).
func TestRealMetricTSMatchesExporterLabels(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			in := metricTSLabels(t, ip, "Input_TSLoss")
			out := metricTSLabels(t, ip, "Output_TSLoss")
			if len(in) == 0 {
				t.Skip("no TS series in the capture")
			}
			checked := 0
			for _, e := range inv.ByKind(KindSource) {
				ts, _ := e.Attrs["metricTS"].(string)
				if ts == "" {
					t.Errorf("source %s (%s) has no metricTS", e.Name, e.NativeID)
					continue
				}
				if !in[ts] {
					t.Errorf("source %s: metricTS %q is not an input TS label of the exporter", e.Name, ts)
				}
				checked++
			}
			for _, e := range inv.ByKind(KindOutputTS) {
				ts, _ := e.Attrs["metricTS"].(string)
				if !out[ts] {
					t.Errorf("output TS %s: metricTS %q is not an output TS label of the exporter", e.Name, ts)
				}
				checked++
			}
			t.Logf("%d metricTS values checked against %d input and %d output labels", checked, len(in), len(out))
		})
	}
}

func TestRealMetricTSExamples(t *testing.T) {
	inv, _ := readInventory(t, "192.0.2.101")
	byAttr := func(k Kind, key string, val any) Entity {
		t.Helper()
		for _, e := range inv.ByKind(k) {
			if e.Attrs[key] == val {
				return e
			}
		}
		t.Fatalf("no %s with %s=%v", k, key, val)
		return Entity{}
	}
	cases := []struct {
		kind     Kind
		key      string
		val      any
		wantTS   string
		wantProt string
	}{
		{KindSource, "inputType", "XGRESS", "233.31.1.11:50000", "UDP"},
		{KindSource, "inputType", "TSFILE", ":25002", "TSFILE"},
		{KindSource, "inputType", "SRT", ":25005", "SRT"},
		{KindSource, "inputType", "ABR2TS", ":25007", "HTTP"},
		{KindOutputTS, "outputType", "SRT", ":26001", "SRT"},
		{KindOutputTS, "outputType", "RIST", ":26000", "RIST"},
		{KindOutputTS, "outputType", "XGRESS", "235.1.1.1:50000", "UDP"},
	}
	for _, c := range cases {
		e := byAttr(c.kind, c.key, c.val)
		if got, _ := e.Attrs["metricTS"].(string); got != c.wantTS {
			t.Errorf("%s %v: metricTS = %q, want %q", c.kind, c.val, got, c.wantTS)
		}
		if e.Protocol != c.wantProt {
			t.Errorf("%s %v: protocol = %q, want %q", c.kind, c.val, e.Protocol, c.wantProt)
		}
	}
}

func hasKey(e Entity, typ KeyType, value string) (Key, bool) {
	for _, k := range e.Keys {
		if k.Type == typ && k.Value == value {
			return k, true
		}
	}
	return Key{}, false
}

func TestRealXgressSourcesCarrySender(t *testing.T) {
	cases := map[string]string{ // device -> sender of its XGRESS sources
		"192.0.2.101":   "203.0.113.109",
		"192.0.2.100":   "203.0.113.109",
		"203.0.113.103": "198.51.100.102",
	}
	for ip, sender := range cases {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			n := 0
			for _, e := range inv.ByKind(KindSource) {
				if e.Attrs["inputType"] != "XGRESS" {
					continue
				}
				n++
				if e.Attrs["sender"] != sender {
					t.Errorf("%s: sender attr = %v, want %s", e.Name, e.Attrs["sender"], sender)
				}
				gotKey := false
				for _, k := range e.Keys {
					if k.Type == KeyUDP {
						gotKey = true
						if k.Attrs["sender"] != sender || k.Direction != DirIn {
							t.Errorf("%s: udp key %+v", e.Name, k)
						}
					}
				}
				if !gotKey {
					t.Errorf("%s has no udp key", e.Name)
				}
			}
			if n == 0 {
				t.Fatal("no XGRESS source")
			}
		})
	}
}

func TestRealPlaceholderChannelIDsProduceNoKey(t *testing.T) {
	inv, _ := readInventory(t, "192.0.2.101")
	for _, e := range inv.Entities {
		for _, k := range e.Keys {
			if k.Type == KeyChannelID {
				t.Errorf("%v: channel_id key %q although every channelId is empty on this device", e.Ref(), k.Value)
			}
		}
	}
	// A device with real channel IDs does get them, folded to lower case.
	inv, _ = readInventory(t, "192.0.2.103")
	found := false
	for _, e := range inv.Entities {
		if k, ok := hasKey(e, KeyChannelID, "tsx"); ok {
			found = true
			if k.Direction == DirNone && e.Kind != KindProcessingService {
				t.Errorf("%v: key without direction", e.Ref())
			}
		}
	}
	if !found {
		t.Error("channelId TSX produced no channel_id key")
	}
}

func TestRealSRTListenerKeysPerInterfaceIP(t *testing.T) {
	inv, _ := readInventory(t, "192.0.2.101")
	// Output SRT listener on Data1 (198.51.100.12), receptionPort 34003.
	var srt, rist Entity
	for _, e := range inv.ByKind(KindOutputTS) {
		switch e.Attrs["outputType"] {
		case "SRT":
			srt = e
		case "RIST":
			rist = e
		}
	}
	if k, ok := hasKey(srt, KeySRT, "srt:198.51.100.12:34003"); !ok || k.Direction != DirOut {
		t.Errorf("SRT listener output keys: %+v", srt.Keys)
	}
	if k, ok := hasKey(rist, KeyRIST, "rist:192.0.2.101:34004"); !ok || k.Direction != DirOut {
		t.Errorf("RIST listener output keys (Data2): %+v", rist.Keys)
	}
	// Caller sources are keyed by the address they call.
	n := 0
	for _, e := range inv.ByKind(KindSource) {
		if e.Attrs["inputType"] == "SRT" {
			n++
			if _, ok := hasKey(e, KeySRT, "srt:192.0.2.16:"+itoa(e.Attrs["sourceUdp"])); !ok {
				t.Errorf("SRT caller source %s keys: %+v", e.Name, e.Keys)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d SRT sources", n)
	}
	// A listener on the big gateway: one key for the single Data1 address.
	inv, _ = readInventory(t, "203.0.113.104")
	e := inv.ByKind(KindOutputTS)
	found := 0
	for _, x := range e {
		if x.Attrs["outputType"] == "SRT" && x.Attrs["mode"] == "Listener" {
			if _, ok := hasKey(x, KeySRT, "srt:198.51.100.102:"+itoa(x.Attrs["receptionPort"])); !ok {
				t.Errorf("listener %s keys %+v", x.Name, x.Keys)
			}
			found++
		}
	}
	if found == 0 {
		t.Error("no SRT listener on 203.0.113.104")
	}
}

func itoa(v any) string {
	n, _ := v.(int)
	return strconv.Itoa(n)
}
