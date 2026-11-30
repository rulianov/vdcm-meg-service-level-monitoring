package vdcm

import (
	"fmt"
	"reflect"
	"sort"
	"testing"
)

// The vDCM API documentation says that enums and optional elements can be added
// without a version change, and the captures are full of nulls. These tests
// mutate the recorded payloads and require that the mapping still produces the
// same topology (or, for unknown values, a sensible one) and never fails.

// projection is an Inventory without Raw, comparable with reflect.DeepEqual.
type projection struct {
	Entities []projEntity
	Edges    []projEdge
	Failed   []Kind
}

type projEntity struct {
	Ref      Ref
	SwRef    string
	Name     string
	Protocol string
	Keys     []string
	Attrs    map[string]any
}

type projEdge struct {
	Kind     EdgeKind
	From, To Ref
	Active   string
}

func project(inv Inventory) projection {
	var p projection
	for _, e := range inv.Entities {
		p.Entities = append(p.Entities, projEntity{e.Ref(), e.SwRef, e.Name, e.Protocol, keyStrings(e.Keys), e.Attrs})
	}
	for _, e := range inv.Edges {
		a := "nil"
		if e.Active != nil {
			a = fmt.Sprint(*e.Active)
		}
		p.Edges = append(p.Edges, projEdge{e.Kind, e.From, e.To, a})
	}
	p.Failed = inv.FailedKinds
	return p
}

func counts(inv Inventory) map[Kind]int {
	m := map[Kind]int{}
	for _, e := range inv.Entities {
		m[e.Kind]++
	}
	return m
}

func inventoryWith(t *testing.T, ip string, mutate func(map[string]any)) Inventory {
	t.Helper()
	r := newReplay(t, ip)
	if mutate != nil {
		r.setAll(mutate)
	}
	inv, err := r.client(t).Inventory(testCtx(t))
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	return inv
}

func TestToleranceUnknownFieldsChangeNothing(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			base := inventoryWith(t, ip, nil)
			mut := inventoryWith(t, ip, func(m map[string]any) {
				m["zz_future_field"] = map[string]any{"nested": []any{1, "two", nil}}
				m["zz_future_flag"] = true
			})
			if !reflect.DeepEqual(project(base), project(mut)) {
				t.Fatal("an added unknown field changed the inventory")
			}
			if len(mut.Warnings) != len(base.Warnings) {
				t.Errorf("warnings %v vs %v", mut.Warnings, base.Warnings)
			}
		})
	}
}

func TestToleranceNumbersAndBooleansAsStrings(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			base := inventoryWith(t, ip, nil)
			mut := inventoryWith(t, ip, func(m map[string]any) {
				for k, v := range m {
					switch x := v.(type) {
					case float64:
						m[k] = fmt.Sprint(x)
					case bool:
						m[k] = fmt.Sprint(x)
					}
				}
			})
			if !reflect.DeepEqual(counts(base), counts(mut)) || len(base.Edges) != len(mut.Edges) {
				t.Fatalf("counts %v vs %v, edges %d vs %d", counts(base), counts(mut), len(base.Edges), len(mut.Edges))
			}
			// Attributes that carry numbers must carry the same numbers.
			if !reflect.DeepEqual(project(base).Entities, project(mut).Entities) {
				t.Fatal("entities differ when numbers arrive as strings")
			}
		})
	}
}

var unknownEnumKeys = []string{"activeState", "inputType", "outputType", "streaming", "publish", "role", "tsBackupMode",
	"processingType", "mode", "type", "state", "protocol", "syncMode", "syncStatus", "nodeActiveState", "currentActivation",
	"ipStreamCreationMode", "ComponentHandling", "receiveMode", "receiveState"}

func TestToleranceUnknownEnumValues(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			base := inventoryWith(t, ip, nil)
			mut := inventoryWith(t, ip, func(m map[string]any) {
				for _, k := range unknownEnumKeys {
					if _, ok := m[k].(string); ok {
						m[k] = "FutureValue"
					}
				}
			})
			// Nothing disappears, nothing is added.
			bc, mc := counts(base), counts(mut)
			for _, k := range kindOrder() {
				// Output services of unknown output types still exist; unknown
				// source types still exist.
				if bc[k] != mc[k] {
					t.Errorf("%s: %d entities, baseline %d", k, mc[k], bc[k])
				}
			}
			for _, e := range mut.ByKind(KindSource) {
				if e.Attrs["inputType"] != "FutureValue" || e.Protocol != "FUTUREVALUE" {
					t.Errorf("unknown source type: %q / %q", e.Attrs["inputType"], e.Protocol)
				}
				if len(e.Raw) == 0 {
					t.Error("raw lost")
				}
			}
			for _, ed := range mut.Edges {
				if ed.Active != nil && (ed.Kind == EdgeAlternate || ed.Kind == EdgeBackup) {
					t.Errorf("unknown activeState must leave Active nil: %+v", ed)
				}
			}
			for _, ed := range mut.Edges {
				if ed.Kind == EdgeRoutes || ed.Kind == EdgeProcesses {
					if ed.Active != nil {
						t.Errorf("unknown activeState on %s edge: %v", ed.Kind, *ed.Active)
					}
				}
			}
		})
	}
}

