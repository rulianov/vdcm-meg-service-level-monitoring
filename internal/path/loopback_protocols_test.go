package path

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// an internal note that is not part of this repository section 9: loopbacks over SRT, RIST and HTTP. The lab has none, so every case here is
// synthetic. A device's own address is 192.0.2.27 (dev-1, which also has 192.0.2.28); 192.0.2.29 is dev-2's; 10.210.9.9 is a shared address
// of the pair dev-3/dev-4; 203.0.113.10 is a public address that no device owns (a NAT).

// secretStreamID stands in for the stream ID of an SRT stream: it may be compared, never shown (TestNoStreamIDInAnyLoopbackOutput).
const secretStreamID = "sid-secret-7f3a"

func owners() map[string][]string {
	return map[string][]string{
		"192.0.2.27": {"dev-1"}, "192.0.2.28": {"dev-1"},
		"192.0.2.29": {"dev-2"},
		"10.210.9.9": {"dev-3", "dev-4"},
	}
}

func matchesOf(t *testing.T, keys ...LoopbackKey) []string {
	t.Helper()
	var s []string
	for _, m := range LoopbackPairs(keys, owners()) {
		s = append(s, m.Output+">"+m.Input+" "+m.Address)
	}
	return s
}

func srtKey(typ, value, outMode, inMode string) LoopbackKey {
	return LoopbackKey{Device: "dev-1", Output: "o", Input: "i", Type: typ, Value: value, OutputMode: outMode, InputMode: inMode, StreamIDsAgree: true}
}

