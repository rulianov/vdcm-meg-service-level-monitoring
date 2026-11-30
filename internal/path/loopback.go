package path

import (
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"

	"vdcm-monitor/internal/correlation"
)

// A loopback (an internal note that is not part of this repository): a device sends a stream and takes the same stream back in on one of
// its own inputs, for example to watch its own output or to process it once more. The correlation makes no link of it (a link joins two
// devices: the candidate's fate is same_device, the class of the input is loopback), so the input starts a service of its own, and until
// now neither path said where that input's stream comes from. The path names the loopback on both ends instead of drawing it: it is not
// a step from one stage to the next, so it changes no stage, no edge, no health and no membership, and it raises nothing.

// Sides of a loopback: which end of it the path holds.
const (
	LoopbackOutput = "output" // the path holds the output; the input that takes it back belongs to Services
	LoopbackInput  = "input"  // the path holds the input; the output it takes back belongs to Services
	LoopbackBoth   = "both"   // the path holds both ends
)

// Loopback is one output that its own device takes back in on one of its inputs.
type Loopback struct {
	// ID is "lb:<output entity>><input entity>".
	ID string `json:"id"`
	// Side is LoopbackOutput, LoopbackInput or LoopbackBoth.
	Side   string    `json:"side"`
	Output EntityRef `json:"output"`
	Input  EntityRef `json:"input"`
	// Address is what both ends carry: "232.100.1.1:50000".
	Address string `json:"address"`
	// Services are the services that hold the end this path does not, by name and id; absent when the path holds both ends or no
	// service holds the other one.
	Services []ServiceRef `json:"services,omitempty"`
}

// ServiceRef names a service.
type ServiceRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LoopbackFact is a loopback as the loader finds it: the output (an output TS, or the packager of a packager format), the input of the same
// device that takes it back, the services (not retired) that hold each of them, and what both ends meet on ("" for UDP: the output's group
// and port are named, as they always were).
type LoopbackFact struct {
	Output, Input                 Member
	OutputServices, InputServices []ServiceRef
	Address                       string
}

// LoopbackKey is one network key that an output and an input of one device both carry, as the loader reads it. Nothing secret is in it: the
// value of a URL key comes without its query ("?(hidden)"), and the stream IDs of an SRT pair are compared in the database, never read.
type LoopbackKey struct {
	// Device is the device of both ends.
	Device        string
	Output, Input string
	// Type is the key type (udp, srt, rist, http_ts, abr_url), Value the key value.
	Type, Value string
	// OutputSender, InputSender: the sender each end names (udp; an input may name several, comma separated).
	OutputSender, InputSender string
	// OutputMode, InputMode: listener or caller (srt, rist).
	OutputMode, InputMode string
	// StreamIDsAgree is false when both ends state a stream ID and the two differ (srt).
	StreamIDsAgree bool
	// OutputElsewhere: an output of another device carries the same key.
	OutputElsewhere bool
}

// LoopbackMatch is an output and an input of one device that make a loopback, and what they meet on ("" for UDP).
type LoopbackMatch struct {
	Output, Input, Address string
}

