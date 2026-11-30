package vdcm

import (
	"encoding/json"
	"reflect"
	"testing"
)

// keyStrings renders keys as "type|value|dir|k=v,..." for compact assertions.
func keyStrings(keys []Key) []string {
	var out []string
	for _, k := range keys {
		s := string(k.Type) + "|" + k.Value + "|" + string(k.Direction)
		if len(k.Attrs) > 0 {
			names := make([]string, 0, len(k.Attrs))
			for n := range k.Attrs {
				names = append(names, n)
			}
			sortStrings(names)
			s += "|"
			for i, n := range names {
				if i > 0 {
					s += ","
				}
				s += n + "=" + k.Attrs[n]
			}
		}
		out = append(out, s)
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func i64(v int64) *int64 { return &v }

// testInterfaces is a device with a bonded data port that has an alias, a
// second data port, a VLAN address and a management port.
func testInterfaces() InterfaceTable {
	return InterfaceTable{
		{Name: "enp1s0f0", OSName: "enp1s0f0", Kind: InterfaceMgmt, Addrs: []string{"192.0.2.101"}},
		{Name: "Data1", OSName: "bond0", Kind: InterfaceData, Addrs: []string{"198.51.100.12", "198.51.100.13", "fe80::1"}},
		{Name: "Data2", OSName: "enp2", Kind: InterfaceData, Addrs: []string{"192.0.2.102"}},
		{Name: "Data1", OSName: "bond0.7", Kind: InterfaceVLAN, VLAN: 7, Addrs: []string{"10.7.0.5"}},
	}
}

func TestChannelIDKey(t *testing.T) {
	ph := map[string]struct{}{"content_name": {}, "tbd": {}}
	cases := []struct {
		name string
		raw  string
		sid  int
		want []string
	}{
		{"empty", "", 0, nil},
		{"blank", "   ", 0, nil},
		{"placeholder", "content_name", 0, nil},
		{"placeholder folded", " Content_Name ", 0, nil},
		{"configured placeholder", "TBD", 0, nil},
		{"plain", "Soccer", 0, []string{"channel_id|soccer|in|scope=stream"}},
		{"trimmed and folded", "  AP Bot ", 0, []string{"channel_id|ap bot|in|scope=stream"}},
		{"scoped by service id", "Soccer", 3, []string{"channel_id|soccer#3|in|scope=service"}},
		{"placeholder wins over sid", "content_name", 3, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := keyStrings(channelIDKey(c.raw, ph, DirIn, c.sid)); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestPlaceholderListIsConfigurable(t *testing.T) {
	def := InventoryOptions{}.placeholders()
	if _, ok := def["content_name"]; !ok || len(def) != 1 {
		t.Fatalf("default placeholders: %v", def)
	}
	custom := InventoryOptions{PlaceholderChannelIDs: []string{"N/A", " TBD "}}.placeholders()
	if _, ok := custom["content_name"]; ok {
		t.Fatal("a custom list replaces the default")
	}
	if len(channelIDKey("tbd", custom, DirIn, 0)) != 0 || len(channelIDKey("n/a", custom, DirIn, 0)) != 0 {
		t.Fatal("custom placeholders are ignored")
	}
	none := InventoryOptions{PlaceholderChannelIDs: []string{}}.placeholders()
	if len(none) != 0 || len(channelIDKey("content_name", none, DirIn, 0)) != 1 {
		t.Fatal("an empty non-nil list disables the filter")
	}
}

func TestSyncIDKey(t *testing.T) {
	if len(syncIDKey("")) != 0 || len(syncIDKey("  ")) != 0 {
		t.Fatal("empty sync id gives a key")
	}
	got := keyStrings(syncIDKey(" Sync-7 "))
	if !reflect.DeepEqual(got, []string{"sync_id|Sync-7|in"}) {
		t.Fatalf("got %v", got)
	}
}

func TestTSIdentKey(t *testing.T) {
	cases := []struct {
		name       string
		onid, tsid *int64
		want       []string
	}{
		{"both", i64(1), i64(101), []string{"ts_ident|1:101|out"}},
		{"missing onid", nil, i64(1), nil},
		{"missing tsid", i64(1), nil, nil},
		{"undetected", i64(4294967295), i64(4294967295), nil},
		{"zero is valid", i64(0), i64(0), []string{"ts_ident|0:0|out"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := keyStrings(tsIdentKey(c.onid, c.tsid, DirOut)); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestSvcIdentKeys(t *testing.T) {
	got := keyStrings(svcIdentKeys(1, []string{"ULTRA Champions League", " ultra champions league ", ""}, DirIn))
	want := []string{"svc_ident|sid:1|in", "svc_ident|name:ultra champions league|in"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if len(svcIdentKeys(0, nil, DirIn)) != 0 {
		t.Fatal("no sid and no name must give no key")
	}
}

func TestUDPKeys(t *testing.T) {
	ifs := testInterfaces()
	cases := []struct {
		name string
		ep   udpEndpoint
		want []string
	}{
		{"multicast input with sender",
			udpEndpoint{Interface: "Data1", Group: "233.31.1.11", Port: 50000, Senders: []string{"203.0.113.109"}, Dir: DirIn},
			[]string{"udp|udp:233.31.1.11:50000|in|sender=203.0.113.109"}},
		{"multicast without sender",
			udpEndpoint{Interface: "Data1", Group: "233.31.1.11", Port: 50000, Dir: DirIn},
			[]string{"udp|udp:233.31.1.11:50000|in"}},
		{"multicast on a vlan",
			udpEndpoint{Interface: "Data1", VLAN: 7, Group: "233.1.1.1", Port: 5000, Dir: DirIn},
			[]string{"udp|udp:233.1.1.1:5000%7|in"}},
		{"several senders",
			udpEndpoint{Interface: "Data1", Group: "233.1.1.1", Port: 5000, Senders: []string{"10.0.0.1", "10.0.0.2"}, Dir: DirIn},
			[]string{"udp|udp:233.1.1.1:5000|in|sender=10.0.0.1,10.0.0.2"}},
		{"ipv6 group",
			udpEndpoint{Interface: "Data1", Group: "ff0e::1", Port: 5000, Dir: DirOut},
			[]string{"udp|udp:[ff0e::1]:5000|out"}},
		{"unicast input: one key per interface address, link-local left out",
			udpEndpoint{Interface: "Data1", Group: "0.0.0.0", Port: 34001, Senders: []string{"203.0.113.109"}, Dir: DirIn},
			[]string{"udp|udp:198.51.100.12:34001|in|sender=203.0.113.109,unicast=true",
				"udp|udp:198.51.100.13:34001|in|sender=203.0.113.109,unicast=true"}},
		{"unicast input on a vlan",
			udpEndpoint{Interface: "Data1", VLAN: 7, Group: "", Port: 34001, Dir: DirIn},
			[]string{"udp|udp:10.7.0.5:34001%7|in|unicast=true"}},
		{"unicast input on unknown interface", udpEndpoint{Interface: "Data9", Group: "0.0.0.0", Port: 1, Dir: DirIn}, nil},
		{"output without target gets no key", udpEndpoint{Interface: "Data1", Group: "", Port: 5000, Dir: DirOut}, nil},
		{"unicast output target is keyed by that address",
			udpEndpoint{Interface: "Data1", Group: "203.0.113.108", Port: 34001, Senders: []string{"198.51.100.12"}, Dir: DirOut},
			[]string{"udp|udp:203.0.113.108:34001|out|sender=198.51.100.12"}},
		{"no port", udpEndpoint{Group: "233.1.1.1", Dir: DirIn}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := keyStrings(udpKeys(c.ep, ifs)); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestUDPSenders(t *testing.T) {
	cases := []struct {
		src  string
		list []string
		want []string
	}{
		{"203.0.113.109", nil, []string{"203.0.113.109"}},
		{"0.0.0.0", nil, nil},
		{"", []string{"10.0.0.2", "10.0.0.1", "0.0.0.0"}, []string{"10.0.0.1", "10.0.0.2"}},
		{"10.0.0.9", []string{"10.0.0.1"}, []string{"10.0.0.9"}}, // sourceIp wins over the list
	}
	for _, c := range cases {
		if got := udpSenders(c.src, c.list); !reflect.DeepEqual(got, c.want) {
			t.Errorf("udpSenders(%q,%v) = %v, want %v", c.src, c.list, got, c.want)
		}
	}
}

func TestPeerKeys(t *testing.T) {
	ifs := testInterfaces()
	resolver := func(h string) []string {
		if h == "relay.example.net" {
			return []string{"198.51.100.7"}
		}
		return nil
	}
	cases := []struct {
		name string
		ep   peerEndpoint
		want []string
	}{
		{"listener keyed once per interface address",
			peerEndpoint{Type: KeySRT, Mode: "Listener", LocalPort: 55001, Interface: "Data1", Dir: DirIn},
			[]string{"srt|srt:198.51.100.12:55001|in|mode=listener", "srt|srt:198.51.100.13:55001|in|mode=listener"}},
		{"listener on Any covers every data interface and vlan address",
			peerEndpoint{Type: KeySRT, Mode: "listener", LocalPort: 55001, Interface: "Any", Dir: DirOut},
			[]string{"srt|srt:198.51.100.12:55001|out|mode=listener", "srt|srt:198.51.100.13:55001|out|mode=listener",
				"srt|srt:192.0.2.102:55001|out|mode=listener", "srt|srt:10.7.0.5:55001|out|mode=listener"}},
		{"listener pinned to an address by sourceIpOverrule",
			peerEndpoint{Type: KeySRT, Mode: "Listener", LocalPort: 55001, Interface: "Data1", IPOverrule: "198.51.100.13", Dir: DirIn},
			[]string{"srt|srt:198.51.100.13:55001|in|mode=listener"}},
		{"overrule Interface keeps the interface addresses",
			peerEndpoint{Type: KeySRT, Mode: "Listener", LocalPort: 1, Interface: "Data2", IPOverrule: "Interface", Dir: DirIn},
			[]string{"srt|srt:192.0.2.102:1|in|mode=listener"}},
		{"listener without port gives no key", peerEndpoint{Type: KeySRT, Mode: "Listener", Interface: "Data1", Dir: DirIn}, nil},
		{"caller keyed by the address it calls",
			peerEndpoint{Type: KeySRT, Mode: "Caller", RemoteHost: "192.0.2.16", RemotePort: 34001, Dir: DirIn},
			[]string{"srt|srt:192.0.2.16:34001|in|mode=caller"}},
		{"caller stream id is kept beside the key",
			peerEndpoint{Type: KeySRT, Mode: "Caller", RemoteHost: "192.0.2.16", RemotePort: 34001, StreamID: " live/a ", Dir: DirOut},
			[]string{"srt|srt:192.0.2.16:34001|out|mode=caller,streamId=live/a"}},
		{"caller host name without resolver",
			peerEndpoint{Type: KeySRT, Mode: "Caller", RemoteHost: "Relay.Example.NET", RemotePort: 9000, Dir: DirOut},
			[]string{"srt|srt:relay.example.net:9000|out|mode=caller"}},
		{"caller host name with resolver keeps both forms",
			peerEndpoint{Type: KeySRT, Mode: "Caller", RemoteHost: "relay.example.net", RemotePort: 9000, Dir: DirOut},
			[]string{"srt|srt:relay.example.net:9000|out|mode=caller", "srt|srt:198.51.100.7:9000|out|mode=caller"}},
		{"caller with unset address", peerEndpoint{Type: KeySRT, Mode: "Caller", RemoteHost: "0.0.0.0", RemotePort: 9, Dir: DirIn}, nil},
		{"rendezvous is both",
			peerEndpoint{Type: KeySRT, Mode: "Rendezvous", RemoteHost: "203.0.113.5", RemotePort: 7000, LocalPort: 7000, Interface: "Data2", Dir: DirIn},
			[]string{"srt|srt:192.0.2.102:7000|in|mode=listener", "srt|srt:203.0.113.5:7000|in|mode=caller"}},
		{"backup leg is marked",
			peerEndpoint{Type: KeyRIST, Mode: "Listener", LocalPort: 4000, Interface: "Data2", Leg: "backup", Dir: DirIn},
			[]string{"rist|rist:192.0.2.102:4000|in|leg=backup,mode=listener"}},
		{"unknown mode gives no key", peerEndpoint{Type: KeySRT, Mode: "Future", RemoteHost: "1.2.3.4", RemotePort: 1, LocalPort: 1, Interface: "Data1"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := keyStrings(peerKeys(c.ep, ifs, resolver))
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %v\nwant %v", got, c.want)
			}
		})
	}
}

func TestZixiKeys(t *testing.T) {
	cases := []struct {
		name string
		call func() []Key
		want []string
	}{
		{"name only", func() []Key { return zixiKeys("decoder", "", 0, DirOut) }, []string{"zixi|zixi:decoder|out"}},
		{"name and broadcaster", func() []Key { return zixiKeys(" decoder ", "203.0.113.100", 56001, DirOut) },
			[]string{"zixi|zixi:decoder|out", "zixi|zixi:203.0.113.100:56001/decoder|out"}},
		{"unset broadcaster", func() []Key { return zixiKeys("s", "0.0.0.0", 2088, DirIn) }, []string{"zixi|zixi:s|in"}},
		{"no name", func() []Key { return zixiKeys("", "10.0.0.1", 1, DirIn) }, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := keyStrings(c.call()); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestNormalizeURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"HTTP://Example.COM:80/a/b/", "http://example.com/a/b", true},
		{"https://example.com:443", "https://example.com", true},
		{"https://example.com:8443/x//y/./z", "https://example.com:8443/x/y/z", true},
		{"https://user:secret@example.com/a", "https://example.com/a", true},
		{"rtmp://Server:1935/live", "rtmp://server/live", true},
		{"http://[2001:db8::1]:8080/p", "http://[2001:db8::1]:8080/p", true},
		{"example.com/a", "", false},
		{"", "", false},
		{"https://host/path?b=2&a=1#frag", "https://host/path?b=2&a=1", true},
	}
	for _, c := range cases {
		got, ok := normalizeURL(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("normalizeURL(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestURLKeys(t *testing.T) {
	t.Run("rtmp output", func(t *testing.T) {
		got := keyStrings(rtmpOutputKeys("rtmp://Live.Example.com:1935/app", "key123"))
		want := []string{"rtmp|rtmp:live.example.com/app/key123|out", "rtmp|rtmp:key123|out|form=stream_key"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if len(rtmpOutputKeys("rtmp://h/app", "")) != 0 || len(rtmpOutputKeys("not a url", "k")) != 0 {
			t.Fatal("incomplete rtmp output gave a key")
		}
	})
	t.Run("rtmp sources", func(t *testing.T) {
		got := keyStrings(rtmpSourceKeys("rtmp://origin.example.com/live/chan1", ""))
		want := []string{"rtmp|rtmp:origin.example.com/live/chan1|in", "rtmp|rtmp:chan1|in|form=stream_key"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("pull: got %v, want %v", got, want)
		}
		got = keyStrings(rtmpSourceKeys("", "9f1c"))
		if !reflect.DeepEqual(got, []string{"rtmp|rtmp:9f1c|in|form=stream_key"}) {
			t.Fatalf("accept: got %v", got)
		}
	})
	t.Run("http ts source", func(t *testing.T) {
		got := keyStrings(httpTSSourceKeys("https://A.example/lane-a/x.stsp", "", "https://B.example/x.stsp"))
		want := []string{"http_ts|http_ts:https://a.example/lane-a/x.stsp|in|leg=main", "http_ts|http_ts:https://b.example/x.stsp|in|leg=alternate"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("http ts output", func(t *testing.T) {
		got := keyStrings(httpTSOutputKeys([]string{"http://127.0.0.1:8091/timedelay/"}, "test"))
		want := []string{"http_ts|http_ts:http://127.0.0.1:8091/timedelay/test|out", "http_ts|http_ts:http://127.0.0.1:8091/timedelay/test.stsp|out"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("abr url source", func(t *testing.T) {
		got := keyStrings(abrURLSourceKeys("https://cdn.example.com/live/ch1/master.m3u8"))
		want := []string{"abr_url|abr_url:https://cdn.example.com/live/ch1/master.m3u8|in", "abr_url|abr_url:https://cdn.example.com/live/ch1/master|in"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if got := keyStrings(abrURLSourceKeys("https://cdn.example.com")); len(got) != 1 {
			t.Fatalf("a host name is not a file extension: %v", got)
		}
	})
	t.Run("abr url publish", func(t *testing.T) {
		got := keyStrings(abrURLPublishKeys("https://cdn.example.com/dash/AP-Bot/", "manifest", ".mpd"))
		want := []string{"abr_url|abr_url:https://cdn.example.com/dash/AP-Bot/manifest|out", "abr_url|abr_url:https://cdn.example.com/dash/AP-Bot/manifest.mpd|out"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if len(abrURLPublishKeys("", "manifest", ".mpd")) != 0 {
			t.Fatal("an empty publishing URL gives no key")
		}
	})
}

func TestDedupeKeysMergesAttrs(t *testing.T) {
	in := []Key{mkKey(KeyUDP, "udp:1.1.1.1:1", DirIn), mkKey(KeyUDP, "udp:1.1.1.1:1", DirIn, "sender", "2.2.2.2"),
		mkKey(KeyUDP, "udp:1.1.1.1:1", DirOut)}
	got := keyStrings(dedupeKeys(in))
	want := []string{"udp|udp:1.1.1.1:1|in|sender=2.2.2.2", "udp|udp:1.1.1.1:1|out"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestProfileMetricIDs(t *testing.T) {
	cases := []struct {
		h, v int
		fr   string
		kbps int
		want []string
	}{
		{1280, 720, "29.97", 3000, []string{"1280x720p29.97002997002997fps@3000kbps", "1280x720p29fps@3000kbps"}},
		{1280, 720, "59.94", 1500, []string{"1280x720p59.94005994005994fps@1500kbps", "1280x720p59fps@1500kbps"}},
		{1920, 1080, "25", 4000, []string{"1920x1080p25fps@4000kbps"}},
		{1920, 1080, "29,97", 6000, []string{"1920x1080p29.97002997002997fps@6000kbps", "1920x1080p29fps@6000kbps"}},
		{0, 720, "25", 1, nil},
		{1280, 720, "", 1, nil},
	}
	for _, c := range cases {
		if got := profileMetricIDs(c.h, c.v, c.fr, c.kbps); !reflect.DeepEqual(got, c.want) {
			t.Errorf("profileMetricIDs(%d,%d,%q,%d) = %v, want %v", c.h, c.v, c.fr, c.kbps, got, c.want)
		}
	}
}

func TestInterfaceTable(t *testing.T) {
	ifs := testInterfaces()
	if got := ifs.IPs("Data2", 0); !reflect.DeepEqual(got, []string{"192.0.2.102"}) {
		t.Errorf("Data2: %v", got)
	}
	if got := ifs.IPs("Data1", 0); !reflect.DeepEqual(got, []string{"198.51.100.12", "198.51.100.13"}) {
		t.Errorf("Data1 must leave out link-local: %v", got)
	}
	if got := ifs.IPs("Mgmt1", 0); !reflect.DeepEqual(got, []string{"192.0.2.101"}) {
		t.Errorf("Mgmt1: %v", got)
	}
	if got := ifs.Primary("Data1", 0); got != "198.51.100.12" {
		t.Errorf("primary: %q", got)
	}
	if got := ifs.Primary("Data1", 7); got != "10.7.0.5" {
		t.Errorf("vlan primary: %q", got)
	}
	if got := ifs.Primary("Data9", 0); got != "" {
		t.Errorf("unknown interface: %q", got)
	}
}

func TestVersionParsing(t *testing.T) {
	v, ok := parseVersion("V26.01.02")
	if !ok || v != [3]int{26, 1, 2} {
		t.Fatalf("got %v %v", v, ok)
	}
	if _, ok := parseVersion("unknown"); ok {
		t.Fatal("garbage parsed")
	}
	cases := []struct {
		version string
		floor   [3]int
		want    bool
	}{
		{"V26.01.02", [3]int{25, 1, 0}, true},
		{"V25.00.09", [3]int{25, 1, 0}, false},
		{"V25.01.00", [3]int{25, 1, 0}, true},
		{"V23.03.00", [3]int{23, 3, 0}, true},
		{"V23.02.99", [3]int{23, 3, 0}, false},
		{"", [3]int{99, 0, 0}, true}, // unknown version counts as new enough
	}
	for _, c := range cases {
		if got := versionAtLeast(c.version, c.floor); got != c.want {
			t.Errorf("versionAtLeast(%q,%v) = %v", c.version, c.floor, got)
		}
	}
}

func TestParseChronyOffset(t *testing.T) {
	cases := map[string]float64{"-67ns": -67e-9, "12us": 12e-6, "1.5ms": 1.5e-3, "-3s": -3}
	for in, want := range cases {
		got := parseChronyOffset(in)
		if got == nil || (*got-want) > 1e-12 || (want-*got) > 1e-12 {
			t.Errorf("parseChronyOffset(%q) = %v, want %v", in, got, want)
		}
	}
	for _, bad := range []string{"", "abc", "12", "x ms"} {
		if parseChronyOffset(bad) != nil {
			t.Errorf("parseChronyOffset(%q) parsed", bad)
		}
	}
}

func TestTolerantScalars(t *testing.T) {
	var d struct {
		S  str     `json:"s"`
		N  num     `json:"n"`
		F  flag    `json:"f"`
		L  strList `json:"l"`
		P  *num    `json:"p"`
		S2 str     `json:"s2"`
		N2 num     `json:"n2"`
	}
	body := `{"s":12,"n":"29,97","f":"true","l":"one","p":null,"s2":{"x":1},"n2":{"y":2}}`
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if d.S != "12" || d.N != 29.97 || !bool(d.F) || !reflect.DeepEqual([]string(d.L), []string{"one"}) || d.P != nil || d.S2 != "" || d.N2 != 0 {
		t.Fatalf("got %+v", d)
	}
}
