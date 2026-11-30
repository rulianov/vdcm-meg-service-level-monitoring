package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

func errorsIs(err, target error) bool { return errors.Is(err, target) }

// upstreamOf returns the single From of the edges of a kind that end at to.
func fromOf(inv Inventory, kind EdgeKind, to Ref) []Ref {
	var out []Ref
	for _, e := range inv.Edges {
		if e.Kind == kind && e.To == to {
			out = append(out, e.From)
		}
	}
	return out
}

func toOf(inv Inventory, kind EdgeKind, from Ref) []Ref {
	var out []Ref
	for _, e := range inv.Edges {
		if e.Kind == kind && e.From == from {
			out = append(out, e.To)
		}
	}
	return out
}

// chainKinds walks upstream from an output service and returns the kinds on the
// way: output TS (its parent), then the routed upstream, then through
// processing back to the source.
func chainKinds(t *testing.T, inv Inventory, osID string) []Kind {
	t.Helper()
	os := Ref{KindOutputService, osID}
	kinds := []Kind{}
	if ts := fromOf(inv, EdgeContains, os); len(ts) == 1 {
		kinds = append(kinds, ts[0].Kind)
	} else {
		t.Fatalf("%v has %d parents", os, len(ts))
	}
	kinds = append(kinds, KindOutputService)
	ups := fromOf(inv, EdgeRoutes, os)
	if len(ups) != 1 {
		t.Fatalf("%v is routed from %d upstreams: %v", os, len(ups), ups)
	}
	cur := ups[0]
	for {
		kinds = append(kinds, cur.Kind)
		switch cur.Kind {
		case KindProfile:
			owners := fromOf(inv, EdgeContains, cur)
			if len(owners) != 1 {
				t.Fatalf("profile %v has %d owners", cur, len(owners))
			}
			cur = owners[0]
		case KindProcessingService:
			ins := fromOf(inv, EdgeProcesses, cur)
			main := []Ref{}
			for _, e := range inv.Edges {
				if e.Kind == EdgeProcesses && e.To == cur && e.Attrs["role"] == "main" {
					main = append(main, e.From)
				}
			}
			if len(main) != 1 {
				t.Fatalf("processing %v has %d main inputs (of %d feeding edges)", cur, len(main), len(ins))
			}
			cur = main[0]
		case KindInputService:
			srcs := fromOf(inv, EdgeContains, cur)
			if len(srcs) != 1 {
				t.Fatalf("input service %v has %d sources", cur, len(srcs))
			}
			cur = srcs[0]
		case KindSource:
			// reverse the list: source first
			for i, j := 0, len(kinds)-1; i < j; i, j = i+1, j-1 {
				kinds[i], kinds[j] = kinds[j], kinds[i]
			}
			return kinds
		default:
			t.Fatalf("unexpected %v in the chain", cur)
		}
	}
}

