//go:build load

// Package load builds a medium-scale dataset (200 vDCMs, 10,000 services,
// tens of thousands of alarms a day) in a PostgreSQL database, and measures the
// HTTP API and the periodic engine loops against it. Nothing here runs in a
// normal `go test ./...`: every file carries the `load` build tag. See
// docs/LOAD_TEST.md for how to run it.
//
// The generator is deterministic: the same Config always produces the same
// vDCMs, entities, keys and alarm sequence (math/rand with explicit seeds; no
// wall-clock input except the "now" anchor, which Config can pin).
package load

import (
	"fmt"
	"math/rand"
	"strconv"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Config is the size and seed of the dataset.
type Config struct {
	Seed int64
	// Channels is the number of end-to-end services after correlation (10,000
	// in the S-LOAD topology of docs/TEST_PLAN.md section 7.1).
	Channels int
	// Gateways, Transcoders and Packagers add up to the vDCM count (200).
	// Gateways come in 1:1 pairs of which only the main carries services; the
	// last 10 transcoders form an 8+2 pool.
	Gateways, Transcoders, Packagers int
	// ThreeStageShare is the share of channels with a packager stage (30 %).
	ThreeStageShare float64
	// AlarmsPerDay is the background alarm rate (50,000 a day = 0.58 a second).
	AlarmsPerDay int
	// HistoryDays is how many days of cleared alarms, events and health
	// history exist before "now".
	HistoryDays int
	// LiveOpen is the number of alarms open at the time of the run.
	LiveOpen int
}

// DefaultConfig is the target scale of docs/TEST_PLAN.md section 7: 200 vDCMs, 10,000 services.
func DefaultConfig() Config {
	return Config{Seed: 20261106, Channels: 10000, Gateways: 40, Transcoders: 130, Packagers: 30,
		ThreeStageShare: 0.30, AlarmsPerDay: 50000, HistoryDays: 14, LiveOpen: 1500}
}

// VDCMs is the number of devices.
func (c Config) VDCMs() int { return c.Gateways + c.Transcoders + c.Packagers }

// Device is one generated vDCM.
type Device struct {
	Index   int
	Role    string // gateway, transcoder, packager
	Name    string
	Mgmt    string
	Data    string // address of its data interface
	ID      string // database id, set when it is inserted
	HAGroup string // name of the ha_group, "" for none
	HARole  string // main, backup, member or standalone
	// Inv is the inventory discovery will apply.
	Inv vdcm.Inventory
	// Bindable lists the entities alarms can sit on.
	Bindable []Bindable
	nextTS   int
	nextPort int
}

// Bindable is an entity an alarm can be bound to, with the identification the
// alarm carries (the sw_ref is derived from board, port, tsRef and subID1).
type Bindable struct {
	Kind              vdcm.Kind
	Board, Port       int
	TSRef             int64
	Sub1              int
	MetricTS          string
	ChannelIdx        int
	ServiceAffectable bool
}

var networks = []string{"News", "Sport", "Movies", "Kids", "Music", "Docs", "Weather", "Cinema", "Drama", "Comedy",
	"Nature", "Travel", "Food", "Business", "Regional", "Premier", "Classic", "Action", "Family", "Live"}
var quals = []string{"HD", "SD", "UHD", "HD Backup", "Radio"}

// Topology is the generated inventory of every vDCM.
type Topology struct {
	Cfg     Config
	Devices []*Device
	// Channel -> devices of its stages (indexes into Devices).
	Stages [][]int
	Names  []string
}

func (d *Device) ts() int { d.nextTS++; return d.nextTS }

// port returns a free listener port on the device.
func (d *Device) port() int { d.nextPort++; return 20000 + d.nextPort }

func ent(kind vdcm.Kind, id, name, swRef, protocol string, attrs map[string]any, keys ...vdcm.Key) vdcm.Entity {
	if attrs == nil {
		attrs = map[string]any{}
	}
	return vdcm.Entity{Kind: kind, NativeID: id, SwRef: swRef, Name: name, Protocol: protocol, Attrs: attrs, Keys: keys,
		Raw: []byte(fmt.Sprintf(`{"id":%q,"name":%q,"kind":%q}`, id, name, kind))}
}

func edge(a, b vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
	return vdcm.Edge{From: a.Ref(), To: b.Ref(), Kind: k}
}

// protocol picks the transport between two stages: 60 % multicast, 25 % SRT, 10 % RIST, 5 % Zixi.
func protocol(r *rand.Rand) string {
	switch x := r.Intn(100); {
	case x < 60:
		return "udp"
	case x < 85:
		return "srt"
	case x < 95:
		return "rist"
	}
	return "zixi"
}

// link returns the output key on the sender and the input key on the receiver of one hop.
func link(proto string, ch, hop int, senderAddr string, recv *Device) (out, in vdcm.Key) {
	switch proto {
	case "udp":
		group := fmt.Sprintf("%d.%d.%d.%d", 233+hop, (ch>>16)&255, (ch>>8)&255, ch&255)
		val := "udp:" + group + ":50000"
		return vdcm.Key{Type: vdcm.KeyUDP, Value: val, Direction: vdcm.DirOut, Attrs: map[string]string{"sender": senderAddr}},
			vdcm.Key{Type: vdcm.KeyUDP, Value: val, Direction: vdcm.DirIn}
	case "srt", "rist":
		port := recv.port()
		val := fmt.Sprintf("%s:%s:%d", proto, recv.Data, port)
		t := vdcm.KeySRT
		if proto == "rist" {
			t = vdcm.KeyRIST
		}
		return vdcm.Key{Type: t, Value: val, Direction: vdcm.DirOut, Attrs: map[string]string{"mode": "caller"}},
			vdcm.Key{Type: t, Value: val, Direction: vdcm.DirIn, Attrs: map[string]string{"mode": "listener"}}
	}
	val := fmt.Sprintf("zixi:CH%05d-%d", ch, hop)
	return vdcm.Key{Type: vdcm.KeyZixi, Value: val, Direction: vdcm.DirOut}, vdcm.Key{Type: vdcm.KeyZixi, Value: val, Direction: vdcm.DirIn}
}

// Build lays out the devices and the inventory of every one of them. It is pure.
func Build(cfg Config) *Topology {
	t := &Topology{Cfg: cfg}
	idx := 0
	add := func(role, prefix string, n int) {
		for i := 0; i < n; i++ {
			t.Devices = append(t.Devices, &Device{Index: idx, Role: role, Name: fmt.Sprintf("%s-%03d", prefix, i+1),
				Mgmt: fmt.Sprintf("10.200.%d.%d", idx/250, idx%250+1), Data: fmt.Sprintf("172.20.%d.%d", idx/250, idx%250+1), HARole: "standalone"})
			idx++
		}
	}
	add("gateway", "gw", cfg.Gateways)
	add("transcoder", "tc", cfg.Transcoders)
	add("packager", "pk", cfg.Packagers)

	var gws, tcs, pks []int // devices that carry services
	for i := 0; i < cfg.Gateways; i++ {
		d := t.Devices[i]
		pair := i / 2
		d.HAGroup = fmt.Sprintf("gw-pair-%02d", pair+1)
		if i%2 == 0 {
			d.HARole = "main"
			gws = append(gws, i)
		} else {
			d.HARole = "backup"
		}
	}
	for i := 0; i < cfg.Transcoders; i++ {
		d := t.Devices[cfg.Gateways+i]
		switch {
		case i >= cfg.Transcoders-8:
			d.HAGroup, d.HARole = "tc-pool-1", "main"
			tcs = append(tcs, d.Index)
		case i >= cfg.Transcoders-10:
			d.HAGroup, d.HARole = "tc-pool-1", "backup"
		default:
			tcs = append(tcs, d.Index)
		}
	}
	for i := 0; i < cfg.Packagers; i++ {
		pks = append(pks, cfg.Gateways+cfg.Transcoders+i)
	}

	r := rand.New(rand.NewSource(cfg.Seed))
	gwPerm, tcPerm, pkPerm := r.Perm(cfg.Channels), r.Perm(cfg.Channels), r.Perm(cfg.Channels)
	t.Stages = make([][]int, cfg.Channels)
	t.Names = make([]string, cfg.Channels)
	for ch := 0; ch < cfg.Channels; ch++ {
		cr := rand.New(rand.NewSource(cfg.Seed*1000003 + int64(ch)))
		gw := t.Devices[gws[gwPerm[ch]%len(gws)]]
		tc := t.Devices[tcs[tcPerm[ch]%len(tcs)]]
		stages := []*Device{gw, tc}
		var pk *Device
		if cr.Float64() < cfg.ThreeStageShare && len(pks) > 0 {
			pk = t.Devices[pks[pkPerm[ch]%len(pks)]]
			stages = append(stages, pk)
		}
		name := fmt.Sprintf("%s %d %s", networks[cr.Intn(len(networks))], ch%997, quals[cr.Intn(len(quals))])
		// About one channel in nine is another instance of its predecessor's channel ID (the same
		// programme on a second gateway), so that the grouped Services view has groups to build.
		chanID := fmt.Sprintf("CH%05d", ch)
		if ch > 0 && ch%9 == 0 {
			chanID = fmt.Sprintf("CH%05d", ch-1)
		}
		t.Names[ch] = name
		for _, s := range stages {
			t.Stages[ch] = append(t.Stages[ch], s.Index)
		}

		p1 := protocol(cr)
		out1, in1 := link(p1, ch, 0, gw.Data, tc)
		t.gatewayStage(gw, ch, name, chanID, cr, out1)
		var out2 *vdcm.Key
		var in2 vdcm.Key
		if pk != nil {
			o, i2 := link(protocol(cr), ch, 1, tc.Data, pk)
			out2, in2 = &o, i2
		}
		t.transcoderStage(tc, ch, name, chanID, cr, in1, out2)
		if pk != nil {
			t.packagerStage(pk, ch, name, chanID, in2)
		}
	}
	return t
}

func (t *Topology) bind(d *Device, kind vdcm.Kind, swBoard, swPort int, ts int64, sub1 int, ch int, metric string, affect bool) {
	d.Bindable = append(d.Bindable, Bindable{Kind: kind, Board: swBoard, Port: swPort, TSRef: ts, Sub1: sub1, MetricTS: metric, ChannelIdx: ch, ServiceAffectable: affect})
}

func sw(board, port int, ts int64, sub int) string {
	p, s := strconv.Itoa(port), strconv.Itoa(sub)
	if port == 65535 {
		p = ""
	}
	if sub == 65535 {
		s = ""
	}
	return fmt.Sprintf("%d-%s-%d-%s-", board, p, ts, s)
}

// gatewayStage: contribution source -> input service -> output service -> output TS.
func (t *Topology) gatewayStage(d *Device, ch int, name, chanID string, r *rand.Rand, out vdcm.Key) {
	n, m := d.ts(), d.ts()
	sid := 1 + r.Intn(60)
	srcMetric, outMetric := fmt.Sprintf(":%d", 24000+n), fmt.Sprintf(":%d", 24000+m)
	extGroup := fmt.Sprintf("239.%d.%d.%d", (ch>>16)&255, (ch>>8)&255, ch&255)
	src := ent(vdcm.KindSource, fmt.Sprintf("s%d", ch), "in "+name, sw(1, 65532, int64(n), 65535), "UDP",
		map[string]any{"metricTS": srcMetric, "channelId": chanID},
		vdcm.Key{Type: vdcm.KeyUDP, Value: "udp:" + extGroup + ":5000", Direction: vdcm.DirIn})
	isvc := ent(vdcm.KindInputService, fmt.Sprintf("i%d", ch), name, sw(1, 65532, int64(n), sid), "",
		map[string]any{"serviceId": sid, "serviceSystemName": name, "sourceId": src.NativeID, "channelId": chanID})
	osvc := ent(vdcm.KindOutputService, fmt.Sprintf("o%d", ch), name, sw(1, 1, int64(m), sid), "", map[string]any{"sid": sid, "channelId": chanID})
	ots := ent(vdcm.KindOutputTS, fmt.Sprintf("t%d", ch), "out "+name, sw(1, 1, int64(m), 65535), "UDP",
		map[string]any{"metricTS": outMetric, "channelId": chanID}, out)
	d.Inv.Entities = append(d.Inv.Entities, src, isvc, osvc, ots)
	d.Inv.Edges = append(d.Inv.Edges, edge(src, isvc, vdcm.EdgeContains), edge(ots, osvc, vdcm.EdgeContains), edge(isvc, osvc, vdcm.EdgeRoutes))
	t.bind(d, vdcm.KindSource, 1, 65532, int64(n), 65535, ch, srcMetric, true)
	t.bind(d, vdcm.KindInputService, 1, 65532, int64(n), sid, ch, srcMetric, true)
	t.bind(d, vdcm.KindOutputTS, 1, 1, int64(m), 65535, ch, outMetric, true)
	t.bind(d, vdcm.KindOutputService, 1, 1, int64(m), sid, ch, outMetric, true)
}

// transcoderStage: source -> input service -> processing service with 4-6 ABR
// profiles -> output service -> output TS. One channel in ten has a backup source TS.
func (t *Topology) transcoderStage(d *Device, ch int, name, chanID string, r *rand.Rand, in vdcm.Key, out *vdcm.Key) {
	n, m := d.ts(), d.ts()
	sid := 1 + r.Intn(60)
	srcMetric, outMetric := fmt.Sprintf(":%d", 24000+n), fmt.Sprintf(":%d", 24000+m)
	src := ent(vdcm.KindSource, fmt.Sprintf("s%d", ch), "in "+name, sw(1, 65532, int64(n), 65535), "UDP",
		map[string]any{"metricTS": srcMetric, "channelId": chanID}, in)
	isvc := ent(vdcm.KindInputService, fmt.Sprintf("i%d", ch), name, sw(1, 65532, int64(n), sid), "",
		map[string]any{"serviceId": sid, "serviceSystemName": name, "sourceId": src.NativeID, "channelId": chanID})
	proc := ent(vdcm.KindProcessingService, fmt.Sprintf("p%d", ch), name+" ABR", "", "",
		map[string]any{"family": "abr", "processingType": "multires", "channelId": chanID})
	osvc := ent(vdcm.KindOutputService, fmt.Sprintf("o%d", ch), name, sw(1, 2, int64(m), sid), "", map[string]any{"sid": sid, "channelId": chanID})
	var okeys []vdcm.Key
	if out != nil {
		okeys = []vdcm.Key{*out}
	}
	ots := ent(vdcm.KindOutputTS, fmt.Sprintf("t%d", ch), "out "+name, sw(1, 2, int64(m), 65535), "UDP",
		map[string]any{"metricTS": outMetric, "channelId": chanID}, okeys...)
	d.Inv.Entities = append(d.Inv.Entities, src, isvc, proc, osvc, ots)
	d.Inv.Edges = append(d.Inv.Edges, edge(src, isvc, vdcm.EdgeContains), edge(ots, osvc, vdcm.EdgeContains),
		edge(isvc, proc, vdcm.EdgeProcesses))
	for k := 0; k < 4+r.Intn(3); k++ {
		p := ent(vdcm.KindProfile, fmt.Sprintf("f%d-%d", ch, k), fmt.Sprintf("%s p%d", name, k+1), sw(1, 3, int64(m), 100+k), "",
			map[string]any{"bitrate": 800000 + 600000*k})
		d.Inv.Entities = append(d.Inv.Entities, p)
		d.Inv.Edges = append(d.Inv.Edges, edge(proc, p, vdcm.EdgeContains), edge(p, osvc, vdcm.EdgeRoutes))
		t.bind(d, vdcm.KindProfile, 1, 3, int64(m), 100+k, ch, outMetric, true)
	}
	if ch%10 == 0 { // TS backup: a second source TS on a multicast feed nobody correlates with
		bk := ent(vdcm.KindSource, fmt.Sprintf("b%d", ch), "backup "+name, sw(1, 65532, int64(d.ts()), 65535), "UDP",
			map[string]any{"metricTS": fmt.Sprintf(":%d", 24000+d.nextTS), "channelId": chanID},
			vdcm.Key{Type: vdcm.KeyUDP, Value: fmt.Sprintf("udp:238.%d.%d.%d:5000", (ch>>16)&255, (ch>>8)&255, ch&255), Direction: vdcm.DirIn})
		d.Inv.Entities = append(d.Inv.Entities, bk)
		d.Inv.Edges = append(d.Inv.Edges, edge(src, bk, vdcm.EdgeTSBackup))
	}
	t.bind(d, vdcm.KindSource, 1, 65532, int64(n), 65535, ch, srcMetric, true)
	t.bind(d, vdcm.KindInputService, 1, 65532, int64(n), sid, ch, srcMetric, true)
	t.bind(d, vdcm.KindOutputTS, 1, 2, int64(m), 65535, ch, outMetric, true)
	t.bind(d, vdcm.KindOutputService, 1, 2, int64(m), sid, ch, outMetric, true)
}

// packagerStage: source -> input service -> output service -> output TS, read by a packager with HLS and DASH formats.
func (t *Topology) packagerStage(d *Device, ch int, name, chanID string, in vdcm.Key) {
	n, m := d.ts(), d.ts()
	srcMetric, outMetric := fmt.Sprintf(":%d", 24000+n), fmt.Sprintf(":%d", 24000+m)
	src := ent(vdcm.KindSource, fmt.Sprintf("s%d", ch), "in "+name, sw(1, 65532, int64(n), 65535), "UDP",
		map[string]any{"metricTS": srcMetric, "channelId": chanID}, in)
	isvc := ent(vdcm.KindInputService, fmt.Sprintf("i%d", ch), name, sw(1, 65532, int64(n), 1), "",
		map[string]any{"serviceId": 1, "serviceSystemName": name, "sourceId": src.NativeID, "channelId": chanID})
	osvc := ent(vdcm.KindOutputService, fmt.Sprintf("o%d", ch), name, sw(1, 4, int64(m), 1), "", map[string]any{"sid": 1, "channelId": chanID})
	ots := ent(vdcm.KindOutputTS, fmt.Sprintf("t%d", ch), "out "+name, sw(1, 4, int64(m), 65535), "UDP",
		map[string]any{"metricTS": outMetric, "channelId": chanID})
	pkg := ent(vdcm.KindPackager, fmt.Sprintf("k%d", ch), name+" packager", "", "", map[string]any{"channelId": chanID})
	hls := ent(vdcm.KindPackagerFormat, fmt.Sprintf("h%d", ch), name+" HLS", "", "HLS", map[string]any{"formatType": "HLS"})
	dash := ent(vdcm.KindPackagerFormat, fmt.Sprintf("d%d", ch), name+" DASH", "", "DASH", map[string]any{"formatType": "DASH"})
	d.Inv.Entities = append(d.Inv.Entities, src, isvc, osvc, ots, pkg, hls, dash)
	d.Inv.Edges = append(d.Inv.Edges, edge(src, isvc, vdcm.EdgeContains), edge(ots, osvc, vdcm.EdgeContains), edge(isvc, osvc, vdcm.EdgeRoutes),
		edge(pkg, hls, vdcm.EdgeContains), edge(pkg, dash, vdcm.EdgeContains), edge(pkg, ots, vdcm.EdgePackages))
	t.bind(d, vdcm.KindSource, 1, 65532, int64(n), 65535, ch, srcMetric, true)
	t.bind(d, vdcm.KindOutputTS, 1, 4, int64(m), 65535, ch, outMetric, true)
}

// Counts summarises the topology.
func (t *Topology) Counts() (entities, edges int) {
	for _, d := range t.Devices {
		entities += len(d.Inv.Entities)
		edges += len(d.Inv.Edges)
	}
	return
}
