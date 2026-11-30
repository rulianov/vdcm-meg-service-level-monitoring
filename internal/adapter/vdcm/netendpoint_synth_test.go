package vdcm

import (
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/netendpoint"
)

// What no capture has: a listener input, a RIST input, rendezvous, a fixed caller port, an address on an interface, a
// host name, IPv6, dual streaming and hitless merge, Zixi in. The device is the synthetic one: Data1 192.168.1.10 and
// Data2 192.168.2.10.
const (
	netSources = `{"Sources":[
	 {"id":"n1","sw_ref":"1-65532-1--","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Listener","source":{"receptionPort":7000,"interface":"Any","sourceIpOverrule":"Interface"}}},
	 {"id":"n2","sw_ref":"1-65532-2--","inputType":"SRT","srtSettings":{"targetUdp":25002,"mode":"Listener","source":{"receptionPort":7001,"interface":"Data2","sourceIpOverrule":"Interface"}}},
	 {"id":"n3","sw_ref":"1-65532-3--","inputType":"SRT","srtSettings":{"targetUdp":25003,"mode":"Rendezvous","source":{"sourceIP":"Peer.Example.COM","sourceUdp":7002,"receptionPort":7002,"interface":"Any"}}},
	 {"id":"n4","sw_ref":"1-65532-4--","inputType":"RIST","ristSettings":{"targetUdp":25004,"mode":"Listener","profile":"Simple","source":{"receptionPort":8000,"interface":"Data1"}}},
	 {"id":"n5","sw_ref":"1-65532-5--","inputType":"RIST","ristSettings":{"targetUdp":25005,"mode":"Caller","profile":"Main","source":{"sourceIP":"2001:DB8::5","sourceUdp":8002,"receptionPort":0,"interface":"Any"}}},
	 {"id":"n6","sw_ref":"1-65532-6--","inputType":"SRT","srtSettings":{"targetUdp":25006,"mode":"Listener","hitlessMerge":"Enabled","source":{"receptionPort":7010,"interface":"Any"},
	   "backupStream":{"mode":"Listener","source":{"receptionPort":7011,"interface":"Any"}}}},
	 {"id":"n7","sw_ref":"1-65532-7--","inputType":"SRT","srtSettings":{"targetUdp":25007,"mode":"Listener","source":{"receptionPort":7020,"interface":"Data1","sourceIpOverrule":"192.168.1.77"}}},
	 {"id":"n8","sw_ref":"1-65532-8--","inputType":"ZIXI","zixiSettings":{"targetUdp":25008,"streamType":"Pull","source":{"streamName":"z1","sourceIP":"10.5.5.5","sourceUdp":2088,"interface":"Any"}}},
	 {"id":"n9","sw_ref":"1-65532-9--","inputType":"SRT","srtSettings":{"targetUdp":25009,"mode":"Caller","source":{"sourceIP":"user:pw@evil.example/x?token=1","sourceUdp":7030,"interface":"Any"}}},
	 {"id":"n10","sw_ref":"1-65532-10--","inputType":"SRT","srtSettings":{"targetUdp":25010,"mode":"Listener","source":{"interface":"Any"}}}
	],"count":10}`
	netOutputs = `{"OutputTSs":[
	 {"id":"o1","sw_ref":"1-0-1--","outputType":"SRT","interface":"Data1","targetUdp":26001,"srtSettings":{"mode":"Caller","target":{"destinationIP":"198.51.100.9","destinationUdp":9000,"receptionPort":40000,"interface":"Any"},
	   "dualStreaming":"Enabled","backupStream":{"mode":"Caller","target":{"destinationIP":"198.51.100.10","destinationUdp":9001}}}},
	 {"id":"o2","sw_ref":"1-0-2--","outputType":"SRT","interface":"Data1","targetUdp":26002,"srtSettings":{"mode":"Caller","target":{"destinationIP":"198.51.100.9","destinationUdp":9000},
	   "dualStreaming":"Disabled","backupStream":{"mode":"Caller","target":{"destinationIP":"198.51.100.10","destinationUdp":9001}}}},
	 {"id":"o3","sw_ref":"1-0-3--","outputType":"RIST","interface":"Data2","targetUdp":26003,"ristSettings":{"mode":"Listener","profile":"Simple","target":{"receptionPort":34010}}},
	 {"id":"o4","sw_ref":"1-0-4--","outputType":"RIST","interface":"Data2","targetUdp":26004,"ristSettings":{"mode":"Caller","profile":"Main","target":{"destinationIP":"ingest.example.com","destinationUdp":6000}}},
	 {"id":"o5","sw_ref":"1-0-5--","outputType":"SRT","interface":"Data1","targetUdp":26005,"srtSettings":{"mode":"Rendezvous","target":{"destinationIP":"198.51.100.9","destinationUdp":7040,"receptionPort":7040,"interface":"Any"}}},
	 {"id":"o6","sw_ref":"1-0-6--","outputType":"ZIXI","interface":"Data1","targetUdp":26006,"zixiSettings":{"target":{"streamName":"out1","destination":"bx.example.com","destinationUdp":0}}},
	 {"id":"o7","sw_ref":"1-0-7--","outputType":"SRT","interface":"Data1","targetUdp":26007,"srtSettings":{"target":{"destinationIP":"198.51.100.9","destinationUdp":9000}}},
	 {"id":"o8","sw_ref":"1-0-8--","outputType":"SRT","interface":"Data1","targetUdp":26008,"srtSettings":{"mode":"Listener","target":{"receptionPort":0,"interface":"Any"}}},
	 {"id":"o9","sw_ref":"1-0-9--","outputType":"XGRESS","interface":"Data1","targetIp":"239.0.0.1","targetUdp":5000},
	 {"id":"o10","sw_ref":"1-0-10--","outputType":"SRT","interface":"Data1","targetUdp":26010,"srtSettings":{"mode":"Listener","target":{"receptionPort":7050,"interface":"Data1","sourceIpOverrule":"Interface"}}}
	],"count":10}`
)