// LoopbackPairs keeps the keys that prove a loopback (an internal note that is not part of this repository sections 4 and 9), one match per
// (output, input), sorted. owners maps an address (canonical) to the devices that own it. Where the evidence is not certain it says nothing:
//
//   - udp: the input names no sender, or names the sender the output states.
//   - srt, rist: one end listens and the other calls, the stream IDs do not disagree, no other device sends the same, and the address they
//     meet on is an address (not a name, not the loopback, unspecified or a multicast address) that this device alone owns: an address of
//     two devices (the shared address of a pair) or of none (a NAT address) proves nothing.
//   - http_ts, abr_url: the device publishes to the very URL it pulls, no other device publishes there, and the host is not the device's
//     loopback or an unspecified address.
func LoopbackPairs(keys []LoopbackKey, owners map[string][]string) []LoopbackMatch {
	best := map[[2]string]string{} // pair -> the smallest key value that proves it
	addr := map[[2]string]string{} // pair -> its address
	for _, k := range keys {
		a, ok := loopbackEvidence(k, owners)
		if !ok {
			continue
		}
		p := [2]string{k.Output, k.Input}
		if v, seen := best[p]; seen && v <= k.Value {
			continue
		}
		best[p], addr[p] = k.Value, a
	}
	out := make([]LoopbackMatch, 0, len(best))
	for p := range best {
		out = append(out, LoopbackMatch{Output: p[0], Input: p[1], Address: addr[p]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Output != out[j].Output {
			return out[i].Output < out[j].Output
		}
		return out[i].Input < out[j].Input
	})
	return out
}

// loopbackEvidence says whether one key proves a loopback, and the address to name it by.
func loopbackEvidence(k LoopbackKey, owners map[string][]string) (string, bool) {
	switch k.Type {
	case "udp":
		named := correlation.CanonAddrs(strings.Split(k.InputSender, ","))
		if len(named) > 0 {
			own := correlation.CanonAddrs([]string{k.OutputSender})
			if len(own) == 0 || !containsStr(named, own[0]) {
				return "", false
			}
		}
		return "", true
	case "srt", "rist":
		om, im := strings.ToLower(k.OutputMode), strings.ToLower(k.InputMode)
		if !k.StreamIDsAgree || k.OutputElsewhere || om == im || !peerMode(om) || !peerMode(im) {
			return "", false
		}
		host, port, err := net.SplitHostPort(strings.TrimPrefix(k.Value, k.Type+":"))
		if err != nil || port == "" || port == "0" {
			return "", false
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			return "", false
		}
		canon := correlation.CanonAddrs([]string{ip.String()})
		if len(canon) != 1 {
			return "", false
		}
		if devs := owners[canon[0]]; len(devs) != 1 || devs[0] != k.Device {
			return "", false
		}
		return strings.ToUpper(k.Type) + " " + net.JoinHostPort(host, port), true
	case "http_ts", "abr_url":
		if k.OutputElsewhere {
			return "", false
		}
		raw := strings.TrimPrefix(k.Value, k.Type+":")
		u, err := url.Parse(strings.Replace(raw, "?(hidden)", "", 1))
		if err != nil || u.Scheme == "" || u.Hostname() == "" {
			return "", false
		}
		h := strings.ToLower(u.Hostname())
		if h == "localhost" || strings.HasSuffix(h, ".localhost") {
			return "", false
		}
		if ip, err := netip.ParseAddr(h); err == nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			return "", false
		}
		word := "HTTP"
		if k.Type == "http_ts" {
			word = "TS over HTTP"
		}
		return word + " " + correlation.RedactText(raw), true
	}
	return "", false
}

func peerMode(m string) bool { return m == "listener" || m == "caller" }

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// loopbacksOf is the Loopbacks of g: the facts of in whose output or input g draws, each once, sorted by id. A fact whose ends are on
// two devices is not a loopback and is left out.
func loopbacksOf(in Input, g Graph) []Loopback {
	if len(in.Loopbacks) == 0 {
		return nil
	}
	drawn := map[string]bool{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				drawn[n.Entity.EntityID] = true
			}
			for _, n := range h.Outputs {
				drawn[n.Entity.EntityID] = true
			}
			for _, b := range h.Blocks { // a packager that publishes what an input of its device pulls back
				drawn[b.ID] = true
			}
		}
	}
	names := map[string]string{}
	for _, d := range in.Devices {
		names[d.ID] = d.Name
	}
	name := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		return id
	}
	seen := map[string]bool{}
	var out []Loopback
	for _, f := range in.Loopbacks {
		if f.Output.VDCMID != f.Input.VDCMID || f.Output.ID == "" || f.Input.ID == "" {
			continue
		}
		var side string
		var far []ServiceRef
		switch o, i := drawn[f.Output.ID], drawn[f.Input.ID]; {
		case o && i:
			side = LoopbackBoth
		case o:
			side, far = LoopbackOutput, f.InputServices
		case i:
			side, far = LoopbackInput, f.OutputServices
		default:
			continue
		}
		id := "lb:" + f.Output.ID + ">" + f.Input.ID
		if seen[id] {
			continue
		}
		seen[id] = true
		o, i := f.Output, f.Input
		a := f.Address
		if a == "" {
			a = address(&o)
		}
		lb := Loopback{ID: id, Side: side, Output: entityRef(&o, name(o.VDCMID)), Input: entityRef(&i, name(i.VDCMID)), Address: a}
		lb.Services = otherServices(far, in.ServiceID)
		out = append(out, lb)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// otherServices is the services of list but self, each once, by name and id; nil when none is left.
func otherServices(list []ServiceRef, self string) []ServiceRef {
	var out []ServiceRef
	seen := map[string]bool{}
	for _, s := range list {
		if s.ID == self || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Name != out[b].Name {
			return out[a].Name < out[b].Name
		}
		return out[a].ID < out[b].ID
	})
	return out
}
