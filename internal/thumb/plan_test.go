package thumb

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/path"
)

func src(attrs map[string]any) path.Member {
	return path.Member{ID: "s", Kind: vdcm.KindSource, Attrs: attrs}
}

func TestSourceAddressRules(t *testing.T) {
	cases := []struct {
		name   string
		attrs  map[string]any
		set    vdcm.ThumbnailSettings
		query  string
		reason string
	}{
		{"xgress multicast", map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetIp": "233.1.1.1", "targetUdp": 5000},
			vdcm.ThumbnailSettings{}, "stage=input&data-interface=Data1&ip=233.1.1.1&udp=5000&runtime=true", ""},
		{"xgress unicast has ip 0.0.0.0", map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetUdp": 5000},
			vdcm.ThumbnailSettings{}, "stage=input&data-interface=Data1&ip=0.0.0.0&udp=5000&runtime=true", ""},
		{"xgress with vlan and source ip", map[string]any{"inputType": "xgress", "interface": "Data1", "targetIp": "233.1.1.1", "targetUdp": 5000, "vlanId": 20, "sender": "10.1.1.1, 10.1.1.2"},
			vdcm.ThumbnailSettings{IPStreamMode: "SourceIP_IP_UDP"}, "stage=input&data-interface=Data1&ip=233.1.1.1&udp=5000&vlanId=20&sourceIp=10.1.1.1&runtime=true", ""},
		{"xgress without port", map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetIp": "233.1.1.1"}, vdcm.ThumbnailSettings{}, "", ReasonNoAddress},
		{"srt is local", map[string]any{"inputType": "SRT", "targetUdp": 26000}, vdcm.ThumbnailSettings{}, "stage=input&data-interface=Local&ip=0.0.0.0&udp=26000&runtime=true", ""},
		{"ts file is local", map[string]any{"inputType": "TSFILE", "targetUdp": float64(25000)}, vdcm.ThumbnailSettings{}, "stage=input&data-interface=Local&ip=0.0.0.0&udp=25000&runtime=true", ""},
		{"asi uses the interface name", map[string]any{"inputType": "ASI", "interface": "ASI1"}, vdcm.ThumbnailSettings{}, "stage=input&data-interface=Local&interface-name=ASI1&ip=0.0.0.0&runtime=true", ""},
		{"dvb-s2 is documented as unsupported", map[string]any{"inputType": "DVB-S2", "targetUdp": 1}, vdcm.ThumbnailSettings{}, "", ReasonUnsupportedKind},
		{"undocumented type", map[string]any{"inputType": "NDI", "targetUdp": 1}, vdcm.ThumbnailSettings{}, "", ReasonUnsupportedKind},
		{"no type", map[string]any{}, vdcm.ThumbnailSettings{}, "", ReasonUnsupportedKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, reason := sourceRef(src(tc.attrs), tc.set)
			if reason != tc.reason {
				t.Fatalf("reason %q, want %q", reason, tc.reason)
			}
			if tc.reason == "" && ref.Query() != tc.query {
				t.Errorf("query %q\n want %q", ref.Query(), tc.query)
			}
		})
	}
}

func TestOutputAddressRules(t *testing.T) {
	cases := []struct {
		name   string
		attrs  map[string]any
		query  string
		reason string
	}{
		{"xgress", map[string]any{"outputType": "XGRESS", "interface": "Data2", "targetIp": "234.1.1.1", "targetUdp": 6000},
			"stage=output&data-interface=Data2&ip=234.1.1.1&udp=6000&runtime=true", ""},
		{"srt is local", map[string]any{"outputType": "SRT", "targetUdp": 6001}, "stage=output&data-interface=Local&ip=0.0.0.0&udp=6001&runtime=true", ""},
		{"asi", map[string]any{"outputType": "ASI", "interface": "ASI2"}, "stage=output&data-interface=Local&interface-name=ASI2&ip=0.0.0.0&runtime=true", ""},
		{"http has none", map[string]any{"outputType": "HTTP"}, "", ReasonUnsupportedKind},
		{"depi needs a session id", map[string]any{"outputType": "DEPI"}, "", ReasonUnsupportedKind},
		{"srt without port", map[string]any{"outputType": "SRT"}, "", ReasonNoAddress},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, reason := outputRef(path.Member{Attrs: tc.attrs})
			if reason != tc.reason {
				t.Fatalf("reason %q, want %q", reason, tc.reason)
			}
			if tc.reason == "" && ref.Query() != tc.query {
				t.Errorf("query %q\n want %q", ref.Query(), tc.query)
			}
		})
	}
}

func TestServiceScopeNeedsExactlyOneServiceUnderTheStream(t *testing.T) {
	is := func(id string, sid int) path.Member {
		return path.Member{ID: id, Kind: vdcm.KindInputService, Attrs: map[string]any{"serviceId": sid}}
	}
	if got := childServiceID(SideInput, []path.Member{is("a", 3)}); got != 3 {
		t.Errorf("one service: %d", got)
	}
	if got := childServiceID(SideInput, []path.Member{is("a", 3), is("b", 4)}); got != 0 {
		t.Errorf("two services of the monitored service share the TS: %d", got)
	}
	if got := childServiceID(SideInput, nil); got != 0 {
		t.Errorf("none: %d", got)
	}
	os := path.Member{ID: "o", Kind: vdcm.KindOutputService, Attrs: map[string]any{"sid": 9}}
	if got := childServiceID(SideOutput, []path.Member{os}); got != 9 {
		t.Errorf("output service: %d", got)
	}
	if got := childServiceID(SideOutput, []path.Member{is("a", 3)}); got != 0 {
		t.Errorf("an input service is not an output service: %d", got)
	}
}

func TestPlanIsDeterministicAndSkipsBlocks(t *testing.T) {
	st, f := labPath()
	devs := map[string]DeviceState{devA: {Reachable: true}, devB: {Reachable: true}}
	a := plan(st.Graph, f, devs, true)
	b := plan(st.Graph, f, devs, true)
	if len(a) != 6 || len(a) != len(b) {
		t.Fatalf("%d positions", len(a))
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].ref != b[i].ref {
			t.Errorf("position %d differs", i)
		}
		if a[i].ID == "blk" {
			t.Error("a processing block has no thumbnail and must not be listed")
		}
	}
}