func netInventory(t *testing.T) Inventory {
	t.Helper()
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, netSources)
	s.route("/api/v2/OutputTSs", 200, netOutputs)
	return synthInventory(t, s)
}

func TestSynthNetEndpoint(t *testing.T) {
	inv := netInventory(t)
	if len(inv.Warnings) != 0 {
		t.Fatalf("warnings %v", inv.Warnings)
	}
	cases := []struct {
		kind    Kind
		id      string
		text    string
		address string
		detail  string // a part of the sentence
		profile string
	}{
		{KindSource, "n1", ":7000", ":7000", "waits for the sender on UDP port 7000, on all addresses of the device.", ""},
		{KindSource, "n2", "192.168.2.10:7001", "192.168.2.10:7001", "on 192.168.2.10 (Data2).", ""},
		{KindSource, "n3", "↔ peer.example.com:7002", "peer.example.com:7002", "SRT rendezvous with peer.example.com, UDP port 7002: both ends use the same port.", ""},
		{KindSource, "n4", "192.168.1.10:8000", "192.168.1.10:8000", "Also uses UDP port 8001 for RTCP.", "Simple"},
		{KindSource, "n5", "← [2001:db8::5]:8002", "[2001:db8::5]:8002", "RIST caller: pulls from [2001:db8::5], UDP port 8002.", "Main"},
		{KindSource, "n6", ":7010 + :7011", ":7010 + :7011", "Backup stream: SRT listener: waits for the sender on UDP port 7011", ""},
		{KindSource, "n7", "192.168.1.77:7020", "192.168.1.77:7020", "on 192.168.1.77 (Data1).", ""},
		{KindSource, "n8", "← 10.5.5.5:2088", "10.5.5.5:2088", "Zixi: pulls from 10.5.5.5, UDP port 2088.", ""},
		{KindOutputTS, "o1", "→ 198.51.100.9:9000 + → 198.51.100.10:9001", "198.51.100.9:9000 + 198.51.100.10:9001", "Its local port is 40000. Backup stream: SRT caller: sends to 198.51.100.10, UDP port 9001.", ""},
		{KindOutputTS, "o2", "→ 198.51.100.9:9000", "198.51.100.9:9000", "The device chooses its own local port.", ""},
		{KindOutputTS, "o3", "192.168.2.10:34010", "192.168.2.10:34010", "RIST listener: waits for callers on UDP port 34010, on 192.168.2.10 (Data2). Also uses UDP port 34011 for RTCP.", "Simple"},
		{KindOutputTS, "o4", "→ ingest.example.com:6000", "ingest.example.com:6000", "RIST caller: sends to ingest.example.com, UDP port 6000.", "Main"},
		{KindOutputTS, "o5", "↔ 198.51.100.9:7040", "198.51.100.9:7040", "SRT rendezvous with 198.51.100.9", ""},
		{KindOutputTS, "o6", "→ bx.example.com", "bx.example.com", "Zixi: sends to bx.example.com.", ""},
		{KindOutputTS, "o7", "→ 198.51.100.9:9000", "198.51.100.9:9000", "SRT caller: sends to 198.51.100.9", ""}, // no mode: the adapter's default is Caller
		{KindOutputTS, "o10", "192.168.1.10:7050", "192.168.1.10:7050", "on 192.168.1.10 (Data1).", ""},
	}
	for _, c := range cases {
		e := entityOf(t, inv, c.kind, c.id)
		v := viewOf(e)
		if v == nil {
			t.Errorf("%s: no endpoint (attrs %v)", c.id, e.Attrs)
			continue
		}
		if v.Text != c.text || e.Attrs["netAddress"] != c.address || !strings.Contains(v.Detail, c.detail) || v.Profile != c.profile {
			t.Errorf("%s: text %q address %v profile %q detail %q\nwant text %q address %q profile %q detail ~ %q", c.id, v.Text, e.Attrs["netAddress"], v.Profile, v.Detail, c.text, c.address, c.profile, c.detail)
		}
	}
	// A caller with a fixed local port keeps it out of the text.
	if v := viewOf(entityOf(t, inv, KindOutputTS, "o1")); v.LocalPort != 40000 || v.Backup == nil || v.Backup.Host != "198.51.100.10" || v.Backup.Port != 9001 {
		t.Errorf("o1: %+v", v)
	}
	// Dual streaming disabled: the backup that the device still lists is not a leg.
	if v := viewOf(entityOf(t, inv, KindOutputTS, "o2")); v.Backup != nil {
		t.Errorf("o2 has a backup: %+v", v.Backup)
	}
	// No endpoint: a caller with a host that is not a host, a listener without a port, UDP.
	for _, c := range []struct {
		kind Kind
		id   string
	}{{KindSource, "n9"}, {KindSource, "n10"}, {KindOutputTS, "o8"}, {KindOutputTS, "o9"}} {
		e := entityOf(t, inv, c.kind, c.id)
		if _, has := e.Attrs["netEndpoint"]; has {
			t.Errorf("%s has an endpoint: %v", c.id, e.Attrs["netEndpoint"])
		}
		if _, has := e.Attrs["netAddress"]; has {
			t.Errorf("%s has an address: %v", c.id, e.Attrs["netAddress"])
		}
	}
	// The hostile host did not reach any attribute of the entity as an endpoint, and the entity is still there.
	if e := entityOf(t, inv, KindSource, "n9"); e.Attrs["metricTS"] != ":25009" {
		t.Errorf("n9: %v", e.Attrs)
	}
}

