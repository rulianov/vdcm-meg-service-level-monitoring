package actions

import (
	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/path"
)

// The lab case: service "HD MPEG4 02" spans Source, MUX 01 (main leg; carries
// its BACKUP input) and MUX 02 (backup leg; its main input is active). Both
// outputs are 235.10.1.1:50000.
const (
	vSrc  = "v-src"
	vMux1 = "v-mux1"
	vMux2 = "v-mux2"

	// native IDs
	nM1  = "11111111-0000-0000-0000-0000000000a1" // MUX 01 main source IN 233.32.1.8:50000
	nB1  = "11111111-0000-0000-0000-0000000000a2" // MUX 01 backup source IN 233.33.1.2:50000
	nM2  = "22222222-0000-0000-0000-0000000000a1" // MUX 02 main source
	nOS2 = "22222222-0000-0000-0000-0000000000b1" // MUX 02 output service
	nIS2 = "22222222-0000-0000-0000-0000000000c1" // input service of m2
	nIB2 = "22222222-0000-0000-0000-0000000000c2" // input service of the backup source of MUX 02
	nPS2 = "22222222-0000-0000-0000-0000000000d1" // MUX 02 processing service
)

func bp(b bool) *bool { return &b }

func node(id, vd, kind, label, role string, active bool) path.Node {
	return path.Node{Entity: path.EntityRef{EntityID: id, VDCMID: vd, Kind: kind, Label: label}, Role: role, Active: active, Health: path.HealthOK}
}

func member(id, vd string, kind vdcm.Kind, native, name string, attrs map[string]any) path.Member {
	return path.Member{ID: id, VDCMID: vd, Kind: kind, NativeID: native, Name: name, Attrs: attrs}
}

func labFixture() PlanInput {
	g := path.Graph{Stages: []path.Stage{
		{Index: 1, Redundancy: path.RedNone, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: vSrc, Name: "Source", Reachable: true}, Leg: path.LegMain, Active: true,
			Inputs:  []path.Node{node("e-src-in", vSrc, "source", "IN srt://x", "main", true)},
			Outputs: []path.Node{node("e-src-out", vSrc, "output_ts", "OUT 233.32.1.8:50000", "main", true)}}}},
		{Index: 2, Redundancy: path.RedPair, Hops: []path.Hop{
			{VDCM: path.VDCMRef{ID: vMux1, Name: "MUX 01", Reachable: true}, Leg: path.LegMain, Active: true,
				Inputs: []path.Node{
					node("e-m1", vMux1, "source", "IN 233.32.1.8:50000", "main", false),
					node("e-b1", vMux1, "source", "IN 233.33.1.2:50000", "backup", true)},
				Outputs: []path.Node{node("e-ots1", vMux1, "output_ts", "OUT 235.10.1.1:50000", "main", true)}},
			{VDCM: path.VDCMRef{ID: vMux2, Name: "MUX 02", Reachable: true}, Leg: path.LegBackup, Active: false,
				Inputs: []path.Node{
					node("e-m2", vMux2, "source", "IN 233.32.1.8:50000", "main", false),
					node("e-b2", vMux2, "source", "IN 233.33.1.2:50000", "backup", false)},
				Blocks:  []path.Block{{ID: "e-ps2", Type: path.BlockTranscode}},
				Outputs: []path.Node{node("e-ots2", vMux2, "output_ts", "OUT 235.10.1.1:50000", "main", false)}},
		}},
	}}
	f := Facts{
		Members: []path.Member{
			// MUX 01: TS backup group m1 (main) + b1 (backup), the backup is selected.
			member("e-m1", vMux1, vdcm.KindSource, nM1, "Main in", map[string]any{"tsBackupMode": "NonRevertive", "activeBackupTS": 1}),
			member("e-b1", vMux1, vdcm.KindSource, nB1, "Backup in", map[string]any{"backupOf": nM1, "backupIndex": 1}),
			member("e-is1", vMux1, vdcm.KindInputService, "11111111-0000-0000-0000-0000000000c1", "svc", nil),
			member("e-ots1", vMux1, vdcm.KindOutputTS, "11111111-0000-0000-0000-0000000000e1", "ts", nil),
			member("e-os1", vMux1, vdcm.KindOutputService, "11111111-0000-0000-0000-0000000000b1", "svc", nil),
			// MUX 02: output service with a main input service and a backup input service; a processing service too.
			member("e-m2", vMux2, vdcm.KindSource, nM2, "Main in", nil),
			member("e-b2", vMux2, vdcm.KindSource, "22222222-0000-0000-0000-0000000000a2", "Backup in", nil),
			member("e-is2", vMux2, vdcm.KindInputService, nIS2, "svc", nil),
			member("e-ib2", vMux2, vdcm.KindInputService, nIB2, "svc bk", nil),
			member("e-ps2", vMux2, vdcm.KindProcessingService, nPS2, "Transcode HD", nil),
			member("e-ots2", vMux2, vdcm.KindOutputTS, "22222222-0000-0000-0000-0000000000e1", "ts", nil),
			member("e-os2", vMux2, vdcm.KindOutputService, nOS2, "svc", nil),
		},
		Edges: []path.DeviceEdge{
			{From: "e-m1", To: "e-b1", Kind: vdcm.EdgeTSBackup, Active: bp(true)},
			{From: "e-m1", To: "e-is1", Kind: vdcm.EdgeContains},
			{From: "e-ots1", To: "e-os1", Kind: vdcm.EdgeContains},
			{From: "e-is1", To: "e-os1", Kind: vdcm.EdgeRoutes},
			{From: "e-m2", To: "e-is2", Kind: vdcm.EdgeContains},
			{From: "e-b2", To: "e-ib2", Kind: vdcm.EdgeContains},
			{From: "e-ots2", To: "e-os2", Kind: vdcm.EdgeContains},
			{From: "e-is2", To: "e-os2", Kind: vdcm.EdgeRoutes, Active: bp(true)},
			{From: "e-ib2", To: "e-os2", Kind: vdcm.EdgeBackup, Active: bp(false)},
			{From: "e-is2", To: "e-ps2", Kind: vdcm.EdgeProcesses},
			{From: "e-ib2", To: "e-ps2", Kind: vdcm.EdgeBackup},
		},
	}
	ok := DeviceStatus{Enabled: true, RESTState: "up", HasPrivileged: true}
	return PlanInput{Graph: g, Facts: f, Devices: map[string]DeviceStatus{vSrc: ok, vMux1: ok, vMux2: ok}}
}

func byTitle(as []Action, title string) *Action {
	for i := range as {
		if as[i].Title == title {
			return &as[i]
		}
	}
	return nil
}
