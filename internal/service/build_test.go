package service

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func r(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }

func e(k vdcm.Kind, id, name, proto string, attrs map[string]any) vdcm.Entity {
	return vdcm.Entity{Kind: k, NativeID: id, Name: name, Protocol: proto, Attrs: attrs}
}

func edge(kind vdcm.EdgeKind, from, to vdcm.Ref) vdcm.Edge {
	return vdcm.Edge{From: from, To: to, Kind: kind}
}

// A gateway: an MPTS source with three services, two routed to outputs.
func gateway() ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "UDP", nil),
		e(vdcm.KindInputService, "i1", "Skiff Action", "", nil),
		e(vdcm.KindInputService, "i2", "Skiff Comedy", "", nil),
		e(vdcm.KindInputService, "i3", "Unrouted", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil),
		e(vdcm.KindOutputService, "o1", "Skiff Action", "", nil),
		e(vdcm.KindOutputService, "o2", "Skiff Comedy", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i1")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i2")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i3")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i2"), r(vdcm.KindOutputService, "o2")),
	}
	return es, ed
}

func TestPassThroughServicesAreOnePerRoutedService(t *testing.T) {
	es, ed := gateway()
	got := Build(es, ed)
	if len(got) != 2 {
		t.Fatalf("an MPTS with two routed services is two services, not one; unrouted inputs are none: %d", len(got))
	}
	for _, c := range got {
		if !reflect.DeepEqual(c.Functions, []string{"passthrough"}) {
			t.Errorf("%s: %v", c.Name, c.Functions)
		}
		if c.Members[r(vdcm.KindSource, "S")] != RoleSource || c.Members[r(vdcm.KindOutputTS, "O")] != RoleOutputTS {
			t.Errorf("%s must list its source and output TS as context members: %v", c.Name, c.Members)
		}
	}
	if got[0].Name != "Skiff Action" || got[1].Name != "Skiff Comedy" || got[0].Anchor != "o1" {
		t.Fatalf("%+v", got)
	}
}

func TestABRChainIsOneServiceWithItsPackager(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "Program 1", "", nil),
		e(vdcm.KindProcessingService, "p", "Warden", "", map[string]any{"family": "abr", "processingType": "MultiRes"}),
		e(vdcm.KindProfile, "pr1", "1080p", "", nil), e(vdcm.KindProfile, "pr2", "720p", "", nil),
		e(vdcm.KindOutputService, "o1", "Warden (1080p)", "", nil), e(vdcm.KindOutputService, "o2", "Warden (720p)", "", nil),
		e(vdcm.KindOutputTS, "T1", "", "UDP", nil), e(vdcm.KindOutputTS, "T2", "", "UDP", nil),
		e(vdcm.KindPackager, "pk", "warden", "", nil),
		e(vdcm.KindPackagerFormat, "f1", "", "DASH", map[string]any{"formatType": "DASH_ISO"}),
		e(vdcm.KindPackagerFormat, "f2", "", "CMAF", map[string]any{"formatType": "CMAF"}),
		e(vdcm.KindInputService, "other", "Other", "", nil),
		e(vdcm.KindOutputService, "oo", "Other out", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "i"), r(vdcm.KindProcessingService, "p")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p"), r(vdcm.KindProfile, "pr1")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p"), r(vdcm.KindProfile, "pr2")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProfile, "pr1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProfile, "pr2"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T2"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgePackages, r(vdcm.KindPackager, "pk"), r(vdcm.KindOutputTS, "T1")),
		edge(vdcm.EdgePackages, r(vdcm.KindPackager, "pk"), r(vdcm.KindOutputTS, "T2")),
		edge(vdcm.EdgeContains, r(vdcm.KindPackager, "pk"), r(vdcm.KindPackagerFormat, "f1")),
		edge(vdcm.EdgeContains, r(vdcm.KindPackager, "pk"), r(vdcm.KindPackagerFormat, "f2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "TX"), r(vdcm.KindOutputService, "oo")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "other"), r(vdcm.KindOutputService, "oo")),
	}
	got := Build(es, ed)
	if len(got) != 2 {
		t.Fatalf("the ABR chain and the other service: %d", len(got))
	}
	var abr Component
	for _, c := range got {
		if c.Name == "Warden" {
			abr = c
		}
	}
	if abr.Name == "" {
		t.Fatalf("the processing service names the channel: %+v", got)
	}
	if want := []string{"abr", "cmaf", "dash", "transcode"}; !reflect.DeepEqual(abr.Functions, want) {
		t.Fatalf("functions %v, want %v", abr.Functions, want)
	}
	for _, ref := range []vdcm.Ref{r(vdcm.KindProfile, "pr1"), r(vdcm.KindProfile, "pr2"), r(vdcm.KindOutputService, "o1"),
		r(vdcm.KindOutputService, "o2"), r(vdcm.KindPackager, "pk"), r(vdcm.KindProcessingService, "p"), r(vdcm.KindInputService, "i")} {
		if _, ok := abr.Members[ref]; !ok {
			t.Errorf("missing member %v", ref)
		}
	}
	if abr.Anchor != "o1" || len(abr.Delivery) != 2 {
		t.Fatalf("anchor is the smallest delivery id: %+v", abr)
	}
}

