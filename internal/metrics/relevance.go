package metrics

import (
	"slices"
	"strings"
)

// Relevance says which sections of the Metrics tab make sense for a block, by what the block IS (its kind and
// protocol), not by whether the store has samples: every vDCM exports the RTP/FEC families for every input TS
// (all zeros on an ABR2TS, SRT or file input), so data cannot tell an RTP/FEC input from any other. A section
// that names transports in `requires` (panels.yaml) is relevant to a block whose transport is one of them; a
// section without `requires` is generic and relevant to every block of its kinds. A block of unknown transport
// is relevant to generic sections only.

// Transport tags (see TransportOf).
const (
	TransportSRT      = "srt"
	TransportRIST     = "rist"
	TransportZixi     = "zixi"
	TransportRTMP     = "rtmp"
	TransportUDP      = "udp" // UDP and RTP, the transports that can carry RTP/FEC
	TransportABR2TS   = "abr2ts"
	TransportHTTP     = "http" // an output over HTTP
	TransportASI      = "asi"
	TransportTSFile   = "tsfile"
	TransportSMPTE22  = "smpte2022"
	TransportSMPTE211 = "smpte2110"
)

var transportTags = map[string]bool{
	TransportSRT: true, TransportRIST: true, TransportZixi: true, TransportRTMP: true, TransportUDP: true,
	TransportABR2TS: true, TransportHTTP: true, TransportASI: true, TransportTSFile: true,
	TransportSMPTE22: true, TransportSMPTE211: true,
}

// TransportOf names the transport of a block from its protocol ("" when it cannot be told). HTTP is ABR2TS on an
// input (the vDCM pulls an ABR stream and converts it to TS) and plain HTTP on an output.
func TransportOf(e Entity) string {
	p := strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "", "/", "").Replace(e.Protocol))
	switch {
	case p == "":
		return ""
	case strings.Contains(p, "2022"):
		return TransportSMPTE22
	case strings.Contains(p, "2110"):
		return TransportSMPTE211
	case p == "srt":
		return TransportSRT
	case p == "rist":
		return TransportRIST
	case p == "zixi":
		return TransportZixi
	case p == "rtmp":
		return TransportRTMP
	case p == "udp" || p == "rtp":
		return TransportUDP
	case p == "asi":
		return TransportASI
	case p == "tsfile" || p == "file":
		return TransportTSFile
	case p == "abr2ts" || p == "hls" || p == "dash" || p == "tsoverhttp":
		return TransportABR2TS
	case p == "http" || p == "https":
		if e.Kind == "source" {
			return TransportABR2TS
		}
		return TransportHTTP
	}
	return ""
}

// RelevantTo reports whether the section makes sense for a block of the given transport.
func (s *Section) RelevantTo(transport string) bool {
	return len(s.Requires) == 0 || (transport != "" && slices.Contains(s.Requires, transport))
}

// RelevantForKind returns, in section and panel order, the panels of the sections that apply to a block of this
// kind and make sense for its transport.
func (p *PanelSet) RelevantForKind(kind, transport string) []*Panel {
	var out []*Panel
	for i := range p.Sections {
		s := &p.Sections[i]
		if s.Scope == "entity" && slices.Contains(s.Kinds, kind) && s.RelevantTo(transport) {
			out = append(out, p.bySc[s.ID]...)
		}
	}
	return out
}
