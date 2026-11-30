package vdcm

import (
	"net"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/hostid"
)

// Correlation keys (docs/ARCHITECTURE.md section 7.2). Everything in this file
// is a pure function of its arguments: no I/O, no clock, no global state. The
// builders call these with values already read from the payloads, so each
// rule can be tested on its own.

// ---- small helpers ------------------------------------------------------

// foldChannelID is the normalisation of a channel ID: trimmed and case-folded.
func foldChannelID(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// canonHost lower-cases a host name and writes an IP address in its canonical
// form so that "233.31.1.011" style variants compare equal.
func canonHost(h string) string { return hostid.Text(h) }

// isUnsetAddr reports whether an address means "none": empty, 0.0.0.0 or ::.
func isUnsetAddr(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	ip, err := netip.ParseAddr(strings.Trim(s, "[]"))
	return err == nil && ip.IsUnspecified()
}

func isIPAddr(s string) bool {
	_, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(s), "[]"))
	return err == nil
}

func hostPort(host string, port int) string {
	return net.JoinHostPort(canonHost(host), strconv.Itoa(port))
}

// mkKey builds a key; attrs are name/value pairs and empty values are dropped.
func mkKey(t KeyType, value string, dir Direction, attrs ...string) Key {
	k := Key{Type: t, Value: value, Direction: dir}
	for i := 0; i+1 < len(attrs); i += 2 {
		if attrs[i+1] == "" {
			continue
		}
		if k.Attrs == nil {
			k.Attrs = map[string]string{}
		}
		k.Attrs[attrs[i]] = attrs[i+1]
	}
	return k
}

// dedupeKeys removes keys with the same type, value and direction, keeping the
// first and merging attributes the first one lacks.
func dedupeKeys(keys []Key) []Key {
	type id struct {
		t KeyType
		v string
		d Direction
	}
	seen := map[id]int{}
	var out []Key
	for _, k := range keys {
		i, dup := seen[id{k.Type, k.Value, k.Direction}]
		if !dup {
			seen[id{k.Type, k.Value, k.Direction}] = len(out)
			out = append(out, k)
			continue
		}
		for name, v := range k.Attrs {
			if _, has := out[i].Attrs[name]; !has {
				if out[i].Attrs == nil {
					out[i].Attrs = map[string]string{}
				}
				out[i].Attrs[name] = v
			}
		}
	}
	return out
}

// ---- channel_id, sync_id, ts_ident, svc_ident ----------------------------

// channelIDKey returns the channel_id key for a channelId: nil when it is
// empty or in the placeholder set. sid > 0 combines it with the service ID
// ("channel#sid"), which is how the key is scoped for a stream that carries
// more than one service.
func channelIDKey(raw string, placeholders map[string]struct{}, dir Direction, sid int) []Key {
	v := foldChannelID(raw)
	if v == "" {
		return nil
	}
	if _, ph := placeholders[v]; ph {
		return nil
	}
	scope := "stream"
	if sid > 0 {
		v += "#" + strconv.Itoa(sid)
		scope = "service"
	}
	return []Key{mkKey(KeyChannelID, v, dir, "scope", scope)}
}

// syncIDKey returns the sync_id key of an input service: nil when empty.
func syncIDKey(raw string) []Key {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil
	}
	return []Key{mkKey(KeySyncID, v, DirIn)}
}

// undetectedTSID is what vDCM reports for a TSID or ONID it has not detected.
const undetectedTSID = 4294967295

// tsIdentKey returns the ts_ident key "ONID:TSID". Both numbers must be known
// and detected. The key only confirms a match, it never creates one.
func tsIdentKey(onid, tsid *int64, dir Direction) []Key {
	if onid == nil || tsid == nil || *onid < 0 || *tsid < 0 || *onid == undetectedTSID || *tsid == undetectedTSID {
		return nil
	}
	return []Key{mkKey(KeyTSIdent, strconv.FormatInt(*onid, 10)+":"+strconv.FormatInt(*tsid, 10), dir)}
}

// svcIdentKeys returns "sid:<n>" and one "name:<folded>" per distinct name.
func svcIdentKeys(sid int, names []string, dir Direction) []Key {
	var out []Key
	if sid > 0 {
		out = append(out, mkKey(KeySvcIdent, "sid:"+strconv.Itoa(sid), dir))
	}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" {
			out = append(out, mkKey(KeySvcIdent, "name:"+n, dir))
		}
	}
	return dedupeKeys(out)
}

// ---- udp -----------------------------------------------------------------

// udpEndpoint describes an XGRESS source or output TS.
type udpEndpoint struct {
	Interface string
	VLAN      int
	Group     string // targetIp; "" or 0.0.0.0 for a unicast input
	Port      int
	Senders   []string // see udpSender
	Dir       Direction
}