func TestRealTranscoderChain(t *testing.T) {
	// 192.0.2.101 (xcoder-03): its LinearTranscodeServices list answers 500, yet
	// source -> input service -> processing -> output service -> output TS
	// exists for every output service.
	inv, _ := readInventory(t, "192.0.2.101")
	want := []Kind{KindSource, KindInputService, KindProcessingService, KindOutputService, KindOutputTS}
	for _, os := range inv.ByKind(KindOutputService) {
		if got := chainKinds(t, inv, os.NativeID); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: chain %v, want %v", os.Name, got, want)
		}
	}
	// The snapshot says what it could not read.
	if !inv.Partial() || !inv.KindFailed(KindProcessingService) {
		t.Errorf("failed kinds %v", inv.FailedKinds)
	}
	var warned bool
	for _, w := range inv.Warnings {
		if contains(w, "/api/v2/LinearTranscodeServices") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no warning for the 500: %v", inv.Warnings)
	}
	var lt *EndpointFailure
	for i := range inv.Failures {
		if contains(inv.Failures[i].Path, "LinearTranscodeServices") {
			lt = &inv.Failures[i]
		}
	}
	if lt == nil || !errorsIs(lt.Err, ErrEndpointFailed) {
		t.Errorf("failure %+v", lt)
	}
	// The three processing services are present, built from BulkAlternates.
	procs := inv.ByKind(KindProcessingService)
	if len(procs) != 3 {
		t.Fatalf("%d processing services", len(procs))
	}
	wantNames := map[string]bool{"Halcyon Channel": true, "ULTRA Champions League": true, "ULTRA Champions League#1": true}
	for _, p := range procs {
		if p.Attrs["detailUnavailable"] != true || !wantNames[p.Name] || p.Attrs["family"] != "linear_transcode" {
			t.Errorf("processing %+v", p)
		}
		if p.Attrs["usertag"] != p.Name {
			t.Errorf("usertag %v", p.Attrs["usertag"])
		}
		delete(wantNames, p.Name)
	}
	// The failed list does not hide the census: BulkAlternates, read in full, names exactly these three.
	if len(inv.ProcessingCensus) != 3 {
		t.Errorf("census %v, want the 3 processing services", inv.ProcessingCensus)
	}
	for _, p := range procs {
		if !inv.ProcessingCensus[p.NativeID] || inv.ProcessingAbsent(p.NativeID) {
			t.Errorf("%s is in the census: %v", p.Name, inv.ProcessingCensus)
		}
	}
	if !inv.ProcessingAbsent("00000000-0000-0000-0000-000000000000") {
		t.Error("a service that BulkAlternates does not list is absent")
	}
	// The decode list is forbidden for the guest account: capability off.
	if !inv.KindFailed(KindDecodeOutput) {
		t.Errorf("decode_output not reported: %v", inv.FailedKinds)
	}
	// Loop-through TSs hang off their sources.
	if n := len(inv.EdgesOf(EdgeTSRoutes)); n != 3 {
		t.Errorf("%d ts_routes edges, want 3", n)
	}
}

// On every captured device the census equals the ids of its processing services (the working processing lists and
// BulkAlternates agree; the decoder's decode service is in it too), so absence from it is a sound reason to age one out.
func TestRealProcessingCensusEqualsTheProcessingServices(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			if inv.ProcessingCensus == nil {
				t.Fatalf("no census (%d processing services)", countKind(inv, KindProcessingService))
			}
			ids := map[string]bool{}
			for _, e := range inv.ByKind(KindProcessingService) {
				ids[e.NativeID] = true
			}
			if !reflect.DeepEqual(inv.ProcessingCensus, ids) {
				t.Errorf("census has %d ids, the entities %d", len(inv.ProcessingCensus), len(ids))
			}
			for id := range ids {
				if inv.ProcessingAbsent(id) {
					t.Errorf("%s is listed yet absent", id)
				}
			}
		})
	}
}

