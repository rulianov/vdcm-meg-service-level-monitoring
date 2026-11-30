package path

import (
	"strconv"

	"vdcm-monitor/internal/adapter/vdcm"
)

// fixture builds the inputs of the golden scenarios by hand. Entity IDs are
// readable ("a-src") so that a golden file can be checked by eye.
type fixture struct {
	in Input
}

func newFixture() *fixture {
	return &fixture{in: Input{ServiceID: "svc-1", Flags: map[string]map[string]float64{}, Bitrate: map[string]float64{}}}
}

func bptr(b bool) *bool { return &b }

func (f *fixture) device(id, name string, o ...func(*Device)) *Device {
	f.in.Devices = append(f.in.Devices, Device{ID: id, Name: name, Reachable: true, Role: "standalone"})
	d := &f.in.Devices[len(f.in.Devices)-1]
	for _, fn := range o {
		fn(d)
	}
	return d
}

func inGroup(group, role string, active *bool) func(*Device) {
	return func(d *Device) { d.GroupID, d.Role, d.NodeActive = group, role, active }
}

func unreachable(d *Device) { d.Reachable = false }

func (f *fixture) group(id, name, typ string, spares, total int) {
	f.in.Groups = append(f.in.Groups, Group{ID: id, Name: name, Type: typ, Spares: spares, SpareTotal: total})
}

func (f *fixture) member(m Member) string {
	f.in.Members = append(f.in.Members, m)
	return m.ID
}

func (f *fixture) edge(from, to string, k vdcm.EdgeKind, active *bool) {
	f.in.Edges = append(f.in.Edges, DeviceEdge{From: from, To: to, Kind: k, Active: active})
}

func (f *fixture) alarm(entity, category, severity string) {
	f.in.Alarms = append(f.in.Alarms, Alarm{EntityID: entity, Category: category, Severity: severity})
}

func (f *fixture) link(id, from, to, status, key string, provisional bool) {
	f.in.Links = append(f.in.Links, Link{ID: id, From: from, To: to, Status: status, Confidence: 0.95, Key: key, Provisional: provisional})
}

// gw is a pass-through gateway: a source, one service, an output TS.
type gw struct{ src, in, svc, ts string }

func (f *fixture) gateway(dev, tag, inProto, inAddr, outProto, outAddr string) gw {
	blocks := []string{"passthrough"}
	if inProto != outProto {
		blocks = append(blocks, "protocol_conversion")
	}
	g := gw{src: tag + "-src", in: tag + "-in", svc: tag + "-svc", ts: tag + "-ts"}
	f.member(Member{ID: g.src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: g.src, Protocol: inProto, Role: "source",
		Attrs: map[string]any{"metricTS": inAddr}})
	f.member(Member{ID: g.in, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: g.in, Name: "News", Role: "input"})
	f.member(Member{ID: g.svc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: g.svc, Name: "News", Role: "output",
		Attrs: map[string]any{"blocks": blocks}})
	f.member(Member{ID: g.ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: g.ts, Protocol: outProto, Role: "output_ts",
		Attrs: map[string]any{"metricTS": outAddr}})
	f.edge(g.src, g.in, vdcm.EdgeContains, nil)
	f.edge(g.in, g.svc, vdcm.EdgeRoutes, nil)
	f.edge(g.ts, g.svc, vdcm.EdgeContains, nil)
	return g
}

// xcoder is an ABR transcoder with one or two sources (the second is an
// alternate input), an UDP output, an SRT listener output and an HLS+DASH
// packager.
type xcoder struct {
	srcA, srcB, proc, ts, srt, pkg string
}

