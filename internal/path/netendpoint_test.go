package path

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// netProtocol says whether the member is a stream end that gets an endpoint.
func netProtocol(m Member) bool {
	switch m.Protocol {
	case "SRT", "RIST", "ZIXI":
		return m.Kind == vdcm.KindSource || m.Kind == vdcm.KindOutputTS || m.Kind == vdcm.KindOutputLTTS
	}
	return false
}

// withEndpoints gives every SRT, RIST and Zixi source and output of the input a listener endpoint, unless it has one.
func withEndpoints(in Input) Input {
	for _, ms := range [][]Member{in.Members, in.Outside} {
		for i := range ms {
			m := &ms[i]
			if !netProtocol(*m) {
				continue
			}
			if m.Attrs == nil {
				m.Attrs = map[string]any{}
			}
			if _, ok := m.Attrs["netEndpoint"]; !ok {
				m.Attrs["netEndpoint"] = map[string]any{"mode": "listener", "port": float64(34004)}
				m.Attrs["netAddress"] = ":34004"
			}
		}
	}
	return in
}

// withoutEndpoints is the input as it was before the feature: no member has the attributes.
func withoutEndpoints(in Input) Input {
	for _, ms := range [][]Member{in.Members, in.Outside} {
		for i := range ms {
			delete(ms[i].Attrs, "netEndpoint")
			delete(ms[i].Attrs, "netAddress")
		}
	}
	return in
}

// stripEndpoints removes every "endpoint" member of the JSON of a graph.
func stripEndpoints(t *testing.T, g Graph) any {
	t.Helper()
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			delete(x, "endpoint")
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	return v
}

// The endpoint is beside the label, never in it: with endpoints on every SRT, RIST and Zixi end of every golden scenario,
// the graph is the same graph except for the "endpoint" fields, so every label, block, edge and group is what the goldens
// say. The topology hash moves exactly for the scenarios that draw such an end.
func TestEndpointsLeaveEveryLabelAlone(t *testing.T) {
	var moved []string
	for name, mk := range scenarios() {
		without := Build(withoutEndpoints(mk()))
		with := Build(withEndpoints(mk()))
		if !reflect.DeepEqual(stripEndpoints(t, with), stripEndpoints(t, without)) {
			t.Errorf("%s: an endpoint changed more than the endpoint field\n%s\nvs\n%s", name, encode(t, with), encode(t, without))
		}
		drawn := strings.Contains(string(encode(t, with)), `"endpoint"`)
		hw, err := TopologyHash(with)
		if err != nil {
			t.Fatal(err)
		}
		hwo, _ := TopologyHash(without)
		if (hw != hwo) != drawn {
			t.Errorf("%s: endpoint drawn %v but the topology hash moved %v", name, drawn, hw != hwo)
		}
		if drawn {
			moved = append(moved, name)
		}
	}
	// The scenarios with an SRT end that is a node of the graph.
	for _, want := range []string{"chain", "pair", "net_endpoint", "single_device"} {
		found := false
		for _, m := range moved {
			found = found || m == want
		}
		if !found {
			t.Errorf("%s draws no endpoint: moved = %v", want, moved)
		}
	}
	if len(moved) == len(scenarios()) {
		t.Errorf("every scenario moved: the set is not pinned to the ones with an SRT, RIST or Zixi end: %v", moved)
	}
}

// ref() fills the endpoint for an SRT/RIST member and not for UDP, and a stored attribute that is not valid gives none.
func TestRefCarriesTheEndpoint(t *testing.T) {
	g := Build(scenarioNetEndpoint())
	hops := hopsOf(g)
	in := hops["vDCM-A"].Inputs[0].Entity
	if in.Label != "IN SRT caller :25004" || in.Endpoint == nil || in.Endpoint.Text != "← 192.0.2.16:34001" ||
		in.Endpoint.Detail != "SRT caller: pulls from 192.0.2.16, UDP port 34001." {
		t.Errorf("SRT caller input: %+v", in)
	}
	out := hops["vDCM-C"].Outputs[0].Entity
	if out.Label != "OUT RIST listener :26000" || out.Endpoint == nil || out.Endpoint.Text != "192.0.2.101:34004" || out.Endpoint.Profile != "Main" {
		t.Errorf("RIST listener output: %+v", out)
	}
	for _, e := range []EntityRef{hops["vDCM-A"].Outputs[0].Entity, hops["vDCM-B"].Inputs[0].Entity, hops["vDCM-B"].Outputs[0].Entity, hops["vDCM-C"].Inputs[0].Entity} {
		if e.Endpoint != nil || e.Protocol != "UDP" {
			t.Errorf("UDP end has an endpoint: %+v", e)
		}
	}
	// The JSON omits the field when there is none.
	b, _ := json.Marshal(hops["vDCM-B"].Inputs[0].Entity)
	if strings.Contains(string(b), "endpoint") {
		t.Errorf("UDP entity JSON: %s", b)
	}
	// An attribute that was stored by hand with a host that is not a host gives no endpoint.
	in2 := scenarioNetEndpoint()
	for i := range in2.Members {
		if in2.Members[i].ID == "a-src" {
			in2.Members[i].Attrs["netEndpoint"] = map[string]any{"mode": "caller", "host": "u:p@x/y?token=1", "port": float64(1)}
		}
	}
	if e := hopsOf(Build(in2))["vDCM-A"].Inputs[0].Entity; e.Endpoint != nil || e.Label != "IN SRT caller :25004" {
		t.Errorf("hostile attribute: %+v", e)
	}
	// The values come from the jsonb column: numbers are float64.
	b, _ = json.Marshal(g)
	if !strings.Contains(string(b), `"endpoint":{"mode":"caller","port":34001,"host":"192.0.2.16","text":"← 192.0.2.16:34001"`) {
		t.Errorf("graph JSON: %s", b)
	}
}

// Nothing secret reaches the stored path: a member whose attributes hold the sentinel in the places the settings keep a
// secret still gives a path without it (the path never reads them).
func TestPathNeverCarriesASecret(t *testing.T) {
	const sentinel = "SENTINEL-DO-NOT-SHOW"
	in := scenarioNetEndpoint()
	for i := range in.Members {
		m := &in.Members[i]
		if netProtocol(*m) {
			for _, k := range []string{"streamId", "passphrase", "authPassphrase", "userName", "streamKey", "destinationUrl", "url"} {
				m.Attrs[k] = sentinel
			}
		}
	}
	if b, _ := json.Marshal(Build(in)); strings.Contains(string(b), sentinel) {
		t.Errorf("the path carries a secret: %s", b)
	}
}
