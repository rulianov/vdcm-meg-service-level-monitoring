package correlation

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/hostid"
)

// The regression corpus (docs/ARCHITECTURE.md §7.3a): topologies taken from a real installation, stripped of
// everything that identifies it, replayed through Run in tests and compared with golden summaries. cmd/corrfixture
// writes the files; nothing here reads a database or the network.

// Corpus is the content of one corpus file: the devices, entities, keys and in-device edges a run reads, with no
// stored links, decisions or services.
type Corpus struct {
	Name     string   `json:"name"`
	Note     string   `json:"note,omitempty"`
	Devices  []Device `json:"devices"`
	Entities []Entity `json:"entities"`
	Edges    []Edge   `json:"edges"`
	// Hosts is the resolution table of the host names of the keys (what DNS answered), when the fixture needs one.
	Hosts map[string]hostid.Resolution `json:"hosts,omitempty"`
}

// Snapshot is the snapshot a run over the corpus reads.
func (c Corpus) Snapshot() Snapshot {
	return Snapshot{Devices: c.Devices, Entities: c.Entities, Edges: c.Edges, Hosts: c.Hosts}
}

// SliceSnapshot keeps the devices whose names are listed, their entities and the edges between them.
func SliceSnapshot(snap Snapshot, deviceNames ...string) Snapshot {
	keep := map[string]bool{}
	for _, n := range deviceNames {
		keep[n] = true
	}
	var out Snapshot
	ids := map[string]bool{}
	for _, d := range snap.Devices {
		if keep[d.Name] {
			out.Devices = append(out.Devices, d)
			ids[d.ID] = true
		}
	}
	ent := map[string]bool{}
	for _, e := range snap.Entities {
		if ids[e.VDCMID] {
			e.Derived = nil
			out.Entities = append(out.Entities, e)
			ent[e.ID] = true
		}
	}
	for _, e := range snap.Edges {
		if ent[e.From] && ent[e.To] {
			out.Edges = append(out.Edges, e)
		}
	}
	return out
}

var ipv4 = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)

// sanitiser replaces what identifies an installation, consistently: equal values stay equal, so every match the
// correlation makes (and every miss) is the same on the corpus as on the original.
type sanitiser struct {
	ips   map[string]string
	words map[string]string // programme and content names, folded
	urls  map[string]string
	devs  map[string]string
	// hosts maps the registered host names and aliases of the devices (lower case) to names under .invalid, so that a key that
	// names a device by its FQDN still names it after the sanitising.
	hosts *strings.Replacer
	n     struct{ ip, word, url int }
}

func newSanitiser() *sanitiser {
	return &sanitiser{ips: map[string]string{}, words: map[string]string{}, urls: map[string]string{}, devs: map[string]string{}}
}

// ip maps a unicast IPv4 address to 10.200.<n/250>.<n%250+1>; multicast, loopback, unspecified and the broadcast
// stay (they say nothing about the site and the correlation treats them specially).
func (s *sanitiser) ip(a string) string {
	p, err := netip.ParseAddr(a)
	if err != nil || !p.Is4() || p.IsMulticast() || p.IsLoopback() || p.IsUnspecified() {
		return a
	}
	if v, ok := s.ips[a]; ok {
		return v
	}
	s.n.ip++
	v := fmt.Sprintf("10.200.%d.%d", (s.n.ip-1)/250, (s.n.ip-1)%250+1)
	s.ips[a] = v
	return v
}

func (s *sanitiser) text(v string) string {
	if s.hosts != nil {
		v = s.hosts.Replace(v)
	}
	return ipv4.ReplaceAllStringFunc(v, s.ip)
}

// word maps a programme or content name (compared case-folded, so the map is too).
func (s *sanitiser) word(v string) string {
	f := strings.ToLower(strings.TrimSpace(v))
	if f == "" {
		return v
	}
	if w, ok := s.words[f]; ok {
		return w
	}
	s.n.word++
	w := fmt.Sprintf("prog-%02d", s.n.word)
	s.words[f] = w
	return w
}

func (s *sanitiser) url(v string) string {
	if u, ok := s.urls[v]; ok {
		return u
	}
	s.n.url++
	u := fmt.Sprintf("u-%02d", s.n.url)
	s.urls[v] = u
	return u
}

// attrs that carry content names, file names or URLs.
var wordAttrs = map[string]bool{"channelId": true, "serviceSystemName": true, "serviceUserName": true, "streamName": true}

