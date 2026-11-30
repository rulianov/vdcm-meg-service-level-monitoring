package path

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// an internal note that is not part of this repository. Two installations watched the same two devices (the Active / Active pair
// oci) and drew the merged service ESPORT 1080 SDR N differently: each drew the 1080 transcode of the member whose service id
// happened to sort first and left the other one out ("no input or output in common"), named a different input in "fed by" and a
// different member in the identity line. A path is a function of what the devices say; ids, the order rows come in and the
// history of an installation must not show in it. The tests here give the same device data other ids (in another sort order),
// another order of every list and other path versions, and require the same picture.

// relabel gives every id the input carries (entity, device, HA group, link, redundancy group, service) a new value from fresh, which
// must return distinct values that contain no old id. What a device says is kept as it is: native ids, attributes, names, keys.
// It returns the input and the map new -> old.
func relabel(t *testing.T, in Input, fresh func() string) (Input, map[string]string) {
	t.Helper()
	ids := map[string]bool{in.ServiceID: true}
	for _, m := range append(append([]Member(nil), in.Members...), in.Outside...) {
		ids[m.ID] = true
	}
	for _, d := range in.Devices {
		ids[d.ID] = true
	}
	for _, g := range in.Groups {
		ids[g.ID] = true
	}
	for _, l := range in.Links {
		ids[l.ID] = true
	}
	for _, g := range in.RGroups {
		ids[g.ID] = true
	}
	delete(ids, "")
	to := map[string]string{}
	back := map[string]string{}
	for id := range ids {
		n := fresh()
		to[id], back[n] = n, id
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	var walk func(v any, device bool) any
	walk = func(v any, device bool) any {
		switch x := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, e := range x {
				kk := k
				if n, ok := to[k]; ok && !device { // maps keyed by entity id (Flags, Bitrate)
					kk = n
				}
				out[kk] = walk(e, device || k == "NativeID" || k == "Attrs")
			}
			return out
		case []any:
			for i := range x {
				x[i] = walk(x[i], device)
			}
			return x
		case string:
			if n, ok := to[x]; ok && !device {
				return n
			}
		}
		return v
	}
	raw, err = json.Marshal(walk(tree, false))
	if err != nil {
		t.Fatal(err)
	}
	var out Input
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, back
}

// unlabel writes the JSON of v with every new id (also inside a derived id such as "d:<from>><to>") replaced by the old one.
func unlabel(t *testing.T, v any, back map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for n, o := range back {
		s = strings.ReplaceAll(s, n, o)
	}
	var tree any
	if err := json.Unmarshal([]byte(s), &tree); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(tree); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// freshIDs makes ids that look like the database's and sort in an order of their own.
func freshIDs(r *rand.Rand) func() string {
	return func() string {
		return fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", r.Uint32(), r.Intn(1<<16), r.Intn(1<<12), r.Intn(1<<12), r.Int63n(1<<48))
	}
}

var (
	blockHandle = regexp.MustCompile(`blk:([a-z_]+):([^:>"]+)(:[^:>"]+)?`)
	laneHandle  = regexp.MustCompile(`lane:passthrough:([^:>"]+)`)
)

// canonHandles names the handles of a graph by what they stand for instead of by the entity id they are made of: the derived blocks
// of a hop ("blk:<type>:<smallest member id>") by the hop, a pass-through lane of several ("lane:passthrough:<smallest source id>",
// also the suffix of its blocks) by its place in the hop. A handle stays the same from one version to the next in an installation;
// two installations may make it from another entity of the same hop, and nothing that is drawn follows it.
func canonHandles(tree map[string]any) {
	hop, lane := map[string]string{}, map[string]string{}
	stages, _ := tree["stages"].([]any)
	for _, sv := range stages {
		st, _ := sv.(map[string]any)
		hops, _ := st["hops"].([]any)
		for _, hv := range hops {
			h, _ := hv.(map[string]any)
			at := fmt.Sprintf("@%v/%v", st["index"], h["vdcm"].(map[string]any)["name"])
			blocks, _ := h["blocks"].([]any)
			for _, bv := range blocks {
				if m := blockHandle.FindStringSubmatch(bv.(map[string]any)["id"].(string)); m != nil {
					hop[m[2]] = at
				}
			}
			lanes, _ := h["lanes"].([]any)
			for k, lv := range lanes {
				if m := laneHandle.FindStringSubmatch(lv.(map[string]any)["id"].(string)); m != nil {
					lane[m[1]] = fmt.Sprintf("%s/lane%d", at, k)
				}
			}
		}
	}
	rename := func(s string) string {
		s = blockHandle.ReplaceAllStringFunc(s, func(x string) string {
			m := blockHandle.FindStringSubmatch(x)
			out := "blk:" + m[1] + ":" + mapOr(hop, m[2])
			if m[3] != "" {
				out += ":" + mapOr(lane, m[3][1:])
			}
			return out
		})
		return laneHandle.ReplaceAllStringFunc(s, func(x string) string { return "lane:passthrough:" + mapOr(lane, laneHandle.FindStringSubmatch(x)[1]) })
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case string:
			return rename(x)
		}
		return v
	}
	walk(tree)
}