// One input feeds an ABR ladder and, at the same time, a pass-through output
// (the lab service "novax"): one service, and its functions say both.
func TestServiceWithLadderAndPassThroughOutputHasBothFunctions(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "SRT", nil),
		e(vdcm.KindInputService, "i", "novax", "", nil),
		e(vdcm.KindProcessingService, "p", "novax", "", map[string]any{"family": "abr", "processingType": "MultiRes"}),
		e(vdcm.KindProfile, "pr1", "VideoProfile#1", "", nil),
		e(vdcm.KindOutputService, "o1", "novax (1080p)", "", map[string]any{"upstreamKind": "processed"}),
		e(vdcm.KindOutputService, "o2", "novax", "", map[string]any{"upstreamKind": "input"}),
		e(vdcm.KindOutputTS, "T1", "", "SRT", nil), e(vdcm.KindOutputTS, "T2", "", "SRT", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "i"), r(vdcm.KindProcessingService, "p")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p"), r(vdcm.KindProfile, "pr1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProfile, "pr1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T2"), r(vdcm.KindOutputService, "o2")),
	}
	got := Build(es, ed)
	if len(got) != 1 {
		t.Fatalf("one input feeding both is one service: %d", len(got))
	}
	if want := []string{"abr", "passthrough", "transcode"}; !reflect.DeepEqual(got[0].Functions, want) {
		t.Fatalf("functions %v, want %v", got[0].Functions, want)
	}
	// Without the pass-through output the service is only transcoded, as before.
	es[5].Attrs = map[string]any{"upstreamKind": "processed"}
	if want := []string{"abr", "transcode"}; !reflect.DeepEqual(Build(es, ed)[0].Functions, want) {
		t.Fatalf("functions %v, want %v", Build(es, ed)[0].Functions, want)
	}
}

func TestDecoderHasNoOutputServiceButIsAService(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "ESPORT", "", nil),
		e(vdcm.KindProcessingService, "d", "ESPORT", "", map[string]any{"family": "decode", "processingType": "Decode"}),
		e(vdcm.KindDecodeOutput, "sdi1", "SDI1", "SDI", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "i"), r(vdcm.KindProcessingService, "d")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindProcessingService, "d"), r(vdcm.KindDecodeOutput, "sdi1")),
	}
	got := Build(es, ed)
	if len(got) != 1 || got[0].Name != "ESPORT" || !reflect.DeepEqual(got[0].Functions, []string{"decode"}) {
		t.Fatalf("a decode chain is a service delivered at its decode output: %+v", got)
	}
}

func TestProtocolConversionAndAlternates(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "SRT", nil), e(vdcm.KindSource, "B", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "Main", "", nil), e(vdcm.KindInputService, "ib", "Backup", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil), e(vdcm.KindOutputService, "o", "Out", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "B"), r(vdcm.KindInputService, "ib")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeBackup, r(vdcm.KindInputService, "ib"), r(vdcm.KindOutputService, "o")),
	}
	got := Build(es, ed)
	if len(got) != 1 {
		t.Fatalf("a backup input belongs to the same service: %d", len(got))
	}
	if _, ok := got[0].Members[r(vdcm.KindInputService, "ib")]; !ok {
		t.Fatal("the backup input must be a member")
	}
	if want := []string{"passthrough", "protocol_conversion"}; !reflect.DeepEqual(got[0].Functions, want) {
		t.Fatalf("SRT in, UDP out is protocol conversion: %v", got[0].Functions)
	}
}

func TestDeterministicAndStable(t *testing.T) {
	es, ed := gateway()
	a := Build(es, ed)
	// Shuffle the input order.
	for i, j := 0, len(es)-1; i < j; i, j = i+1, j-1 {
		es[i], es[j] = es[j], es[i]
	}
	for i, j := 0, len(ed)-1; i < j; i, j = i+1, j-1 {
		ed[i], ed[j] = ed[j], ed[i]
	}
	b := Build(es, ed)
	if len(a) != len(b) {
		t.Fatal("order changed the result")
	}
	for i := range a {
		if a[i].Anchor != b[i].Anchor || a[i].Name != b[i].Name || !reflect.DeepEqual(a[i].Functions, b[i].Functions) || len(a[i].Members) != len(b[i].Members) {
			t.Fatalf("service %d differs when inputs are reordered:\n%+v\n%+v", i, a[i], b[i])
		}
	}
}

func TestNoServicesWithoutDelivery(t *testing.T) {
	es := []vdcm.Entity{e(vdcm.KindSource, "S", "", "UDP", nil), e(vdcm.KindInputService, "i", "x", "", nil)}
	ed := []vdcm.Edge{edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i"))}
	if got := Build(es, ed); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if got := Build(nil, nil); len(got) != 0 {
		t.Fatal("empty inventory")
	}
}

func TestLoopThroughOutputTSIsAService(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "SRT", nil),
		e(vdcm.KindOutputLTTS, "L1", "UDP 203.0.113.108:34001", "UDP", nil),
		e(vdcm.KindOutputLTTS, "L2", "SRT :26010", "SRT", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L1")),
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L2")),
	}
	cs := Build(es, ed)
	if len(cs) != 2 {
		t.Fatalf("each loop-through output is a service: %+v", cs)
	}
	c := cs[0]
	if c.Anchor != "ltts:L1" || c.Name != "UDP 203.0.113.108:34001" || c.Members[r(vdcm.KindSource, "S")] != RoleSource ||
		c.Members[r(vdcm.KindOutputLTTS, "L1")] != RoleOutputTS {
		t.Fatalf("%+v", c)
	}
	if !reflect.DeepEqual(c.Functions, []string{"passthrough", "protocol_conversion"}) {
		t.Fatalf("SRT in, UDP out: %v", c.Functions)
	}
	if !reflect.DeepEqual(cs[1].Functions, []string{"passthrough"}) {
		t.Fatalf("SRT in, SRT out: %v", cs[1].Functions)
	}
}

