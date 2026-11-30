package netendpoint

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Endpoint is the API form of an endpoint (docs/API_SPEC.md section 2, EntityRef.endpoint): the stored leg, plus the
// short text and the sentence. The text of a stream with a backup leg is "main + backup".
type Endpoint struct {
	Leg
	Profile string     `json:"profile,omitempty"`
	Text    string     `json:"text"`
	Detail  string     `json:"detail"`
	Backup  *BackupLeg `json:"backup,omitempty"`
}

// BackupLeg is the backup leg of an Endpoint with its own text and sentence.
type BackupLeg struct {
	Leg
	Text   string `json:"text"`
	Detail string `json:"detail"`
}

// View decodes attrs.netEndpoint of an entity of the given kind and protocol and adds the text and the sentence. It
// returns nil when the entity has no endpoint, or when what is stored does not give a right text: a stored attribute is
// not trusted, every leg is checked again. The direction comes from the kind (a source is in, an output TS out).
func View(kind, protocol string, attrs map[string]any) *Endpoint {
	raw, ok := attrs[AttrEndpoint]
	if !ok || raw == nil {
		return nil
	}
	return viewValue(kind, protocol, raw)
}

// FromJSON is View for the jsonb column attrs->'netEndpoint' (empty or "null" for none).
func FromJSON(kind, protocol string, raw []byte) *Endpoint {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return viewValue(kind, protocol, v)
}

func viewValue(kind, protocol string, raw any) *Endpoint {
	dir, okDir := DirOfKind(kind)
	proto, okProto := protocolName(protocol)
	m, okMap := raw.(map[string]any)
	if !okDir || !okProto || !okMap {
		return nil
	}
	main, ok := decodeLeg(m, proto)
	if !ok {
		return nil
	}
	ep := &Endpoint{Leg: main}
	if proto == "RIST" {
		ep.Profile = Profile(str(m["profile"]))
	}
	ep.Text = main.text(dir)
	ep.Detail = main.sentence(proto, dir, ep.Profile)
	if bm, ok := m["backup"].(map[string]any); ok {
		if bl, ok := decodeLeg(bm, proto); ok {
			bk := &BackupLeg{Leg: bl, Text: bl.text(dir), Detail: bl.sentence(proto, dir, ep.Profile)}
			ep.Backup = bk
			ep.Text += " + " + bk.Text
			ep.Detail += " Backup stream: " + bk.Detail
		}
	}
	return ep
}

// decodeLeg reads one stored leg and checks it again.
func decodeLeg(m map[string]any, proto string) (Leg, bool) {
	return check(proto, Leg{Mode: str(m["mode"]), Port: toInt(m["port"]), Host: str(m["host"]), Bind: str(m["bind"]),
		Iface: str(m["iface"]), LocalPort: toInt(m["localPort"])})
}

// sentence is the full statement of a leg for a tooltip, the Selected panel, Path as text and a screen reader. proto is
// the protocol as protocolName writes it.
func (l Leg) sentence(proto string, dir Dir, profile string) string {
	var b strings.Builder
	port := strconv.Itoa(l.Port)
	switch {
	case proto == "Zixi":
		if dir == In {
			b.WriteString("Zixi: pulls from " + bracket(l.Host))
		} else {
			b.WriteString("Zixi: sends to " + bracket(l.Host))
		}
		if l.Port > 0 {
			b.WriteString(", UDP port " + port)
		}
		b.WriteString(".")
		return b.String()
	case l.Mode == ModeListener:
		who := "callers"
		if dir == In {
			who = "the sender"
		}
		b.WriteString(proto + " listener: waits for " + who + " on UDP port " + port)
		switch {
		case l.Bind != "" && l.Iface != "":
			b.WriteString(", on " + l.Bind + " (" + l.Iface + ").")
		case l.Bind != "":
			b.WriteString(", on " + l.Bind + ".")
		case l.Iface != "":
			b.WriteString(", on interface " + l.Iface + ".")
		default:
			b.WriteString(", on all addresses of the device.")
		}
	case l.Mode == ModeCaller:
		verb := "sends to"
		if dir == In {
			verb = "pulls from"
		}
		b.WriteString(proto + " caller: " + verb + " " + bracket(l.Host) + ", UDP port " + port + ".")
		switch {
		case l.LocalPort > 0:
			b.WriteString(" Its local port is " + strconv.Itoa(l.LocalPort) + ".")
		case dir == Out:
			b.WriteString(" The device chooses its own local port.")
		}
	case l.Mode == ModeRendezvous:
		b.WriteString("SRT rendezvous with " + bracket(l.Host) + ", UDP port " + port + ": both ends use the same port.")
	}
	if proto == "RIST" && profile == "Simple" && l.Mode != ModeRendezvous {
		b.WriteString(" Also uses UDP port " + strconv.Itoa(l.Port+1) + " for RTCP.")
	}
	return b.String()
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	}
	return 0
}