// keepAttrs is the whitelist of entity attributes the correlation, the single-device service builder and the path read.
// Everything else (user names, user tags, flow names, URLs, file names, ladders) is left out of the corpus.
var keepAttrs = map[string]bool{
	"inputType": true, "protocol": true, "metricTS": true, "nameSource": true, "channelId": true, "serviceId": true, "sid": true,
	"serviceSystemName": true, "serviceUserName": true, "sourceId": true, "outputTsId": true, "upstreamId": true,
	"upstreamKind": true, "upstreamEntityKind": true, "family": true, "processingType": true, "blocks": true, "mode": true,
	"streamId": true, "sender": true, "targetIp": true, "targetUdp": true, "interface": true, "vlanId": true, "outputType": true,
	"backupOf": true, "backupIndex": true, "backupCount": true, "tsBackupMode": true, "activeBackupTS": true, "TSID": true,
	"ONID": true, "receptionPort": true, "sourceIp": true, "sourceUdp": true, "serviceCount": true, "spts": true,
	"packagerType": true, "formatType": true, "listenInterface": true, "destination": true, "streamName": true,
}

// sanitiseAttrs returns a copy of attrs without content names and URLs and with the addresses mapped.
func (s *sanitiser) attrs(a map[string]any) map[string]any {
	if a == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range a {
		switch {
		case !keepAttrs[k]:
			continue
		case wordAttrs[k]:
			if str, ok := v.(string); ok {
				out[k] = s.word(str)
				continue
			}
		}
		switch x := v.(type) {
		case string:
			out[k] = s.text(x)
		case []any:
			var l []any
			for _, e := range x {
				if str, ok := e.(string); ok {
					l = append(l, s.text(str))
				} else {
					l = append(l, e)
				}
			}
			out[k] = l
		default:
			out[k] = v
		}
	}
	return out
}

func (s *sanitiser) key(k Key) Key {
	out := Key{Type: k.Type, Direction: k.Direction}
	switch k.Type {
	case string(vdcm.KeyChannelID):
		v, sid, has := strings.Cut(k.Value, "#")
		out.Value = s.word(v)
		if has {
			out.Value += "#" + sid
		}
	case string(vdcm.KeySvcIdent):
		if n, ok := strings.CutPrefix(k.Value, "name:"); ok {
			out.Value = "name:" + strings.ToLower(s.word(n))
		} else {
			out.Value = k.Value
		}
	case string(vdcm.KeyRTMP), string(vdcm.KeyHTTPTS), string(vdcm.KeyABRURL), string(vdcm.KeyZixi):
		out.Value = k.Type + ":" + s.url(k.Value)
	default: // udp, srt, rist, sync_id, ts_ident: addresses and numbers
		out.Value = s.text(k.Value)
	}
	if k.Attrs != nil {
		out.Attrs = map[string]string{}
		for n, v := range k.Attrs {
			out.Attrs[n] = s.text(v)
		}
	}
	return out
}