// SRT and RIST: the output and the input of one device meet on an address that device alone owns, one end listens and the other calls, and
// no stream ID says otherwise. Then, and only then, it is a loopback.
func TestLoopbackPairsSRTAndRIST(t *testing.T) {
	for _, c := range []struct {
		name string
		key  LoopbackKey
		want string
	}{
		{"srt caller input dials its own listener output", srtKey("srt", "srt:192.0.2.27:34003", "listener", "caller"), "o>i SRT 192.0.2.27:34003"},
		{"srt caller output dials its own listener input", srtKey("srt", "srt:192.0.2.28:34010", "caller", "listener"), "o>i SRT 192.0.2.28:34010"},
		{"rist caller input dials its own listener output", srtKey("rist", "rist:192.0.2.27:5000", "listener", "caller"), "o>i RIST 192.0.2.27:5000"},
		{"both listen", srtKey("srt", "srt:192.0.2.27:34003", "listener", "listener"), ""},
		{"both call", srtKey("srt", "srt:192.0.2.27:34003", "caller", "caller"), ""},
		{"a mode is not stated", srtKey("srt", "srt:192.0.2.27:34003", "", "caller"), ""},
		{"the stream IDs differ", func() LoopbackKey {
			k := srtKey("srt", "srt:192.0.2.27:34003", "listener", "caller")
			k.StreamIDsAgree = false
			return k
		}(), ""},
		{"the address is shared by two devices (a pair's address)", func() LoopbackKey {
			k := srtKey("srt", "srt:10.210.9.9:34040", "listener", "caller")
			k.Device = "dev-3"
			return k
		}(), ""},
		{"the address belongs to no device (a NAT address)", srtKey("srt", "srt:203.0.113.10:34050", "listener", "caller"), ""},
		{"the address belongs to another device", srtKey("srt", "srt:192.0.2.29:34030", "listener", "caller"), ""},
		{"a host name, not an address", srtKey("srt", "srt:dev-1.example.net:34003", "listener", "caller"), ""},
		{"the loopback address", srtKey("srt", "srt:127.0.0.1:34003", "listener", "caller"), ""},
		{"the unspecified address", srtKey("srt", "srt:0.0.0.0:34003", "listener", "caller"), ""},
		{"another device sends the same", func() LoopbackKey {
			k := srtKey("srt", "srt:192.0.2.27:34003", "listener", "caller")
			k.OutputElsewhere = true
			return k
		}(), ""},
		{"no port", srtKey("srt", "srt:192.0.2.27", "listener", "caller"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := strings.Join(matchesOf(t, c.key), ",")
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A listener keyed on two of its device's addresses meets the input on both: one loopback, named by the smallest key.
func TestLoopbackPairsNameAPairOnce(t *testing.T) {
	got := matchesOf(t, srtKey("srt", "srt:192.0.2.28:34003", "listener", "caller"), srtKey("srt", "srt:192.0.2.27:34003", "listener", "caller"))
	if strings.Join(got, ",") != "o>i SRT 192.0.2.27:34003" {
		t.Fatalf("got %v", got)
	}
}

func httpKey(typ, value string) LoopbackKey {
	return LoopbackKey{Device: "dev-1", Output: "o", Input: "i", Type: typ, Value: value}
}

// HTTP: the device publishes to a URL and pulls the very same URL back (through the server it publishes to), and no other device publishes
// there. A URL on the device itself (localhost) or an unspecified host proves nothing.
func TestLoopbackPairsHTTP(t *testing.T) {
	for _, c := range []struct {
		name string
		key  LoopbackKey
		want string
	}{
		{"ts over http", httpKey("http_ts", "http_ts:http://origin.example.net/live/news24.stsp"), "o>i TS over HTTP http://origin.example.net/live/news24.stsp"},
		{"hls from the packager's publish url", httpKey("abr_url", "abr_url:https://cdn.example.net/hls/news24.m3u8"), "o>i HTTP https://cdn.example.net/hls/news24.m3u8"},
		{"the query stays hidden", httpKey("abr_url", "abr_url:https://cdn.example.net/hls/news24.m3u8?(hidden)"), "o>i HTTP https://cdn.example.net/hls/news24.m3u8?(hidden)"},
		{"another device publishes there too", func() LoopbackKey {
			k := httpKey("http_ts", "http_ts:http://origin.example.net/live/news24.stsp")
			k.OutputElsewhere = true
			return k
		}(), ""},
		{"localhost", httpKey("http_ts", "http_ts:http://localhost:8080/live/news24"), ""},
		{"127.0.0.1", httpKey("abr_url", "abr_url:http://127.0.0.1/hls/news24"), ""},
		{"[::1]", httpKey("abr_url", "abr_url:http://[::1]:8080/hls/news24"), ""},
		{"0.0.0.0", httpKey("http_ts", "http_ts:http://0.0.0.0/live/news24"), ""},
		{"not a url", httpKey("http_ts", "http_ts:news24"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strings.Join(matchesOf(t, c.key), ","); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// UDP keeps its rule and its address: the sender, and no address of its own (the path names the output's group and port).
func TestLoopbackPairsUDPAsBefore(t *testing.T) {
	k := LoopbackKey{Device: "dev-1", Output: "o", Input: "i", Type: "udp", Value: "udp:232.100.1.1:50000", OutputSender: "192.0.2.27", InputSender: "192.0.2.27"}
	if got := matchesOf(t, k); strings.Join(got, ",") != "o>i " {
		t.Fatalf("got %q", got)
	}
	k.InputSender = "192.0.2.29"
	if got := matchesOf(t, k); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
	// A UDP key is not held to the owner rule (a multicast group belongs to nobody): the same pair with the output sent elsewhere too
	// still counts as it did before, because the link rule already keeps an input that another device feeds out.
	k.InputSender, k.OutputElsewhere = "", true
	if got := matchesOf(t, k); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

// ---- the picture ---------------------------------------------------------------------------------------------------------------------------

// srtLoopbackInputs: a gateway feeds a transcoder by UDP; the transcoder sends SRT as a listener on :34003 (service "News 24"), and a second
// input of the transcoder calls its own address 192.0.2.27:34003 with a stream ID (service "News 24 return").
func srtLoopbackInputs() (chain, ret Input) {
	mk := func(svc string) *fixture {
		f := newFixture()
		f.in.ServiceID = svc
		f.device("dev-0", "Gateway")
		f.device("dev-1", "Transcoder")
		return f
	}
	c := mk("svc-news")
	g := c.gateway("dev-0", "g", "UDP", "239.20.0.1:5000", "UDP", "239.20.0.2:5000")
	x := c.gateway("dev-1", "x", "UDP", "239.20.0.2:5000", "SRT", ":34003")
	c.attrs(x.ts, map[string]any{"mode": "Listener", "receptionPort": 34003})
	c.link("l-gx", g.ts, x.src, "auto", "udp:239.20.0.2:5000", false)

	r := newFixture()
	r.in.ServiceID = "svc-return"
	r.device("dev-1", "Transcoder")
	back := r.gateway("dev-1", "r", "SRT", ":20001", "UDP", "239.20.0.9:5000")
	r.attrs(back.src, map[string]any{"mode": "Caller", "sourceIp": "192.0.2.27", "sourceUdp": 34003, "streamId": secretStreamID})

	fact := LoopbackFact{Output: memberOf(c.in, x.ts), Input: memberOf(r.in, back.src), Address: "SRT 192.0.2.27:34003",
		OutputServices: []ServiceRef{{ID: "svc-news", Name: "News 24"}}, InputServices: []ServiceRef{{ID: "svc-return", Name: "News 24 return"}}}
	c.in.Loopbacks, r.in.Loopbacks = []LoopbackFact{fact}, []LoopbackFact{fact}
	return c.in, r.in
}

// abrLoopbackInputs: a transcoder with a packager that publishes HLS (service "News 24 OTT"), and an HLS input of the same device that pulls
// the packager's publish URL (service "News 24 check").
func abrLoopbackInputs() (chain, ret Input) {
	c := newFixture()
	c.in.ServiceID = "svc-ott"
	c.device("dev-1", "Transcoder")
	x := c.xcoder("dev-1", "x", "239.20.0.2:5000", "", nil, nil)

	r := newFixture()
	r.in.ServiceID = "svc-check"
	r.device("dev-1", "Transcoder")
	back := r.gateway("dev-1", "h", "HLS", ":20002", "UDP", "239.20.0.10:5000")

	fact := LoopbackFact{Output: memberOf(c.in, x.pkg), Input: memberOf(r.in, back.src), Address: "HTTP https://cdn.example.net/hls/news24.m3u8",
		OutputServices: []ServiceRef{{ID: "svc-ott", Name: "News 24 OTT"}}, InputServices: []ServiceRef{{ID: "svc-check", Name: "News 24 check"}}}
	c.in.Loopbacks, r.in.Loopbacks = []LoopbackFact{fact}, []LoopbackFact{fact}
	return c.in, r.in
}

// An SRT loopback is named on both pictures with the address both ends meet on, and changes nothing else.
func TestSRTLoopbackOnBothPictures(t *testing.T) {
	chain, ret := srtLoopbackInputs()
	for _, c := range []struct {
		in       Input
		side     string
		svc      string
		outLabel string
	}{
		{chain, LoopbackOutput, "svc-return", "OUT SRT listener :34003"},
		{ret, LoopbackInput, "svc-news", "OUT SRT listener :34003"},
	} {
		g := BuildChecked(c.in)
		if len(g.Loopbacks) != 1 {
			t.Fatalf("%s: loopbacks %+v", c.in.ServiceID, g.Loopbacks)
		}
		lb := g.Loopbacks[0]
		if lb.Side != c.side || lb.Address != "SRT 192.0.2.27:34003" || lb.Output.Label != c.outLabel || len(lb.Services) != 1 || lb.Services[0].ID != c.svc {
			t.Errorf("%s: %+v", c.in.ServiceID, lb)
		}
		if !strings.HasPrefix(lb.Input.Label, "IN SRT caller") {
			t.Errorf("%s: input label %q", c.in.ServiceID, lb.Input.Label)
		}
		base := BuildChecked(withoutLoopbacks(c.in))
		g.Loopbacks = nil
		if !bytes.Equal(encode(t, g), encode(t, base)) {
			t.Errorf("%s: the loopback changed the picture", c.in.ServiceID)
		}
	}
}

// The output end of an HTTP loopback can be a packager: it is a block of the picture, not an output, and the loopback is named on it.
func TestABRLoopbackEndsAtThePackager(t *testing.T) {
	chain, ret := abrLoopbackInputs()
	g := BuildChecked(chain)
	if len(g.Loopbacks) != 1 || g.Loopbacks[0].Side != LoopbackOutput || g.Loopbacks[0].Output.EntityID != "x-pkg" || g.Loopbacks[0].Output.Label != "PKG origin" {
		t.Fatalf("loopbacks of the packager's service %+v", g.Loopbacks)
	}
	blocks := map[string]bool{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, b := range h.Blocks {
				blocks[b.ID] = true
			}
		}
	}
	if !blocks["x-pkg"] {
		t.Fatal("the packager is not a block of the picture")
	}
	r := BuildChecked(ret)
	if len(r.Loopbacks) != 1 || r.Loopbacks[0].Side != LoopbackInput || r.Loopbacks[0].Address != "HTTP https://cdn.example.net/hls/news24.m3u8" {
		t.Fatalf("loopbacks of the pulling service %+v", r.Loopbacks)
	}
}

// No stream ID of an SRT or RIST stream is anywhere in a picture, even when the members carry one and the loopback was found by comparing it.
func TestNoStreamIDInAnyLoopbackOutput(t *testing.T) {
	chain, ret := srtLoopbackInputs()
	for _, in := range []Input{chain, ret} {
		if b := encode(t, BuildChecked(in)); bytes.Contains(b, []byte(secretStreamID)) {
			t.Fatalf("%s: the graph holds the stream ID", in.ServiceID)
		}
	}
	_ = vdcm.KindSource
}

// The goldens are outputs too: no golden of the path, the correlation or the dry run holds a stream ID of the synthetic corpus or fixtures
// (the corpus input does: that is what is compared).
func TestNoStreamIDInAnyGolden(t *testing.T) {
	var files []string
	for _, g := range []string{"testdata/*.golden.json", "../correlation/testdata/corpus/*.golden*.txt", "../../cmd/corrplan/testdata/*.golden"} {
		m, err := filepath.Glob(g)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) < 10 {
		t.Fatalf("only %d golden files found", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("sid-secret")) {
			t.Errorf("%s holds a stream ID", f)
		}
	}
}
