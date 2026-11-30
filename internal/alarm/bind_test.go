package alarm

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func entities() *EntityIndex {
	return NewEntityIndex([]EntityRef{
		{ID: "src25004", Kind: vdcm.KindSource, SwRef: "1-65532-6--", MetricTS: ":25004"},
		{ID: "ltts18", Kind: vdcm.KindOutputLTTS, SwRef: "1-0-18--", MetricTS: ""},
		{ID: "svc-in", Kind: vdcm.KindInputService, SwRef: "1-65532-6-1-"},
		{ID: "out-svc", Kind: vdcm.KindOutputService, SwRef: "1-0-4-1-"},
		{ID: "out-ts", Kind: vdcm.KindOutputTS, SwRef: "1-0-4--", MetricTS: "233.31.1.8:50000"},
		{ID: "src-shared", Kind: vdcm.KindSource, SwRef: "1-0-3--", MetricTS: "233.30.1.3:50000"},
		{ID: "out-shared", Kind: vdcm.KindOutputTS, SwRef: "1-0-3--", MetricTS: "235.1.1.1:50000"},
		{ID: "proc", Kind: vdcm.KindProcessingService, SwRef: "2-65534-21-1-"},
	})
}

func alarm(text string, typeID, board, port int, ts int64, sub1, sub2 int, detail map[string][]string) vdcm.RawAlarm {
	return vdcm.RawAlarm{Text: text, TypeID: typeID, Board: board, Port: port, TSRef: ts, Sub1: sub1, Sub2: sub2, Detail: detail}
}

func TestBindBySwRef(t *testing.T) {
	ix := entities()
	for _, tc := range []struct {
		name string
		a    vdcm.RawAlarm
		want string
		how  string
	}{
		{"PID Error on a local source", alarm("PID Error", 9, 1, 65532, 6, 65535, 65535, nil), "src25004", BoundSwRef},
		{"Streaming Error on a loop-through output", alarm("Streaming Error", 844, 1, 0, 18, 65535, 65535, nil), "ltts18", BoundSwRef},
		{"Service Loss names the input service", alarm("Service Loss", 28, 1, 65532, 6, 1, 65535, nil), "svc-in", BoundSwRef},
		{"Service loss at output", alarm("Service loss at output", 73, 1, 0, 4, 1, 65535, nil), "out-svc", BoundSwRef},
		{"PTS Discontinuity on a processing service", alarm("PTS Discontinuity", 800, 2, 65534, 21, 1, 201, nil), "proc", BoundSwRef},
	} {
		got, how := ix.Bind(tc.a)
		if got.ID != tc.want || how != tc.how {
			t.Errorf("%s: bound to %q by %s, want %q by %s", tc.name, got.ID, how, tc.want, tc.how)
		}
	}
}

func TestSharedSwRefPrefersTheSideOfTheAlarm(t *testing.T) {
	ix := entities()
	// A source and an output TS can share "1-0-3--": the alarm's meaning decides.
	in, _ := ix.Bind(alarm("CC Error", 3, 1, 0, 3, 65535, 65535, nil))
	out, _ := ix.Bind(alarm("TS Out Loss", 131, 1, 0, 3, 65535, 65535, nil))
	if in.ID != "src-shared" || out.ID != "out-shared" {
		t.Fatalf("input alarm -> %s, output alarm -> %s", in.ID, out.ID)
	}
}

func TestBindFallsBackToTheTSLabel(t *testing.T) {
	ix := entities()
	// Metric-only alarms carry no identification: the TS text decides.
	a := vdcm.RawAlarm{Text: "TS Out Loss", TypeID: 131, Board: 1, Port: 0, TSRef: naTSRef, Sub1: naSub,
		Detail: map[string][]string{"TS": {"233.31.1.8:50000"}}}
	if got, how := ix.Bind(a); got.ID != "out-ts" || how != BoundTS {
		t.Fatalf("%v %s", got, how)
	}
	local := vdcm.RawAlarm{Text: "PID Error", Board: 1, Port: 0, TSRef: naTSRef, Sub1: naSub,
		Detail: map[string][]string{"TS": {"0.0.0.0:25004"}}}
	if got, how := ix.Bind(local); got.ID != "src25004" || how != BoundTS {
		t.Fatalf("a local stream's 0.0.0.0:25004 must match the label :25004: %v %s", got, how)
	}
}

func TestNodeAndUnplaceableAlarms(t *testing.T) {
	ix := entities()
	if _, how := ix.Bind(alarm("Licensing Warning", 847, 0, 65535, naTSRef, 65535, 65535, nil)); how != BoundVDCM {
		t.Fatalf("node alarms belong to the vDCM: %s", how)
	}
	if _, how := ix.Bind(alarm("Throughput mode problem", 938, 1, 0, 0, 65535, 65535, nil)); how == BoundSwRef {
		t.Fatalf("a port-level alarm must not be bound to a stream: %s", how)
	}
	if _, how := ix.Bind(alarm("Mystery", 1, 1, 0, 777, 5, 65535, nil)); how != BoundUnbound {
		t.Fatalf("an alarm that matches nothing is reported as unbound: %s", how)
	}
}

func TestNormalizeTS(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:25004": ":25004", "127.0.0.1:26006": ":26006", "233.31.1.8:50000": "233.31.1.8:50000",
		" 203.0.113.108:34001 ": "203.0.113.108:34001", "": "",
	} {
		if got := NormalizeTS(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}