// udpKeys implements the udp row of ARCHITECTURE 7.2. A multicast endpoint has
// one key "udp:<group>:<port>[%<vlan>]". A unicast input (no target group) has
// one key per address of the receiving interface. The sender goes beside the
// key as attribute "sender" (comma separated when the stream names several).
func udpKeys(ep udpEndpoint, ifs InterfaceTable) []Key {
	if ep.Port <= 0 {
		return nil
	}
	sender := strings.Join(ep.Senders, ",")
	suffix := ""
	if ep.VLAN != 0 {
		suffix = "%" + strconv.Itoa(ep.VLAN)
	}
	if !isUnsetAddr(ep.Group) {
		return []Key{mkKey(KeyUDP, "udp:"+hostPort(ep.Group, ep.Port)+suffix, ep.Dir, "sender", sender)}
	}
	if ep.Dir != DirIn {
		return nil
	}
	var out []Key
	for _, ip := range ifs.IPs(ep.Interface, ep.VLAN) {
		out = append(out, mkKey(KeyUDP, "udp:"+hostPort(ip, ep.Port)+suffix, ep.Dir, "sender", sender, "unicast", "true"))
	}
	return out
}

// udpSenders chooses the sender address(es) of an input: sourceIp when it is
// set (vDCM fills it even in IP_UDP mode), otherwise the sourceIps list.
func udpSenders(sourceIP string, sourceIPs []string) []string {
	if !isUnsetAddr(sourceIP) {
		return []string{canonHost(sourceIP)}
	}
	var out []string
	for _, s := range sourceIPs {
		if !isUnsetAddr(s) {
			out = appendUnique(out, canonHost(s))
		}
	}
	sort.Strings(out)
	return out
}

// ---- srt and rist ----------------------------------------------------------

// peerEndpoint describes one side of an SRT or RIST link.
type peerEndpoint struct {
	Type       KeyType // KeySRT or KeyRIST
	Mode       string  // Listener, Caller, Rendezvous; any case
	RemoteHost string  // peer address (caller, rendezvous)
	RemotePort int
	LocalPort  int // receptionPort (listener, rendezvous)
	Interface  string
	VLAN       int
	IPOverrule string // sourceIpOverrule: an address, or "Interface"
	StreamID   string
	Dir        Direction
	Leg        string // "" or "backup"
}

// peerKeys implements the srt and rist rows. A listener is keyed once per
// address of the interface it listens on; a caller by the address it calls.
// Host names are keyed as written (lower-cased) and, when resolve is given,
// also by each address it returns.
func peerKeys(ep peerEndpoint, ifs InterfaceTable, resolve func(string) []string) []Key {
	mode := strings.ToLower(strings.TrimSpace(ep.Mode))
	var out []Key
	if mode == "listener" || mode == "rendezvous" {
		out = append(out, listenerKeys(ep, ifs)...)
	}
	if mode == "caller" || mode == "rendezvous" {
		out = append(out, callerKeys(ep, resolve)...)
	}
	return dedupeKeys(out)
}

func listenerKeys(ep peerEndpoint, ifs InterfaceTable) []Key {
	if ep.LocalPort <= 0 {
		return nil
	}
	ips := ifs.IPs(ep.Interface, ep.VLAN)
	if o := strings.TrimSpace(ep.IPOverrule); o != "" && !strings.EqualFold(o, "interface") && isIPAddr(o) {
		ips = []string{canonHost(o)}
	}
	var out []Key
	for _, ip := range ips {
		out = append(out, mkKey(ep.Type, string(ep.Type)+":"+hostPort(ip, ep.LocalPort), ep.Dir,
			"mode", "listener", "leg", ep.Leg))
	}
	return out
}

func callerKeys(ep peerEndpoint, resolve func(string) []string) []Key {
	if isUnsetAddr(ep.RemoteHost) || ep.RemotePort <= 0 {
		return nil
	}
	hosts := []string{ep.RemoteHost}
	if resolve != nil && !isIPAddr(ep.RemoteHost) {
		hosts = append(hosts, resolve(ep.RemoteHost)...)
	}
	var out []Key
	for _, h := range hosts {
		out = append(out, mkKey(ep.Type, string(ep.Type)+":"+hostPort(h, ep.RemotePort), ep.Dir,
			"mode", "caller", "streamId", strings.TrimSpace(ep.StreamID), "leg", ep.Leg))
	}
	return out
}

// ---- zixi ------------------------------------------------------------------

// zixiKeys returns "zixi:<streamName>" and, when the broadcaster address is
// known, "zixi:<host>:<port>/<streamName>".
func zixiKeys(streamName, host string, port int, dir Direction) []Key {
	name := strings.TrimSpace(streamName)
	if name == "" {
		return nil
	}
	out := []Key{mkKey(KeyZixi, "zixi:"+name, dir)}
	if !isUnsetAddr(host) && port > 0 {
		out = append(out, mkKey(KeyZixi, "zixi:"+hostPort(host, port)+"/"+name, dir))
	}
	return out
}

// ---- urls: rtmp, http_ts, abr_url -----------------------------------------

// defaultPort is the well-known port of a URL scheme, "" when there is none.
func defaultPort(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https", "rtmps":
		return "443"
	case "rtmp":
		return "1935"
	case "ftp":
		return "21"
	}
	return ""
}

