package vdcm

import (
	"strings"

	"vdcm-monitor/internal/netendpoint"
)

// The real network endpoint of an SRT, RIST or Zixi stream (docs/DESIGN_STREAM_ENDPOINTS.md): attrs.netEndpoint and the
// flat attrs.netAddress. They are written from the same settings the correlation keys read, and from nothing else: a
// stream ID, a passphrase, a user name or a stream key is never read here. metricTS, mode, receptionPort and the other
// attributes are untouched.

// listenerFollowsTSInterface is the one assumption of the endpoint: a listener output whose target names no interface
// (a RIST output has none, and neither has a loop-through SRT TS) listens on the address of the interface of its output
// TS, as the correlation keys have always assumed (build_outputs.go, listenIface). Nothing in the REST data says it. If
// `ss -lun` on a lab device shows such a listener on 0.0.0.0, set this to false: the endpoint then shows no bind for it
// (docs/DESIGN_STREAM_ENDPOINTS.md section 9).
const listenerFollowsTSInterface = true

// primaryOf is the interface lookup of the device for netendpoint.Build, nil when the device's interface table is not
// known (then a listener on a named interface shows the name, not an address).
func (b *builder) primaryOf() func(string, int) string {
	if len(b.ifs) == 0 {
		return nil
	}
	return b.ifs.Primary
}

// peerLegFacts turns the endpoint of the correlation keys into the facts of one leg.
func (b *builder) peerLegFacts(ep peerEndpoint, protocol string) netendpoint.Facts {
	return netendpoint.Facts{Protocol: protocol, Dir: netDir(ep.Dir), Mode: ep.Mode, Host: ep.RemoteHost, RemotePort: ep.RemotePort,
		LocalPort: ep.LocalPort, Overrule: ep.IPOverrule, Iface: ep.Interface, VLAN: ep.VLAN, Primary: b.primaryOf()}
}

func netDir(d Direction) netendpoint.Dir {
	if d == DirOut {
		return netendpoint.Out
	}
	return netendpoint.In
}

// setNetEndpoint stores the endpoint of the main leg, and of the backup leg when there is one that is valid. A main leg
// that is not valid stores nothing (a backup alone is not an endpoint of the stream). profile is the RIST profile.
func (b *builder) setNetEndpoint(e *Entity, main netendpoint.Facts, backup *netendpoint.Facts, profile string) {
	leg, ok := netendpoint.Build(main)
	if !ok {
		return
	}
	st := netendpoint.Stored{Leg: leg, Profile: netendpoint.Profile(profile)}
	if !strings.EqualFold(main.Protocol, "RIST") {
		st.Profile = ""
	}
	if backup != nil {
		if bl, ok := netendpoint.Build(*backup); ok {
			st.Backup = &bl
		}
	}
	netendpoint.Set(e.Attrs, st)
}
