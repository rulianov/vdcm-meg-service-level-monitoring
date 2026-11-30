package vdcm

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"vdcm-monitor/internal/netendpoint"
)

// viewOf is the endpoint of an entity as the API shows it.
func viewOf(e Entity) *netendpoint.Endpoint {
	return netendpoint.View(string(e.Kind), e.Protocol, e.Attrs)
}

// netEntities are the sources and outputs of the first release's protocols.
func netEntities(inv Inventory) []Entity {
	var out []Entity
	for _, k := range []Kind{KindSource, KindOutputTS, KindOutputLTTS} {
		for _, e := range inv.ByKind(k) {
			switch e.Protocol {
			case "SRT", "RIST", "ZIXI":
				out = append(out, e)
			}
		}
	}
	return out
}

func outputByMetricTS(t *testing.T, inv Inventory, ts string) Entity {
	t.Helper()
	for _, k := range []Kind{KindOutputTS, KindOutputLTTS} {
		for _, e := range inv.ByKind(k) {
			if e.Attrs["metricTS"] == ts {
				return e
			}
		}
	}
	t.Fatalf("no output with metricTS %s", ts)
	return Entity{}
}

// TestRealNetEndpointExamples pins the endpoint of the captured streams that the design names, and that the internal
// port, the label inputs and the generated names are what they were before the endpoint existed.
func TestRealNetEndpointExamples(t *testing.T) {
	inv, _ := readInventory(t, "192.0.2.101")

	// The owner's example: RIST listener, internal :26000, real port 34004. The bind is the assumption of
	// listenerFollowsTSInterface (the output TS is on Data2, 192.0.2.101).
	rist := outputByMetricTS(t, inv, ":26000")
	if v := viewOf(rist); v == nil || v.Mode != "listener" || v.Port != 34004 || v.Profile != "Main" ||
		v.Bind != "192.0.2.101" || v.Iface != "Data2" || v.Text != "192.0.2.101:34004" {
		t.Errorf("RIST output: %+v", v)
	}
	if rist.Attrs["netAddress"] != "192.0.2.101:34004" || rist.Attrs["receptionPort"] != 34004 || rist.Attrs["mode"] != "Listener" {
		t.Errorf("RIST output attrs: %v", rist.Attrs)
	}
	if rist.Name != "RIST :26000" {
		t.Errorf("the generated name changed: %q", rist.Name)
	}

	// SRT listener on target.interface Any: no bind.
	srt := outputByMetricTS(t, inv, ":26001")
	if v := viewOf(srt); v == nil || v.Mode != "listener" || v.Port != 34003 || v.Bind != "" || v.Iface != "" || v.Text != ":34003" {
		t.Errorf("SRT output: %+v", v)
	}
	if srt.Name != "SRT :26001" || srt.Attrs["netAddress"] != ":34003" {
		t.Errorf("SRT output name or address: %q %v", srt.Name, srt.Attrs["netAddress"])
	}

	// A loop-through SRT TS: the target names no interface, the block's own is Data1.
	lt := outputByMetricTS(t, inv, ":26010")
	if lt.Kind != KindOutputLTTS {
		t.Fatalf("kind %s", lt.Kind)
	}
	if v := viewOf(lt); v == nil || v.Port != 3700 || v.Text != "198.51.100.12:3700" {
		t.Errorf("loop-through SRT: %+v", v)
	}

	// The two SRT caller sources.
	want := map[string]string{":25005": "← 192.0.2.16:34001", ":25006": "← 192.0.2.16:34002"}
	n := 0
	for _, e := range inv.ByKind(KindSource) {
		ts, _ := e.Attrs["metricTS"].(string)
		w, ok := want[ts]
		if !ok {
			continue
		}
		n++
		v := viewOf(e)
		if v == nil || v.Mode != "caller" || v.Host != "192.0.2.16" || v.Text != w || v.LocalPort != 0 {
			t.Errorf("SRT caller source %s: %+v", ts, v)
		}
		if !strings.HasPrefix(e.Name, "SRT caller 192.0.2.16:") {
			t.Errorf("the name of the caller source changed: %q", e.Name)
		}
	}
	if n != 2 {
		t.Errorf("%d caller sources", n)
	}

	// The caller output to a public address.
	inv, _ = readInventory(t, "203.0.113.103")
	out := outputByMetricTS(t, inv, ":26000")
	if v := viewOf(out); v == nil || v.Mode != "caller" || v.Host != "203.0.113.12" || v.Port != 5000 || v.Text != "→ 203.0.113.12:5000" ||
		v.Detail != "SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port." {
		t.Errorf("SRT caller output: %+v", v)
	}
	if out.Attrs["destination"] != "203.0.113.12:5000" || out.Attrs["netAddress"] != "203.0.113.12:5000" {
		t.Errorf("caller output attrs: %v", out.Attrs)
	}
	// Listeners of the same device.
	for ts, port := range map[string]int{":26001": 7800, ":26002": 7900, ":26003": 8100} {
		if v := viewOf(outputByMetricTS(t, inv, ts)); v == nil || v.Port != port || v.Text != ":"+strconv.Itoa(port) {
			t.Errorf("%s: %+v", ts, v)
		}
	}

	// The Zixi output of the big gateway.
	inv, _ = readInventory(t, "203.0.113.104")
	zx := outputByMetricTS(t, inv, ":26008")
	if v := viewOf(zx); v == nil || v.Text != "→ 203.0.113.100:56001" || v.Detail != "Zixi: sends to 203.0.113.100, UDP port 56001." {
		t.Errorf("Zixi output: %+v", v)
	}
	if zx.Attrs["destination"] != "203.0.113.100" {
		t.Errorf("destination attr changed: %v", zx.Attrs["destination"])
	}
}

