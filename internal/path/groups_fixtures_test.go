package path

import (
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
)

// Fixtures of model groups: the inputs of the v3 goldens, built by hand with readable ids. A group is written the way
// the device reports it: legs in order, main first, a backup naming the position of the root it backs up.

var gT0 = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func gleg(entity string, role redgroup.Role, idx, parent int, active *bool) redgroup.Leg {
	l := redgroup.Leg{EntityID: entity, RawID: entity, Role: role, Index: idx, Active: active}
	if parent >= 0 {
		p := parent
		l.Parent = &p
	}
	return l
}

func gpol(mode, activation string, d1, d2 int) redgroup.Policy {
	p := redgroup.Policy{Mode: mode, Activation: activation}
	if d1 >= 0 {
		p.DelayMainToBackupS = &d1
	}
	if d2 >= 0 {
		p.DelayBackupToMainS = &d2
	}
	return p
}

// group adds a redundancy group to the input and switches the input to model groups.
func (f *fixture) group3(level redgroup.Level, owner string, sel redgroup.Selection, pol redgroup.Policy, legs ...redgroup.Leg) string {
	f.in.Model = appsettings.ModelGroups
	id := redgroup.GroupID(owner, level)
	f.in.RGroups = append(f.in.RGroups, redgroup.Group{ID: id, VDCMID: "", OwnerEntityID: owner, Level: level, Selection: sel,
		Policy: pol, Legs: legs, ObservedAt: gT0})
	return id
}

// input adds a source and its input service to a device. role is the service_member role of the source ("source", or
// "leg" for a source the service holds only as a leg of a group).
func (f *fixture) input(dev, tag, proto, addr, mode, isName, role string) (src, is string) {
	src, is = tag+"-src", tag+"-in"
	attrs := map[string]any{"metricTS": addr}
	if mode != "" {
		attrs["mode"] = mode
	}
	f.member(Member{ID: src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: src, Protocol: proto, Role: role, Attrs: attrs})
	isRole := "input"
	if role == "leg" {
		isRole = "leg"
	}
	f.member(Member{ID: is, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: is, Name: isName, Role: isRole})
	f.edge(src, is, vdcm.EdgeContains, nil)
	return src, is
}

// processor adds a transcoder with one profile and one output service on an output TS of the device.
func (f *fixture) processor(dev, tag, name, tsAddr string) (proc, osvc, ts string) {
	proc, osvc, ts = tag+"-proc", tag+"-osvc", tag+"-ts"
	f.member(Member{ID: proc, VDCMID: dev, Kind: vdcm.KindProcessingService, NativeID: proc, Name: name, Role: "processing",
		Attrs: map[string]any{"family": "transcode", "processingType": "Transcode", "profileCount": 1, "blocks": []string{"transcoding"}}})
	prof := tag + "-prof"
	f.member(Member{ID: prof, VDCMID: dev, Kind: vdcm.KindProfile, NativeID: prof, Name: "VideoProfile#1", Role: "profile",
		Attrs: map[string]any{"ladder": "1920x1080p25 @ 6000 kbps", "hResolution": 1920, "vResolution": 1080, "frameRate": "25", "esRateKbps": 6000, "codec": "H264"}})
	f.edge(proc, prof, vdcm.EdgeContains, nil)
	f.member(Member{ID: osvc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: osvc, Name: name, Role: "output",
		Attrs: map[string]any{"blocks": []string{"transcoding"}}})
	f.edge(prof, osvc, vdcm.EdgeRoutes, nil)
	f.member(Member{ID: ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: ts, Protocol: "SRT", Role: "output_ts",
		Attrs: map[string]any{"metricTS": tsAddr, "mode": "listener"}})
	f.edge(ts, osvc, vdcm.EdgeContains, nil)
	return proc, osvc, ts
}