// An unknown interface table (the device list failed) shows the interface name, never an address.
func TestSynthNetEndpointWithoutInterfaceTable(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, netSources)
	s.route("/api/v2/OutputTSs", 200, netOutputs)
	for _, p := range []string{"/api/v2/AppSettings/Xgress/Configuration", "/api/v2/AppSettings/Xgress/Configuration/Aliases"} {
		s.route(p, 500, `{}`)
	}
	inv := synthInventory(t, s)
	v := viewOf(entityOf(t, inv, KindOutputTS, "o3"))
	if v == nil || v.Text != ":34010" || v.Bind != "" || v.Iface != "Data2" ||
		!strings.Contains(v.Detail, "on interface Data2.") {
		t.Errorf("o3 without an interface table: %+v", v)
	}
}

// The attribute values are plain scalars, so that the JSON of the entity and the stored column are the same shape.
func TestSynthNetEndpointAttrIsJSONScalars(t *testing.T) {
	inv := netInventory(t)
	e := entityOf(t, inv, KindOutputTS, "o1")
	b, err := json.Marshal(e.Attrs["netEndpoint"])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"backup":{"host":"198.51.100.10","mode":"caller","port":9001},"host":"198.51.100.9","localPort":40000,"mode":"caller","port":9000}`
	if string(b) != want {
		t.Errorf("netEndpoint = %s\nwant %s", b, want)
	}
}

// ---- secrets ---------------------------------------------------------------

const sentinel = "SENTINEL-DO-NOT-SHOW"

// A secret in every place the settings can hold one. The endpoint is built from the settings, so what it must prove is
// that nothing of this reaches netEndpoint, netAddress, or what the API makes of them, and that the attributes the
// feature did not add do not start to hold more than they did.
var secretSources = strings.ReplaceAll(`{"Sources":[
 {"id":"x1","sw_ref":"1-65532-1--","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Caller","streamId":"@@","security":{"passphrase":"@@","keyLength":16},
   "hitlessMerge":"Enabled","source":{"sourceIP":"198.51.100.1","sourceUdp":7000,"receptionPort":0,"interface":"Any"},
   "backupStream":{"mode":"Caller","streamId":"@@","security":{"passphrase":"@@"},"source":{"sourceIP":"198.51.100.2","sourceUdp":7001}}}},
 {"id":"x2","sw_ref":"1-65532-2--","inputType":"RIST","ristSettings":{"targetUdp":25002,"mode":"Listener","profile":"Main","security":{"passphrase":"@@"},
   "authentication":{"username":"@@","passphrase":"@@"},"source":{"receptionPort":8000,"interface":"Any"}}},
 {"id":"x3","sw_ref":"1-65532-3--","inputType":"ZIXI","zixiSettings":{"targetUdp":25003,"streamType":"Pull","security":{"userName":"@@","password":"@@"},
   "source":{"streamName":"z1","sourceIP":"10.5.5.5","sourceUdp":2088,"interface":"Any"}}},
 {"id":"x4","sw_ref":"1-65532-4--","inputType":"ABR2TS","abr2tsSettings":{"protocol":"RTMP_PULL","ABR_Url":"rtmp://u:@@@live.example.com/app/stream?key=@@","streamKey":"@@","targetUdp":25004}}
],"count":4}`, "@@", sentinel)

var secretOutputs = strings.ReplaceAll(`{"OutputTSs":[
 {"id":"y1","sw_ref":"1-0-1--","outputType":"SRT","interface":"Data1","targetUdp":26001,"srtSettings":{"mode":"Caller","streamId":"@@","security":{"passphrase":"@@"},
   "target":{"destinationIP":"198.51.100.9","destinationUdp":9000,"interface":"Any"},"dualStreaming":"Enabled",
   "backupStream":{"mode":"Caller","streamId":"@@","security":{"passphrase":"@@"},"target":{"destinationIP":"198.51.100.10","destinationUdp":9001}}}},
 {"id":"y2","sw_ref":"1-0-2--","outputType":"RIST","interface":"Data2","targetUdp":26002,"ristSettings":{"mode":"Listener","profile":"Simple","security":{"passphrase":"@@"},
   "authentication":{"username":"@@","passphrase":"@@"},"target":{"receptionPort":34010}}},
 {"id":"y3","sw_ref":"1-0-3--","outputType":"ZIXI","interface":"Data1","targetUdp":26003,"zixiSettings":{"security":{"userName":"@@","encrypt":"Enabled","password":"@@"},
   "target":{"streamName":"out1","destination":"10.7.7.7","destinationUdp":2088}}},
 {"id":"y4","sw_ref":"1-0-4--","outputType":"RTMP","interface":"Data1","targetUdp":26004,"rtmpSettings":{"destinationUrl":"rtmps://u:@@@live.example.com:443/app","streamKey":"@@"}},
 {"id":"y5","sw_ref":"1-0-5--","outputType":"SRT","interface":"Data1","targetUdp":26005,"srtSettings":{"mode":"Caller","streamId":"@@",
   "target":{"destinationIP":"http://@@:@@@evil.example/x?token=@@","destinationUdp":9000}}}
],"count":5}`, "@@", sentinel)

func TestSecretsNeverReachTheEndpoint(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, secretSources)
	s.route("/api/v2/OutputTSs", 200, secretOutputs)
	inv := synthInventory(t, s)
	if len(inv.Warnings) != 0 {
		t.Fatalf("warnings %v", inv.Warnings)
	}
	endpoints := 0
	for _, e := range inv.Entities {
		if e.Kind != KindSource && e.Kind != KindOutputTS {
			continue
		}
		// What the feature adds: the stored attribute, the flat address, and the API form.
		added := map[string]any{"netEndpoint": e.Attrs["netEndpoint"], "netAddress": e.Attrs["netAddress"], "view": viewOf(e)}
		b, _ := json.Marshal(added)
		if strings.Contains(string(b), sentinel) {
			t.Errorf("%s %s: the endpoint carries a secret: %s", e.Kind, e.NativeID, b)
		}
		if added["netEndpoint"] != nil {
			endpoints++
		}
		// The attributes of the entity, all of them except the ones that held a secret before this feature and are
		// outside it (docs/DESIGN_STREAM_ENDPOINTS.md sections 4 and 8): the stream ID of a source, and the URL of an
		// RTMP output, which keeps its query.
		for k, v := range e.Attrs {
			if k == "streamId" || k == "destinationUrl" || k == "url" {
				continue
			}
			if b, _ := json.Marshal(v); strings.Contains(string(b), sentinel) {
				t.Errorf("%s %s: attrs.%s carries a secret: %s", e.Kind, e.NativeID, k, b)
			}
		}
		if strings.Contains(e.Name, sentinel) {
			t.Errorf("%s: the name carries a secret: %q", e.NativeID, e.Name)
		}
	}
	// y5 has a host that is a URL with user information and a token: no endpoint, so no text either.
	if _, has := entityOf(t, inv, KindOutputTS, "y5").Attrs["netEndpoint"]; has {
		t.Error("y5 (a URL as destination) has an endpoint")
	}
	if endpoints != 6 {
		t.Errorf("%d entities have an endpoint, want 6 (x1 x2 x3 y1 y2 y3)", endpoints)
	}
	// The endpoint of the SRT caller has what it should, and only that.
	b, _ := json.Marshal(entityOf(t, inv, KindSource, "x1").Attrs["netEndpoint"])
	if string(b) != `{"backup":{"host":"198.51.100.2","mode":"caller","port":7001},"host":"198.51.100.1","mode":"caller","port":7000}` {
		t.Errorf("x1 netEndpoint = %s", b)
	}
	_ = netendpoint.AttrEndpoint
}