// sortByID puts the lists the graph keeps in id order (edges, unresolved markers, loopbacks) in the order of the ids they have after
// unlabel: a set keyed by id, not a sequence the devices define. Handles are named by what they stand for first (canonHandles).
func sortByID(t *testing.T, s string) string {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal([]byte(s), &tree); err != nil {
		t.Fatal(err)
	}
	canonHandles(tree)
	for _, k := range []string{"edges", "unresolved", "loopbacks"} {
		list, _ := tree[k].([]any)
		sort.SliceStable(list, func(i, j int) bool {
			a, _ := list[i].(map[string]any)["id"].(string)
			b, _ := list[j].(map[string]any)["id"].(string)
			return a < b
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(tree); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Every golden scenario, built with other ids in another order and every list shuffled, gives the same graph once the ids are
// put back: the per-service path is a function of what the devices say.
func TestBuildDoesNotDependOnIDs(t *testing.T) {
	all := map[string]func() Input{}
	for name, mk := range scenarios() {
		all[name] = mk
	}
	for name, mk := range scenariosV3() {
		all["v3/"+name] = mk
	}
	for name, mk := range checkedScenarios() {
		all["checked/"+name] = mk
	}
	all["esport/1080 S"] = func() Input { return esportInputs(func(s string) string { return s })["ESPORT 1080 SDR S"] }
	all["esport/1080 N"] = func() Input { return esportInputs(func(s string) string { return s })["ESPORT 1080 SDR N"] }
	all["esport/720 S"] = func() Input { return esportInputs(func(s string) string { return s })["ESPORT 720 SDR S"] }
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	r := rand.New(rand.NewSource(20261124))
	for _, name := range names {
		mk := all[name]
		build := Build
		if strings.HasPrefix(name, "checked/") {
			build = BuildChecked
		}
		want := sortByID(t, unlabel(t, build(mk()), nil))
		for i := 0; i < 8; i++ {
			in, back := relabel(t, shuffled(mk(), r), freshIDs(r))
			got := sortByID(t, unlabel(t, build(in), back))
			if got != want {
				t.Errorf("%s: other ids (run %d) give another graph:\n%s", name, i, firstDiff(want, got))
				break
			}
		}
	}
}

// firstDiff shows the first line where two texts differ, with a little context.
func firstDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			lo := max(0, i-6)
			return fmt.Sprintf("line %d\n--- want ---\n%s\n--- got ---\n%s", i+1, strings.Join(x[lo:min(len(x), i+4)], "\n"), strings.Join(y[lo:min(len(y), i+4)], "\n"))
		}
	}
	return fmt.Sprintf("lengths %d and %d", len(x), len(y))
}

// ---- ESPORT Delta on the Active / Active pair oci ---------------------------------------------------------------------------

// esportDevice adds the entities of one device of the pair to a service's input: the SRT listener input and its input service (both
// shared by the services of the device) and, when asked, the 1080 transcode (named after the device's own input) and the 720
// transcode. id turns a base name into the id one installation gave the entity.
func esportDevice(f *fixture, id func(string) string, dev, name1080 string, with1080, with720 bool) {
	src, in := id(dev+"/src"), id(dev+"/in")
	f.member(Member{ID: src, VDCMID: id(dev), Kind: vdcm.KindSource, NativeID: dev + "-0001", Protocol: "SRT", Role: "source",
		Attrs: map[string]any{"metricTS": ":25002", "mode": "listener"}})
	f.member(Member{ID: in, VDCMID: id(dev), Kind: vdcm.KindInputService, NativeID: dev + "-0002", Name: name1080, SwRef: "1-65532-2-1-", Role: "input"})
	f.edge(src, in, vdcm.EdgeContains, nil)
	transcode := func(tag, name, swRef, kind string, outs []struct{ proto, addr, ref string }) {
		proc := id(dev + "/" + tag)
		f.member(Member{ID: proc, VDCMID: id(dev), Kind: vdcm.KindProcessingService, NativeID: dev + "-" + tag, Name: name, SwRef: swRef, Role: "processing",
			Attrs: map[string]any{"family": "transcode", "processingType": kind, "blocks": []string{"transcoding"}}})
		f.edge(in, proc, vdcm.EdgeProcesses, nil)
		for _, o := range outs {
			osvc, ts := id(dev+"/"+tag+"/osvc/"+o.proto), id(dev+"/"+tag+"/ts/"+o.proto)
			f.member(Member{ID: osvc, VDCMID: id(dev), Kind: vdcm.KindOutputService, NativeID: dev + "-" + tag + "-os-" + o.proto, Name: name, SwRef: o.ref + "1-",
				Protocol: o.proto, Role: "output", Attrs: map[string]any{"blocks": []string{"transcoding"}}})
			f.member(Member{ID: ts, VDCMID: id(dev), Kind: vdcm.KindOutputTS, NativeID: dev + "-" + tag + "-ts-" + o.proto, SwRef: o.ref + "-",
				Protocol: o.proto, Role: "output_ts", Attrs: map[string]any{"metricTS": o.addr}})
			f.edge(proc, osvc, vdcm.EdgeRoutes, nil)
			f.edge(ts, osvc, vdcm.EdgeContains, nil)
		}
	}
	if with1080 {
		transcode("p1080", name1080, "2-65534-0-1-", "FHD_Transcode", []struct{ proto, addr, ref string }{{"SRT", ":26000", "1-0-0-"}, {"HTTP", ":0", "1-65530-0-"}})
	}
	if with720 {
		transcode("p720", "ESPORT 720 SDR S", "2-65534-2-1-", "HD_Transcode", []struct{ proto, addr, ref string }{{"HTTP", ":0", "1-65530-1-"}})
	}
}

// esportInputs are the inputs of the three member services, as the loader reads them: ESPORT 1080 SDR S on the main device, ESPORT 1080 SDR N
// on the backup device (each device names its input service after its own 1080), and ESPORT 720 SDR S on both.
func esportInputs(id func(string) string) map[string]Input {
	mk := func(name string, east1080, west1080, both720 bool) Input {
		f := newFixture()
		f.in.ServiceID = id("svc/" + name)
		f.in.Groups = append(f.in.Groups, Group{ID: id("ha/oci"), Name: "oci", Type: "pair", SpareTotal: 1, Mode: HAModeActiveActive})
		if east1080 || both720 {
			f.device(id("east"), "vdcm-gw-tc-pkg-us-east", inGroup(id("ha/oci"), "main", bptr(true)))
			esportDevice(f, id, "east", "ESPORT 1080 SDR S", east1080, both720)
		}
		if west1080 || both720 {
			f.device(id("west"), "vdcm-gw-tc-pkg-us-west", inGroup(id("ha/oci"), "backup", bptr(true)))
			esportDevice(f, id, "west", "ESPORT 1080 SDR N", west1080, both720)
		}
		return f.in
	}
	return map[string]Input{
		"ESPORT 1080 SDR S": mk("ESPORT 1080 SDR S", true, false, false),
		"ESPORT 1080 SDR N": mk("ESPORT 1080 SDR N", false, true, false),
		"ESPORT 720 SDR S":  mk("ESPORT 720 SDR S", false, false, true),
	}
}

// esportPicture builds the merged picture the way Store.Shared does (orderShared, then Union) from the members in the order given,
// with the service ids and path versions of one installation.
func esportPicture(t *testing.T, id func(string) string, order []string, version map[string]int) (Graph, []Skipped, []placed) {
	t.Helper()
	ins := esportInputs(id)
	var have []placed
	for _, name := range order {
		g := BuildChecked(ins[name])
		have = append(have, placed{SharedService{ID: ins[name].ServiceID, Name: name, Functions: []string{"transcode"}, Health: HealthOK},
			Stored{Version: version[name], ComputedAt: time.Date(2026, 11, 24, 0, 0, version[name], 0, time.UTC), Graph: g}})
	}
	ordered := orderShared(have)
	parts := make([]sharedPart, 0, len(ordered))
	for _, p := range ordered {
		parts = append(parts, sharedPart{ID: p.ID, Graph: p.st.Graph})
	}
	g, skipped := Union(parts)
	return g, skipped, ordered
}

// The lab and the k3s install as they were on 2026-11-24 (the first eight characters of the real service ids), and many installations
// made up at random: the same picture in every one, with all three members drawn.
func TestESPORTMergedPictureIsAFunctionOfTheDeviceData(t *testing.T) {
	type install struct {
		name    string
		svc     map[string]string
		version map[string]int
	}
	installs := []install{
		{"lab", map[string]string{"ESPORT 1080 SDR N": "e67a5deb", "ESPORT 1080 SDR S": "14cfa603", "ESPORT 720 SDR S": "7f6b42e5"},
			map[string]int{"ESPORT 1080 SDR N": 44, "ESPORT 1080 SDR S": 1, "ESPORT 720 SDR S": 2}},
		{"k3s", map[string]string{"ESPORT 1080 SDR N": "1e841a45", "ESPORT 1080 SDR S": "90a74970", "ESPORT 720 SDR S": "eb64840d"},
			map[string]int{"ESPORT 1080 SDR N": 14, "ESPORT 1080 SDR S": 51, "ESPORT 720 SDR S": 4}},
	}
	r := rand.New(rand.NewSource(1124))
	for i := 0; i < 40; i++ {
		fresh := freshIDs(r)
		svc := map[string]string{}
		for _, n := range []string{"ESPORT 1080 SDR N", "ESPORT 1080 SDR S", "ESPORT 720 SDR S"} {
			svc[n] = fresh()
		}
		installs = append(installs, install{fmt.Sprintf("random %d", i), svc,
			map[string]int{"ESPORT 1080 SDR N": 1 + r.Intn(60), "ESPORT 1080 SDR S": 1 + r.Intn(60), "ESPORT 720 SDR S": 1 + r.Intn(60)}})
	}
	var want string
	for _, inst := range installs {
		fresh := freshIDs(r)
		ids := map[string]string{}
		back := map[string]string{}
		id := func(base string) string {
			if strings.HasPrefix(base, "svc/") {
				n := inst.svc[strings.TrimPrefix(base, "svc/")]
				back[n] = base
				return n
			}
			if _, ok := ids[base]; !ok {
				ids[base] = fresh()
				back[ids[base]] = base
			}
			return ids[base]
		}
		order := []string{"ESPORT 1080 SDR N", "ESPORT 1080 SDR S", "ESPORT 720 SDR S"}
		r.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
		g, skipped, ordered := esportPicture(t, id, order, inst.version)
		if len(skipped) != 0 {
			t.Fatalf("%s: members left out of the picture: %+v", inst.name, skipped)
		}
		if ordered[0].Name != "ESPORT 1080 SDR N" {
			t.Errorf("%s: anchor %s, want the first by name", inst.name, ordered[0].Name)
		}
		got := sortByID(t, unlabel(t, g, back))
		if want == "" {
			want = got
			checkESPORTPicture(t, g)
			continue
		}
		if got != want {
			t.Fatalf("%s draws another picture:\n%s", inst.name, firstDiff(want, got))
		}
	}
	file := filepath.Join("testdata", "shared_esport_delta.golden.json")
	if *update {
		if err := os.WriteFile(file, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	golden, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/path -run ESPORT -update)", err)
	}
	if string(golden) != want {
		t.Errorf("the picture differs from %s (run with -update to accept)\n%s", file, firstDiff(string(golden), want))
	}
}

// checkESPORTPicture says what the picture must show: one stage, the Active / Active pair, on each device its input, its own 1080
// transcode and the 720 transcode, every output in place.
func checkESPORTPicture(t *testing.T, g Graph) {
	t.Helper()
	if len(g.Stages) != 1 {
		t.Fatalf("%d stages, want 1", len(g.Stages))
	}
	st := g.Stages[0]
	if st.Redundancy != RedPair || !st.ActiveActive() || st.HAGroup.Devices != nil {
		t.Errorf("stage %+v group %+v, want the Active / Active pair", st, st.HAGroup)
	}
	want := map[string][]string{"vdcm-gw-tc-pkg-us-east": {"Transcode · ESPORT 1080 SDR S", "Transcode · ESPORT 720 SDR S"}, "vdcm-gw-tc-pkg-us-west": {"Transcode · ESPORT 1080 SDR N", "Transcode · ESPORT 720 SDR S"}}
	if len(st.Hops) != 2 {
		t.Fatalf("%d hops, want 2", len(st.Hops))
	}
	for _, h := range st.Hops {
		var lanes []string
		for _, l := range h.Lanes {
			lanes = append(lanes, l.Label)
		}
		sort.Strings(lanes)
		if strings.Join(lanes, "|") != strings.Join(want[h.VDCM.Name], "|") {
			t.Errorf("%s: lanes %v, want %v", h.VDCM.Name, lanes, want[h.VDCM.Name])
		}
		outs := 0
		for _, n := range h.Outputs {
			if n.Entity.Kind == string(vdcm.KindOutputTS) {
				outs++
			}
		}
		if outs != 3 || len(h.Inputs) != 1 || len(h.Services) != 2 {
			t.Errorf("%s: %d outputs, %d inputs, services %v; want 3, 1 and two services", h.VDCM.Name, outs, len(h.Inputs), h.Services)
		}
	}
	if v := Protection(g); v != nil && v.OnAir == OnAirBackup {
		t.Errorf("the picture of an Active / Active pair is on a backup: %+v", v)
	}
}

// The orders the two installations used before the fix (the anchor was the smallest service id, the others joined by name in one
// pass): in either order no member is left out now, and both give the picture of the ordered members.
func TestESPORTUnionDrawsAMemberThatSharesWithALaterOne(t *testing.T) {
	id := func(s string) string { return s }
	ins := esportInputs(id)
	part := func(name string) sharedPart {
		return sharedPart{ID: ins[name].ServiceID, Graph: BuildChecked(ins[name])}
	}
	lab, ls := Union([]sharedPart{part("ESPORT 1080 SDR S"), part("ESPORT 1080 SDR N"), part("ESPORT 720 SDR S")})
	k3s, ks := Union([]sharedPart{part("ESPORT 1080 SDR N"), part("ESPORT 1080 SDR S"), part("ESPORT 720 SDR S")})
	if len(ls) != 0 || len(ks) != 0 {
		t.Fatalf("left out: lab order %+v, k3s order %+v", ls, ks)
	}
	checkESPORTPicture(t, lab)
	checkESPORTPicture(t, k3s)
	// A member that shares nothing with any other is still left out, with the reason, and changes nothing.
	f := newFixture()
	f.device("v-x", "elsewhere")
	f.gateway("v-x", "x", "UDP", "233.1.1.1:5000", "UDP", "233.1.1.2:5000")
	alone, as := Union([]sharedPart{part("ESPORT 1080 SDR N"), {ID: "svc-x", Graph: Build(f.in)}, part("ESPORT 1080 SDR S"), part("ESPORT 720 SDR S")})
	if len(as) != 1 || as[0].ID != "svc-x" || as[0].Reason != "it has no input or output in common with the others on the path" {
		t.Fatalf("skipped %+v", as)
	}
	if unlabel(t, alone, nil) != unlabel(t, k3s, nil) {
		t.Errorf("a member left out changed the picture")
	}
}

// The label names every shared input, by device, whatever order the rows come in.
func TestInputLabelIsAFunctionOfTheDevices(t *testing.T) {
	in := []sharedInput{{"ESPORT 1080 SDR N", "vdcm-gw-tc-pkg-us-west", "1-65532-2-1-"}, {"ESPORT 1080 SDR S", "vdcm-gw-tc-pkg-us-east", "1-65532-2-1-"}}
	for _, c := range [][]sharedInput{in, {in[1], in[0]}} {
		if got := inputLabel(c); got != "ESPORT 1080 SDR S / ESPORT 1080 SDR N" {
			t.Errorf("%v: %q", c, got)
		}
	}
	same := []sharedInput{{"Halcyon Channel", "MEG", "1"}, {"halcyon channel", "MEG 2", "1"}}
	if got := inputLabel(same); got != "Halcyon Channel" {
		t.Errorf("one name, two inputs: %q", got)
	}
	many := []sharedInput{{"D", "d", ""}, {"A", "a", ""}, {"C", "c", ""}, {"B", "b", ""}, {"E", "e", ""}}
	if got := inputLabel(many); got != "A / B / C +2 more" {
		t.Errorf("many: %q", got)
	}
	if got := inputLabel(nil); got != "" {
		t.Errorf("none: %q", got)
	}
}

// The rule before the fix, replayed on the unchanged join step (unionBuilder.add): the anchor was the member with the most stages and
// the smallest service id, the others joined by name in one pass, and a member that shared nothing with the members before it was left
// out. With the service ids of the two installations it gives the two screenshots: the lab draws ESPORT 1080 SDR S and leaves out N, k3s
// draws N and leaves out S.
func TestESPORTOldOnePassRuleGivesBothScreenshots(t *testing.T) {
	onePass := func(order []sharedPart) (drawn, skipped []string) {
		u := &unionBuilder{hops: map[hopID]*Hop{}, stageOf: map[int]*Stage{}, edges: map[string]*Edge{}, unres: map[string]*Unresolved{},
			entityAt: map[string]hopID{}, blocks: map[string]*Block{}, members: map[string]map[string]bool{}}
		for i, p := range order {
			if u.add(i, p.ID, clone(p.Graph)) != "" {
				skipped = append(skipped, p.ID)
				continue
			}
			drawn = append(drawn, p.ID)
		}
		return drawn, skipped
	}
	for _, c := range []struct {
		install string
		ids     map[string]string
		leftOut string
		anchor  string
	}{
		{"lab", map[string]string{"ESPORT 1080 SDR N": "e67a5deb", "ESPORT 1080 SDR S": "14cfa603", "ESPORT 720 SDR S": "7f6b42e5"}, "ESPORT 1080 SDR N", "ESPORT 1080 SDR S"},
		{"k3s", map[string]string{"ESPORT 1080 SDR N": "1e841a45", "ESPORT 1080 SDR S": "90a74970", "ESPORT 720 SDR S": "eb64840d"}, "ESPORT 1080 SDR S", "ESPORT 1080 SDR N"},
	} {
		id := func(s string) string {
			if n, ok := c.ids[strings.TrimPrefix(s, "svc/")]; ok && strings.HasPrefix(s, "svc/") {
				return n
			}
			return s
		}
		ins := esportInputs(id)
		// The old order: smallest id first (all three have one stage), then by name.
		anchor := ""
		for name, sid := range c.ids {
			if anchor == "" || sid < c.ids[anchor] {
				anchor = name
			}
		}
		order := []sharedPart{{ID: c.ids[anchor], Graph: BuildChecked(ins[anchor])}}
		for _, name := range []string{"ESPORT 1080 SDR N", "ESPORT 1080 SDR S", "ESPORT 720 SDR S"} {
			if name != anchor {
				order = append(order, sharedPart{ID: c.ids[name], Graph: BuildChecked(ins[name])})
			}
		}
		_, skipped := onePass(order)
		if anchor != c.anchor || len(skipped) != 1 || skipped[0] != c.ids[c.leftOut] {
			t.Errorf("%s: anchor %s, left out %v; the screenshot drew %s and left out %s", c.install, anchor, skipped, c.anchor, c.leftOut)
		}
	}
}