func TestLoopThroughTakesTheNameOfTheProgramItCarries(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "SRT caller 192.0.2.16:34001", "SRT", nil),
		e(vdcm.KindInputService, "P", "Halcyon Channel", "SRT", map[string]any{"channelId": "halcyon"}),
		e(vdcm.KindOutputLTTS, "L1", "UDP 203.0.113.108:34001", "UDP", map[string]any{"nameSource": "generated"}),
		e(vdcm.KindOutputLTTS, "L2", "Operator chosen", "UDP", map[string]any{"nameSource": "user"}),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "P")),
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L1")),
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L2")),
	}
	cs := Build(es, ed)
	if len(cs) != 2 {
		t.Fatalf("%+v", cs)
	}
	if c := cs[0]; c.Name != "Halcyon Channel" || c.ChannelID != "halcyon" || c.Members[r(vdcm.KindInputService, "P")] != RoleInput {
		t.Fatalf("a transparent pass-through is the channel it carries: %+v", c)
	}
	if cs[1].Name != "Operator chosen" {
		t.Fatalf("an operator's name for the output wins: %q", cs[1].Name)
	}

	// Several programs in the TS: the first by name, and how many more.
	es = append(es, e(vdcm.KindInputService, "Q", "Eurosprint", "SRT", nil))
	ed = append(ed, edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "Q")))
	if c := Build(es, ed)[0]; c.Name != "Eurosprint +1" || c.ChannelID != "" {
		t.Fatalf("%q %q", c.Name, c.ChannelID)
	}
}

func TestBackupTSIsAMemberOfTheServiceOfItsMainTS(t *testing.T) {
	// A loop-through service and an ordinary routed one, each with a backup TS behind its main source.
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "233.30.1.3:50000", "UDP", nil),
		e(vdcm.KindSource, "SB", "233.30.1.4:50000", "UDP", nil),
		e(vdcm.KindOutputLTTS, "L", "UDP 234.99.1.2:50000", "UDP", nil),
		e(vdcm.KindSource, "G", "", "UDP", nil),
		e(vdcm.KindSource, "GB", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "News", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil),
		e(vdcm.KindOutputService, "o", "News", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "S"), r(vdcm.KindSource, "SB")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "G"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "G"), r(vdcm.KindSource, "GB")),
	}
	cs := Build(es, ed)
	if len(cs) != 2 {
		t.Fatalf("%+v", cs)
	}
	for _, c := range cs {
		main, bk := r(vdcm.KindSource, "S"), r(vdcm.KindSource, "SB")
		if c.Anchor != "ltts:L" {
			main, bk = r(vdcm.KindSource, "G"), r(vdcm.KindSource, "GB")
		}
		if c.Members[main] != RoleSource || c.Members[bk] != RoleSource {
			t.Errorf("%s: the backup TS belongs to the service with its main TS: %v", c.Name, c.Members)
		}
	}
}

// ---- legacy Build over the whole-lab corpus -------------------------------------------------------------------

var updateGolden = flag.Bool("update", false, "rewrite testdata/build_whole_lab.golden.txt")

type corpusEntity struct {
	ID, VDCMID, Kind, NativeID, SwRef, Name, Protocol string
	Attrs                                             map[string]any
}

type corpusEdge struct{ From, To, Kind string }

// corpusDevices reads internal/correlation/testdata/corpus/whole_lab.json (read-only: real lab entities, sanitised)
// and returns, per device name in order, the entities and the edges of that device.
func corpusDevices(t testing.TB) (names []string, ents map[string][]vdcm.Entity, edges map[string][]vdcm.Edge) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "correlation", "testdata", "corpus", "whole_lab.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Devices  []struct{ ID, Name string }
		Entities []corpusEntity
		Edges    []corpusEdge
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	byID := map[string]corpusEntity{}
	ents, edges = map[string][]vdcm.Entity{}, map[string][]vdcm.Edge{}
	for _, d := range c.Devices {
		names = append(names, d.ID)
	}
	sort.Strings(names)
	for _, ce := range c.Entities {
		byID[ce.ID] = ce
		ents[ce.VDCMID] = append(ents[ce.VDCMID], vdcm.Entity{Kind: vdcm.Kind(ce.Kind), NativeID: ce.NativeID, SwRef: ce.SwRef,
			Name: ce.Name, Protocol: ce.Protocol, Attrs: ce.Attrs})
	}
	for _, ce := range c.Edges {
		f, to := byID[ce.From], byID[ce.To]
		if f.VDCMID != to.VDCMID {
			continue
		}
		edges[f.VDCMID] = append(edges[f.VDCMID], vdcm.Edge{Kind: vdcm.EdgeKind(ce.Kind),
			From: vdcm.Ref{Kind: vdcm.Kind(f.Kind), NativeID: f.NativeID}, To: vdcm.Ref{Kind: vdcm.Kind(to.Kind), NativeID: to.NativeID}})
	}
	return names, ents, edges
}