// Sanitise turns a snapshot into a corpus: devices become dev-NN (by name order), entity IDs readable
// "dev-NN/kind/NNN", unicast addresses 10.200.x.y, programme names prog-NN, URLs and file names u-NN; credentials,
// raw payloads, tags, stored keys of rules and links never enter (a Snapshot has none of the first two, and the
// corpus drops the rest). Entity names are rebuilt from the sanitised address, so no site name survives.
func Sanitise(name, note string, snap Snapshot) Corpus {
	s := newSanitiser()
	c := Corpus{Name: name, Note: note}
	devs := append([]Device(nil), snap.Devices...)
	sort.Slice(devs, func(i, j int) bool { return devs[i].Name < devs[j].Name })
	for i, d := range devs {
		s.devs[d.ID] = fmt.Sprintf("dev-%02d", i+1)
	}
	ents := append([]Entity(nil), snap.Entities...)
	sort.Slice(ents, func(i, j int) bool {
		a, b := ents[i], ents[j]
		if s.devs[a.VDCMID] != s.devs[b.VDCMID] {
			return s.devs[a.VDCMID] < s.devs[b.VDCMID]
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.NativeID < b.NativeID
	})
	var pairs []string
	for _, d := range devs {
		if h := strings.ToLower(d.Host); h != "" && !isIP(h) {
			pairs = append(pairs, h, s.devs[d.ID]+".lab.invalid")
		}
		for i, a := range d.Aliases {
			pairs = append(pairs, strings.ToLower(a), fmt.Sprintf("%s-alias%d.lab.invalid", s.devs[d.ID], i+1))
		}
	}
	s.hosts = newHostReplacer(pairs)
	newID := map[string]string{}
	count := map[string]int{}
	for _, e := range ents {
		k := s.devs[e.VDCMID] + "/" + string(e.Kind)
		count[k]++
		newID[e.ID] = fmt.Sprintf("%s/%03d", k, count[k])
	}
	haIDs := map[string]string{}
	for _, d := range devs {
		nd := Device{ID: s.devs[d.ID], Name: s.devs[d.ID], HAType: d.HAType, HAMode: d.HAMode}
		if d.HAGroup != "" {
			if haIDs[d.HAGroup] == "" {
				haIDs[d.HAGroup] = fmt.Sprintf("ha-%d", len(haIDs)+1)
			}
			nd.HAGroup = haIDs[d.HAGroup]
		}
		if h := strings.ToLower(d.Host); h != "" {
			if isIP(h) {
				nd.Host = s.ip(h)
			} else {
				nd.Host = s.devs[d.ID] + ".lab.invalid"
			}
		}
		for i := range d.Aliases {
			nd.Aliases = append(nd.Aliases, fmt.Sprintf("%s-alias%d.lab.invalid", s.devs[d.ID], i+1))
		}
		for _, a := range d.Addrs {
			if p, err := netip.ParseAddr(a); err == nil && p.Is4() {
				nd.Addrs = append(nd.Addrs, s.ip(a))
			}
		}
		sort.Strings(nd.Addrs)
		nd.Addrs = slicesCompact(nd.Addrs)
		c.Devices = append(c.Devices, nd)
	}
	for _, e := range ents {
		ne := Entity{ID: newID[e.ID], VDCMID: s.devs[e.VDCMID], Kind: e.Kind, NativeID: e.NativeID, SwRef: "", Protocol: e.Protocol, Attrs: s.attrs(e.Attrs)}
		switch e.Kind {
		case vdcm.KindInputService, vdcm.KindOutputService, vdcm.KindProcessingService, vdcm.KindProfile, vdcm.KindPackager,
			vdcm.KindPackagerFormat, vdcm.KindDecodeOutput:
			ne.Name = s.word(e.Name)
		default: // sources and output TSs are named by their address
			ne.Name = s.text(e.Name)
			if e.attr("nameSource") != "generated" || strings.ContainsAny(e.Name, "/\\") || strings.Contains(e.Name, ".ts") {
				ne.Name = string(e.Kind) + " " + e.attr("metricTS")
				ne.Name = strings.TrimSpace(s.text(ne.Name))
			}
		}
		for _, k := range e.Keys {
			ne.Keys = append(ne.Keys, s.key(k))
		}
		c.Entities = append(c.Entities, ne)
	}
	for _, e := range snap.Edges {
		f, t := newID[e.From], newID[e.To]
		if f != "" && t != "" {
			c.Edges = append(c.Edges, Edge{From: f, To: t, Kind: e.Kind})
		}
	}
	sort.Slice(c.Edges, func(i, j int) bool {
		a, b := c.Edges[i], c.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Kind < b.Kind
	})
	// native IDs referenced by attributes (sourceId, backupOf, outputTsId, upstreamId) stay as they are: they only
	// point inside one device and carry no site information.
	return c
}

// MarshalCorpus renders a corpus as stable JSON, one device, entity or edge per line (small diffs, small files).
func MarshalCorpus(c Corpus) ([]byte, error) {
	var b strings.Builder
	head, _ := json.Marshal(struct {
		Name string `json:"name"`
		Note string `json:"note,omitempty"`
	}{c.Name, c.Note})
	b.WriteString(strings.TrimSuffix(string(head), "}"))
	section := func(name string, n int, at func(i int) any) error {
		b.WriteString(`,"` + name + `":[`)
		for i := 0; i < n; i++ {
			raw, err := json.Marshal(at(i))
			if err != nil {
				return err
			}
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString("\n" + string(raw))
		}
		b.WriteString("\n]")
		return nil
	}
	if err := section("devices", len(c.Devices), func(i int) any { return c.Devices[i] }); err != nil {
		return nil, err
	}
	if err := section("entities", len(c.Entities), func(i int) any { return c.Entities[i] }); err != nil {
		return nil, err
	}
	if err := section("edges", len(c.Edges), func(i int) any { return c.Edges[i] }); err != nil {
		return nil, err
	}
	if len(c.Hosts) > 0 {
		raw, err := json.Marshal(c.Hosts) // map keys are sorted
		if err != nil {
			return nil, err
		}
		b.WriteString(",\n\"hosts\":" + string(raw))
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

// Golden renders what a run makes of a snapshot as text that a person can review: links, services (by name, devices,
// stages and member roles), and the class of every input. The text depends on nothing but the snapshot.
func Golden(snap Snapshot) string {
	out := Run(snap)
	byID := map[string]Entity{}
	for _, e := range snap.Entities {
		byID[e.ID] = e
	}
	dev := map[string]string{}
	for _, d := range snap.Devices {
		dev[d.ID] = d.Name
	}
	label := func(id string) string {
		e := byID[id]
		return dev[e.VDCMID] + ":" + string(e.Kind) + ":" + strings.TrimSpace(e.Name)
	}
	var b strings.Builder
	var lines []string
	for _, l := range out.Links {
		sender := ""
		if l.Explanation.Sender != nil {
			sender = " sender=" + l.Explanation.Sender.State
		}
		lines = append(lines, fmt.Sprintf("link %s -> %s %s %s %.2f %s%s", label(l.From), label(l.To), l.Rule, l.Status, l.Confidence, l.Explanation.Resolution, sender))
	}
	sort.Strings(lines)
	fmt.Fprintf(&b, "# links (%d)\n%s\n", len(lines), strings.Join(lines, "\n"))
	var svcs []string
	for _, x := range out.Services.Services {
		var members []string
		for id, r := range x.Members {
			e := byID[id]
			if e.Kind == vdcm.KindSource || e.Kind == vdcm.KindOutputTS || e.Kind == vdcm.KindOutputLTTS || e.Kind == vdcm.KindPackager {
				members = append(members, fmt.Sprintf("  %s %s", r, label(id)))
			}
		}
		sort.Strings(members)
		var devs []string
		for _, v := range x.VDCMs {
			devs = append(devs, dev[v])
		}
		sort.Strings(devs)
		svcs = append(svcs, fmt.Sprintf("service %q devices=%s stages=%d twins=%d receivers=%d segments=%d\n%s", x.Name, strings.Join(devs, ","), x.Stages, x.Twins, x.Receivers, len(x.Segments), strings.Join(members, "\n")))
	}
	sort.Strings(svcs)
	fmt.Fprintf(&b, "# services (%d)\n%s\n", len(svcs), strings.Join(svcs, "\n"))
	classes := Classify(snap, out)
	var cl []string
	ids := make([]string, 0, len(classes))
	for id := range classes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cl = append(cl, fmt.Sprintf("%-20s %s", classes[id], label(id)))
	}
	sort.Strings(cl)
	counts := ClassCounts(classes)
	var cs []string
	for _, c := range Classes {
		cs = append(cs, c+"="+strconv.Itoa(counts[c]))
	}
	fmt.Fprintf(&b, "# inputs (%s)\n%s\n", strings.Join(cs, " "), strings.Join(cl, "\n"))
	if len(out.Services.Warnings) > 0 {
		w := append([]string(nil), out.Services.Warnings...)
		sort.Strings(w)
		fmt.Fprintf(&b, "# warnings\n%s\n", strings.Join(w, "\n"))
	}
	return b.String()
}

func isIP(s string) bool {
	_, err := netip.ParseAddr(strings.Trim(s, "[]"))
	return err == nil
}

// newHostReplacer builds a replacer from pairs (old, new, old, new...) ordered longest old first.
func newHostReplacer(pairs []string) *strings.Replacer {
	type pr struct{ o, n string }
	var l []pr
	for i := 0; i+1 < len(pairs); i += 2 {
		l = append(l, pr{pairs[i], pairs[i+1]})
	}
	sort.SliceStable(l, func(i, j int) bool { return len(l[i].o) > len(l[j].o) })
	var flat []string
	for _, p := range l {
		flat = append(flat, p.o, p.n)
	}
	if len(flat) == 0 {
		return nil
	}
	return strings.NewReplacer(flat...)
}

func slicesCompact(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
