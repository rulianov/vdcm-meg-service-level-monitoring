package thumb

import (
	"fmt"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/path"
)

// Facts are the entities of a service and the edges between them (the rows the
// path builder reads).
type Facts struct {
	Members []path.Member
	Edges   []path.DeviceEdge
}

// DeviceState is what is known about a device when the positions are planned.
type DeviceState struct {
	// Reachable is the monitor's view (the hop's vDCM reference).
	Reachable bool
	// Reason, when set, is why every position of the device is unavailable
	// (no credential, the settings could not be read ...).
	Reason string
	// Settings are the device's thumbnail facts.
	Settings vdcm.ThumbnailSettings
}

// planned is a position with the device request behind it. The request is
// never serialised.
type planned struct {
	Position
	ref vdcm.ThumbnailRef
}

// plan lists the positions of a path. Pure: same input, same output.
//
// Positions are the inputs (sources) and the outputs (output TSs) of every hop
// of every stage; the processing blocks between them have no thumbnail on the
// vDCM. An unsupported position is listed with its reason so the page can say
// why there is no picture.
func plan(g path.Graph, f Facts, devs map[string]DeviceState, enabled bool) []planned {
	byID := map[string]path.Member{}
	for _, m := range f.Members {
		byID[m.ID] = m
	}
	children := map[string][]path.Member{} // contains edges: parent -> children that are members
	for _, e := range f.Edges {
		if e.Kind != vdcm.EdgeContains {
			continue
		}
		if c, ok := byID[e.To]; ok {
			children[e.From] = append(children[e.From], c)
		}
	}
	var out []planned
	seen := map[string]bool{}
	add := func(stage int, hop path.Hop, side string, n path.Node) {
		if seen[n.Entity.EntityID] {
			return
		}
		seen[n.Entity.EntityID] = true
		p := planned{Position: Position{
			ID: n.Entity.EntityID, Stage: stage, Side: side, Leg: hop.Leg, Role: n.Role, Active: n.Active,
			VDCMID: hop.VDCM.ID, VDCMName: hop.VDCM.Name, EntityID: n.Entity.EntityID, Kind: n.Entity.Kind,
			Label: n.Entity.Label, Protocol: n.Entity.Protocol, Endpoint: n.Entity.Endpoint, Health: n.Health, Scope: ScopeStream,
		}}
		m, known := byID[n.Entity.EntityID]
		dev := devs[hop.VDCM.ID]
		ref, sid, reason := address(side, n.Entity.Kind, m, known, dev.Settings, childServiceID(side, children[n.Entity.EntityID]))
		// A stream type the device cannot photograph stays "unsupported" whatever the device is doing.
		switch {
		case !enabled:
			reason = ReasonDisabled
		case reason == ReasonUnsupportedKind:
		case !hop.VDCM.Reachable || !dev.Reachable:
			reason = ReasonDeviceUnreachable
		case dev.Reason != "":
			reason = dev.Reason
		case dev.Settings.Known && !dev.Settings.Enabled:
			reason = ReasonDeviceDisabled
		}
		if reason == "" {
			p.Supported, p.ref = true, ref
			if sid > 0 {
				p.Scope = ScopeService
			}
		} else {
			p.Reason, p.ReasonText = reason, ReasonText(reason)
		}
		out = append(out, p)
	}
	for _, stg := range g.Stages {
		for _, hop := range stg.Hops {
			for _, n := range hop.Inputs {
				add(stg.Index, hop, SideInput, n)
			}
			for _, n := range hop.Outputs {
				add(stg.Index, hop, SideOutput, n)
			}
		}
	}
	return out
}

// childServiceID returns the service ID of the one input service (or output
// service) of the monitored service that sits under the source (or output TS):
// with it the picture is that service's, not the first program of the TS.
// With none or several it returns 0 and the picture is that of the whole TS.
func childServiceID(side string, kids []path.Member) int {
	want, attr := vdcm.KindInputService, "serviceId"
	if side == SideOutput {
		want, attr = vdcm.KindOutputService, "sid"
	}
	sid, n := 0, 0
	for _, k := range kids {
		if k.Kind != want {
			continue
		}
		n++
		sid = attrInt(k.Attrs, attr)
	}
	if n != 1 {
		return 0
	}
	return sid
}

