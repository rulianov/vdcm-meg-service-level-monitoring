// Package labexport reads a read-only export of a lab installation (the rows of vdcm, ha_group, vdcm_interface, entity,
// correlation_key, entity_edge, link, service, service_member and the latest service_path, as JSON files written with
// SELECT-only queries; secrets, URL-valued attributes and URL-valued keys never enter, see docs/DESIGN_PATH_PAIR_ROBUST.md
// section 9) and turns it into a correlation.Snapshot, so that the real engines can be replayed over the data of the lab.
// Nothing in it belongs to a production binary.
package labexport

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/correlation"
)

// Export is the raw content of an export directory.
type Export struct {
	Dir      string
	VDCM     []VDCMRow
	HAGroups []HAGroupRow
	IFs      []IFRow
	Entities []EntityRow
	Keys     []KeyRow
	Edges    []EdgeRow
	Links    []LinkRow
	Services []ServiceRow
	Members  []MemberRow
	Paths    []PathRow
	Settings map[string]json.RawMessage
}

// VDCMRow is a row of vdcm (no credential, no fingerprint).
type VDCMRow struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	MgmtHost   string  `json:"mgmt_host"`
	RestPort   int     `json:"rest_port"`
	HAGroupID  *string `json:"ha_group_id"`
	HARole     string  `json:"ha_role"`
	NodeActive *bool   `json:"node_active"`
	RestState  string  `json:"rest_state"`
	Enabled    bool    `json:"enabled"`
	Product    string  `json:"product"`
}

// HAGroupRow is a row of ha_group.
type HAGroupRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Mode string `json:"mode"`
}

// IFRow is a row of vdcm_interface.
type IFRow struct {
	VDCMID string   `json:"vdcm_id"`
	Name   string   `json:"name"`
	Kind   string   `json:"kind"`
	VLAN   int      `json:"vlan_id"`
	IPs    []string `json:"ip_addresses"`
}

// EntityRow is a row of entity (no raw payload).
type EntityRow struct {
	ID       string         `json:"id"`
	VDCMID   string         `json:"vdcm_id"`
	Kind     string         `json:"kind"`
	NativeID string         `json:"native_id"`
	SwRef    string         `json:"sw_ref"`
	Name     string         `json:"name"`
	Protocol string         `json:"protocol"`
	Attrs    map[string]any `json:"attrs"`
}

// KeyRow is a row of correlation_key.
type KeyRow struct {
	EntityID  string            `json:"entity_id"`
	Type      string            `json:"key_type"`
	Value     string            `json:"key_value"`
	Direction string            `json:"direction"`
	Attrs     map[string]string `json:"attrs"`
}

// EdgeRow is a row of entity_edge.
type EdgeRow struct {
	From   string         `json:"from_id"`
	To     string         `json:"to_id"`
	Kind   string         `json:"kind"`
	Active *bool          `json:"active"`
	Attrs  map[string]any `json:"attrs"`
}

// LinkRow is a row of link.
type LinkRow struct {
	ID          string                  `json:"id"`
	From        string                  `json:"from_entity"`
	To          string                  `json:"to_entity"`
	Rule        string                  `json:"rule"`
	Confidence  float64                 `json:"confidence"`
	Status      string                  `json:"status"`
	Explanation correlation.Explanation `json:"explanation"`
	DecidedBy   *string                 `json:"decided_by"`
}

// ServiceRow is a row of service.
type ServiceRow struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	NameSource  string     `json:"name_source"`
	AnchorKey   string     `json:"anchor_key"`
	ChannelID   string     `json:"channel_id"`
	Health      string     `json:"health"`
	Protected   bool       `json:"protected"`
	Redundancy  string     `json:"redundancy"`
	CreatedAt   time.Time  `json:"created_at"`
	RetiredAt   *time.Time `json:"retired_at"`
	ForwardedTo *string    `json:"forwarded_to"`
}

// MemberRow is a row of service_member.
type MemberRow struct {
	ServiceID string `json:"service_id"`
	EntityID  string `json:"entity_id"`
	Role      string `json:"role"`
}

