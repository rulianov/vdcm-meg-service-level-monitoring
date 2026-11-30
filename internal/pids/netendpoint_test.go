package pids

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/netendpoint"
)

// The PID window header: the real endpoint beside the label (which keeps the internal port) for an SRT, RIST or Zixi
// input or output, nothing for the others.
func TestStructureCarriesTheNetworkEndpoint(t *testing.T) {
	r := newRig(t, fastLimits())
	srt := r.ents.ents[idSrc2]
	srt.Protocol, srt.Label = "SRT", "IN SRT caller :25005"
	srt.Endpoint = netendpoint.View("source", "SRT", map[string]any{"netEndpoint": map[string]any{"mode": "caller", "host": "192.0.2.16", "port": float64(34001)}})
	rist := r.ents.ents[idOTS]
	rist.Protocol, rist.Label = "RIST", "OUT RIST listener :26000"
	rist.Endpoint = netendpoint.View("output_ts", "RIST", map[string]any{"netEndpoint": map[string]any{"mode": "listener", "port": float64(34004), "profile": "Main"}})
	r.ents.ents[idSrc2], r.ents.ents[idOTS] = srt, rist
	r.dev.set(func(d *fakeDevice) {
		d.body["pids"] = `{"services": [], "emm_pids": [], "unref_pids": []}`
	})

	s := decode[Structure](t, get(r.mux(), "viewer", pidsURL(idSrc2)))
	if s.Label != "IN SRT caller :25005" || s.Endpoint == nil || s.Endpoint.Text != "← 192.0.2.16:34001" || s.Endpoint.Host != "192.0.2.16" || s.Endpoint.Port != 34001 {
		t.Errorf("source: %q %+v", s.Label, s.Endpoint)
	}
	s = decode[Structure](t, get(r.mux(), "viewer", pidsURL(idOTS)))
	if s.Side != SideOutput || s.Endpoint == nil || s.Endpoint.Text != ":34004" || s.Endpoint.Profile != "Main" ||
		!strings.HasPrefix(s.Endpoint.Detail, "RIST listener: waits for callers on UDP port 34004") {
		t.Errorf("output: %+v", s.Endpoint)
	}
	// A UDP input has none, and the answer does not mention the field.
	rec := get(r.mux(), "viewer", pidsURL(idSrc))
	if s := decode[Structure](t, rec); s.Endpoint != nil || strings.Contains(rec.Body.String(), `"endpoint"`) {
		t.Errorf("UDP: %+v %s", s.Endpoint, rec.Body)
	}
}
