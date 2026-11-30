package correlation

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// twinEdgesRef is twinEdges as it was before it compared only the segments of one HA group with each other: the
// full pairwise scan. The test below checks that both give the same edges in the same order.
func twinEdgesRef(in ServiceInput, segs []*segment, segsOf map[string][]int, byID map[string]*Entity) []sedge {
	group := map[string]string{}
	for _, d := range in.Devices {
		if d.HAGroup != "" {
			group[d.ID] = d.HAGroup
		}
	}
	srcIdx := map[string]*Entity{}
	for i := range in.Entities {
		if e := &in.Entities[i]; e.Kind == vdcm.KindSource && group[e.VDCMID] != "" {
			srcIdx[e.VDCMID+"\x00"+e.NativeID] = e
		}
	}
	type facts struct {
		sync, chans, inKeys map[string]bool
	}
	fs := make([]facts, len(segs))
	for i, s := range segs {
		if group[s.vdcmID] == "" {
			continue
		}
		f := facts{sync: map[string]bool{}, chans: map[string]bool{}, inKeys: map[string]bool{}}
		for id := range s.members {
			e := byID[id]
			if e == nil {
				continue
			}
			for _, k := range in.Eff[id] {
				switch k.Type {
				case string(vdcm.KeySyncID):
					f.sync[k.Value] = true
				case string(vdcm.KeyChannelID):
					v, _, _ := strings.Cut(k.Value, "#")
					f.chans[v] = true
				}
			}
			if e.Kind != vdcm.KindInputService {
				continue
			}
			sid := e.intAttr("serviceId")
			src := srcIdx[segs[i].vdcmID+"\x00"+e.attr("sourceId")]
			if src == nil || sid <= 0 {
				continue
			}
			for _, k := range in.Eff[src.ID] {
				if k.Direction == DirIn && k.Use != UseTwin && k.Type != string(vdcm.KeyChannelID) {
					f.inKeys[k.Type+"|"+k.Value+"|"+itoa(sid)] = true
				}
			}
		}
		fs[i] = f
	}
	chanCount := map[string]int{}
	for i, s := range segs {
		for c := range fs[i].chans {
			chanCount[s.vdcmID+"\x00"+c]++
		}
	}
	var out []sedge
	for a := 0; a < len(segs); a++ {
		ga := group[segs[a].vdcmID]
		if ga == "" {
			continue
		}
		for b := a + 1; b < len(segs); b++ {
			if group[segs[b].vdcmID] != ga || segs[a].vdcmID == segs[b].vdcmID {
				continue
			}
			w := 0.0
			if shares(fs[a].sync, fs[b].sync, nil) {
				w = weightSync
			} else if shares(fs[a].inKeys, fs[b].inKeys, nil) {
				w = weightTwin
			} else if shares(fs[a].chans, fs[b].chans, func(c string) bool {
				return chanCount[segs[a].vdcmID+"\x00"+c] == 1 && chanCount[segs[b].vdcmID+"\x00"+c] == 1
			}) {
				w = weightTwin
			}
			if w > 0 {
				out = append(out, sedge{a: a, b: b, weight: w, kind: "twin"})
			}
		}
	}
	return out
}

func TestTwinEdgesSameAsFullPairwiseScan(t *testing.T) {
	total := 0
	for seed := int64(1); seed <= 25; seed++ {
		r := rand.New(rand.NewSource(seed))
		s := newScenario()
		const devices = 12
		for d := 0; d < devices; d++ {
			s.device(fmt.Sprintf("D%02d", d), fmt.Sprintf("10.9.0.%d", d+1))
		}
		// Four HA groups of two or three devices; the rest stand alone.
		for g := 0; g < 4; g++ {
			s.haGroup(fmt.Sprintf("G%d", g), fmt.Sprintf("D%02d", g*3), fmt.Sprintf("D%02d", g*3+1))
			if g%2 == 0 {
				s.haGroup(fmt.Sprintf("G%d", g), fmt.Sprintf("D%02d", g*3+2))
			}
		}
		for d := 0; d < devices; d++ {
			for j := 0; j < 4+r.Intn(8); j++ {
				ch := r.Intn(25)
				in := []Key{udpIn(fmt.Sprintf("233.1.%d.%d", ch, r.Intn(3)), 50000, "")}
				if r.Intn(2) == 0 {
					in = append(in, chanKey("in", fmt.Sprintf("CH%d", ch)))
				}
				s.chain(fmt.Sprintf("D%02d", d), fmt.Sprintf("svc %d/%d", d, j), 1+r.Intn(3), in, nil)
			}
		}
		snap := s.snapshot()
		out := Run(snap)
		in := ServiceInput{Devices: snap.Devices, Entities: snap.Entities, Edges: snap.Edges, Links: out.Links, Eff: out.Eff, Limits: snap.Limits}
		sort.Slice(in.Entities, func(i, j int) bool { return in.Entities[i].ID < in.Entities[j].ID })
		segs, segsOf, byID := buildSegments(in)
		got, want := twinEdges(in, segs, segsOf, byID), twinEdgesRef(in, segs, segsOf, byID)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: %d edges, reference %d", seed, len(got), len(want))
		}
		total += len(got)
	}
	if total == 0 {
		t.Fatal("no twin edges were produced: the test checks nothing")
	}
	t.Logf("%d twin edges compared", total)
}