// PathRow is the latest stored path of a live service.
type PathRow struct {
	ServiceID string          `json:"service_id"`
	Version   int             `json:"version"`
	Graph     json.RawMessage `json:"graph"`
}

// Read reads an export directory.
func Read(dir string) (*Export, error) {
	x := &Export{Dir: dir}
	load := func(name string, v any) error {
		b, err := os.ReadFile(filepath.Join(dir, name+".json"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, v); err != nil {
			return fmt.Errorf("%s.json: %w", name, err)
		}
		return nil
	}
	for name, v := range map[string]any{"vdcm": &x.VDCM, "ha_group": &x.HAGroups, "ifs": &x.IFs, "ent": &x.Entities, "key": &x.Keys,
		"edge": &x.Edges, "link": &x.Links, "service": &x.Services, "member": &x.Members, "path": &x.Paths} {
		if err := load(name, v); err != nil {
			return nil, err
		}
	}
	var settings []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if err := load("setting", &settings); err != nil {
		return nil, err
	}
	x.Settings = map[string]json.RawMessage{}
	for _, s := range settings {
		x.Settings[s.Key] = s.Value
	}
	return x, nil
}

// Model is the redundancy_model of the export ("legacy" when none is stored).
func (x *Export) Model() string {
	var m struct {
		Model string `json:"model"`
	}
	if raw, ok := x.Settings["redundancy_model"]; ok {
		_ = json.Unmarshal(raw, &m)
	}
	if m.Model == "" {
		return "legacy"
	}
	return m.Model
}

// Snapshot is what the engine reads from the stored state (store.go loadSnapshot), built from the export: devices with their
// interface addresses and registered host, entities with the keys the adapter wrote (derived rows apart), edges, the stored
// links and the stored live services.
func (x *Export) Snapshot() correlation.Snapshot {
	var s correlation.Snapshot
	groups := map[string]HAGroupRow{}
	for _, g := range x.HAGroups {
		groups[g.ID] = g
	}
	addrs := map[string][]string{}
	for _, i := range x.IFs {
		addrs[i.VDCMID] = append(addrs[i.VDCMID], i.IPs...)
	}
	for _, v := range x.VDCM {
		d := correlation.Device{ID: v.ID, Name: v.Name}
		if v.HAGroupID != nil {
			g := groups[*v.HAGroupID]
			d.HAGroup, d.HAType, d.HAMode, d.HAName = *v.HAGroupID, g.Type, g.Mode, g.Name
		}
		d.Host, d.Aliases, d.Addrs = correlation.DeviceHosts(v.MgmtHost, v.Name, "", addrs[v.ID])
		s.Devices = append(s.Devices, d)
	}
	idx := map[string]int{}
	for _, e := range x.Entities {
		idx[e.ID] = len(s.Entities)
		s.Entities = append(s.Entities, correlation.Entity{ID: e.ID, VDCMID: e.VDCMID, Kind: vdcm.Kind(e.Kind), NativeID: e.NativeID,
			SwRef: e.SwRef, Name: e.Name, Protocol: e.Protocol, Attrs: e.Attrs})
	}
	for _, k := range x.Keys {
		i, ok := idx[k.EntityID]
		if !ok {
			continue
		}
		kk := correlation.Key{Type: k.Type, Value: k.Value, Direction: k.Direction, Attrs: k.Attrs}
		if kk.Derived() {
			s.Entities[i].Derived = append(s.Entities[i].Derived, kk)
		} else {
			s.Entities[i].Keys = append(s.Entities[i].Keys, kk)
		}
	}
	for _, e := range x.Edges {
		s.Edges = append(s.Edges, correlation.Edge{From: e.From, To: e.To, Kind: vdcm.EdgeKind(e.Kind)})
	}
	for _, l := range x.Links {
		by := ""
		if l.DecidedBy != nil {
			by = *l.DecidedBy
		}
		s.Links = append(s.Links, correlation.StoredLink{ID: l.ID, From: l.From, To: l.To, Rule: l.Rule, Confidence: l.Confidence,
			Status: l.Status, DecidedBy: by, Explanation: l.Explanation})
	}
	byID := map[string]*correlation.ExistingService{}
	var ids []string
	for _, sv := range x.Services {
		if sv.RetiredAt != nil {
			continue
		}
		es := &correlation.ExistingService{ID: sv.ID, Anchor: sv.AnchorKey, Name: sv.Name, NameSource: sv.NameSource, ChannelID: sv.ChannelID,
			CreatedAt: sv.CreatedAt, Members: map[string]string{}}
		byID[sv.ID] = es
		ids = append(ids, sv.ID)
	}
	for _, m := range x.Members {
		if es := byID[m.ServiceID]; es != nil {
			es.Members[m.EntityID] = m.Role
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		s.Services = append(s.Services, *byID[id])
	}
	s.Model = x.Model()
	return s
}

// ---- loading into a scratch database ------------------------------------------------------------------------------------------

// Load writes the export into an empty, migrated database, so that the real engines can run over it: the devices (no credential:
// the monitor never contacts them in a replay), HA groups with their mode, interfaces, entities, keys (derived rows included),
// edges, redundancy groups, the stored links, and the stored services with their members, in the state the lab had. Rows keep the
// ids of the lab.
func (x *Export) Load(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, g := range x.HAGroups {
		if _, err := tx.Exec(ctx, `INSERT INTO ha_group (id, name, type, mode) VALUES ($1,$2,$3,$4)`, g.ID, g.Name, g.Type, g.Mode); err != nil {
			return fmt.Errorf("ha_group: %w", err)
		}
	}
	for _, v := range x.VDCM {
		state := v.RestState
		if state == "" {
			state = "up"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vdcm (id, name, mgmt_host, rest_port, ha_group_id, ha_role, node_active, rest_state, svc_metrics_state, enabled, product)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'up',$9,$10)`, v.ID, v.Name, v.MgmtHost, v.RestPort, v.HAGroupID, v.HARole, v.NodeActive, state, v.Enabled, v.Product); err != nil {
			return fmt.Errorf("vdcm %s: %w", v.Name, err)
		}
	}
	for _, i := range x.IFs {
		if _, err := tx.Exec(ctx, `INSERT INTO vdcm_interface (vdcm_id, name, kind, vlan_id, ip_addresses) VALUES ($1,$2,$3,$4,$5)`, i.VDCMID, i.Name, i.Kind, i.VLAN, i.IPs); err != nil {
			return fmt.Errorf("vdcm_interface: %w", err)
		}
	}
	var b pgx.Batch
	for _, e := range x.Entities {
		attrs, _ := json.Marshal(e.Attrs)
		if e.Attrs == nil {
			attrs = []byte("{}")
		}
		b.Queue(`INSERT INTO entity (id, vdcm_id, kind, native_id, sw_ref, name, protocol, attrs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			e.ID, e.VDCMID, e.Kind, e.NativeID, e.SwRef, e.Name, e.Protocol, attrs)
	}
	if err := flush(ctx, tx, &b, "entity"); err != nil {
		return err
	}
	for _, k := range x.Keys {
		attrs, _ := json.Marshal(k.Attrs)
		if k.Attrs == nil {
			attrs = []byte("{}")
		}
		b.Queue(`INSERT INTO correlation_key (entity_id, key_type, key_value, direction, attrs) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
			k.EntityID, k.Type, k.Value, k.Direction, attrs)
	}
	if err := flush(ctx, tx, &b, "correlation_key"); err != nil {
		return err
	}
	for _, e := range x.Edges {
		attrs, _ := json.Marshal(e.Attrs)
		if e.Attrs == nil {
			attrs = []byte("{}")
		}
		b.Queue(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, e.From, e.To, e.Kind, e.Active, attrs)
	}
	if err := flush(ctx, tx, &b, "entity_edge"); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, e := range x.Entities {
		known[e.ID] = true
	}
	if raw, err := os.ReadFile(filepath.Join(x.Dir, "redgroup.json")); err == nil {
		var gs []struct {
			ID          string          `json:"id"`
			VDCMID      string          `json:"vdcm_id"`
			OwnerEntity string          `json:"owner_entity"`
			Level       string          `json:"level"`
			Selection   string          `json:"selection"`
			Policy      json.RawMessage `json:"policy"`
		}
		if err := json.Unmarshal(raw, &gs); err != nil {
			return fmt.Errorf("redgroup.json: %w", err)
		}
		for _, g := range gs {
			if _, err := tx.Exec(ctx, `INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection, policy) VALUES ($1,$2,$3,$4,$5,$6)`,
				g.ID, g.VDCMID, g.OwnerEntity, g.Level, g.Selection, string(g.Policy)); err != nil {
				return fmt.Errorf("redundancy_group: %w", err)
			}
		}
		raw, err := os.ReadFile(filepath.Join(x.Dir, "redleg.json"))
		if err == nil {
			var ls []struct {
				GroupID     string  `json:"group_id"`
				Pos         int     `json:"pos"`
				EntityID    *string `json:"entity_id"`
				Role        string  `json:"role"`
				Idx         int     `json:"idx"`
				Parent      *int    `json:"parent"`
				AlternateID *int    `json:"alternate_id"`
				Active      *bool   `json:"active"`
				State       string  `json:"state"`
				Programme   string  `json:"programme"`
			}
			if err := json.Unmarshal(raw, &ls); err != nil {
				return fmt.Errorf("redleg.json: %w", err)
			}
			for _, l := range ls {
				if l.EntityID != nil && !known[*l.EntityID] {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO redundancy_leg (group_id, pos, entity_id, role, idx, parent, alternate_id, active, state, programme) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
					l.GroupID, l.Pos, l.EntityID, l.Role, l.Idx, l.Parent, l.AlternateID, l.Active, l.State, l.Programme); err != nil {
					return fmt.Errorf("redundancy_leg: %w", err)
				}
			}
		}
	}
	for _, s := range x.Services {
		if _, err := tx.Exec(ctx, `INSERT INTO service (id, name, name_source, anchor_key, channel_id, health, protected, redundancy, created_at, retired_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, s.ID, s.Name, s.NameSource, s.AnchorKey, s.ChannelID, s.Health, s.Protected, s.Redundancy, s.CreatedAt, s.RetiredAt); err != nil {
			return fmt.Errorf("service %s: %w", s.ID, err)
		}
	}
	for _, s := range x.Services {
		if s.ForwardedTo != nil {
			if _, err := tx.Exec(ctx, `UPDATE service SET forwarded_to=$2 WHERE id=$1`, s.ID, *s.ForwardedTo); err != nil {
				return err
			}
		}
	}
	for _, m := range x.Members {
		if !known[m.EntityID] {
			continue // a retired service may hold an entity that has since been removed
		}
		b.Queue(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, m.ServiceID, m.EntityID, m.Role)
	}
	if err := flush(ctx, tx, &b, "service_member"); err != nil {
		return err
	}
	for _, l := range x.Links {
		if !known[l.From] || !known[l.To] {
			continue
		}
		ex, _ := json.Marshal(l.Explanation)
		b.Queue(`INSERT INTO link (id, from_entity, to_entity, rule, confidence, status, explanation, decided_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			l.ID, l.From, l.To, l.Rule, l.Confidence, l.Status, ex, l.DecidedBy)
	}
	if err := flush(ctx, tx, &b, "link"); err != nil {
		return err
	}
	for k, v := range x.Settings {
		if _, err := tx.Exec(ctx, `INSERT INTO app_setting (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, k, string(v)); err != nil {
			return fmt.Errorf("app_setting %s: %w", k, err)
		}
	}
	return tx.Commit(ctx)
}

func flush(ctx context.Context, tx pgx.Tx, b *pgx.Batch, what string) error {
	if b.Len() == 0 {
		return nil
	}
	res := tx.SendBatch(ctx, b)
	defer res.Close()
	for i := 0; i < b.Len(); i++ {
		if _, err := res.Exec(); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	*b = pgx.Batch{}
	return nil
}