// render prints components in a stable form: everything Build produced before WP3a, nothing it did not.
func render(cs []Component) string {
	var sb strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&sb, "service anchor=%s name=%q channel=%q functions=%v\n", c.Anchor, c.Name, c.ChannelID, c.Functions)
		var del []string
		for _, d := range c.Delivery {
			del = append(del, string(d.Kind)+"/"+d.NativeID)
		}
		fmt.Fprintf(&sb, "  delivery %v\n", del)
		var ms []string
		for ref, role := range c.Members {
			ms = append(ms, fmt.Sprintf("%s/%s=%s", ref.Kind, ref.NativeID, role))
		}
		sort.Strings(ms)
		for _, m := range ms {
			fmt.Fprintf(&sb, "  member %s\n", m)
		}
		var ls []string
		for ref, kind := range c.Legs {
			ls = append(ls, fmt.Sprintf("%s/%s=%s", ref.Kind, ref.NativeID, kind))
		}
		sort.Strings(ls)
		for _, l := range ls {
			fmt.Fprintf(&sb, "  leg %s\n", l)
		}
		for _, w := range c.Warnings {
			fmt.Fprintf(&sb, "  warning %s\n", w)
		}
	}
	return sb.String()
}

// Legacy Build must not change: testdata/build_whole_lab.golden.txt was written by the Build that existed before
// WP3a (the union of processes, routes, alternate, backup and merge edges), over every device of the whole-lab corpus.
func TestLegacyBuildUnchangedOnWholeLab(t *testing.T) {
	names, ents, edges := corpusDevices(t)
	var sb strings.Builder
	n := 0
	for _, dev := range names {
		cs := Build(ents[dev], edges[dev])
		n += len(cs)
		fmt.Fprintf(&sb, "== device %s: %d services\n%s", dev, len(cs), render(cs))
		// BuildWith with zero Options is Build.
		if got := render(BuildWith(ents[dev], edges[dev], Options{})); got != render(cs) {
			t.Fatalf("%s: BuildWith(Options{}) differs from Build", dev)
		}
	}
	if n == 0 {
		t.Fatal("the corpus produced no services")
	}
	path := filepath.Join("testdata", "build_whole_lab.golden.txt")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != sb.String() {
		t.Fatalf("legacy Build changed on the whole-lab corpus (see %s; run with -update only for an intended change)", path)
	}
}

// ---- carry-only membership (WP3a) ---------------------------------------------------------------------------

func carry(es []vdcm.Entity, ed []vdcm.Edge) []Component {
	return BuildWith(es, ed, Options{CarryOnly: true})
}

func byAnchor(t *testing.T, cs []Component, anchor string) Component {
	t.Helper()
	for _, c := range cs {
		if c.Anchor == anchor {
			return c
		}
	}
	t.Fatalf("no service with anchor %q in %d services", anchor, len(cs))
	return Component{}
}

func anchors(cs []Component) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Anchor)
	}
	return out
}

var (
	srcGP  = r(vdcm.KindSource, "SG")
	srcGPB = r(vdcm.KindSource, "SGB")
	isGP   = r(vdcm.KindInputService, "isGP")
	procGP = r(vdcm.KindProcessingService, "pGP")
	profGP = r(vdcm.KindProfile, "prGP")
	outGP  = r(vdcm.KindOutputService, "o26007")
	otsGP  = r(vdcm.KindOutputTS, "T26007")
	srcJeo = r(vdcm.KindSource, "SJ")
	isJeo  = r(vdcm.KindInputService, "isJ")
	srcSoc = r(vdcm.KindSource, "SS")
	isSoc  = r(vdcm.KindInputService, "isS")
	outSoc = r(vdcm.KindOutputService, "oSoccer")
	otsSoc = r(vdcm.KindOutputTS, "TSoccer")
	outJeo = r(vdcm.KindOutputService, "oJackpot")
	otsJeo = r(vdcm.KindOutputTS, "TJackpot")
)

// goldPlaza is the lab shape of "The Gold Plaza" on xCoder 01 (docs/REDUNDANCY_DESIGN.md section 1): an SRT main source
// with a TS backup, a processing service with the alternate input Jackpot (a backup edge), an output service
// whose alternate feeder is the Soccer input service, and Soccer's own pass-through service. With jackpotRoutes,
// Jackpot also has an output service of its own (it is a service of its own device in the real lab).
func goldPlaza(jackpotRoutes bool) ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "SG", "SRT caller 198.51.100.102:55010", "SRT", nil),
		e(vdcm.KindSource, "SGB", "SRT caller :55012", "SRT", nil),
		e(vdcm.KindInputService, "isGP", "The Gold Plaza", "", nil),
		e(vdcm.KindProcessingService, "pGP", "The Gold Plaza", "", map[string]any{"family": "linear_encode", "processingType": "Transcode"}),
		e(vdcm.KindProfile, "prGP", "VideoProfile#1", "", nil),
		e(vdcm.KindOutputService, "o26007", "The Gold Plaza", "", map[string]any{"upstreamKind": "processed"}),
		e(vdcm.KindOutputTS, "T26007", "SRT :26007", "SRT", nil),
		e(vdcm.KindSource, "SJ", "UDP 233.30.1.4:50000", "UDP", nil),
		e(vdcm.KindInputService, "isJ", "Jackpot", "", nil),
		e(vdcm.KindSource, "SS", "UDP 233.30.1.5:50000", "UDP", nil),
		e(vdcm.KindInputService, "isS", "Soccer", "", nil),
		e(vdcm.KindOutputService, "oSoccer", "Soccer", "", map[string]any{"upstreamKind": "input"}),
		e(vdcm.KindOutputTS, "TSoccer", "UDP 234.1.1.5:50000", "UDP", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, srcGP, isGP),
		edge(vdcm.EdgeTSBackup, srcGP, srcGPB),
		edge(vdcm.EdgeProcesses, isGP, procGP),
		edge(vdcm.EdgeContains, procGP, profGP),
		edge(vdcm.EdgeRoutes, profGP, outGP),
		edge(vdcm.EdgeContains, otsGP, outGP),
		edge(vdcm.EdgeContains, srcJeo, isJeo),
		edge(vdcm.EdgeBackup, isJeo, procGP),
		edge(vdcm.EdgeContains, srcSoc, isSoc),
		edge(vdcm.EdgeRoutes, isSoc, outSoc),
		edge(vdcm.EdgeContains, otsSoc, outSoc),
		edge(vdcm.EdgeAlternate, isSoc, outGP),
	}
	if jackpotRoutes {
		es = append(es, e(vdcm.KindOutputService, "oJackpot", "Jackpot", "", map[string]any{"upstreamKind": "input"}),
			e(vdcm.KindOutputTS, "TJackpot", "UDP 234.1.1.4:50000", "UDP", nil))
		ed = append(ed, edge(vdcm.EdgeRoutes, isJeo, outJeo), edge(vdcm.EdgeContains, otsJeo, outJeo))
	}
	return es, ed
}

