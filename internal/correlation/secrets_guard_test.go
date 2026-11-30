package correlation

import (
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/hostid"
)

// The owner's rule: the stream ID of an SRT or RIST stream is never shown, nor is a URL token or an RTMP stream key (an internal note that is not part of this repository
// M1 and S3). The correlation compares the raw values; nothing it serialises towards a client carries them. This test puts a sentinel into every
// place a secret can sit and walks every output: the Explain response (trace, links, twins, summary), the identity list, the services.

const secretSentinel = "SENTINEL-SECRET-VALUE"

func TestNoSecretReachesExplainIdentityOrServices(t *testing.T) {
	for name, tc := range map[string]struct {
		opt  tsxOpt
		keys []Key
		attr map[string]any
	}{
		"srt stream id (listener)":          {opt: tsxOpt{}, attr: map[string]any{"streamId": secretSentinel}},
		"srt stream id (caller)":            {opt: tsxOpt{mode: "Caller", host: "203.0.113.5", port: 9000}, attr: map[string]any{"streamId": secretSentinel}},
		"rist stream id":                    {opt: tsxOpt{proto: "RIST", mode: "Caller", host: "203.0.113.5", port: 9000}, attr: map[string]any{"streamId": secretSentinel}},
		"http url with a token":             {opt: tsxOpt{proto: "HTTP", keys: []Key{{Type: "http_ts", Value: "http_ts:http://origin.example/live/x?token=" + secretSentinel, Direction: DirIn}}}},
		"abr url with a token":              {opt: tsxOpt{proto: "ABR", keys: []Key{{Type: "abr_url", Value: "abr_url:https://cdn.example/a.mpd?sig=" + secretSentinel + "#frag", Direction: DirIn}}}},
		"rtmp url ending in the stream key": {opt: tsxOpt{proto: "RTMP", keys: []Key{{Type: "rtmp", Value: "rtmp:ingest.example/app/" + secretSentinel, Direction: DirIn}}}},
		"rtmp bare stream key":              {opt: tsxOpt{proto: "RTMP", keys: []Key{{Type: "rtmp", Value: "rtmp:" + secretSentinel, Direction: DirIn, Attrs: map[string]string{"form": "stream_key"}}}}},
		"zixi stream name":                  {opt: tsxOpt{proto: "ZIXI", keys: []Key{{Type: "zixi", Value: "zixi:bc.example:2077/" + secretSentinel, Direction: DirIn}, {Type: "zixi", Value: "zixi:" + secretSentinel, Direction: DirIn}}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
			var srcs []string
			for _, d := range []string{"a", "b"} {
				opt := tc.opt
				src, _, _ := s.tsx(d, "TSX", opt)
				for k, v := range tc.attr {
					s.byID(src).Attrs[k] = v
				}
				srcs = append(srcs, src)
			}
			// An output on the same device that names a URL with a token in its entity name and its keys.
			s.add("a", "output_ts", "http://origin.example/live/x?token="+secretSentinel, nil, Key{Type: "http_ts", Value: "http_ts:http://origin.example/live/x?token=" + secretSentinel, Direction: DirOut})
			for _, model := range []string{"", "groups"} {
				snap := s.snapshot()
				snap.Model = model
				out := Run(snap)
				var rendered []string
				for _, src := range srcs {
					ex, ok := Explain(snap, src)
					if !ok {
						t.Fatal("no explain")
					}
					b, err := json.Marshal(ex)
					if err != nil {
						t.Fatal(err)
					}
					rendered = append(rendered, string(b))
				}
				b, _ := json.Marshal(ServiceIdentities(snap, out))
				rendered = append(rendered, string(b))
				for _, x := range out.Services.Services {
					rendered = append(rendered, x.Name, x.ChannelID, strings.Join(x.Segments, ","))
				}
				for _, l := range out.Links {
					b, _ := json.Marshal(redactedLink(l))
					rendered = append(rendered, string(b))
				}
				for i, r := range rendered {
					if strings.Contains(r, secretSentinel) {
						t.Errorf("model %q, output %d carries a secret: %.400s", model, i, r)
					}
				}
			}
		})
	}
}

// redactedLink is what the review queue and the link list serialise (scanLink redacts the evidence keys).
func redactedLink(l Link) Link {
	for i := range l.Explanation.Evidence {
		l.Explanation.Evidence[i].Key = RedactKey(l.Explanation.Evidence[i].Key)
	}
	return l
}

// The stream ID is compared (two sources of one pair with another stream ID are not twins) and rendered as "(set)".
func TestStreamIDIsComparedAndNeverRendered(t *testing.T) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	var ids []string
	for i, d := range []string{"a", "b"} {
		src, _, _ := s.tsx(d, "TSX", tsxOpt{mode: "Caller", host: "203.0.113.5", port: 9000})
		s.byID(src).Attrs["streamId"] = []string{secretSentinel + "-1", secretSentinel + "-2"}[i]
		ids = append(ids, src)
	}
	snap := s.snapshot()
	if n := len(Run(snap).Services.Services); n != 2 {
		t.Fatalf("different stream IDs are different inputs: %d services", n)
	}
	ex, _ := Explain(snap, ids[0])
	b, _ := json.Marshal(ex)
	if strings.Contains(string(b), secretSentinel) {
		t.Fatalf("explain shows the stream ID: %s", b)
	}
	if !strings.Contains(string(b), "caller 203.0.113.5:9000 stream (set)") {
		t.Fatalf("explain says that a stream ID is set: %s", b)
	}
	// The same stream ID joins them.
	s.byID(ids[1]).Attrs["streamId"] = secretSentinel + "-1"
	snap = s.snapshot()
	if n := len(Run(snap).Services.Services); n != 1 {
		t.Fatalf("the same stream ID joins: %d services", n)
	}
}

func TestRedactKeyAndAddress(t *testing.T) {
	for in, want := range map[string]string{
		"http_ts:http://h.example/x?token=S":      "http_ts:http://h.example/x?(hidden)",
		"abr_url:https://c.example/a.mpd?s=1#f":   "abr_url:https://c.example/a.mpd?(hidden)",
		"rtmp:ingest.example/app/KEY":             "rtmp:ingest.example/app/(stream key)",
		"rtmp:KEY":                                "rtmp:(stream key)",
		"rtmp:ingest.example:1935":                "rtmp:ingest.example:1935",
		"zixi:bc.example:2077/NAME":               "zixi:bc.example:2077/(stream key)",
		"zixi:NAME":                               "zixi:(stream key)",
		"udp:233.1.1.1:5000":                      "udp:233.1.1.1:5000",
		"srt:192.0.2.71:10000":                    "srt:192.0.2.71:10000",
		"channel_id:oci":                          "channel_id:oci",
		"see http://h.example/x?token=S for more": "see http://h.example/x?(hidden) for more",
	} {
		if got := RedactKey(in); got != want {
			t.Errorf("RedactKey(%q) = %q, want %q", in, got, want)
		}
	}
	if got := RedactAddress("caller 1.2.3.4:5 stream abc"); got != "caller 1.2.3.4:5 stream (set)" {
		t.Errorf("%q", got)
	}
	if got := RedactAddress("rtmp:KEY,http_ts:http://h/x?t=1"); got != "rtmp:(stream key),http_ts:http://h/x?(hidden)" {
		t.Errorf("%q", got)
	}
	if got := RedactAddress("233.1.1.1:5000 from 10.0.0.1"); got != "233.1.1.1:5000 from 10.0.0.1" {
		t.Errorf("%q", got)
	}
	_ = hostid.Text
}
