package netendpoint

import (
	"encoding/json"
	"strings"
	"testing"
)

func prim(m map[string]string) func(string, int) string {
	return func(name string, vlan int) string { return m[name] }
}

// roundTrip stores the leg the way the adapter does and reads it back the way the API does: JSON in between, so that
// numbers are float64 as they are from the jsonb column.
func roundTrip(t *testing.T, kind, protocol string, s Stored) *Endpoint {
	t.Helper()
	attrs := map[string]any{}
	Set(attrs, s)
	b, err := json.Marshal(attrs)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	return View(kind, protocol, back)
}

// TestGrammar is the table of docs/DESIGN_STREAM_ENDPOINTS.md section 5.1: every row, both directions.
func TestGrammar(t *testing.T) {
	tab := prim(map[string]string{"Data2": "192.0.2.101", "Data3": "fe80::1", "Data6": "2001:db8::7"})
	cases := []struct {
		name     string
		f        Facts
		kind     string
		text     string
		address  string
		detail   string
		wantNone bool
	}{
		{name: "srt listener out any", kind: "output_ts",
			f:    Facts{Protocol: "SRT", Dir: Out, Mode: "Listener", LocalPort: 34003, Iface: "Any", Primary: tab},
			text: ":34003", address: ":34003",
			detail: "SRT listener: waits for callers on UDP port 34003, on all addresses of the device."},
		{name: "rist listener out named interface with table", kind: "output_ts",
			f:    Facts{Protocol: "RIST", Dir: Out, Mode: "Listener", LocalPort: 34004, Iface: "Data2", Primary: tab},
			text: "192.0.2.101:34004", address: "192.0.2.101:34004",
			detail: "RIST listener: waits for callers on UDP port 34004, on 192.0.2.101 (Data2)."},
		{name: "rist listener named interface without table", kind: "output_ts",
			f:    Facts{Protocol: "RIST", Dir: Out, Mode: "Listener", LocalPort: 34004, Iface: "Data2"},
			text: ":34004", address: ":34004",
			detail: "RIST listener: waits for callers on UDP port 34004, on interface Data2."},
		{name: "rist listener interface unknown to the table", kind: "output_ts",
			f:    Facts{Protocol: "RIST", Dir: Out, Mode: "Listener", LocalPort: 34004, Iface: "Data9", Primary: tab},
			text: ":34004", address: ":34004"},
		{name: "link-local primary address is not a bind", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Listener", LocalPort: 5000, Iface: "Data3", Primary: tab},
			text: ":5000", address: ":5000"},
		{name: "ipv6 bind", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "listener", LocalPort: 5000, Iface: "Data6", Primary: tab},
			text: "[2001:db8::7]:5000", address: "[2001:db8::7]:5000",
			detail: "SRT listener: waits for the sender on UDP port 5000, on 2001:db8::7 (Data6)."},
		{name: "overrule as an address wins over the interface", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Listener", LocalPort: 5000, Iface: "Any", Overrule: "192.0.2.108", Primary: tab},
			text: "192.0.2.108:5000", address: "192.0.2.108:5000",
			detail: "SRT listener: waits for the sender on UDP port 5000, on 192.0.2.108."},
		{name: "overrule Interface is no address", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Listener", LocalPort: 5000, Iface: "Any", Overrule: "Interface"},
			text: ":5000", address: ":5000"},
		{name: "overrule that is not an address is ignored", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Listener", LocalPort: 5000, Overrule: "user:pw@x"},
			text: ":5000", address: ":5000"},
		{name: "caller out", kind: "output_ts",
			f:    Facts{Protocol: "SRT", Dir: Out, Mode: "Caller", Host: "203.0.113.12", RemotePort: 5000},
			text: "→ 203.0.113.12:5000", address: "203.0.113.12:5000",
			detail: "SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port."},
		{name: "caller out with a fixed local port", kind: "output_ltts",
			f:    Facts{Protocol: "SRT", Dir: Out, Mode: "Caller", Host: "203.0.113.12", RemotePort: 5000, LocalPort: 40000},
			text: "→ 203.0.113.12:5000", address: "203.0.113.12:5000",
			detail: "SRT caller: sends to 203.0.113.12, UDP port 5000. Its local port is 40000."},
		{name: "caller in", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Caller", Host: "192.0.2.16", RemotePort: 34001},
			text: "← 192.0.2.16:34001", address: "192.0.2.16:34001",
			detail: "SRT caller: pulls from 192.0.2.16, UDP port 34001."},
		{name: "rist caller out fqdn lower-cased", kind: "output_ts",
			f:    Facts{Protocol: "RIST", Dir: Out, Mode: "Caller", Host: "Ingest.Example.COM", RemotePort: 6000},
			text: "→ ingest.example.com:6000", address: "ingest.example.com:6000"},
		{name: "caller ipv6", kind: "output_ts",
			f:    Facts{Protocol: "SRT", Dir: Out, Mode: "Caller", Host: "2001:DB8::1", RemotePort: 5000},
			text: "→ [2001:db8::1]:5000", address: "[2001:db8::1]:5000",
			detail: "SRT caller: sends to [2001:db8::1], UDP port 5000. The device chooses its own local port."},
		{name: "caller ipv6 in brackets", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Caller", Host: "[2001:db8::1]", RemotePort: 5000},
			text: "← [2001:db8::1]:5000", address: "[2001:db8::1]:5000"},
		{name: "rendezvous", kind: "source",
			f:    Facts{Protocol: "SRT", Dir: In, Mode: "Rendezvous", Host: "198.51.100.9", RemotePort: 7000, LocalPort: 7000},
			text: "↔ 198.51.100.9:7000", address: "198.51.100.9:7000",
			detail: "SRT rendezvous with 198.51.100.9, UDP port 7000: both ends use the same port."},
		{name: "rendezvous out takes the reception port when the destination port is 0", kind: "output_ts",
			f:    Facts{Protocol: "SRT", Dir: Out, Mode: "Rendezvous", Host: "198.51.100.9", LocalPort: 7100},
			text: "↔ 198.51.100.9:7100", address: "198.51.100.9:7100"},
		{name: "rist rendezvous does not exist", kind: "source",
			f:        Facts{Protocol: "RIST", Dir: In, Mode: "Rendezvous", Host: "198.51.100.9", RemotePort: 7000},
			wantNone: true},
		{name: "zixi out", kind: "output_ts",
			f:    Facts{Protocol: "ZIXI", Dir: Out, Host: "203.0.113.100", RemotePort: 56001},
			text: "→ 203.0.113.100:56001", address: "203.0.113.100:56001",
			detail: "Zixi: sends to 203.0.113.100, UDP port 56001."},
		{name: "zixi out without a port", kind: "output_ts",
			f:    Facts{Protocol: "ZIXI", Dir: Out, Host: "bx.example.com"},
			text: "→ bx.example.com", address: "bx.example.com",
			detail: "Zixi: sends to bx.example.com."},
		{name: "zixi in", kind: "source",
			f:    Facts{Protocol: "ZIXI", Dir: In, Host: "10.1.2.3", RemotePort: 2077},
			text: "← 10.1.2.3:2077", address: "10.1.2.3:2077",
			detail: "Zixi: pulls from 10.1.2.3, UDP port 2077."},
		{name: "rist simple listener adds the RTCP port", kind: "output_ts",
			f:    Facts{Protocol: "RIST", Dir: Out, Mode: "Listener", LocalPort: 34004},
			text: ":34004", address: ":34004"},
		{name: "unknown mode", kind: "source", f: Facts{Protocol: "SRT", Dir: In, Mode: "Push", Host: "10.0.0.1", RemotePort: 5}, wantNone: true},
		{name: "no mode", kind: "source", f: Facts{Protocol: "SRT", Dir: In, Host: "10.0.0.1", RemotePort: 5}, wantNone: true},
		{name: "listener without a port", kind: "source", f: Facts{Protocol: "SRT", Dir: In, Mode: "Listener"}, wantNone: true},
		{name: "caller without a host", kind: "source", f: Facts{Protocol: "SRT", Dir: In, Mode: "Caller", RemotePort: 5000}, wantNone: true},
		{name: "caller with 0.0.0.0", kind: "source", f: Facts{Protocol: "SRT", Dir: In, Mode: "Caller", Host: "0.0.0.0", RemotePort: 5000}, wantNone: true},
		{name: "caller without a port", kind: "output_ts", f: Facts{Protocol: "SRT", Dir: Out, Mode: "Caller", Host: "10.0.0.1"}, wantNone: true},
		{name: "port out of range", kind: "output_ts", f: Facts{Protocol: "SRT", Dir: Out, Mode: "Listener", LocalPort: 70000}, wantNone: true},
		{name: "protocol of a later release", kind: "output_ts", f: Facts{Protocol: "RTMP", Dir: Out, Mode: "Caller", Host: "h", RemotePort: 1935}, wantNone: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			leg, ok := Build(c.f)
			if c.wantNone {
				if ok {
					t.Fatalf("Build = %+v, want none", leg)
				}
				return
			}
			if !ok {
				t.Fatal("Build gave none")
			}
			st := Stored{Leg: leg}
			if c.f.Protocol == "RIST" && strings.Contains(c.name, "simple") {
				st.Profile = Profile("simple")
			}
			ep := roundTrip(t, c.kind, c.f.Protocol, st)
			if ep == nil {
				t.Fatal("View gave none")
			}
			if ep.Text != c.text {
				t.Errorf("text = %q, want %q", ep.Text, c.text)
			}
			if got := st.Address(); got != c.address {
				t.Errorf("address = %q, want %q", got, c.address)
			}
			if c.detail != "" && ep.Detail != c.detail {
				t.Errorf("detail = %q, want %q", ep.Detail, c.detail)
			}
		})
	}
}