func wantMembers(t *testing.T, c Component, want map[vdcm.Ref]string) {
	t.Helper()
	if !reflect.DeepEqual(c.Members, want) {
		t.Errorf("%s members:\n got %v\nwant %v", c.Name, c.Members, want)
	}
}

// The reported bug: alternates and backups of each other end up in one service. Legacy Build still does that; the
// carry-only model does not.
func TestCarryOnlyJackpotAndSoccerStaySeparate(t *testing.T) {
	es, ed := goldPlaza(false)
	if got := Build(es, ed); len(got) != 1 {
		t.Fatalf("legacy joins alternates and backups into one service: %v", anchors(got))
	}
	got := carry(es, ed)
	if want := []string{"o26007", "oSoccer"}; !reflect.DeepEqual(anchors(got), want) {
		t.Fatalf("anchors %v, want %v", anchors(got), want)
	}
	gp := byAnchor(t, got, "o26007")
	wantMembers(t, gp, map[vdcm.Ref]string{
		srcGP: RoleSource, isGP: RoleInput, procGP: RoleProcessing, profGP: RoleProfile, outGP: RoleOutput, otsGP: RoleOutputTS,
		srcGPB: RoleLeg,                  // the TS backup of the main source
		isJeo:  RoleLeg, srcJeo: RoleLeg, // Jackpot has no carry route of its own on this device
		isSoc: RoleLeg, srcSoc: RoleLeg, // Soccer has one: it stays a service of its own too
	})
	wantLegs := map[vdcm.Ref]string{srcGPB: "ts_backup", isJeo: "backup", srcJeo: "backup", isSoc: "alternate", srcSoc: "alternate"}
	if !reflect.DeepEqual(gp.Legs, wantLegs) {
		t.Errorf("legs %v, want %v", gp.Legs, wantLegs)
	}
	if gp.Name != "The Gold Plaza" || !reflect.DeepEqual(gp.Delivery, []vdcm.Ref{outGP}) || !reflect.DeepEqual(gp.Functions, []string{"encode"}) {
		t.Errorf("anchor, name, delivery and functions come from the carry members only (no protocol conversion from the UDP legs): %+v", gp)
	}
	soc := byAnchor(t, got, "oSoccer")
	wantMembers(t, soc, map[vdcm.Ref]string{srcSoc: RoleSource, isSoc: RoleInput, outSoc: RoleOutput, otsSoc: RoleOutputTS})
	if soc.Legs != nil || soc.Name != "Soccer" || !reflect.DeepEqual(soc.Functions, []string{"passthrough"}) {
		t.Errorf("%+v", soc)
	}
	for _, c := range got {
		if _, ok := c.Members[isJeo]; ok && c.Members[isJeo] != RoleLeg {
			t.Errorf("Jackpot has no carry route here: %+v", c)
		}
	}
}

// Three services: Jackpot is a service of its own as well when it has a carry route (on its own device in the lab).
func TestCarryOnlyLegWithOwnRouteIsAServiceAndALeg(t *testing.T) {
	es, ed := goldPlaza(true)
	got := carry(es, ed)
	if want := []string{"o26007", "oJackpot", "oSoccer"}; !reflect.DeepEqual(anchors(got), want) {
		t.Fatalf("anchors %v, want %v", anchors(got), want)
	}
	jeo := byAnchor(t, got, "oJackpot")
	wantMembers(t, jeo, map[vdcm.Ref]string{srcJeo: RoleSource, isJeo: RoleInput, outJeo: RoleOutput, otsJeo: RoleOutputTS})
	gp := byAnchor(t, got, "o26007")
	if gp.Members[isJeo] != RoleLeg || gp.Members[srcJeo] != RoleLeg || gp.Members[isSoc] != RoleLeg || gp.Members[srcSoc] != RoleLeg {
		t.Errorf("both legs are members of the owner too: %v", gp.Members)
	}
	if len(gp.Members) != 11 {
		t.Errorf("members %d: %v", len(gp.Members), gp.Members)
	}
}