// Fixture C of an internal note that is not part of this repository: the owner replaces a transcode of xCoder-03 between two
// reads (a new GUID in BulkAlternates and in the routing's processedService.sourceId), and the processing list keeps
// failing. The second inventory's census lacks the old GUID, and its entities and edges hold only the new one.
func TestRealReplacedTranscodeLeavesTheCensus(t *testing.T) {
	first, _ := readInventory(t, "192.0.2.101")
	var oldID string // the smallest id of a transcode that feeds an output service
	for id := range first.ProcessingCensus {
		if len(toOf(first, EdgeRoutes, Ref{KindProcessingService, id})) > 0 && (oldID == "" || id < oldID) {
			oldID = id
		}
	}
	if oldID == "" {
		t.Fatal("no routed processing service in the capture")
	}
	const newID = "fffffff0-0000-4000-8000-000000000001"
	r := newReplay(t, "192.0.2.101")
	for _, p := range []string{"/api/v2/ProcessingServices/BulkAlternates", "/api/v3/OutputServiceRoutings", "/api/v2/OutputServices/BulkAlternates"} {
		r.editBody(p, func(b json.RawMessage) json.RawMessage { return bytes.ReplaceAll(b, []byte(oldID), []byte(newID)) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	second, err := r.client(t).Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.ProcessingCensus) != len(first.ProcessingCensus) || second.ProcessingCensus[oldID] || !second.ProcessingCensus[newID] {
		t.Fatalf("census after the replacement: %d ids, old listed %v, new listed %v", len(second.ProcessingCensus), second.ProcessingCensus[oldID], second.ProcessingCensus[newID])
	}
	if !second.ProcessingAbsent(oldID) || second.ProcessingAbsent(newID) || first.ProcessingAbsent(oldID) {
		t.Error("the replaced GUID is absent from the second census only")
	}
	if !second.KindFailed(KindProcessingService) {
		t.Errorf("the processing list still fails: %v", second.FailedKinds)
	}
	if _, ok := second.Find(KindProcessingService, oldID); ok {
		t.Error("the snapshot still holds the replaced processing service")
	}
	newRef := Ref{KindProcessingService, newID}
	if _, ok := second.Find(KindProcessingService, newID); !ok {
		t.Fatal("the snapshot lacks the new processing service")
	}
	for _, e := range second.Edges {
		if e.From.NativeID == oldID || e.To.NativeID == oldID {
			t.Errorf("an edge still names the replaced service: %s %v -> %v", e.Kind, e.From, e.To)
		}
	}
	if len(fromOf(second, EdgeProcesses, newRef)) == 0 || len(toOf(second, EdgeRoutes, newRef)) == 0 {
		t.Errorf("the new service is linked: in %v, out %v", fromOf(second, EdgeProcesses, newRef), toOf(second, EdgeRoutes, newRef))
	}
	if len(second.ByKind(KindProcessingService)) != len(first.ByKind(KindProcessingService)) {
		t.Errorf("%d processing services after, %d before", len(second.ByKind(KindProcessingService)), len(first.ByKind(KindProcessingService)))
	}
}

func TestRealPackagerSiteGraph(t *testing.T) {
	// 203.0.113.103: 4 ABR services with their profiles, each profile's output
	// service and SPTS, and 5 packagers linked to the SPTSs through
	// ats[].outputTSId.
	inv, _ := readInventory(t, "203.0.113.103")
	var abr []Entity
	for _, p := range inv.ByKind(KindProcessingService) {
		if p.Attrs["family"] == "abr" {
			abr = append(abr, p)
		}
	}
	if len(abr) != 4 {
		t.Fatalf("%d ABR services", len(abr))
	}
	routed := map[string]bool{}
	for _, r := range rawList(t, "203.0.113.103", "api_v3_OutputServiceRoutings", "OutputServiceRoutings") {
		for _, id := range jsonPathStrings(r, "processedService", "sourceId") {
			routed[id] = true
		}
	}
	profiles, profilesWithOutput := 0, 0
	for _, a := range abr {
		ps := toOf(inv, EdgeContains, a.Ref())
		if want := a.Attrs["profileCount"]; len(ps) != want {
			t.Errorf("%s: %d profiles, profileCount %v", a.Name, len(ps), want)
		}
		profiles += len(ps)
		for _, pr := range ps {
			// Every profile that a routing names feeds an output service whose
			// SPTS exists. (Two profiles of the lab device have no output.)
			oss := toOf(inv, EdgeRoutes, pr)
			if len(oss) == 0 && routed[pr.NativeID] {
				t.Errorf("profile %v of %s is routed in the capture but feeds no output service", pr, a.Name)
			}
			if len(oss) > 0 {
				profilesWithOutput++
			}
			for _, o := range oss {
				ts := fromOf(inv, EdgeContains, o)
				if len(ts) != 1 {
					t.Errorf("output service %v has %d TSs", o, len(ts))
					continue
				}
				e, _ := inv.Find(KindOutputTS, ts[0].NativeID)
				if e.Attrs["spts"] != true {
					t.Errorf("output TS %v is not an SPTS: %v", ts[0], e.Attrs)
				}
			}
		}
	}
	if profiles != countKind(inv, KindProfile) || profiles != 9 {
		t.Errorf("%d profiles linked, %d entities", profiles, countKind(inv, KindProfile))
	}
	routedProfiles := 0
	for id := range routed {
		if _, ok := inv.Find(KindProfile, id); ok {
			routedProfiles++
		}
	}
	if profilesWithOutput != routedProfiles || routedProfiles != 7 {
		t.Errorf("%d profiles feed an output service, the routings name %d", profilesWithOutput, routedProfiles)
	}
	// Every ABR output service has the full chain.
	want := []Kind{KindSource, KindInputService, KindProcessingService, KindProfile, KindOutputService, KindOutputTS}
	abrChains := 0
	for _, os := range inv.ByKind(KindOutputService) {
		if os.Attrs["upstreamEntityKind"] == string(KindProfile) {
			abrChains++
			if got := chainKinds(t, inv, os.NativeID); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: chain %v, want %v", os.Name, got, want)
			}
		}
	}
	if abrChains == 0 {
		t.Error("no ABR output service")
	}
	// The ABR routing's sourceUrl is only the collection URL: the owner of the
	// profile is found through the ABR list. Check a known one.
	hbo := Ref{KindProfile, "0cd7b976-1f6e-4185-84b7-e6e93bc2abb9"}
	owner := fromOf(inv, EdgeContains, hbo)
	if len(owner) != 1 || owner[0] != (Ref{KindProcessingService, "aecda312-be0a-4716-85f7-cd4e8a3d1785"}) {
		t.Errorf("owner of the hbx+ profile: %v", owner)
	}
	// Packagers.
	pk := inv.ByKind(KindPackager)
	if len(pk) != 5 {
		t.Fatalf("%d packagers", len(pk))
	}
	wantTS := map[string][]string{
		"ru":     {"00010000-0000-0003-0000-000000000001"},
		"AP-Bot": {"00010000-0000-000c-0000-000000000001", "00010000-0000-000e-0000-000000000001", "00010000-0000-0010-0000-000000000001"},
		"warden": {"00010000-0000-0000-0000-000000000001"},
		"hbx+":   {"00010000-0000-0006-0000-000000000001", "00010000-0000-0007-0000-000000000001"},
		"tshttp": nil,
	}
	for _, p := range pk {
		var got []string
		for _, ts := range toOf(inv, EdgePackages, p.Ref()) {
			if ts.Kind != KindOutputTS {
				t.Errorf("%s packages a %v", p.Name, ts)
			}
			if _, ok := inv.Find(KindOutputTS, ts.NativeID); !ok {
				t.Errorf("%s packages unknown TS %v", p.Name, ts)
			}
			got = append(got, ts.NativeID)
		}
		sortStrings(got)
		w := wantTS[p.Name]
		sortStrings(w)
		if !reflect.DeepEqual(got, w) {
			t.Errorf("packager %s reads %v, want %v", p.Name, got, w)
		}
	}
	// Formats.
	fm := inv.ByKind(KindPackagerFormat)
	if len(fm) != 5 {
		t.Fatalf("%d formats", len(fm))
	}
	states := map[string]int{}
	protos := map[string]int{}
	for _, f := range fm {
		states[f.Attrs["publishState"].(string)]++
		protos[f.Protocol]++
		if len(fromOf(inv, EdgeContains, f.Ref())) != 1 {
			t.Errorf("format %s has no packager", f.Name)
		}
	}
	if states["enabled"] != 4 || states["auto"] != 1 || protos["DASH"] != 4 || protos["CMAF"] != 1 {
		t.Errorf("publish states %v protocols %v", states, protos)
	}
	// Upstream: its XGRESS sources come from the big gateway's data address.
	for _, s := range inv.ByKind(KindSource) {
		if s.Attrs["inputType"] == "XGRESS" && s.Attrs["sender"] != "198.51.100.102" {
			t.Errorf("source %s sender %v", s.Name, s.Attrs["sender"])
		}
	}
}

func TestRealDecoderChain(t *testing.T) {
	// 192.0.2.100: a decode chain has no output service and no output TS.
	inv, _ := readInventory(t, "192.0.2.100")
	if countKind(inv, KindOutputService) != 0 || countKind(inv, KindOutputTS) != 0 {
		t.Fatalf("a decode chain has no output service or output TS: %v", counts(inv))
	}
	procs := inv.ByKind(KindProcessingService)
	outs := inv.ByKind(KindDecodeOutput)
	if len(procs) != 1 || len(outs) != 1 {
		t.Fatalf("%d processing services, %d decode outputs", len(procs), len(outs))
	}
	proc, out := procs[0], outs[0]
	if proc.Attrs["family"] != "decode" || proc.Name != "ESPORT" || out.Protocol != "SDI" || out.Attrs["interface"] != "SDI1" {
		t.Errorf("proc %+v out %+v", proc.Attrs, out.Attrs)
	}
	ins := fromOf(inv, EdgeProcesses, proc.Ref())
	if len(ins) != 1 || ins[0].Kind != KindInputService {
		t.Fatalf("decode input: %v", ins)
	}
	srcs := fromOf(inv, EdgeContains, ins[0])
	if len(srcs) != 1 || srcs[0].Kind != KindSource {
		t.Fatalf("input service source: %v", srcs)
	}
	if got := toOf(inv, EdgeProcesses, proc.Ref()); len(got) != 1 || got[0] != out.Ref() {
		t.Errorf("decode output link: %v", got)
	}
	// The decoder was captured with a Rest user: nothing failed.
	if inv.Partial() {
		t.Errorf("failed %v, warnings %v", inv.FailedKinds, inv.Warnings)
	}
	if proc.Attrs["blocks"] == nil || out.Attrs["blocks"] == nil {
		t.Error("decoding hint missing")
	}
}

func TestRealGatewayChains(t *testing.T) {
	for _, ip := range []string{"192.0.2.103", "203.0.113.104"} {
		t.Run(ip, func(t *testing.T) {
			inv, _ := readInventory(t, ip)
			passthrough, processed := 0, 0
			for _, os := range inv.ByKind(KindOutputService) {
				switch os.Attrs["upstreamKind"] {
				case "input":
					passthrough++
					if got := chainKinds(t, inv, os.NativeID); !reflect.DeepEqual(got, []Kind{KindSource, KindInputService, KindOutputService, KindOutputTS}) {
						t.Errorf("pass-through chain %v", got)
					}
				case "processed":
					processed++
					if got := chainKinds(t, inv, os.NativeID); !reflect.DeepEqual(got, []Kind{KindSource, KindInputService, KindProcessingService, KindOutputService, KindOutputTS}) {
						t.Errorf("processed chain %v", got)
					}
				default:
					t.Errorf("output service %s: upstream %v", os.Name, os.Attrs["upstreamKind"])
				}
			}
			if passthrough == 0 || processed == 0 {
				t.Errorf("pass-through %d, processed %d", passthrough, processed)
			}
		})
	}
	// The big gateway has a Zixi output.
	inv, _ := readInventory(t, "203.0.113.104")
	var z *Entity
	for _, e := range inv.ByKind(KindOutputTS) {
		if e.Attrs["outputType"] == "ZIXI" {
			e := e
			z = &e
		}
	}
	if z == nil {
		t.Fatal("no Zixi output")
	}
	if z.Protocol != "ZIXI" || z.Attrs["metricTS"] != ":26008" {
		t.Errorf("zixi output %+v", z)
	}
	if _, ok := hasKey(*z, KeyZixi, "zixi:decoder"); !ok {
		t.Errorf("zixi keys %v", z.Keys)
	}
	if _, ok := hasKey(*z, KeyZixi, "zixi:203.0.113.100:56001/decoder"); !ok {
		t.Errorf("zixi keys %v", z.Keys)
	}
}

func TestRealPassThroughOutputsKeyOnTheirSource(t *testing.T) {
	// The gateways emit the same 39 groups on different data networks; an
	// output multicast key carries its interface address as the sender.
	inv, _ := readInventory(t, "192.0.2.103")
	n := 0
	for _, e := range inv.ByKind(KindOutputTS) {
		if e.Attrs["outputType"] != "XGRESS" {
			continue
		}
		n++
		var udp *Key
		for i := range e.Keys {
			if e.Keys[i].Type == KeyUDP {
				udp = &e.Keys[i]
			}
		}
		if udp == nil || udp.Direction != DirOut || udp.Attrs["sender"] != "203.0.113.109" {
			t.Fatalf("%s: udp key %+v", e.Name, udp)
		}
	}
	if n == 0 {
		t.Fatal("no XGRESS output")
	}
}