func TestRISTSimpleDetail(t *testing.T) {
	ep := roundTrip(t, "output_ts", "RIST", Stored{Leg: Leg{Mode: ModeListener, Port: 34004}, Profile: "Simple"})
	if want := "RIST listener: waits for callers on UDP port 34004, on all addresses of the device. Also uses UDP port 34005 for RTCP."; ep.Detail != want {
		t.Errorf("detail = %q", ep.Detail)
	}
	if ep.Profile != "Simple" {
		t.Errorf("profile = %q", ep.Profile)
	}
	main := roundTrip(t, "output_ts", "RIST", Stored{Leg: Leg{Mode: ModeListener, Port: 34004}, Profile: "Main"})
	if strings.Contains(main.Detail, "RTCP") || main.Profile != "Main" {
		t.Errorf("Main profile: %+v", main)
	}
	// The profile is a RIST field: an SRT entity that carries one shows none.
	srt := roundTrip(t, "output_ts", "SRT", Stored{Leg: Leg{Mode: ModeListener, Port: 34004}, Profile: "Simple"})
	if srt.Profile != "" || strings.Contains(srt.Detail, "RTCP") {
		t.Errorf("SRT with a profile: %+v", srt)
	}
}

func TestBackupLeg(t *testing.T) {
	st := Stored{Leg: Leg{Mode: ModeCaller, Host: "203.0.113.12", Port: 5000},
		Backup: &Leg{Mode: ModeCaller, Host: "203.0.113.13", Port: 5001}}
	ep := roundTrip(t, "output_ts", "SRT", st)
	if want := "→ 203.0.113.12:5000 + → 203.0.113.13:5001"; ep.Text != want {
		t.Errorf("text = %q, want %q", ep.Text, want)
	}
	if ep.Backup == nil || ep.Backup.Text != "→ 203.0.113.13:5001" || ep.Backup.Host != "203.0.113.13" {
		t.Fatalf("backup = %+v", ep.Backup)
	}
	if !strings.Contains(ep.Detail, " Backup stream: SRT caller: sends to 203.0.113.13, UDP port 5001.") {
		t.Errorf("detail = %q", ep.Detail)
	}
	if got, want := st.Address(), "203.0.113.12:5000 + 203.0.113.13:5001"; got != want {
		t.Errorf("address = %q, want %q", got, want)
	}
	// A mixed pair: the backup of a listener input is a listener on another port.
	in := roundTrip(t, "source", "SRT", Stored{Leg: Leg{Mode: ModeListener, Port: 5000}, Backup: &Leg{Mode: ModeListener, Port: 5001}})
	if in.Text != ":5000 + :5001" {
		t.Errorf("listener pair text = %q", in.Text)
	}
	// A backup leg that is not valid is left out; the main leg stays.
	bad := roundTrip(t, "output_ts", "SRT", Stored{Leg: Leg{Mode: ModeListener, Port: 5000}, Backup: &Leg{Mode: ModeCaller, Host: "a b", Port: 1}})
	if bad == nil || bad.Backup != nil || bad.Text != ":5000" {
		t.Errorf("bad backup: %+v", bad)
	}
}