// ts_backup sources are leg members of the service of their main source and never union services.
func TestCarryOnlyTSBackupSourcesAreLegs(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "233.30.1.3:50000", "UDP", nil),
		e(vdcm.KindSource, "B1", "233.30.1.4:50000", "UDP", nil),
		e(vdcm.KindSource, "B2", "233.30.1.6:50000", "UDP", nil),
		e(vdcm.KindOutputLTTS, "L", "UDP 234.99.1.2:50000", "UDP", nil),
		e(vdcm.KindSource, "G", "", "UDP", nil),
		e(vdcm.KindSource, "GB", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "News", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil),
		e(vdcm.KindOutputService, "o", "News", "", nil),
		// GB is also the main source of its own service, and the backup of G: two services, no union.
		e(vdcm.KindInputService, "ib", "Other", "", nil),
		e(vdcm.KindOutputTS, "OB", "", "UDP", nil),
		e(vdcm.KindOutputService, "ob", "Other", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, "S"), r(vdcm.KindOutputLTTS, "L")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "S"), r(vdcm.KindSource, "B1")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "S"), r(vdcm.KindSource, "B2")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "G"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i"), r(vdcm.KindOutputService, "o")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "G"), r(vdcm.KindSource, "GB")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "GB"), r(vdcm.KindInputService, "ib")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "OB"), r(vdcm.KindOutputService, "ob")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "ib"), r(vdcm.KindOutputService, "ob")),
	}
	if got := Build(es, ed); len(got) != 3 {
		t.Fatalf("legacy: %v", anchors(got))
	}
	cs := carry(es, ed)
	if want := []string{"ltts:L", "o", "ob"}; !reflect.DeepEqual(anchors(cs), want) {
		t.Fatalf("anchors %v, want %v", anchors(cs), want)
	}
	lt := byAnchor(t, cs, "ltts:L")
	if lt.Members[r(vdcm.KindSource, "S")] != RoleSource || lt.Members[r(vdcm.KindSource, "B1")] != RoleLeg || lt.Members[r(vdcm.KindSource, "B2")] != RoleLeg {
		t.Errorf("loop-through: %v", lt.Members)
	}
	if want := map[vdcm.Ref]string{r(vdcm.KindSource, "B1"): "ts_backup", r(vdcm.KindSource, "B2"): "ts_backup"}; !reflect.DeepEqual(lt.Legs, want) {
		t.Errorf("legs %v", lt.Legs)
	}
	main := byAnchor(t, cs, "o")
	if main.Members[r(vdcm.KindSource, "G")] != RoleSource || main.Members[r(vdcm.KindSource, "GB")] != RoleLeg {
		t.Errorf("routed service: %v", main.Members)
	}
	if main.Members[r(vdcm.KindInputService, "ib")] != "" {
		t.Errorf("the backup's own service does not leak into the main one: %v", main.Members)
	}
	other := byAnchor(t, cs, "ob")
	if other.Members[r(vdcm.KindSource, "GB")] != RoleSource || other.Legs != nil {
		t.Errorf("a backup TS that routes elsewhere is the source of its own service: %+v", other)
	}
}

// Alternate, backup and merge on an output service: none unions, every feeder is a leg.
func TestCarryOnlyAlternateBackupAndMergeOnAnOutputService(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "SM", "", "UDP", nil), e(vdcm.KindInputService, "main", "Main", "", nil),
		e(vdcm.KindSource, "SA", "", "UDP", nil), e(vdcm.KindInputService, "alt", "Alternate", "", nil),
		e(vdcm.KindSource, "SG", "", "UDP", nil), e(vdcm.KindInputService, "merged", "Extra audio", "", nil),
		e(vdcm.KindSource, "SGB", "", "UDP", nil), e(vdcm.KindInputService, "mbk", "Extra audio backup", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil), e(vdcm.KindOutputService, "out", "Out", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SM"), r(vdcm.KindInputService, "main")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SA"), r(vdcm.KindInputService, "alt")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SG"), r(vdcm.KindInputService, "merged")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SGB"), r(vdcm.KindInputService, "mbk")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "main"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeAlternate, r(vdcm.KindInputService, "alt"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeBackup, r(vdcm.KindInputService, "alt"), r(vdcm.KindOutputService, "out")), // also a backup: the smaller kind wins
		edge(vdcm.EdgeMerge, r(vdcm.KindInputService, "merged"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeBackup, r(vdcm.KindInputService, "mbk"), r(vdcm.KindOutputService, "out")),
	}
	if got := Build(es, ed); len(got) != 1 || len(got[0].Members) != 10 {
		t.Fatalf("legacy: one service holding all: %+v", got)
	}
	cs := carry(es, ed)
	if len(cs) != 1 {
		t.Fatalf("%v", anchors(cs))
	}
	c := cs[0]
	wantMembers(t, c, map[vdcm.Ref]string{
		r(vdcm.KindSource, "SM"): RoleSource, r(vdcm.KindInputService, "main"): RoleInput,
		r(vdcm.KindOutputTS, "O"): RoleOutputTS, r(vdcm.KindOutputService, "out"): RoleOutput,
		r(vdcm.KindInputService, "alt"): RoleLeg, r(vdcm.KindSource, "SA"): RoleLeg,
		r(vdcm.KindInputService, "merged"): RoleLeg, r(vdcm.KindSource, "SG"): RoleLeg,
		r(vdcm.KindInputService, "mbk"): RoleLeg, r(vdcm.KindSource, "SGB"): RoleLeg,
	})
	wantLegs := map[vdcm.Ref]string{
		r(vdcm.KindInputService, "alt"): "alternate", r(vdcm.KindSource, "SA"): "alternate",
		r(vdcm.KindInputService, "merged"): "merge", r(vdcm.KindSource, "SG"): "merge",
		r(vdcm.KindInputService, "mbk"): "backup", r(vdcm.KindSource, "SGB"): "backup",
	}
	if !reflect.DeepEqual(c.Legs, wantLegs) {
		t.Errorf("legs %v", c.Legs)
	}
	if c.Name != "Out" || !reflect.DeepEqual(c.Functions, []string{"passthrough"}) {
		t.Errorf("%+v", c)
	}
}

