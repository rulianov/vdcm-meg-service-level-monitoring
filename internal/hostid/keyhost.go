package hostid

import "strings"

// KeyParts is a correlation key value split around its host.
type KeyParts struct {
	// Prefix is what comes before the host ("srt:", "http_ts:http://"), Host the host text as written, Port the port text
	// with its colon (":10000", "" when none), Rest what follows the host and port ("/delta/x", "%12", "").
	Prefix, Host, Port, Rest string
	PortNum                  int
	HasPort                  bool
}

// Value puts the parts back together with another host (written canonically: IPv6 with brackets).
func (p KeyParts) Value(host string) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return p.Prefix + host + p.Port + p.Rest
}

// SplitKey splits the value of a correlation key of the given type around its host. ok is false for a key without a host
// (a stream key, a Zixi stream name, an ident) and for a value it cannot read.
//
//	udp      udp:<host>:<port>[%<vlan>]
//	srt/rist srt:<host>:<port>
//	zixi     zixi:<host>:<port>/<stream>      (zixi:<stream> has no host)
//	rtmp     rtmp:<host>[:<port>]/<path>      (a stream-key form has no host)
//	http_ts, abr_url   <type>:<scheme>://<host>[:<port>]<path>[?query]
func SplitKey(keyType, value string, attrs map[string]string) (KeyParts, bool) {
	rest, ok := strings.CutPrefix(value, keyType+":")
	if !ok {
		return KeyParts{}, false
	}
	p := KeyParts{Prefix: keyType + ":"}
	var hp string // host[:port]
	switch keyType {
	case "udp", "srt", "rist":
		i := len(rest)
		if keyType == "udp" {
			if j := strings.IndexByte(rest, '%'); j >= 0 {
				i = j
			}
		}
		hp, p.Rest = rest[:i], rest[i:]
		if _, _, has := SplitHostPort(hp); !has {
			return KeyParts{}, false
		}
	case "zixi":
		i := strings.IndexByte(rest, '/')
		if i < 0 {
			return KeyParts{}, false
		}
		hp, p.Rest = rest[:i], rest[i:]
		if _, _, has := SplitHostPort(hp); !has {
			return KeyParts{}, false
		}
	case "rtmp":
		if attrs["form"] == "stream_key" {
			return KeyParts{}, false
		}
		i := strings.IndexAny(rest, "/?")
		if i < 0 {
			i = len(rest)
		}
		hp, p.Rest = rest[:i], rest[i:]
	case "http_ts", "abr_url":
		j := strings.Index(rest, "://")
		if j < 0 {
			return KeyParts{}, false
		}
		p.Prefix += rest[:j+3]
		rest = rest[j+3:]
		i := strings.IndexAny(rest, "/?")
		if i < 0 {
			i = len(rest)
		}
		hp, p.Rest = rest[:i], rest[i:]
	default:
		return KeyParts{}, false
	}
	host, port, has := SplitHostPort(hp)
	if host == "" {
		return KeyParts{}, false
	}
	p.Host, p.PortNum, p.HasPort = host, port, has
	if has {
		p.Port = hp[len(hp)-len(portSuffix(hp)):]
	}
	return p, true
}

// portSuffix returns ":<digits>" at the end of hp.
func portSuffix(hp string) string {
	i := strings.LastIndexByte(hp, ':')
	if i < 0 {
		return ""
	}
	return hp[i:]
}