func TestSafeHost(t *testing.T) {
	long := strings.Repeat("a", 300)
	cases := map[string]string{
		"203.0.113.12":                   "203.0.113.12",
		" 192.0.2.16 ":                   "192.0.2.16",
		"Ingest.Example.COM":             "ingest.example.com",
		"ingest.example.com.":            "ingest.example.com",
		"my_host-1.lan":                  "my_host-1.lan",
		"2001:DB8:0:0:0:0:0:1":           "2001:db8::1",
		"[2001:db8::1]":                  "2001:db8::1",
		"fe80::1%eth0":                   "",
		"user:pw@x":                      "",
		"user@host":                      "",
		"http://h/?token=1":              "",
		"host/path":                      "",
		"host?x=1":                       "",
		"host#frag":                      "",
		"host:5000":                      "",
		"10.0.0.1:5000":                  "",
		"a b":                            "",
		"host\tname":                     "",
		"host\nname":                     "",
		"host\x00":                       "",
		"":                               "",
		".":                              "",
		"a..b":                           "",
		".a":                             "",
		"-":                              "",
		"bücher.example":                 "",
		"srt://x":                        "",
		long:                             "",
		strings.Repeat("a", 64) + ".com": "",
	}
	for in, want := range cases {
		if got := SafeHost(in); got != want {
			t.Errorf("SafeHost(%.40q) = %q, want %q", in, got, want)
		}
	}
}