// An alternate that is a profile (an ABR ladder of another processing service) or a processing service: a leg of the
// owner, and a service of its own too when it has a carry route.
func TestCarryOnlyAlternateThatIsAProfile(t *testing.T) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S1", "", "UDP", nil), e(vdcm.KindInputService, "i1", "One", "", nil),
		e(vdcm.KindProcessingService, "p1", "One", "", map[string]any{"family": "abr", "processingType": "MultiRes"}),
		e(vdcm.KindProfile, "pr1", "1080p", "", nil), e(vdcm.KindOutputService, "o1", "One (1080p)", "", nil), e(vdcm.KindOutputTS, "T1", "", "UDP", nil),
		e(vdcm.KindSource, "S2", "", "UDP", nil), e(vdcm.KindInputService, "i2", "Two", "", nil),
		e(vdcm.KindProcessingService, "p2", "Two", "", map[string]any{"family": "abr", "processingType": "MultiRes"}),
		e(vdcm.KindProfile, "pr2", "1080p", "", nil), e(vdcm.KindOutputService, "o2", "Two (1080p)", "", nil), e(vdcm.KindOutputTS, "T2", "", "UDP", nil),
		// A ladder that feeds nothing: its profile is an alternate feeder of o1, no more.
		e(vdcm.KindProcessingService, "p3", "Spare", "", map[string]any{"family": "abr", "processingType": "MultiRes"}),
		e(vdcm.KindProfile, "pr3", "720p", "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S1"), r(vdcm.KindInputService, "i1")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "i1"), r(vdcm.KindProcessingService, "p1")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p1"), r(vdcm.KindProfile, "pr1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProfile, "pr1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T1"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S2"), r(vdcm.KindInputService, "i2")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "i2"), r(vdcm.KindProcessingService, "p2")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p2"), r(vdcm.KindProfile, "pr2")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProfile, "pr2"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "T2"), r(vdcm.KindOutputService, "o2")),
		edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "p3"), r(vdcm.KindProfile, "pr3")),
		edge(vdcm.EdgeAlternate, r(vdcm.KindProfile, "pr2"), r(vdcm.KindOutputService, "o1")),
		edge(vdcm.EdgeAlternate, r(vdcm.KindProfile, "pr3"), r(vdcm.KindOutputService, "o1")),
		// A processing service as the alternate input of another processing service.
		edge(vdcm.EdgeAlternate, r(vdcm.KindProcessingService, "p3"), r(vdcm.KindProcessingService, "p2")),
	}
	if got := Build(es, ed); len(got) != 1 {
		t.Fatalf("legacy joins the two ladders: %v", anchors(got))
	}
	cs := carry(es, ed)
	if want := []string{"o1", "o2"}; !reflect.DeepEqual(anchors(cs), want) {
		t.Fatalf("anchors %v, want %v", anchors(cs), want)
	}
	one, two := byAnchor(t, cs, "o1"), byAnchor(t, cs, "o2")
	if one.Members[r(vdcm.KindProfile, "pr2")] != RoleLeg || one.Members[r(vdcm.KindProfile, "pr3")] != RoleLeg || one.Members[r(vdcm.KindProfile, "pr1")] != RoleProfile {
		t.Errorf("profiles: %v", one.Members)
	}
	if _, ok := one.Members[r(vdcm.KindProcessingService, "p2")]; ok {
		t.Errorf("only the alternate itself is a leg, not the ladder it belongs to: %v", one.Members)
	}
	if two.Members[r(vdcm.KindProfile, "pr2")] != RoleProfile || two.Members[r(vdcm.KindProcessingService, "p2")] != RoleProcessing {
		t.Errorf("an alternate with its own carry route stays in its own service: %v", two.Members)
	}
	if two.Members[r(vdcm.KindProcessingService, "p3")] != RoleLeg {
		t.Errorf("a processing service can be a leg too: %v", two.Members)
	}
	if want := map[vdcm.Ref]string{r(vdcm.KindProfile, "pr2"): "alternate", r(vdcm.KindProfile, "pr3"): "alternate"}; !reflect.DeepEqual(one.Legs, want) {
		t.Errorf("legs %v", one.Legs)
	}
	if !reflect.DeepEqual(one.Functions, []string{"abr", "transcode"}) || one.Name != "One" {
		t.Errorf("%+v", one)
	}
}

func shuffled(es []vdcm.Entity, ed []vdcm.Edge, seed int64) ([]vdcm.Entity, []vdcm.Edge) {
	rnd := rand.New(rand.NewSource(seed))
	es2 := append([]vdcm.Entity(nil), es...)
	ed2 := append([]vdcm.Edge(nil), ed...)
	rnd.Shuffle(len(es2), func(i, j int) { es2[i], es2[j] = es2[j], es2[i] })
	rnd.Shuffle(len(ed2), func(i, j int) { ed2[i], ed2[j] = ed2[j], ed2[i] })
	return es2, ed2
}

