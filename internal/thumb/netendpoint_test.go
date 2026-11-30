package thumb

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/path"
)

// A position carries the real network endpoint of its entity next to the label; the others carry none.
func TestPositionsCarryTheNetworkEndpoint(t *testing.T) {
	ep := netendpoint.View("source", "SRT", map[string]any{"netEndpoint": map[string]any{"mode": "caller", "host": "192.0.2.16", "port": float64(34001)}})
	g := path.Graph{Stages: []path.Stage{{Index: 1, Hops: []path.Hop{{
		VDCM: path.VDCMRef{ID: "v1", Name: "GW", Reachable: true},
		Inputs: []path.Node{
			{Entity: path.EntityRef{EntityID: "s-srt", VDCMID: "v1", Kind: "source", Label: "IN SRT caller :25005", Protocol: "SRT", Endpoint: ep}},
			{Entity: path.EntityRef{EntityID: "s-udp", VDCMID: "v1", Kind: "source", Label: "IN 233.1.1.1:5000", Protocol: "UDP"}},
		},
	}}}}}
	f := Facts{Members: []path.Member{
		{ID: "s-srt", Kind: vdcm.KindSource, Attrs: map[string]any{"inputType": "SRT", "targetUdp": 25005}},
		{ID: "s-udp", Kind: vdcm.KindSource, Attrs: map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetIp": "233.1.1.1", "targetUdp": 5000}},
	}}
	got := map[string]Position{}
	for _, p := range plan(g, f, map[string]DeviceState{"v1": {Reachable: true}}, true) {
		got[p.ID] = p.Position
	}
	if p := got["s-srt"]; p.Label != "IN SRT caller :25005" || p.Endpoint == nil || p.Endpoint.Text != "← 192.0.2.16:34001" {
		t.Errorf("SRT position: %+v", p)
	}
	if p := got["s-udp"]; p.Endpoint != nil {
		t.Errorf("UDP position: %+v", p)
	}
	if len(got) != 2 {
		t.Errorf("%d positions", len(got))
	}
}
