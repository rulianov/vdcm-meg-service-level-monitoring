package correlation

import (
	"fmt"
	"math/rand"
	"sort"
	"strconv"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/hostid"
)

// scenario builds an inventory for several vDCMs without a database.
type scenario struct {
	devs  []Device
	ents  []Entity
	edges []Edge
	n     int
	links []StoredLink
	ovr   []Override
	rules []Rule
	have  []ExistingService
	hosts map[string]hostid.Resolution
}

func newScenario() *scenario { return &scenario{} }

func (s *scenario) device(id string, addrs ...string) *scenario {
	s.devs = append(s.devs, Device{ID: id, Name: id, Addrs: canonAddrs(addrs)})
	return s
}

func (s *scenario) haGroup(group string, devs ...string) *scenario {
	for i := range s.devs {
		for _, d := range devs {
			if s.devs[i].ID == d {
				s.devs[i].HAGroup = group
			}
		}
	}
	return s
}

func (s *scenario) add(dev string, kind vdcm.Kind, name string, attrs map[string]any, keys ...Key) *Entity {
	s.n++
	if attrs == nil {
		attrs = map[string]any{}
	}
	e := Entity{ID: fmt.Sprintf("%s/%s/%d", dev, kind, s.n), VDCMID: dev, Kind: kind, NativeID: strconv.Itoa(s.n), Name: name, Attrs: attrs, Keys: keys}
	s.ents = append(s.ents, e)
	return &s.ents[len(s.ents)-1]
}

func (s *scenario) edge(from, to string, kind vdcm.EdgeKind) {
	s.edges = append(s.edges, Edge{From: from, To: to, Kind: kind})
}

func (s *scenario) byID(id string) *Entity {
	for i := range s.ents {
		if s.ents[i].ID == id {
			return &s.ents[i]
		}
	}
	return nil
}

// key builders ------------------------------------------------------------

func udpOut(group string, port int, sender string) Key {
	return Key{Type: "udp", Value: fmt.Sprintf("udp:%s:%d", group, port), Direction: DirOut, Attrs: map[string]string{"sender": sender}}
}

func udpIn(group string, port int, sender string) Key {
	k := Key{Type: "udp", Value: fmt.Sprintf("udp:%s:%d", group, port), Direction: DirIn}
	if sender != "" {
		k.Attrs = map[string]string{"sender": sender}
	}
	return k
}

func peerKey(typ, dir, host string, port int, mode string, extra ...string) Key {
	k := Key{Type: typ, Value: fmt.Sprintf("%s:%s:%d", typ, host, port), Direction: dir, Attrs: map[string]string{"mode": mode}}
	for i := 0; i+1 < len(extra); i += 2 {
		k.Attrs[extra[i]] = extra[i+1]
	}
	return k
}

func chanKey(dir, v string) Key {
	return Key{Type: "channel_id", Value: v, Direction: dir, Attrs: map[string]string{"scope": "stream"}}
}

func plainKey(typ, dir, v string) Key { return Key{Type: typ, Value: v, Direction: dir} }

// chain adds, on one device, source -> input service -> output service ->
// output TS (a pass-through service) and returns the source and the output TS.
type chainIDs struct{ src, isvc, osvc, ots *Entity }

func (s *scenario) chain(dev, name string, sid int, in, out []Key) chainIDs {
	src := s.add(dev, vdcm.KindSource, "in "+name, nil, in...)
	isvc := s.add(dev, vdcm.KindInputService, name, map[string]any{"serviceId": float64(sid), "serviceSystemName": name, "sourceId": src.NativeID})
	ots := s.add(dev, vdcm.KindOutputTS, "out "+name, nil, out...)
	osvc := s.add(dev, vdcm.KindOutputService, name, map[string]any{"sid": float64(sid)})
	s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	s.edge(isvc.ID, osvc.ID, vdcm.EdgeRoutes)
	return chainIDs{src, isvc, osvc, ots}
}

// mpts adds a device with one source of n services routed to one output TS.
func (s *scenario) mpts(dev string, n int, in, out []Key, sidOf func(i int) int, nameOf func(i int) string) (src, ots *Entity) {
	src = s.add(dev, vdcm.KindSource, "mpts in", nil, in...)
	ots = s.add(dev, vdcm.KindOutputTS, "mpts out", nil, out...)
	for i := 0; i < n; i++ {
		name := nameOf(i)
		isvc := s.add(dev, vdcm.KindInputService, name, map[string]any{"serviceId": float64(sidOf(i)), "serviceSystemName": name, "sourceId": src.NativeID})
		osvc := s.add(dev, vdcm.KindOutputService, name, map[string]any{"sid": float64(i + 1)})
		s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
		s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
		s.edge(isvc.ID, osvc.ID, vdcm.EdgeRoutes)
	}
	return src, ots
}

func (s *scenario) snapshot() Snapshot {
	return Snapshot{Devices: s.devs, Entities: s.ents, Edges: s.edges, Rules: s.rules, Links: s.links, Overrides: s.ovr, Services: s.have, Hosts: s.hosts}
}

func (s *scenario) run() Output { return Run(s.snapshot()) }

// shuffled returns a copy of the snapshot with every slice in random order.
func (s *scenario) shuffled(seed int64) Snapshot {
	r := rand.New(rand.NewSource(seed))
	snap := s.snapshot()
	snap.Devices = append([]Device(nil), snap.Devices...)
	snap.Entities = append([]Entity(nil), snap.Entities...)
	snap.Edges = append([]Edge(nil), snap.Edges...)
	r.Shuffle(len(snap.Devices), func(i, j int) { snap.Devices[i], snap.Devices[j] = snap.Devices[j], snap.Devices[i] })
	r.Shuffle(len(snap.Entities), func(i, j int) { snap.Entities[i], snap.Entities[j] = snap.Entities[j], snap.Entities[i] })
	r.Shuffle(len(snap.Edges), func(i, j int) { snap.Edges[i], snap.Edges[j] = snap.Edges[j], snap.Edges[i] })
	return snap
}

// linkMap summarises links as "from -> to": status/confidence.
func linkMap(out Output) map[string]Link {
	m := map[string]Link{}
	for _, l := range out.Links {
		m[l.From+" -> "+l.To] = l
	}
	return m
}

func linkNames(out Output) []string {
	var s []string
	for _, l := range out.Links {
		s = append(s, fmt.Sprintf("%s -> %s %s %.2f", l.From, l.To, l.Status, l.Confidence))
	}
	sort.Strings(s)
	return s
}

// serviceSummary lists services as the sorted vDCMs and name.
func serviceSummary(out Output) []string {
	var s []string
	for _, x := range out.Services.Services {
		s = append(s, fmt.Sprintf("%v %s", x.VDCMs, x.Name))
	}
	sort.Strings(s)
	return s
}

func rngShuffle(snap Snapshot, seed int64) Snapshot {
	s := &scenario{devs: snap.Devices, ents: snap.Entities, edges: snap.Edges, hosts: snap.Hosts}
	out := s.shuffled(seed)
	out.Model = snap.Model
	return out
}
