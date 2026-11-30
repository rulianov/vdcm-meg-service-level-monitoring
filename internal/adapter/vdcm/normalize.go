package vdcm

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Normalised protocol names (Entity.Protocol).
const (
	ProtoUDP    = "UDP"
	ProtoSRT    = "SRT"
	ProtoRIST   = "RIST"
	ProtoZixi   = "ZIXI"
	ProtoRTMP   = "RTMP"
	ProtoHLS    = "HLS"
	ProtoDASH   = "DASH"
	ProtoHTTP   = "HTTP"
	ProtoTSFile = "TSFILE"
	ProtoASI    = "ASI"
	ProtoSDI    = "SDI"
)

// ABR2TS source protocols (abr2tsSettings.protocol).
const (
	abrProtoABR        = "ABR"
	abrProtoRTMPPull   = "RTMP_PULL"
	abrProtoRTMPAccept = "RTMP_ACCEPT"
	abrProtoTSOverHTTP = "TS_OVER_HTTP"
)

// sourceProtocol normalises a source's transport. ABR2TS covers HLS/DASH
// pulls, RTMP and TS over HTTP, told apart by abr2tsSettings.protocol and, for
// ABR, by the manifest extension (default HLS). Unknown input types keep their
// own name in upper case.
func sourceProtocol(inputType, abrProtocol, abrURL string) string {
	t := strings.ToUpper(strings.TrimSpace(inputType))
	switch t {
	case "XGRESS":
		return ProtoUDP
	case "SRT", "RIST", "ZIXI", "ASI", "SDI":
		return t
	case "TSFILE":
		return ProtoTSFile
	case "ABR2TS":
		return abr2tsProtocol(abrProtocol, abrURL)
	default:
		return t
	}
}

func abr2tsProtocol(protocol, rawURL string) string {
	switch strings.ToUpper(strings.TrimSpace(protocol)) {
	case abrProtoTSOverHTTP:
		return ProtoHTTP
	case abrProtoRTMPPull, abrProtoRTMPAccept:
		return ProtoRTMP
	default: // ABR, or a value added later
		if strings.EqualFold(path.Ext(urlPathOf(rawURL)), ".mpd") {
			return ProtoDASH
		}
		return ProtoHLS
	}
}

// urlPathOf returns the path of a raw URL (no normalisation).
func urlPathOf(raw string) string {
	if norm, ok := normalizeURL(raw); ok {
		return urlPath(norm)
	}
	return ""
}

// outputProtocol normalises an output TS transport.
func outputProtocol(outputType string) string {
	t := strings.ToUpper(strings.TrimSpace(outputType))
	if t == "XGRESS" {
		return ProtoUDP
	}
	return t // SRT, RIST, ZIXI, RTMP, HTTP, ASI, DEPI and values added later
}

// decodeOutputProtocol normalises a decode output type.
func decodeOutputProtocol(outputType string) string {
	switch strings.ToUpper(strings.TrimSpace(outputType)) {
	case "SDI_2110":
		return "ST2110"
	case "SDI_2022_6":
		return "ST2022-6"
	default:
		return strings.ToUpper(strings.TrimSpace(outputType))
	}
}

// formatProtocol normalises a packager format type.
func formatProtocol(t string) string {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "DASH_ISO":
		return ProtoDASH
	case "HLS", "HLS_MP4":
		return ProtoHLS
	default:
		return strings.ToUpper(strings.TrimSpace(t))
	}
}

// localSourceType reports whether a source type has an internal targetUdp
// instead of a network address: its metric TS label is ":<targetUdp>".
func localSourceType(inputType string) bool {
	switch strings.ToUpper(strings.TrimSpace(inputType)) {
	case "ABR2TS", "ZIXI", "TSFILE", "SRT", "RIST", "ISDB-T", "ATSC1", "ATSC3", "DVB-T":
		return true
	}
	return false
}

// OriginOnlySource reports whether a source type is fed by something that is not another monitored device's output: a TS file
// the device plays, or a tuner (an antenna). Such an input is always the origin of a path: no output of another vDCM can be its
// upstream, whatever labels they share. ASI and SDI are not listed: a cable can join the ASI output of one device to the ASI input
// of another. protocol is Entity.Protocol (the normalised name), inputType the REST input type; either may be empty.
func OriginOnlySource(protocol, inputType string) bool {
	for _, t := range []string{protocol, inputType} {
		switch strings.ToUpper(strings.TrimSpace(t)) {
		case "TSFILE", "ISDB-T", "ATSC1", "ATSC3", "DVB-T":
			return true
		}
	}
	return false
}

// localOutputType reports whether an output TS type uses an internal
// 26000-26999 port (SRT, RTMP, Zixi, RIST).
func localOutputType(outputType string) bool {
	switch strings.ToUpper(strings.TrimSpace(outputType)) {
	case "SRT", "RTMP", "ZIXI", "RIST":
		return true
	}
	return false
}