func TestToleranceUnknownEnumsInDeviceCalls(t *testing.T) {
	r := newReplay(t, "192.0.2.101")
	r.setAll(func(m map[string]any) {
		for _, k := range unknownEnumKeys {
			if _, ok := m[k].(string); ok {
				m[k] = "FutureValue"
			}
		}
	})
	c := r.client(t)
	ctx := testCtx(t)
	d, err := c.DeviceInfo(ctx)
	if err != nil || d.HA.Role != "FutureValue" || d.IPStreamMode != "FutureValue" || d.Name == "" {
		t.Fatalf("device info %+v, %v", d, err)
	}
	ns, err := c.NodeStatus(ctx)
	if err != nil || ns.Active || ns.ActiveState != "FutureValue" {
		t.Fatalf("node status %+v, %v", ns, err)
	}
	if _, err := c.AppStatus(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SlowFacts(ctx); err != nil {
		t.Fatal(err)
	}
	caps, err := c.Capabilities(ctx)
	if err != nil || !caps.HasV3Routings || caps.ComponentHandling != "FutureValue" {
		t.Fatalf("capabilities %+v, %v (an unknown ComponentHandling is not Managed)", caps, err)
	}
	st, err := c.Redundancy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sa := range st.ServiceAlternates {
		for _, l := range sa.Legs {
			if l.Active || l.State != "FutureValue" {
				t.Errorf("leg %+v", l)
			}
		}
	}
}

var optionalBlocks = []string{"tsBackup", "hitlessMerge", "serviceSettings", "serviceBackup", "pipSettings", "tags", "channelId",
	"sourceIps", "versions", "settingsSync", "thumbnail", "vlan", "backup", "highAvailability", "externalIdentifier",
	"audioProfiles", "alternateSourceName", "backupServices", "mergedServices", "xgressSettings", "abr2tsSettings"}

func TestToleranceMissingOptionalBlocks(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			base := inventoryWith(t, ip, nil)
			mut := inventoryWith(t, ip, func(m map[string]any) {
				for _, k := range optionalBlocks {
					delete(m, k)
				}
			})
			bc, mc := counts(base), counts(mut)
			if !reflect.DeepEqual(bc, mc) {
				t.Errorf("counts %v, baseline %v", mc, bc)
			}
			if len(mut.Edges) != len(base.Edges) {
				// Input services lose their serviceId/name with xgressSettings but keep their links.
				t.Errorf("%d edges, baseline %d", len(mut.Edges), len(base.Edges))
			}
		})
	}
}

func TestToleranceNullEverything(t *testing.T) {
	nullable := []string{"channelId", "tags", "sourceIp", "targetIp", "name", "TSID", "ONID", "vlanId", "serviceUserName",
		"serviceSystemName", "syncId", "userName", "rate", "interface", "sw_ref", "url", "alternateSourceId", "activeState",
		"processingType", "externalIdentifier", "frameRate", "esRate", "hResolution", "vResolution", "codec", "targetUdp",
		"sid", "connectedClients", "maxClients", "streaming", "publish", "type", "servers", "presentations"}
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			base := inventoryWith(t, ip, nil)
			mut := inventoryWith(t, ip, func(m map[string]any) {
				for _, k := range nullable {
					if _, ok := m[k]; ok {
						m[k] = nil
					}
				}
			})
			bc, mc := counts(base), counts(mut)
			if !reflect.DeepEqual(bc, mc) {
				t.Errorf("counts %v, baseline %v", mc, bc)
			}
			for _, e := range mut.Entities {
				if e.NativeID == "" || e.Attrs == nil {
					t.Errorf("entity without identity or attrs: %+v", e)
				}
			}
		})
	}
}