func (f *fixture) xcoder(dev, tag string, addrA, addrB string, activeA, activeB *bool) xcoder {
	x := xcoder{srcA: tag + "-srcA", proc: tag + "-proc", ts: tag + "-ts", srt: tag + "-srt", pkg: tag + "-pkg"}
	f.member(Member{ID: x.srcA, VDCMID: dev, Kind: vdcm.KindSource, NativeID: x.srcA, Protocol: "UDP", Role: "source", Attrs: map[string]any{"metricTS": addrA}})
	f.member(Member{ID: tag + "-inA", VDCMID: dev, Kind: vdcm.KindInputService, NativeID: tag + "-inA", Name: "UCX", Role: "input"})
	f.edge(x.srcA, tag+"-inA", vdcm.EdgeContains, nil)
	f.member(Member{ID: x.proc, VDCMID: dev, Kind: vdcm.KindProcessingService, NativeID: x.proc, Name: "UCX", Role: "processing",
		Attrs: map[string]any{"family": "abr", "processingType": "ABR", "profileCount": 2, "blocks": []string{"abr"}}})
	f.edge(tag+"-inA", x.proc, vdcm.EdgeProcesses, activeA)
	if addrB != "" {
		x.srcB = tag + "-srcB"
		f.member(Member{ID: x.srcB, VDCMID: dev, Kind: vdcm.KindSource, NativeID: x.srcB, Protocol: "UDP", Role: "source", Attrs: map[string]any{"metricTS": addrB}})
		f.member(Member{ID: tag + "-inB", VDCMID: dev, Kind: vdcm.KindInputService, NativeID: tag + "-inB", Name: "UCX", Role: "input"})
		f.edge(x.srcB, tag+"-inB", vdcm.EdgeContains, nil)
		f.edge(tag+"-inB", x.proc, vdcm.EdgeAlternate, activeB)
	}
	for i, ladder := range []string{"1920x1080p25 @ 6000 kbps", "1280x720p25 @ 3000 kbps"} {
		id := tag + "-prof" + strconv.Itoa(i)
		h, v, kbps := []int{1920, 1280}[i], []int{1080, 720}[i], []int{6000, 3000}[i]
		f.member(Member{ID: id, VDCMID: dev, Kind: vdcm.KindProfile, NativeID: id, Name: "VideoProfile#" + strconv.Itoa(i+1), Role: "profile",
			Attrs: map[string]any{"ladder": ladder, "hResolution": h, "vResolution": v, "frameRate": "25", "esRateKbps": kbps, "codec": "H264"}})
		f.edge(x.proc, id, vdcm.EdgeContains, nil)
		f.member(Member{ID: tag + "-osvc" + strconv.Itoa(i), VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: tag + "-osvc" + strconv.Itoa(i), Role: "output",
			Attrs: map[string]any{"blocks": []string{"abr"}}})
		f.edge(id, tag+"-osvc"+strconv.Itoa(i), vdcm.EdgeRoutes, nil)
		ts := x.ts
		if i == 1 {
			ts = x.srt
		}
		f.edge(ts, tag+"-osvc"+strconv.Itoa(i), vdcm.EdgeContains, nil)
	}
	f.member(Member{ID: x.ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: x.ts, Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "235.1.1.1:50000"}})
	f.member(Member{ID: x.srt, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: x.srt, Protocol: "SRT", Role: "output_ts", Attrs: map[string]any{"metricTS": ":34003", "mode": "listener"}})
	f.member(Member{ID: x.pkg, VDCMID: dev, Kind: vdcm.KindPackager, NativeID: x.pkg, Name: "origin", Role: "packager"})
	for _, fm := range []struct{ id, typ string }{{"hls", "HLS"}, {"dash", "DASH_ISO"}} {
		id := tag + "-" + fm.id
		f.member(Member{ID: id, VDCMID: dev, Kind: vdcm.KindPackagerFormat, NativeID: id, Role: "packager", Attrs: map[string]any{"formatType": fm.typ}})
		f.edge(x.pkg, id, vdcm.EdgeContains, nil)
	}
	f.edge(x.pkg, x.ts, vdcm.EdgePackages, nil)
	return x
}