// Building twice, and building from shuffled input, gives the same services, members, legs and order.
func TestCarryOnlyIsIdempotentAndOrderIndependent(t *testing.T) {
	es, ed := goldPlaza(true)
	want := render(carry(es, ed))
	if got := render(carry(es, ed)); got != want {
		t.Fatal("two builds of the same input differ")
	}
	for seed := int64(1); seed <= 40; seed++ {
		es2, ed2 := shuffled(es, ed, seed)
		if got := render(carry(es2, ed2)); got != want {
			t.Fatalf("seed %d: order changed the result:\n%s\nwant\n%s", seed, got, want)
		}
	}
	// The same over every device of the whole-lab corpus.
	names, ents, edges := corpusDevices(t)
	for _, dev := range names {
		want := render(carry(ents[dev], edges[dev]))
		for seed := int64(1); seed <= 3; seed++ {
			es2, ed2 := shuffled(ents[dev], edges[dev], seed)
			if got := render(carry(es2, ed2)); got != want {
				t.Fatalf("%s seed %d: order changed the result", dev, seed)
			}
		}
	}
}

// Over the real lab: carry-only only ever splits a legacy service, never joins or loses delivery entities, and a
// device with no alternate, backup, merge or ts_backup edge is built exactly as before.
func TestCarryOnlyOnWholeLabRefinesLegacy(t *testing.T) {
	names, ents, edges := corpusDevices(t)
	split, legsSeen := 0, 0
	for _, dev := range names {
		legacy, got := Build(ents[dev], edges[dev]), carry(ents[dev], edges[dev])
		redundant := false
		for _, ed := range edges[dev] {
			switch ed.Kind {
			case vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge, vdcm.EdgeTSBackup:
				redundant = true
			}
		}
		// Every delivery entity is in exactly one carry-only service, inside the legacy service that held it.
		legacyOf := map[vdcm.Ref]string{}
		for _, c := range legacy {
			for _, d := range c.Delivery {
				legacyOf[d] = c.Anchor
			}
		}
		seen := map[vdcm.Ref]bool{}
		perLegacy := map[string]int{}
		for _, c := range got {
			if len(c.Delivery) == 0 || c.Anchor != c.Delivery[0].NativeID && !strings.HasPrefix(c.Anchor, "ltts:") {
				t.Errorf("%s: anchor %q is not the smallest delivery entity %v", dev, c.Anchor, c.Delivery)
			}
			home := ""
			for _, d := range c.Delivery {
				if seen[d] {
					t.Errorf("%s: %v is delivered by two services", dev, d)
				}
				seen[d] = true
				if home != "" && legacyOf[d] != home {
					t.Errorf("%s: carry-only joined deliveries of different legacy services", dev)
				}
				home = legacyOf[d]
			}
			perLegacy[home]++
			legsSeen += len(c.Legs)
			for ref, role := range c.Members {
				if _, isLeg := c.Legs[ref]; isLeg != (role == RoleLeg) {
					t.Errorf("%s %s: %v role %q but Legs says %v", dev, c.Anchor, ref, role, c.Legs[ref])
				}
			}
		}
		for d := range legacyOf {
			if !seen[d] {
				t.Errorf("%s: delivery %v lost", dev, d)
			}
		}
		for _, n := range perLegacy {
			if n > 1 {
				split++
			}
		}
		if !redundant && render(legacy) != render(got) {
			t.Errorf("%s: no redundancy edges, yet the carry-only result differs from legacy", dev)
		}
	}
	if legsSeen == 0 {
		t.Error("the lab has ts_backup and backup edges: some leg members are expected")
	}
	t.Logf("legacy services split by carry-only: %d, leg members: %d", split, legsSeen)
}

// ---- the groups-mode veto of the Syncer's joined-component pass -------------------------------------------------

func TestSplitsDeliveryVeto(t *testing.T) {
	dbID := map[vdcm.Ref]string{outSoc: "os", otsSoc: "ts", isSoc: "is", outGP: "og", otsGP: "tg"}
	soccer := Component{Name: "Soccer", Members: map[vdcm.Ref]string{outSoc: RoleOutput, otsSoc: RoleOutputTS, isSoc: RoleInput}}
	stored := func(name string, members map[string]string) *existing { return &existing{name: name, members: members} }
	wide := map[string]string{"os": RoleOutput, "ts": RoleOutputTS, "og": RoleOutput, "tg": RoleOutputTS, "is": RoleInput}
	for _, tc := range []struct {
		name string
		c    Component
		e    *existing
		want bool
	}{
		{"another programme's wide row", soccer, stored("The Gold Plaza", wide), true},
		{"same name: a rename or the same programme", soccer, stored("Soccer", wide), false},
		{"the same deliveries: nothing to split", soccer, stored("Other", map[string]string{"os": RoleOutput, "ts": RoleOutputTS}), false},
		{"component without delivery of its own", Component{Name: "x", Members: map[vdcm.Ref]string{isSoc: RoleInput}}, stored("Other", wide), false},
		{"stored row without delivery", soccer, stored("Other", map[string]string{"is": RoleInput}), false},
	} {
		if got := splitsDelivery(tc.c, tc.e, dbID); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