// TestRealNetEndpointEveryStream: all SRT listener outputs of every capture show their receptionPort,
// and every SRT/RIST/Zixi entity of the captures has an endpoint (the captures have no incomplete stream).
func TestRealNetEndpointEveryStream(t *testing.T) {
	total := 0
	for _, ip := range labDevices {
		inv, _ := readInventory(t, ip)
		for _, e := range netEntities(inv) {
			total++
			v := viewOf(e)
			if v == nil {
				t.Errorf("%s %s %s (%s): no endpoint, attrs %v", ip, e.Kind, e.Protocol, e.Attrs["metricTS"], e.Attrs)
				continue
			}
			if strings.EqualFold(strOf(e.Attrs["mode"]), "listener") && e.Kind != KindSource {
				if rp, _ := e.Attrs["receptionPort"].(int); rp == 0 || v.Port != rp {
					t.Errorf("%s %s: listener port %d, receptionPort %v", ip, e.Attrs["metricTS"], v.Port, e.Attrs["receptionPort"])
				}
			}
			if v.Text == "" || v.Detail == "" || e.Attrs["netAddress"] == nil {
				t.Errorf("%s %s: empty text, detail or netAddress: %+v", ip, e.Attrs["metricTS"], v)
			}
			// metricTS is still the internal port.
			ts, _ := e.Attrs["metricTS"].(string)
			if tu, _ := e.Attrs["targetUdp"].(int); tu == 0 || ts != ":"+strconv.Itoa(tu) {
				t.Errorf("%s: metricTS %q, targetUdp %v", ip, ts, e.Attrs["targetUdp"])
			}
		}
	}
	if total < 25 {
		t.Errorf("only %d SRT/RIST/Zixi entities in the captures", total)
	}
}

func strOf(v any) string { s, _ := v.(string); return s }

// Nothing but the SRT, RIST and Zixi entities gets an endpoint.
func TestRealNetEndpointOnlyWhereDefined(t *testing.T) {
	for _, ip := range labDevices {
		inv, _ := readInventory(t, ip)
		for _, e := range inv.Entities {
			_, has := e.Attrs["netEndpoint"]
			_, hasAddr := e.Attrs["netAddress"]
			if has != hasAddr {
				t.Errorf("%s %v: netEndpoint %v but netAddress %v", ip, e.Ref(), has, hasAddr)
			}
			if !has {
				continue
			}
			switch {
			case e.Kind != KindSource && e.Kind != KindOutputTS && e.Kind != KindOutputLTTS:
				t.Errorf("%s: %s has an endpoint", ip, e.Kind)
			case e.Protocol != "SRT" && e.Protocol != "RIST" && e.Protocol != "ZIXI":
				t.Errorf("%s: protocol %s has an endpoint", ip, e.Protocol)
			}
		}
	}
}

// The oracle: the device's own words for the endpoint, in the metrics of the capture (srt_config and rist_config:
// "listener :34004", "caller 203.0.113.12:5000"), against what the REST settings gave. Real values on both sides.
var (
	reMetricLine = regexp.MustCompile(`^vdcm_(?:srt|rist)_connected_gauge\{(.*)\}\s`)
	reLabel      = regexp.MustCompile(`(\w+)="([^"]*)"`)
)

func TestRealNetEndpointAgreesWithMetricsConfig(t *testing.T) {
	checked := 0
	for _, ip := range labDevices {
		b, err := os.ReadFile(filepath.Join(capturePath(t, ip), "metrics-9123.prom"))
		if err != nil {
			continue
		}
		inv, _ := readInventory(t, ip)
		// device config text per (TS, side)
		type cfg struct {
			mode, host string
			port       int
		}
		seen := map[string]cfg{}
		for _, line := range strings.Split(string(b), "\n") {
			m := reMetricLine.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			labels := map[string]string{}
			for _, l := range reLabel.FindAllStringSubmatch(m[1], -1) {
				labels[l[1]] = l[2]
			}
			text := labels["srt_config"] + labels["rist_config"]
			side := "out"
			if labels["direction"] == "input" {
				side = "in"
			}
			mode, rest, _ := strings.Cut(text, " ")
			host, port, ok := splitHostPort(rest)
			if !ok {
				t.Errorf("%s: unreadable config %q", ip, text)
				continue
			}
			p, _ := strconv.Atoi(port)
			seen[labels["TS"]+"|"+side] = cfg{mode, host, p}
		}
		for _, e := range netEntities(inv) {
			side := "out"
			if e.Kind == KindSource {
				side = "in"
			}
			want, ok := seen[strOf(e.Attrs["metricTS"])+"|"+side]
			if !ok {
				continue // an idle stream has no connected series
			}
			v := viewOf(e)
			if v == nil {
				t.Errorf("%s %v: metrics say %+v, no endpoint", ip, e.Attrs["metricTS"], want)
				continue
			}
			checked++
			if v.Mode != want.mode || v.Port != want.port || (want.mode == "caller" && v.Host != want.host) {
				t.Errorf("%s %s %s: endpoint %+v, device config %+v", ip, side, e.Attrs["metricTS"], v.Leg, want)
			}
		}
	}
	if checked == 0 {
		t.Skip("no capture with srt_config or rist_config")
	}
	t.Logf("%d endpoints agree with the device's own config text", checked)
}

// splitHostPort splits ":34004" and "203.0.113.12:5000".
func splitHostPort(s string) (host, port string, ok bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}