func TestToleranceWholeBlocksReplacedByScalars(t *testing.T) {
	// A block that is an object in one release may be a string or number in
	// another; the entity must still be built.
	blocks := []string{"srtSettings", "ristSettings", "zixiSettings", "tsfileSettings", "xgressSettings", "processing",
		"serviceSettings", "videoSettings", "target", "source", "tsBackup", "hitlessMerge"}
	for _, ip := range []string{"192.0.2.101", "203.0.113.103", "192.0.2.100"} {
		t.Run(ip, func(t *testing.T) {
			r := newReplay(t, ip)
			r.setAll(func(m map[string]any) {
				for _, k := range blocks {
					if _, ok := m[k].(map[string]any); ok {
						m[k] = "Disabled"
					}
				}
			})
			inv, err := r.client(t).Inventory(testCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			base := inventoryWith(t, ip, nil)
			if len(inv.ByKind(KindSource)) != len(base.ByKind(KindSource)) || len(inv.ByKind(KindOutputTS)) != len(base.ByKind(KindOutputTS)) {
				t.Errorf("counts %v vs %v", counts(inv), counts(base))
			}
		})
	}
}

func TestToleranceSyntheticMutations(t *testing.T) {
	s := synthDevice(t)
	base := synthInventory(t, s)
	for name, f := range map[string]func(map[string]any){
		"extra":  func(m map[string]any) { m["extra_x"] = []any{map[string]any{"a": 1}} },
		"nulls":  func(m map[string]any) { delete(m, "channelId"); m["tags"] = nil },
		"strnum": func(m map[string]any) {},
	} {
		t.Run(name, func(t *testing.T) {
			s2 := synthDevice(t)
			for path, body := range synthDefaults {
				s2.route(path, 200, string(mutateJSON([]byte(body), f)))
			}
			for path, body := range map[string]string{
				"/api/v2/Sources": synthSources, "/api/v2/InputServices": synthInputs, "/api/v2/OutputTSs": synthOutputTSs,
				"/api/v3/OutputServiceRoutings": synthRoutings, "/api/v2/LinearTranscodeServices": synthLinear,
				"/api/v2/ProcessingServices/BulkAlternates": synthProcAlts, "/api/v2/OutputServices/BulkAlternates": synthOutAlts,
				"/api/v2/Sources/Backup": synthBackup,
			} {
				s2.route(path, 200, string(mutateJSON([]byte(body), f)))
			}
			got := synthInventory(t, s2)
			if name == "nulls" {
				if !reflect.DeepEqual(counts(got), counts(base)) {
					t.Errorf("counts %v vs %v", counts(got), counts(base))
				}
				return
			}
			if !reflect.DeepEqual(project(got), project(base)) {
				t.Error("inventory changed")
			}
		})
	}
}

func TestToleranceMalformedItemsAreSkippedAndReported(t *testing.T) {
	s := synthDevice(t)
	// One element of the Sources list is not an object.
	s.route("/api/v2/Sources", 200, `{"Sources":[{"id":"s1","inputType":"XGRESS","xgressSettings":{"interface":"Data1","targetIp":"233.1.1.1","targetUdp":5000}}, "garbage", 7],"count":3}`)
	inv := synthInventory(t, s)
	if !inv.KindFailed(KindSource) {
		t.Fatalf("failed %v", inv.FailedKinds)
	}
	// The one good element is kept; the others are known only from the copies
	// embedded in input services, and say so.
	s1 := entityOf(t, inv, KindSource, "s1")
	if s1.Attrs["detailUnavailable"] != nil {
		t.Errorf("s1 %v", s1.Attrs)
	}
	if s3 := entityOf(t, inv, KindSource, "s3"); s3.Attrs["detailUnavailable"] != true {
		t.Errorf("s3 %v", s3.Attrs)
	}
	found := false
	for _, w := range inv.Warnings {
		if len(w) > 0 && contains(w, "2 item(s)") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings %v", inv.Warnings)
	}
	// A list whose body is not JSON at all is a failed list, not a failed snapshot.
	s.route("/api/v2/OutputTSs", 200, `<html>proxy error</html>`)
	inv = synthInventory(t, s)
	if !inv.KindFailed(KindOutputTS) {
		t.Fatalf("failed %v", inv.FailedKinds)
	}
	// An empty collection is not a failure.
	s.route("/api/v2/OutputTSs", 200, `{"count":0}`)
	s.route("/api/v2/Sources", 200, `{"Sources":null,"count":0}`)
	inv = synthInventory(t, s)
	if inv.KindFailed(KindOutputTS) || inv.KindFailed(KindSource) {
		t.Fatalf("empty lists reported as failed: %v / %v", inv.FailedKinds, inv.Warnings)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestInventoryEntityOrderIsByKind(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	last := -1
	for _, e := range inv.Entities {
		r := kindRank(e.Kind)
		if r < last {
			t.Fatalf("entity %v out of order", e.Ref())
		}
		last = r
	}
	var kinds []string
	for _, e := range inv.Edges {
		kinds = append(kinds, string(e.Kind))
	}
	if !sort.StringsAreSorted(kinds) {
		t.Errorf("edges are not sorted by kind: %v", kinds)
	}
}