// outside adds an entity outside the service (the far end of a link).
func (f *fixture) outside(id, dev, addr string) {
	f.in.Outside = append(f.in.Outside, Member{ID: id, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: id, Protocol: "UDP",
		Attrs: map[string]any{"metricTS": addr}})
}

// scenarioGoldPlaza is the lab's The Gold Plaza after the fix (docs/REDUNDANCY_DESIGN.md section 4): three groups on
// xCoder 01. Input TS group (Floating, Always, delays 0 and 10): leg A SRT :25011 carries, leg B SRT :55012 stands by and
// is fed by another programme (Nova Tournament, outside the service). Service alternate group: the main input service
// The Gold Plaza and the backup service Jackpot (UDP 233.30.1.4) on standby. Output alternate group on :26007:
// processed, with Soccer's pass-through on standby.
func scenarioGoldPlaza() Input {
	f := newFixture()
	f.device("v-s", "Source")
	f.device("v-x", "xCoder 01")
	s := f.gateway("v-s", "s", "UDP", "233.30.0.1:50000", "SRT", ":25011")
	srcA, inA := f.input("v-x", "gpA", "SRT", ":25011", "caller", "The Gold Plaza", "source")
	srcB, _ := f.input("v-x", "gpB", "SRT", ":55012", "caller", "Nova Tournament", "leg")
	srcJ, inJ := f.input("v-x", "gpJ", "UDP", "233.30.1.4:50000", "", "Jackpot", "leg")
	srcS, inS := f.input("v-x", "gpS", "UDP", "233.30.3.1:50000", "", "Soccer", "leg")
	proc, osvc, _ := f.processor("v-x", "gp", "The Gold Plaza", ":26007")
	f.edge(srcA, srcB, vdcm.EdgeTSBackup, bptr(false))
	f.edge(inA, proc, vdcm.EdgeProcesses, bptr(true))
	f.edge(inJ, proc, vdcm.EdgeBackup, bptr(false))
	f.edge(inS, osvc, vdcm.EdgeBackup, bptr(false))
	f.link("l-s", s.ts, srcA, "auto", "srt::25011", false)
	f.outside("nova-ts", "v-o", "233.30.2.1:50000")
	f.outside("jeo-ts", "v-o", "233.30.1.4:50000")
	f.outside("soc-ts", "v-o", "233.30.3.1:50000")
	f.link("l-b", "nova-ts", srcB, "auto", "udp:233.30.2.1:50000", false)
	f.link("l-j", "jeo-ts", srcJ, "auto", "udp:233.30.1.4:50000", false)
	f.link("l-so", "soc-ts", srcS, "auto", "udp:233.30.3.1:50000", false)
	f.group3(redgroup.LevelInputTS, srcA, redgroup.SelectionSelect, gpol("Floating", "Always", 0, 10),
		gleg(srcA, redgroup.RoleMain, 0, -1, bptr(true)), gleg(srcB, redgroup.RoleBackup, 1, 0, bptr(false)))
	f.group3(redgroup.LevelSvcAlternate, proc, redgroup.SelectionSelect, gpol("NonRevertive", "", 0, 10),
		gleg(inA, redgroup.RoleMain, 0, -1, bptr(true)), gleg(inJ, redgroup.RoleBackup, 1, 0, bptr(false)))
	f.group3(redgroup.LevelOutAlternate, osvc, redgroup.SelectionSelect, redgroup.Policy{},
		gleg(proc, redgroup.RoleMain, 0, -1, bptr(true)), gleg(inS, redgroup.RoleBackup, 1, 0, bptr(false)))
	f.in.Functions = []string{"transcode"}
	return f.in
}