func scenarioChain() Input {
	f := newFixture()
	f.device("v-a", "vDCM-A")
	f.device("v-b", "vDCM-B")
	f.device("v-c", "vDCM-C")
	a := f.gateway("v-a", "a", "SRT", ":25004", "UDP", "233.31.1.11:50000")
	b := f.gateway("v-b", "b", "UDP", "233.31.1.11:50000", "UDP", "233.31.2.11:50000")
	c := f.gateway("v-c", "c", "UDP", "233.31.2.11:50000", "SRT", ":34003")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.31.1.11:50000", false)
	f.link("l-bc", b.ts, c.src, "auto", "udp:233.31.2.11:50000", false)
	// Loss at the first input; the second and third hops lose their streams.
	f.alarm(a.src, "loss", "critical")
	f.alarm(b.src, "loss", "critical")
	f.alarm(c.src, "loss", "critical")
	f.alarm(c.svc, "loss", "critical")
	f.alarm(c.ts, "etr290_p1", "major")
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

// scenarioNetEndpoint is the chain of scenarioChain with the real network endpoint of its SRT and RIST ends: an SRT caller
// input (internal :25004, real 192.0.2.16:34001) and a RIST listener output on a data address (internal :26000, real
// 192.0.2.101:34004). The labels are the ones of a chain without endpoints.
func scenarioNetEndpoint() Input {
	f := newFixture()
	f.device("v-a", "vDCM-A")
	f.device("v-b", "vDCM-B")
	f.device("v-c", "vDCM-C")
	a := f.gateway("v-a", "a", "SRT", ":25004", "UDP", "233.31.1.11:50000")
	b := f.gateway("v-b", "b", "UDP", "233.31.1.11:50000", "UDP", "233.31.2.11:50000")
	c := f.gateway("v-c", "c", "UDP", "233.31.2.11:50000", "RIST", ":26000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.31.1.11:50000", false)
	f.link("l-bc", b.ts, c.src, "auto", "udp:233.31.2.11:50000", false)
	f.attrs(a.src, map[string]any{"mode": "Caller", "sourceIp": "192.0.2.16", "sourceUdp": 34001,
		"netEndpoint": map[string]any{"mode": "caller", "host": "192.0.2.16", "port": 34001}, "netAddress": "192.0.2.16:34001"})
	f.attrs(c.ts, map[string]any{"mode": "Listener", "receptionPort": 34004,
		"netEndpoint": map[string]any{"mode": "listener", "port": 34004, "bind": "192.0.2.101", "iface": "Data2", "profile": "Main"}, "netAddress": "192.0.2.101:34004"})
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

// attrs adds attributes to a member of the fixture.
func (f *fixture) attrs(id string, a map[string]any) {
	for i := range f.in.Members {
		if f.in.Members[i].ID == id {
			for k, v := range a {
				f.in.Members[i].Attrs[k] = v
			}
			return
		}
	}
	panic("no member " + id)
}

func scenarioPair() Input {
	f := newFixture()
	f.device("v-m", "vDCM-Source-01", inGroup("g-1", "main", bptr(false)))
	f.device("v-k", "Source", inGroup("g-1", "backup", bptr(true)))
	f.device("v-x", "CX vDCM-xCoder-03")
	f.group("g-1", "Source pair", "pair", 0, 1)
	m := f.gateway("v-m", "m", "SRT", ":25004", "UDP", "233.31.1.11:50000")
	k := f.gateway("v-k", "k", "SRT", ":25004", "UDP", "233.31.2.11:50000")
	x := f.xcoder("v-x", "x", "233.31.1.11:50000", "233.31.2.11:50000", bptr(false), bptr(true))
	f.link("l-1", m.ts, x.srcA, "auto", "udp:233.31.1.11:50000", false)
	f.link("l-2", k.ts, x.srcB, "auto", "udp:233.31.2.11:50000", false)
	f.alarm(m.src, "loss", "critical")
	f.alarm(x.srcA, "loss", "critical") // the main input of the transcoder starves
	f.alarm(x.pkg, "packager", "major")
	f.in.Functions = []string{"abr", "dash", "hls", "transcode"}
	return f.in
}

func scenarioPoolTakeover() Input {
	f := newFixture()
	f.device("v-m1", "Main-1", inGroup("g-p", "main", nil), unreachable)
	f.device("v-b1", "Spare-1", inGroup("g-p", "backup", bptr(true)))
	f.device("v-x", "Downstream")
	f.group("g-p", "Pool", "pool", 0, 1)
	m := f.gateway("v-m1", "m", "UDP", "233.40.1.1:50000", "UDP", "233.41.1.1:50000")
	b := f.gateway("v-b1", "b", "UDP", "233.40.1.1:50000", "UDP", "233.41.1.1:50000")
	d := f.gateway("v-x", "d", "UDP", "233.41.1.1:50000", "SRT", ":35000")
	f.link("l-m", m.ts, d.src, "auto", "udp:233.41.1.1:50000", false)
	f.link("l-b", b.ts, d.src, "auto", "udp:233.41.1.1:50000", false)
	return f.in
}

func scenarioAmbiguous() Input {
	f := newFixture()
	f.device("v-p", "Gateway-P")
	f.device("v-q", "Gateway-Q")
	f.device("v-x", "Transcoder")
	p := f.gateway("v-p", "p", "SRT", ":1", "UDP", "233.36.1.1:50000")
	x := f.xcoder("v-x", "x", "233.36.1.1:50000", "", nil, nil)
	f.in.Outside = append(f.in.Outside, Member{ID: "q-ts", VDCMID: "v-q", Kind: vdcm.KindOutputTS, NativeID: "q-ts", Protocol: "UDP",
		Attrs: map[string]any{"metricTS": "233.36.1.1:50000"}})
	f.link("l-p", p.ts, x.srcA, "ambiguous", "udp:233.36.1.1:50000", true)
	f.link("l-q", "q-ts", x.srcA, "ambiguous", "udp:233.36.1.1:50000", false)
	return f.in
}

func scenarioPartial() Input {
	f := newFixture()
	f.device("v-a", "Upstream-A")
	f.device("v-x", "Transcoder")
	x := f.xcoder("v-x", "x", "233.50.1.1:50000", "", nil, nil)
	f.in.Outside = append(f.in.Outside, Member{ID: "a-ts", VDCMID: "v-a", Kind: vdcm.KindOutputTS, NativeID: "a-ts", Protocol: "UDP",
		Attrs: map[string]any{"metricTS": "233.50.1.1:50000"}})
	f.link("l-a", "a-ts", x.srcA, "auto", "udp:233.50.1.1:50000", false)
	return f.in
}

func scenarioSingle() Input {
	f := newFixture()
	f.device("v-x", "Transcoder")
	f.xcoder("v-x", "x", "233.60.1.1:50000", "233.60.2.1:50000", bptr(true), bptr(false))
	f.in.Flags = map[string]map[string]float64{}
	return f.in
}

func scenarioLoopThrough() Input {
	f := newFixture()
	f.device("v-g", "Gateway")
	f.member(Member{ID: "g-src", VDCMID: "v-g", Kind: vdcm.KindSource, NativeID: "g-src", Protocol: "SRT", Role: "source", Attrs: map[string]any{"metricTS": ":25010"}})
	f.member(Member{ID: "g-ltts", VDCMID: "v-g", Kind: vdcm.KindOutputLTTS, NativeID: "g-ltts", Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "233.70.1.1:50000"}})
	f.edge("g-src", "g-ltts", vdcm.EdgeTSRoutes, nil)
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

func scenarioOutputOnly() Input {
	f := newFixture()
	f.device("v-g", "Gateway")
	f.member(Member{ID: "g-ts", VDCMID: "v-g", Kind: vdcm.KindOutputTS, NativeID: "g-ts", Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "233.71.1.1:50000"}})
	return f.in
}

func scenarioLiveLive() Input {
	f := newFixture()
	f.device("v-1", "Live-1", inGroup("g-l", "main", bptr(true)), func(d *Device) { d.HARole = "LiveLive" })
	f.device("v-2", "Live-2", inGroup("g-l", "backup", bptr(true)), func(d *Device) { d.HARole = "LiveLive" })
	f.group("g-l", "Live-live", "pair", 0, 1)
	f.gateway("v-1", "a", "UDP", "233.80.1.1:50000", "UDP", "233.81.1.1:50000")
	f.gateway("v-2", "b", "UDP", "233.80.1.1:50000", "UDP", "233.81.2.1:50000")
	return f.in
}

// scenarios lists the golden scenarios by name.
func scenarios() map[string]func() Input {
	return map[string]func() Input{
		"chain":         scenarioChain,
		"net_endpoint":  scenarioNetEndpoint,
		"pair":          scenarioPair,
		"pool_takeover": scenarioPoolTakeover,
		"ambiguous":     scenarioAmbiguous,
		"partial":       scenarioPartial,
		"single_device": scenarioSingle,
		"loop_through":  scenarioLoopThrough,
		"output_only":   scenarioOutputOnly,
		"live_live":     scenarioLiveLive,
		// An HA pair that runs Active / Active: both devices carry, the stage names the mode; and the same pair with
		// its backup device down.
		"active_active":      func() Input { return scenarioActiveActive("active_active", noop, noop) },
		"active_active_down": func() Input { return scenarioActiveActive("active_active", noop, unreachable) },
		// An Active / Active pair feeding a transcoder that takes both streams (both inputs carry): the wires out of
		// both legs are solid.
		"active_active_chain": func() Input {
			f := newFixture()
			f.device("v-m", "DGW 01", inGroup("g-1", "main", bptr(false)))
			f.device("v-k", "DGW 02", inGroup("g-1", "backup", bptr(true)))
			f.device("v-x", "Transcoder")
			f.group("g-1", "DGW pair", "pair", 0, 1)
			f.in.Groups[0].Mode = "active_active"
			m := f.gateway("v-m", "m", "SRT", ":25004", "UDP", "233.31.1.11:50000")
			k := f.gateway("v-k", "k", "SRT", ":25004", "UDP", "233.31.2.11:50000")
			x := f.xcoder("v-x", "x", "233.31.1.11:50000", "233.31.2.11:50000", bptr(true), bptr(true))
			f.link("l-1", m.ts, x.srcA, "auto", "udp:233.31.1.11:50000", false)
			f.link("l-2", k.ts, x.srcB, "auto", "udp:233.31.2.11:50000", false)
			return f.in
		},
		// Two encoders feed the main and the backup (TS backup) input of a gateway: stage 1 holds both (docs §7.3 step 4a).
		"backup_source": func() Input { return backupSource(nil, nil, bptr(false)) },
		"backup_source_declared": func() Input {
			return backupSource(declaredRole("main", bptr(true)), declaredRole("backup", bptr(true)), bptr(false))
		},
		"mux_pair":     func() Input { return muxPair(declaredRole("main", bptr(true)), declaredRole("backup", bptr(false))) },
		"novax":        scenarioNovax,
		"mpts_mixed":   scenarioMPTSMixed,
		"source_files": scenarioSourceFiles,
		"multiplex":    scenarioMultiplex,
		"receive_only": func() Input { return apBot() },
		"receive_only_alarm": func() Input {
			return apBot(func(f *fixture, g gw, r [2][2]string) {
				f.alarm(r[0][0], "loss", "critical")
				f.alarm(r[0][1], "etr290_p1", "major")
			})
		},
	}
}
