package labexport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
)

func write(t *testing.T, dir, name string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A tiny export: a pair registered by FQDN with a feeding device, one service, one stored path.
func tinyExport(t *testing.T) *Export {
	dir := t.TempDir()
	g := "g1"
	write(t, dir, "vdcm", []map[string]any{
		{"id": "a", "name": "feeder", "mgmt_host": "10.0.0.1", "ha_role": "standalone", "enabled": true, "product": "vdcm"},
		{"id": "e", "name": "east.proj", "mgmt_host": "East.Proj.Cloud.Example.", "ha_group_id": g, "ha_role": "main", "enabled": true, "product": "vdcm"},
	})
	write(t, dir, "ha_group", []map[string]any{{"id": g, "name": "oci", "type": "pair", "mode": "active_active"}})
	write(t, dir, "ifs", []map[string]any{{"vdcm_id": "e", "name": "Data1", "kind": "data", "ip_addresses": []string{"192.0.2.71", "fe80::1"}}})
	write(t, dir, "ent", []map[string]any{{"id": "s1", "vdcm_id": "e", "kind": "source", "native_id": "n1", "name": "SRT listener :10000", "protocol": "SRT", "attrs": map[string]any{"mode": "Listener"}}})
	write(t, dir, "key", []map[string]any{
		{"entity_id": "s1", "key_type": "srt", "key_value": "srt:192.0.2.71:10000", "direction": "in", "attrs": map[string]string{"mode": "listener"}},
		{"entity_id": "s1", "key_type": "channel_id", "key_value": "oci", "direction": "in", "attrs": map[string]string{"rule": "default-channel_id"}},
	})
	write(t, dir, "edge", []map[string]any{})
	write(t, dir, "link", []map[string]any{})
	write(t, dir, "service", []map[string]any{{"id": "sv", "name": "OCI", "name_source": "derived", "anchor_key": "k", "health": "OK", "created_at": time.Unix(1, 0)}})
	write(t, dir, "member", []map[string]any{{"service_id": "sv", "entity_id": "s1", "role": "source"}})
	graph := path.Graph{Stages: []path.Stage{{Index: 1, Redundancy: "none", Hops: []path.Hop{{VDCM: path.VDCMRef{ID: "e", Name: "east.proj"}, Leg: "main", Active: true}}}}, Edges: []path.Edge{}, Unresolved: []path.Unresolved{}}
	raw, _ := json.Marshal(graph)
	write(t, dir, "path", []map[string]any{{"service_id": "sv", "version": 3, "graph": json.RawMessage(raw)}})
	write(t, dir, "setting", []map[string]any{{"key": "redundancy_model", "value": map[string]any{"model": "groups"}}})
	x, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestSnapshotOfAnExport(t *testing.T) {
	x := tinyExport(t)
	if x.Model() != "groups" {
		t.Fatalf("model %q", x.Model())
	}
	snap := x.Snapshot()
	if snap.Model != "groups" || len(snap.Devices) != 2 || len(snap.Entities) != 1 || len(snap.Services) != 1 {
		t.Fatalf("%+v", snap)
	}
	var east = snap.Devices[1]
	if snap.Devices[0].ID == "e" {
		east = snap.Devices[0]
	}
	if east.Host != "east.proj.cloud.example" || east.HAType != "pair" || east.HAMode != "active_active" || east.HAName != "oci" {
		t.Fatalf("device %+v", east)
	}
	if len(east.Addrs) != 2 { // the link-local address stays an address of the device
		t.Fatalf("addrs %v", east.Addrs)
	}
	e := snap.Entities[0]
	if len(e.Keys) != 1 || len(e.Derived) != 1 {
		t.Fatalf("a key written by a rule is a derived row, not a fact: keys %d derived %d", len(e.Keys), len(e.Derived))
	}
}

func TestOldStateAndDiff(t *testing.T) {
	x := tinyExport(t)
	old := x.OldState()
	if len(old) != 1 || old["sv"].Name != "OCI" || len(old["sv"].Members) != 1 || len(old["sv"].Sig) != 1 || !strings.Contains(old["sv"].Sig[0], "east.proj(main,active)") {
		t.Fatalf("%+v", old["sv"])
	}
	rep := &Report{Old: old, New: map[string]*ServiceState{}, RetiredNow: map[string]string{"sv": "keeper"}}
	if d := rep.Diff(nil); len(d) != 1 || !strings.HasPrefix(d[0], "RETIRED sv") || !strings.Contains(d[0], "forwarded to keeper") {
		t.Fatalf("%v", d)
	}
	same := *old["sv"]
	rep.New["sv"] = &same
	if d := rep.Diff(nil); len(d) != 0 {
		t.Fatalf("equal states differ: %v", d)
	}
	changed := *old["sv"]
	changed.Sig = []string{"stage 1 pair: a(main,active) b(backup,active)"}
	rep.New["sv"] = &changed
	if d := rep.Diff(nil); len(d) != 1 || !strings.HasPrefix(d[0], "CHANGED sv") || !strings.Contains(d[0], "picture") {
		t.Fatalf("%v", d)
	}
	rep.New["new"] = &ServiceState{ID: "new", Name: "N"}
	if d := rep.Diff(nil); len(d) != 2 || !strings.HasPrefix(d[0], "CREATED new") {
		t.Fatalf("%v", d)
	}
}