// TestHostileHosts: a host that is not a host gives no endpoint at all, never one with the host cut out and never text.
func TestHostileHosts(t *testing.T) {
	hostile := []string{"user:pw@x.example", "http://h/?token=1", "h.example/stream?key=abc", "a b.example", "x@y", strings.Repeat("a", 300), "h:99"}
	for _, h := range hostile {
		for _, mode := range []string{"Caller", "Rendezvous"} {
			if l, ok := Build(Facts{Protocol: "SRT", Dir: Out, Mode: mode, Host: h, RemotePort: 5000}); ok {
				t.Errorf("Build(%q, %s) = %+v", h, mode, l)
			}
		}
		if l, ok := Build(Facts{Protocol: "ZIXI", Dir: Out, Host: h, RemotePort: 5000}); ok {
			t.Errorf("Zixi %q = %+v", h, l)
		}
		// A hostile value that reached the stored attribute some other way is not shown either.
		attrs := map[string]any{AttrEndpoint: map[string]any{"mode": "caller", "host": h, "port": 5000}}
		if ep := View("output_ts", "SRT", attrs); ep != nil {
			t.Errorf("View of stored host %q = %+v", h, ep)
		}
		// A hostile bind is dropped, the listener stays.
		attrs = map[string]any{AttrEndpoint: map[string]any{"mode": "listener", "port": 5000, "bind": h, "iface": h}}
		ep := View("output_ts", "SRT", attrs)
		if ep == nil || ep.Text != ":5000" || ep.Bind != "" || ep.Iface != "" {
			t.Errorf("View of stored bind %q = %+v", h, ep)
		}
	}
}

func TestViewIgnoresWhatIsNotAnEndpoint(t *testing.T) {
	good := map[string]any{AttrEndpoint: map[string]any{"mode": "listener", "port": float64(34004)}}
	for _, c := range []struct{ kind, protocol string }{
		{"output_service", "SRT"}, {"decode_output", "SRT"}, {"output_ts", "UDP"}, {"source", "TSFILE"}, {"source", "RTMP"}, {"", "SRT"},
	} {
		if ep := View(c.kind, c.protocol, good); ep != nil {
			t.Errorf("View(%q, %q) = %+v", c.kind, c.protocol, ep)
		}
	}
	for _, attrs := range []map[string]any{nil, {}, {AttrEndpoint: nil}, {AttrEndpoint: "x"}, {AttrEndpoint: map[string]any{}}} {
		if ep := View("source", "SRT", attrs); ep != nil {
			t.Errorf("View(%v) = %+v", attrs, ep)
		}
	}
	if FromJSON("source", "SRT", []byte("null")) != nil || FromJSON("source", "SRT", nil) != nil || FromJSON("source", "SRT", []byte("{")) != nil {
		t.Error("FromJSON of nothing gave an endpoint")
	}
	if ep := FromJSON("output_ts", "RIST", []byte(`{"mode":"listener","port":34004,"bind":"192.0.2.101","iface":"Data2","profile":"Main"}`)); ep == nil ||
		ep.Text != "192.0.2.101:34004" || ep.Profile != "Main" {
		t.Errorf("FromJSON = %+v", ep)
	}
}

// TestAPIShape pins the JSON of the API: the field names the web reads, and no secret-looking field.
func TestAPIShape(t *testing.T) {
	ep := roundTrip(t, "output_ts", "SRT", Stored{Leg: Leg{Mode: ModeCaller, Host: "203.0.113.12", Port: 5000, LocalPort: 40000},
		Backup: &Leg{Mode: ModeCaller, Host: "203.0.113.13", Port: 5000}})
	b, _ := json.Marshal(ep)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"mode", "port", "host", "localPort", "text", "detail", "backup"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	for _, k := range []string{"bind", "iface", "profile"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected %q in %s", k, b)
		}
	}
	bk := m["backup"].(map[string]any)
	for _, k := range []string{"mode", "port", "host", "text", "detail"} {
		if _, ok := bk[k]; !ok {
			t.Errorf("missing backup.%q in %s", k, b)
		}
	}
}

func TestStoredAttrIsScalars(t *testing.T) {
	m := Stored{Leg: Leg{Mode: ModeListener, Port: 34004, Bind: "192.0.2.101", Iface: "Data2"}, Profile: "Main",
		Backup: &Leg{Mode: ModeListener, Port: 34005}}.Attr()
	if m["port"] != 34004 || m["bind"] != "192.0.2.101" || m["iface"] != "Data2" || m["profile"] != "Main" {
		t.Errorf("attr = %v", m)
	}
	if bk, _ := m["backup"].(map[string]any); bk["port"] != 34005 {
		t.Errorf("backup = %v", m["backup"])
	}
}