// scenarioGroupsSameName is the same-name main/backup case: both senders carry the same programme and are members of the
// service, so the backup input is just another input in the same box: one group, two legs, no chip.
func scenarioGroupsSameName() Input {
	f := newFixture()
	f.device("v-a", "Source A")
	f.device("v-b", "Source B")
	f.device("v-x", "Gateway")
	a := f.gateway("v-a", "a", "SRT", ":25004", "UDP", "233.31.1.11:50000")
	b := f.gateway("v-b", "b", "SRT", ":25004", "UDP", "233.31.2.11:50000")
	x := f.gateway("v-x", "x", "UDP", "233.31.1.11:50000", "SRT", ":34003")
	srcB, _ := f.input("v-x", "xb", "UDP", "233.31.2.11:50000", "", "News", "leg")
	f.edge(x.src, srcB, vdcm.EdgeTSBackup, bptr(false))
	f.link("l-1", a.ts, x.src, "auto", "udp:233.31.1.11:50000", false)
	f.link("l-2", b.ts, srcB, "auto", "udp:233.31.2.11:50000", false)
	f.group3(redgroup.LevelInputTS, x.src, redgroup.SelectionSelect, gpol("Revertive", "Always", 0, 10),
		gleg(x.src, redgroup.RoleMain, 0, -1, bptr(true)), gleg(srcB, redgroup.RoleBackup, 1, 0, bptr(false)))
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

// backupsGateway is a gateway whose main source has n TS backups; active is the position of the carrying leg.
func backupsGateway(mode string, n, active int) Input {
	f := newFixture()
	f.device("v-x", "Gateway")
	x := f.gateway("v-x", "x", "SRT", ":25004", "UDP", "233.31.1.11:50000")
	legs := []redgroup.Leg{gleg(x.src, redgroup.RoleMain, 0, -1, bptr(active == 0))}
	for i := 1; i <= n; i++ {
		tag := "xb" + itoa(i)
		src, _ := f.input("v-x", tag, "SRT", ":2500"+itoa(4+i), "", "News", "leg")
		f.edge(x.src, src, vdcm.EdgeTSBackup, bptr(active == i))
		f.outside("snd"+itoa(i), "v-o", ":2500"+itoa(4+i))
		f.link("l-"+tag, "snd"+itoa(i), src, "auto", "srt::2500"+itoa(4+i), false)
		legs = append(legs, gleg(src, redgroup.RoleBackup, i, 0, bptr(active == i)))
	}
	f.group3(redgroup.LevelInputTS, x.src, redgroup.SelectionSelect, gpol(mode, "Always", 0, 10), legs...)
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

// alternateBase is a transcoder with a main input service; the callers add the legs of its alternate group.
type alternateBase struct {
	f    *fixture
	proc string
	main string // the main input service
	src  string
}

func newAlternateBase() *alternateBase {
	f := newFixture()
	f.device("v-x", "xCoder 01")
	src, is := f.input("v-x", "m", "UDP", "233.31.1.11:50000", "", "News", "source")
	proc, _, _ := f.processor("v-x", "x", "News", ":26007")
	f.edge(is, proc, vdcm.EdgeProcesses, bptr(true))
	f.in.Functions = []string{"transcode"}
	return &alternateBase{f: f, proc: proc, main: is, src: src}
}

// leg adds an input service of the device as a leg and returns its id; kind is the edge to the processing service.
func (a *alternateBase) leg(tag, addr, name string, kind vdcm.EdgeKind, active *bool) string {
	src, is := a.f.input("v-x", tag, "UDP", addr, "", name, "leg")
	a.f.edge(is, a.proc, kind, active)
	a.f.outside(tag+"-snd", "v-o", addr)
	a.f.link("l-"+tag, tag+"-snd", src, "auto", "udp:"+addr, false)
	return is
}

// scenarioAlternateBackups: a main with a backup and an alternate with a backup (program switching, main on air).
func scenarioAlternateBackups() Input {
	a := newAlternateBase()
	b1 := a.leg("b1", "233.31.2.11:50000", "News backup", vdcm.EdgeBackup, bptr(false))
	alt := a.leg("a1", "233.31.3.11:50000", "Sports", vdcm.EdgeAlternate, bptr(false))
	ab := a.leg("a1b", "233.31.4.11:50000", "Sports backup", vdcm.EdgeBackup, bptr(false))
	a.f.group3(redgroup.LevelSvcAlternate, a.proc, redgroup.SelectionSelect, gpol("Revertive", "", 0, 10),
		gleg(a.main, redgroup.RoleMain, 0, -1, bptr(true)), gleg(b1, redgroup.RoleBackup, 1, 0, bptr(false)),
		gleg(alt, redgroup.RoleAlternate, 1, -1, bptr(false)), gleg(ab, redgroup.RoleBackup, 1, 2, bptr(false)))
	return a.f.in
}

// scenarioVirtualAlternate: a main and a virtual alternate (no input, slate); the main is on air.
func scenarioVirtualAlternate() Input {
	a := newAlternateBase()
	virt := gleg("", redgroup.RoleVirtual, 1, -1, bptr(false))
	virt.Name = "Slate"
	a.f.group3(redgroup.LevelSvcAlternate, a.proc, redgroup.SelectionSelect, gpol("NonRevertive", "", 0, 10),
		gleg(a.main, redgroup.RoleMain, 0, -1, bptr(true)), virt)
	return a.f.in
}

// scenarioMergedBackup: a main and a merged service (always on air) whose backup service carries.
func scenarioMergedBackup() Input {
	a := newAlternateBase()
	mg := a.leg("mg", "233.31.5.11:50000", "Merged", vdcm.EdgeMerge, nil)
	mb := a.leg("mgb", "233.31.6.11:50000", "Merged backup", vdcm.EdgeBackup, bptr(true))
	a.f.group3(redgroup.LevelSvcAlternate, a.proc, redgroup.SelectionSelect, gpol("Floating", "", 0, 10),
		gleg(a.main, redgroup.RoleMain, 0, -1, bptr(true)), gleg(mg, redgroup.RoleMerged, 0, -1, nil),
		gleg(mb, redgroup.RoleBackup, 1, 1, bptr(true)))
	return a.f.in
}

// scenarioSwitchedProgram: the alternate is on air, the program was switched (a deliberate switch, not a failover).
func scenarioSwitchedProgram() Input {
	a := newAlternateBase()
	alt := a.leg("a1", "233.31.3.11:50000", "Sports", vdcm.EdgeAlternate, bptr(true))
	a.f.group3(redgroup.LevelSvcAlternate, a.proc, redgroup.SelectionSelect, gpol("NonRevertive", "", 0, 10),
		gleg(a.main, redgroup.RoleMain, 0, -1, bptr(false)), gleg(alt, redgroup.RoleAlternate, 1, -1, bptr(true)))
	return a.f.in
}

// scenarioHitlessMerge: a source with SRT hitless merge (both sockets carry) and a transcoder output with dual streaming.
func scenarioHitlessMerge() Input {
	f := newFixture()
	f.device("v-x", "xCoder 01")
	src, is := f.input("v-x", "m", "SRT", ":25004", "caller", "News", "source")
	proc, _, ts := f.processor("v-x", "x", "News", ":26007")
	f.edge(is, proc, vdcm.EdgeProcesses, bptr(true))
	f.group3(redgroup.LevelInputMerge, src, redgroup.SelectionMerge, redgroup.Policy{},
		gleg(src, redgroup.RoleMain, 0, -1, nil), redgroup.Leg{EntityID: src, RawID: src, Sub: "backup_socket", Role: redgroup.RoleBackup, Index: 1})
	f.group3(redgroup.LevelOutMerge, ts, redgroup.SelectionMerge, redgroup.Policy{},
		gleg(ts, redgroup.RoleMain, 0, -1, nil), redgroup.Leg{EntityID: ts, RawID: ts, Sub: "backup_socket", Role: redgroup.RoleBackup, Index: 1})
	f.in.Functions = []string{"transcode"}
	return f.in
}

// scenarioSharedBackup: one backup source is a leg of the groups of two mains; a third source is main of its own group and
// the backup of the first (one entity, different roles in different groups).
func scenarioSharedBackup() Input {
	f := newFixture()
	f.device("v-x", "Gateway")
	a1 := f.gateway("v-x", "a1", "SRT", ":25001", "UDP", "233.31.1.11:50000")
	a2 := f.gateway("v-x", "a2", "SRT", ":25002", "UDP", "233.31.1.12:50000")
	shared, _ := f.input("v-x", "sh", "SRT", ":25009", "", "Spare", "leg")
	f.edge(a1.src, shared, vdcm.EdgeTSBackup, bptr(false))
	f.edge(a2.src, shared, vdcm.EdgeTSBackup, bptr(false))
	f.outside("snd", "v-o", ":25009")
	f.link("l-sh", "snd", shared, "auto", "srt::25009", false)
	f.group3(redgroup.LevelInputTS, a1.src, redgroup.SelectionSelect, gpol("Floating", "Always", 0, 10),
		gleg(a1.src, redgroup.RoleMain, 0, -1, bptr(true)), gleg(shared, redgroup.RoleBackup, 1, 0, bptr(false)))
	f.group3(redgroup.LevelInputTS, a2.src, redgroup.SelectionSelect, gpol("Revertive", "Always", 0, 10),
		gleg(a2.src, redgroup.RoleMain, 0, -1, bptr(false)), gleg(shared, redgroup.RoleBackup, 1, 0, bptr(true)))
	return f.in
}

// scenarioPairGroups: a main/backup pair of gateways in one HA group, each with its own input TS group. Every hop has its
// own group; the pair does not multiply them.
func scenarioPairGroups() Input {
	f := newFixture()
	f.device("v-m", "MUX 01", inGroup("g-1", "main", bptr(true)))
	f.device("v-k", "MUX 02", inGroup("g-1", "backup", bptr(false)))
	f.group("g-1", "MUX pair", "pair", 0, 1)
	for _, d := range []struct{ dev, tag string }{{"v-m", "m"}, {"v-k", "k"}} {
		x := f.gateway(d.dev, d.tag, "SRT", ":25004", "UDP", "233.31.1.11:50000")
		bsrc, _ := f.input(d.dev, d.tag+"b", "SRT", ":25005", "", "News", "leg")
		f.edge(x.src, bsrc, vdcm.EdgeTSBackup, bptr(false))
		f.outside(d.tag+"-snd", "v-o", ":25005")
		f.link("l-"+d.tag, d.tag+"-snd", bsrc, "auto", "srt::25005", false)
		f.group3(redgroup.LevelInputTS, x.src, redgroup.SelectionSelect, gpol("Revertive", "Always", 0, 10),
			gleg(x.src, redgroup.RoleMain, 0, -1, bptr(true)), gleg(bsrc, redgroup.RoleBackup, 1, 0, bptr(false)))
	}
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in
}

// scenariosV3 lists the golden scenarios of model groups by name.
func scenariosV3() map[string]func() Input {
	return map[string]func() Input{
		"v3_gold_plaza":        scenarioGoldPlaza,
		"v3_same_name":         scenarioGroupsSameName,
		"v3_three_backups":     func() Input { return backupsGateway("Revertive", 3, 2) },
		"v3_floating":          func() Input { return backupsGateway("Floating", 1, 1) },
		"v3_mixed_backups":     func() Input { return backupsGateway("Mixed", 3, 0) },
		"v3_alternate_backups": scenarioAlternateBackups,
		"v3_virtual_alternate": scenarioVirtualAlternate,
		"v3_merged_backup":     scenarioMergedBackup,
		"v3_switched_program":  scenarioSwitchedProgram,
		"v3_hitless_merge":     scenarioHitlessMerge,
		"v3_shared_backup":     scenarioSharedBackup,
		"v3_pair_input_groups": scenarioPairGroups,
	}
}