// normalizeURL writes a URL in the form used for url keys: lower-case scheme
// and host, no user information, no default port, no fragment, no trailing
// slash. ok is false when raw is not an absolute URL.
func normalizeURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := canonHost(u.Hostname())
	port := u.Port()
	if port == defaultPort(scheme) {
		port = ""
	}
	hp := host
	if strings.Contains(host, ":") { // IPv6
		hp = "[" + host + "]"
	}
	if port != "" {
		hp += ":" + port
	}
	p := u.EscapedPath()
	if p != "" {
		p = "/" + strings.Trim(path.Clean("/"+p), "/")
		if p == "/" {
			p = ""
		}
	}
	out := scheme + "://" + hp + p
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out, true
}

// urlPath returns the path of a normalised URL ("" when there is none).
func urlPath(norm string) string {
	if i := strings.Index(norm, "://"); i >= 0 {
		norm = norm[i+3:]
	}
	if i := strings.IndexByte(norm, '/'); i >= 0 {
		p := norm[i:]
		if q := strings.IndexByte(p, '?'); q >= 0 {
			p = p[:q]
		}
		return p
	}
	return ""
}

// rtmpFull renders "<host[:port]>/<path>" of a normalised rtmp URL.
func rtmpFull(norm, tail string) string {
	rest := norm
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if tail != "" {
		rest += "/" + strings.Trim(tail, "/")
	}
	return rest
}

// rtmpOutputKeys: destinationUrl + streamKey of an RTMP output.
func rtmpOutputKeys(destURL, streamKey string) []Key {
	key := strings.TrimSpace(streamKey)
	norm, ok := normalizeURL(destURL)
	if !ok || key == "" {
		return nil
	}
	return []Key{
		mkKey(KeyRTMP, "rtmp:"+rtmpFull(norm, key), DirOut),
		mkKey(KeyRTMP, "rtmp:"+key, DirOut, "form", "stream_key"),
	}
}

// rtmpSourceKeys: an RTMP_PULL source names the full URL; an RTMP_ACCEPT source
// only has the stream key that publishers must use.
func rtmpSourceKeys(pullURL, acceptKey string) []Key {
	var out []Key
	if norm, ok := normalizeURL(pullURL); ok {
		out = append(out, mkKey(KeyRTMP, "rtmp:"+rtmpFull(norm, ""), DirIn))
		if p := urlPath(norm); p != "" {
			out = append(out, mkKey(KeyRTMP, "rtmp:"+path.Base(p), DirIn, "form", "stream_key"))
		}
	}
	if k := strings.TrimSpace(acceptKey); k != "" {
		out = append(out, mkKey(KeyRTMP, "rtmp:"+k, DirIn, "form", "stream_key"))
	}
	return dedupeKeys(out)
}

// httpTSSourceKeys: ABR_Url, backupUrl and the secondary URLs of a
// TS_OVER_HTTP source.
func httpTSSourceKeys(urls ...string) []Key {
	var out []Key
	for i, u := range urls {
		if norm, ok := normalizeURL(u); ok {
			leg := "main"
			if i > 0 {
				leg = "alternate"
			}
			out = append(out, mkKey(KeyHTTPTS, "http_ts:"+norm, DirIn, "leg", leg))
		}
	}
	return dedupeKeys(out)
}

// stsp is the playlist extension of TS-over-HTTP streams.
const stsp = ".stsp"

// httpTSOutputKeys: each server URL joined with the stream name, with and
// without the playlist extension a puller asks for.
func httpTSOutputKeys(serverURLs []string, streamName string) []Key {
	name := strings.Trim(strings.TrimSpace(streamName), "/")
	if name == "" {
		return nil
	}
	var out []Key
	for _, s := range serverURLs {
		norm, ok := normalizeURL(s)
		if !ok {
			continue
		}
		out = append(out, mkKey(KeyHTTPTS, "http_ts:"+norm+"/"+name, DirOut),
			mkKey(KeyHTTPTS, "http_ts:"+norm+"/"+name+stsp, DirOut))
	}
	return dedupeKeys(out)
}

// abrURLSourceKeys: the ABR_Url of an HLS or DASH pull source, with and
// without its file extension.
func abrURLSourceKeys(rawURL string) []Key {
	norm, ok := normalizeURL(rawURL)
	if !ok {
		return nil
	}
	out := []Key{mkKey(KeyABRURL, "abr_url:"+norm, DirIn)}
	if ext := path.Ext(urlPath(norm)); ext != "" {
		out = append(out, mkKey(KeyABRURL, "abr_url:"+strings.TrimSuffix(norm, ext), DirIn))
	}
	return dedupeKeys(out)
}

// abrURLPublishKeys: a packager presentation published under publishingURL.
// ext is the extension the manifest has (".mpd", ".m3u8"); both forms are keys.
func abrURLPublishKeys(publishingURL, presentation, ext string) []Key {
	name := strings.Trim(strings.TrimSpace(presentation), "/")
	norm, ok := normalizeURL(publishingURL)
	if !ok || name == "" {
		return nil
	}
	base := norm + "/" + name
	out := []Key{mkKey(KeyABRURL, "abr_url:"+base, DirOut)}
	if ext != "" {
		out = append(out, mkKey(KeyABRURL, "abr_url:"+base+ext, DirOut))
	}
	return out
}