// address builds the device request for an entity of the path, or the reason it
// cannot be built. The rules are those of the vDCM API documentation,
// "Thumbnails": the data port and the target IP and UDP port for Xgress
// streams; data-interface Local, ip 0.0.0.0 and the target UDP port for the
// streams that do not arrive on a data port; the interface name for ASI.
func address(side, kind string, m path.Member, known bool, set vdcm.ThumbnailSettings, sid int) (vdcm.ThumbnailRef, int, string) {
	if !known {
		return vdcm.ThumbnailRef{}, 0, ReasonNoAddress
	}
	switch {
	case side == SideInput && kind == string(vdcm.KindSource):
		ref, reason := sourceRef(m, set)
		ref.SID = sid
		return ref, sid, reason
	case side == SideOutput && kind == string(vdcm.KindOutputTS):
		ref, reason := outputRef(m)
		ref.SID = sid
		return ref, sid, reason
	}
	return vdcm.ThumbnailRef{}, 0, ReasonUnsupportedKind
}

// localInputs are the source types the vDCM documents with data-interface Local.
var localInputs = map[string]bool{
	"TSFILE": true, "RTMP": true, "ABR2TS": true, "TSOHTTP": true, "ZIXI": true, "SRT": true, "RIST": true,
	"ISDB-T": true, "ATSC1": true, "ATSC3": true,
}

func sourceRef(m path.Member, set vdcm.ThumbnailSettings) (vdcm.ThumbnailRef, string) {
	typ := strings.ToUpper(attrStr(m.Attrs, "inputType"))
	ref := vdcm.ThumbnailRef{Stage: vdcm.ThumbInput}
	switch {
	case typ == "XGRESS":
		ref.Interface = attrStr(m.Attrs, "interface")
		ref.IP = orNoIP(attrStr(m.Attrs, "targetIp"))
		ref.UDP = attrInt(m.Attrs, "targetUdp")
		ref.VLAN = attrInt(m.Attrs, "vlanId")
		if set.SourceIPMode() {
			ref.SourceIP = firstOf(attrStr(m.Attrs, "sender"))
		}
		if ref.Interface == "" || ref.UDP <= 0 {
			return ref, ReasonNoAddress
		}
	case typ == "ASI":
		ref.Interface, ref.IP = vdcm.ThumbLocal, vdcm.ThumbNoIP
		ref.InterfaceName = attrStr(m.Attrs, "interface")
		if ref.InterfaceName == "" {
			return ref, ReasonNoAddress
		}
	case localInputs[typ]:
		ref.Interface, ref.IP = vdcm.ThumbLocal, vdcm.ThumbNoIP
		ref.UDP = attrInt(m.Attrs, "targetUdp")
		if ref.UDP <= 0 {
			return ref, ReasonNoAddress
		}
	default:
		// DVB-S2 is documented as not supported; other input types are not documented at all.
		return ref, ReasonUnsupportedKind
	}
	return ref, ""
}

// localOutputs are the output types the vDCM documents with data-interface Local.
var localOutputs = map[string]bool{"SRT": true, "RTMP": true, "ZIXI": true, "RIST": true}

func outputRef(m path.Member) (vdcm.ThumbnailRef, string) {
	typ := strings.ToUpper(attrStr(m.Attrs, "outputType"))
	ref := vdcm.ThumbnailRef{Stage: vdcm.ThumbOutput}
	switch {
	case typ == "XGRESS":
		ref.Interface = attrStr(m.Attrs, "interface")
		ref.IP = orNoIP(attrStr(m.Attrs, "targetIp"))
		ref.UDP = attrInt(m.Attrs, "targetUdp")
		ref.VLAN = attrInt(m.Attrs, "vlanId")
		if ref.Interface == "" || ref.UDP <= 0 {
			return ref, ReasonNoAddress
		}
	case typ == "ASI":
		ref.Interface, ref.IP = vdcm.ThumbLocal, vdcm.ThumbNoIP
		ref.InterfaceName = attrStr(m.Attrs, "interface")
		if ref.InterfaceName == "" {
			return ref, ReasonNoAddress
		}
	case localOutputs[typ]:
		ref.Interface, ref.IP = vdcm.ThumbLocal, vdcm.ThumbNoIP
		ref.UDP = attrInt(m.Attrs, "targetUdp")
		if ref.UDP <= 0 {
			return ref, ReasonNoAddress
		}
	default:
		// TS over HTTP and DEPI (which needs a session ID) have none; other types are not documented.
		return ref, ReasonUnsupportedKind
	}
	return ref, ""
}

func orNoIP(s string) string {
	if s == "" {
		return vdcm.ThumbNoIP
	}
	return s
}

func firstOf(list string) string {
	if i := strings.IndexByte(list, ','); i >= 0 {
		list = list[:i]
	}
	return strings.TrimSpace(list)
}

func attrStr(a map[string]any, k string) string {
	if v, ok := a[k].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// attrInt reads a number the way it comes back from JSONB (float64) or from a
// builder (int, int64).
func attrInt(a map[string]any, k string) int {
	switch v := a[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return 0
}