// metricTSLabel renders the Prometheus TS label of a stream: "<ip>:<port>" for
// IP streams, ":<port>" for local ones. An empty string means the label is
// not known (no port).
func metricTSLabel(local bool, ip string, port int) string {
	if port <= 0 {
		return ""
	}
	if local {
		return ":" + strconv.Itoa(port)
	}
	if strings.TrimSpace(ip) == "" {
		ip = "0.0.0.0"
	}
	return hostPort(ip, port)
}

// profileMetricIDs renders the profile_id label forms seen in the packager
// metrics ("1280x720p29.97002997002997fps@3000kbps" and the same with the
// frame rate truncated to an integer). Only progressive rates were observed.
func profileMetricIDs(h, v int, frameRate string, kbps int) []string {
	fr := strings.TrimSpace(strings.ReplaceAll(frameRate, ",", "."))
	scan := "p"
	if strings.HasPrefix(fr, "i") {
		scan, fr = "i", fr[1:]
	}
	f, err := strconv.ParseFloat(fr, 64)
	if err != nil || h <= 0 || v <= 0 || f <= 0 {
		return nil
	}
	exact := f
	for _, ntsc := range []struct{ shown, num float64 }{{23.98, 24000}, {29.97, 30000}, {47.95, 48000}, {59.94, 60000}, {119.88, 120000}} {
		if fr == strconv.FormatFloat(ntsc.shown, 'f', -1, 64) {
			exact = ntsc.num / 1001
		}
	}
	base := fmt.Sprintf("%dx%d%s", h, v, scan)
	tail := "fps@" + strconv.Itoa(kbps) + "kbps"
	out := []string{base + strconv.FormatFloat(exact, 'f', -1, 64) + tail}
	if trunc := strconv.Itoa(int(exact)); trunc != strconv.FormatFloat(exact, 'f', -1, 64) {
		out = append(out, base+trunc+tail)
	}
	return out
}

// hostLabel is a short human label for URLs: host and path (the query values masked, see displayURL).
func hostLabel(raw string) string {
	if norm, ok := normalizeURL(raw); ok {
		norm = maskQuery(norm)
		if i := strings.Index(norm, "://"); i >= 0 {
			return norm[i+3:]
		}
		return norm
	}
	return displayURL(raw)
}

// maskedValue replaces every query value of a URL shown to people.
const maskedValue = "***"

// displayURL is a URL in the form that is safe to keep in an attribute, a leg name and a screen: normalised as for the url
// keys (lower-case scheme and host, no default port, no trailing slash), with no user information, no fragment and every
// query value masked, the keys kept ("http://h/x.ts?token=***&sig=***"). Signed CDN URLs carry their secret in the query,
// and a path is kept as it is (a secret in the path cannot be told from the rest). A part of the query with no "=" is a
// bare value and is masked too. A string that is not an absolute URL is cut at its fragment, loses what looks like user
// information and has its query masked the same way; it is never returned as it came.
func displayURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if norm, ok := normalizeURL(raw); ok {
		return maskQuery(norm)
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	rest, scheme := raw, ""
	if i := strings.Index(rest, "://"); i >= 0 {
		scheme, rest = rest[:i+3], rest[i+3:]
	}
	query := ""
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest, query = rest[:i], rest[i+1:]
		query = "?" + maskQueryValues(query)
		if query == "?" {
			query = ""
		}
	}
	authority := rest
	if i := strings.IndexAny(rest, "/\\"); i >= 0 {
		authority = rest[:i]
	}
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		rest = rest[i+1:]
	}
	return scheme + rest + query
}

// maskQuery masks the query of an already normalised URL.
func maskQuery(norm string) string {
	i := strings.IndexByte(norm, '?')
	if i < 0 {
		return norm
	}
	q := maskQueryValues(norm[i+1:])
	if q == "" {
		return norm[:i]
	}
	return norm[:i+1] + q
}

// maskQueryValues keeps the keys of a raw query and masks the values: "a=1&b=2&c" is "a=***&b=***&***".
func maskQueryValues(q string) string {
	if q == "" {
		return ""
	}
	parts := strings.Split(q, "&")
	out := parts[:0]
	for _, p := range parts {
		if p == "" {
			continue
		}
		if k, _, ok := strings.Cut(p, "="); ok {
			out = append(out, k+"="+maskedValue)
		} else {
			out = append(out, maskedValue)
		}
	}
	return strings.Join(out, "&")
}

// attrSet stores v under k unless it is the zero value of its kind.
func attrSet(m map[string]any, k string, v any) {
	switch t := v.(type) {
	case string:
		if t == "" {
			return
		}
	case []string:
		if len(t) == 0 {
			return
		}
	case nil:
		return
	}
	m[k] = v
}

func optInt(n *num) *int64 {
	if n == nil {
		return nil
	}
	v := n.int64()
	return &v
}

func boolPtr(b bool) *bool { return &b }

// activeFromState maps an activeState string to the tri-state of Edge.Active.
func activeFromState(s string) *bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active":
		return boolPtr(true)
	case "inactive":
		return boolPtr(false)
	}
	return nil
}
