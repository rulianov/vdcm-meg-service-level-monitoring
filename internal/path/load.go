package path

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
)

// querier is what the loader needs from a transaction or a pool.
type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// filterOn is the SQL form of "all services, or these". The condition is written for the case at hand (no condition
// for all, the uuid column against $1 for a list) and the arguments follow (argsOf): a single statement that tests
// "$1 IS NULL OR col = ANY($1)" gets a plan that must serve both, which reads the whole table for a chunk of 200
// services, 50 times in a full refresh, and took minutes when the statistics were not yet in.
func filterOn(col string, ids []string) string {
	if ids == nil {
		return "true"
	}
	return col + " = ANY($1::uuid[])"
}

// argsOf is the argument list that goes with filterOn.
func argsOf(ids []string) []any {
	if ids == nil {
		return nil
	}
	return []any{ids}
}

// load reads the inputs of the given non-retired services (all of them for
// nil ids). Services without members are returned with an empty Input. The model
// decides whether the redundancy groups are read too: in the models "groups" and
// "shadow" every Input gets its RGroups (docs/REDUNDANCY_REBUILD.md A.8); in the
// legacy model nothing more is read than before.
func load(ctx context.Context, q querier, ids []string, model string, now time.Time) (map[string]*Input, error) {
	out := map[string]*Input{}
	args := argsOf(ids)
	wantGroups := model == appsettings.ModelGroups || model == appsettings.ModelShadow

	rows, err := q.Query(ctx, `SELECT s.id::text, s.name, s.functions, s.receivers_omitted FROM service s WHERE s.retired_at IS NULL AND `+filterOn("s.id", ids), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		in := &Input{Flags: map[string]map[string]float64{}, Model: model}
		if err := rows.Scan(&in.ServiceID, &in.Name, &in.Functions, &in.ReceiversOmitted); err != nil {
			rows.Close()
			return nil, err
		}
		out[in.ServiceID] = in
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}

	// Members.
	rows, err = q.Query(ctx, `SELECT m.service_id::text, m.role, e.id::text, e.vdcm_id::text, e.kind, e.native_id, e.name, e.sw_ref, e.protocol, e.attrs
		FROM service_member m JOIN entity e ON e.id = m.entity_id AND e.removed_at IS NULL
		WHERE `+filterOn("m.service_id", ids), args...)
	if err != nil {
		return nil, err
	}
	memberOf := map[string]map[string]bool{} // service -> entity ID
	for rows.Next() {
		var sid, kind string
		var m Member
		var attrs []byte
		if err := rows.Scan(&sid, &m.Role, &m.ID, &m.VDCMID, &kind, &m.NativeID, &m.Name, &m.SwRef, &m.Protocol, &attrs); err != nil {
			rows.Close()
			return nil, err
		}
		in := out[sid]
		if in == nil {
			continue
		}
		m.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &m.Attrs)
		in.Members = append(in.Members, m)
		if memberOf[sid] == nil {
			memberOf[sid] = map[string]bool{}
		}
		memberOf[sid][m.ID] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// In-device edges between members of one service.
	rows, err = q.Query(ctx, `SELECT a.service_id::text, d.from_entity::text, d.to_entity::text, d.kind, d.active, d.attrs
		FROM entity_edge d
		JOIN service_member a ON a.entity_id = d.from_entity
		JOIN service_member b ON b.entity_id = d.to_entity AND b.service_id = a.service_id
		WHERE `+filterOn("a.service_id", ids), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, kind string
		var e DeviceEdge
		var attrs []byte
		if err := rows.Scan(&sid, &e.From, &e.To, &kind, &e.Active, &attrs); err != nil {
			rows.Close()
			return nil, err
		}
		if in := out[sid]; in != nil {
			e.Kind = vdcm.EdgeKind(kind)
			if wantGroups && len(attrs) > 0 {
				_ = json.Unmarshal(attrs, &e.Attrs)
			}
			in.Edges = append(in.Edges, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Links that end at a member (an input of the service).
	rows, err = q.Query(ctx, `SELECT m.service_id::text, l.id::text, l.from_entity::text, l.to_entity::text, l.status, l.confidence, l.explanation
		FROM link l JOIN service_member m ON m.entity_id = l.to_entity
		WHERE l.status <> 'rejected' AND `+filterOn("m.service_id", ids), args...)
	if err != nil {
		return nil, err
	}
	outsideIDs := map[string]bool{}
	for rows.Next() {
		var sid string
		var l Link
		var conf float32
		var raw []byte
		if err := rows.Scan(&sid, &l.ID, &l.From, &l.To, &l.Status, &conf, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		in := out[sid]
		if in == nil {
			continue
		}
		l.Confidence = float64(int(float64(conf)*100+0.5)) / 100
		var ex correlation.Explanation
		_ = json.Unmarshal(raw, &ex)
		l.Provisional = ex.Provisional
		l.Key = linkKey(ex)
		l.Label = labelOnly(ex)
		in.Links = append(in.Links, l)
		if !memberOf[sid][l.From] {
			outsideIDs[l.From] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The far end of links that leave the service, to name them.
	outside := map[string]Member{}
	if len(outsideIDs) > 0 {
		list := make([]string, 0, len(outsideIDs))
		for id := range outsideIDs {
			list = append(list, id)
		}
		rows, err = q.Query(ctx, `SELECT e.id::text, e.vdcm_id::text, e.kind, e.native_id, e.name, e.sw_ref, e.protocol, e.attrs
			FROM entity e WHERE e.id = ANY($1::text[]::uuid[]) AND e.removed_at IS NULL`, list)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var kind string
			var m Member
			var attrs []byte
			if err := rows.Scan(&m.ID, &m.VDCMID, &kind, &m.NativeID, &m.Name, &m.SwRef, &m.Protocol, &attrs); err != nil {
				rows.Close()
				return nil, err
			}
			m.Kind = vdcm.Kind(kind)
			_ = json.Unmarshal(attrs, &m.Attrs)
			outside[m.ID] = m
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	// Open alarms bound to members.
	rows, err = q.Query(ctx, `SELECT m.service_id::text, a.entity_id::text, a.category, a.severity, a.role, coalesce(ra.entity_id::text, '')
		FROM alarm a JOIN service_member m ON m.entity_id = a.entity_id
		LEFT JOIN alarm ra ON ra.id = a.root_alarm_id
		WHERE a.state IN ('open','flapping','clearing') AND `+filterOn("m.service_id", ids), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid string
		var a Alarm
		if err := rows.Scan(&sid, &a.EntityID, &a.Category, &a.Severity, &a.Role, &a.RootEntityID); err != nil {
			rows.Close()
			return nil, err
		}
		if in := out[sid]; in != nil {
			in.Alarms = append(in.Alarms, a)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Latest status gauges of members.
	rows, err = q.Query(ctx, `SELECT m.service_id::text, s.entity_id::text, s.flags
		FROM entity_status s JOIN service_member m ON m.entity_id = s.entity_id
		WHERE `+filterOn("m.service_id", ids), args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, eid string
		var raw []byte
		if err := rows.Scan(&sid, &eid, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if in := out[sid]; in != nil {
			var f map[string]float64
			if json.Unmarshal(raw, &f) == nil {
				in.Flags[eid] = f
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := loadLoopbacks(ctx, q, ids, out, memberOf); err != nil {
		return nil, err
	}

	// Devices and HA groups are shared by all services.
	devices, err := loadDevices(ctx, q)
	if err != nil {
		return nil, err
	}
	groups, err := (&correlation.HAStore{}).List(ctx, q, "")
	if err != nil {
		return nil, err
	}
	var gs []Group
	for _, g := range groups {
		gs = append(gs, Group{ID: g.ID, Name: g.Name, Type: g.Type, Spares: g.Spares, SpareTotal: g.SpareTotal, Mode: g.Mode})
	}
	for _, in := range out {
		in.Devices, in.Groups = devices, gs
		for _, l := range in.Links {
			if m, ok := outside[l.From]; ok && !memberOf[in.ServiceID][l.From] {
				in.Outside = append(in.Outside, m)
			}
		}
	}
	if wantGroups {
		if err := loadRGroups(ctx, q, out, now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// loadRGroups fills Input.RGroups: the stored groups whose owner is a member of the service (redstore.Load), and for an
// owner that has none the groups the in-device edges give (redgroup.FromEdges), the fallback for the first minutes after
// a deploy, for a device whose groups were never read and for the dry run. A reader that cannot do what redstore needs
// (no QueryRow or Exec) leaves the groups empty.
func loadRGroups(ctx context.Context, q querier, inputs map[string]*Input, now time.Time) error {
	rq, ok := q.(redstore.Queryer)
	if !ok {
		return nil
	}
	owners := map[string]bool{}
	for _, in := range inputs {
		for _, m := range in.Members {
			owners[m.ID] = true
		}
	}
	list := make([]string, 0, len(owners))
	for id := range owners {
		list = append(list, id)
	}
	sort.Strings(list)
	var stored []redgroup.Group
	// A database older than migration 00029 (the lab before the deploy, read by the dry run of cmd/corrplan) has no group
	// tables: the groups then all come from the edges. A failed statement would abort the transaction, so ask first.
	var haveTables bool
	if err := rq.QueryRow(ctx, `SELECT to_regclass('redundancy_group') IS NOT NULL AND to_regclass('redundancy_leg') IS NOT NULL`).Scan(&haveTables); err != nil {
		return err
	}
	if len(list) > 0 && haveTables {
		var err error
		if stored, err = redstore.Load(ctx, rq, redstore.Filter{OwnerEntityIDs: list}); err != nil {
			return err
		}
	}
	byOwner := map[string][]redgroup.Group{}
	for _, g := range stored {
		byOwner[g.OwnerEntityID] = append(byOwner[g.OwnerEntityID], g)
	}
	for _, in := range inputs {
		have := map[string]bool{}
		for _, m := range in.Members {
			for _, g := range byOwner[m.ID] {
				in.RGroups = append(in.RGroups, g)
				have[m.ID] = true
			}
		}
		if len(in.Edges) == 0 && len(in.Members) == 0 {
			continue
		}
		ents := make([]redgroup.EntityRow, 0, len(in.Members))
		for _, m := range in.Members {
			ents = append(ents, redgroup.EntityRow{ID: m.ID, VDCMID: m.VDCMID, Kind: string(m.Kind), NativeID: m.NativeID, Attrs: m.Attrs})
		}
		edges := make([]redgroup.EdgeRow, 0, len(in.Edges))
		for _, e := range in.Edges {
			edges = append(edges, redgroup.EdgeRow{From: e.From, To: e.To, Kind: string(e.Kind), Active: e.Active, Attrs: e.Attrs})
		}
		for _, g := range redgroup.FromEdges(ents, edges, now) {
			if !have[g.OwnerEntityID] {
				in.RGroups = append(in.RGroups, g)
			}
		}
	}
	return nil
}

// loadLoopbacks fills Input.Loopbacks (loopback.go): an output and a source of one device that carry the same network key (udp, srt,
// rist, http_ts, abr_url), where nothing links into the source and LoopbackPairs finds the key proves it. Either end must be a member of
// one of the services. What leaves the database is safe to hold: the value of a URL key comes without its query, and the stream IDs of an
// SRT pair are compared here, in SQL; they are never read. A packager format end stands for its packager (the block the path draws).
func loadLoopbacks(ctx context.Context, q querier, ids []string, out map[string]*Input, memberOf map[string]map[string]bool) error {
	// From the members, both ways: an output's key to the inputs that carry it, an input's key to the outputs (the primary key and
	// the lookup index of correlation_key), then the same device and no link. UDP keeps its narrower kind (output TS only).
	rows, err := q.Query(ctx, `WITH mem AS (SELECT DISTINCT m.entity_id FROM service_member m WHERE `+filterOn("m.service_id", ids)+`),
		pairs AS (
			SELECT ko.entity_id AS o, ki.entity_id AS i, ko.key_type AS t, ko.key_value AS v,
				ko.attrs->>'sender' AS os, ki.attrs->>'sender' AS si, ko.attrs->>'mode' AS om, ki.attrs->>'mode' AS im,
				NOT (coalesce(ko.attrs->>'streamId', '') <> '' AND coalesce(ki.attrs->>'streamId', '') <> ''
					AND ko.attrs->>'streamId' <> ki.attrs->>'streamId') AS sid
			FROM mem JOIN correlation_key ko ON ko.entity_id = mem.entity_id AND ko.direction = 'out'
				AND ko.key_type IN ('udp', 'srt', 'rist', 'http_ts', 'abr_url')
			JOIN correlation_key ki ON ki.key_type = ko.key_type AND ki.key_value = ko.key_value AND ki.direction = 'in'
			UNION
			SELECT ko.entity_id, ki.entity_id, ko.key_type, ko.key_value,
				ko.attrs->>'sender', ki.attrs->>'sender', ko.attrs->>'mode', ki.attrs->>'mode',
				NOT (coalesce(ko.attrs->>'streamId', '') <> '' AND coalesce(ki.attrs->>'streamId', '') <> ''
					AND ko.attrs->>'streamId' <> ki.attrs->>'streamId')
			FROM mem JOIN correlation_key ki ON ki.entity_id = mem.entity_id AND ki.direction = 'in'
				AND ki.key_type IN ('udp', 'srt', 'rist', 'http_ts', 'abr_url')
			JOIN correlation_key ko ON ko.key_type = ki.key_type AND ko.key_value = ki.key_value AND ko.direction = 'out')
		SELECT o.vdcm_id::text, p.o::text, p.i::text, p.t,
			CASE WHEN p.t IN ('http_ts', 'abr_url') AND p.v ~ '[?#]' THEN split_part(split_part(p.v, '?', 1), '#', 1) || '?(hidden)' ELSE p.v END,
			coalesce(p.os, ''), coalesce(p.si, ''), coalesce(p.om, ''), coalesce(p.im, ''), p.sid,
			EXISTS (SELECT 1 FROM correlation_key k2 JOIN entity e2 ON e2.id = k2.entity_id AND e2.removed_at IS NULL
				WHERE k2.key_type = p.t AND k2.key_value = p.v AND k2.direction = 'out' AND e2.vdcm_id <> o.vdcm_id)
		FROM pairs p
		JOIN entity o ON o.id = p.o AND o.removed_at IS NULL
			AND (o.kind = 'output_ts' OR (p.t <> 'udp' AND o.kind = 'output_ltts') OR (p.t = 'abr_url' AND o.kind = 'packager_format'))
		JOIN entity i ON i.id = p.i AND i.removed_at IS NULL AND i.kind = 'source' AND i.vdcm_id = o.vdcm_id
		WHERE NOT EXISTS (SELECT 1 FROM link l WHERE l.to_entity = p.i AND l.status <> 'rejected')`, argsOf(ids)...)
	if err != nil {
		return err
	}
	var keys []LoopbackKey
	peers := false
	for rows.Next() {
		var k LoopbackKey
		if err := rows.Scan(&k.Device, &k.Output, &k.Input, &k.Type, &k.Value, &k.OutputSender, &k.InputSender, &k.OutputMode, &k.InputMode,
			&k.StreamIDsAgree, &k.OutputElsewhere); err != nil {
			rows.Close()
			return err
		}
		peers = peers || k.Type == "srt" || k.Type == "rist"
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	var owners map[string][]string
	if peers {
		if owners, err = addressOwners(ctx, q); err != nil {
			return err
		}
	}
	matches := LoopbackPairs(keys, owners)
	if len(matches) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var list []string
	for _, m := range matches {
		for _, id := range []string{m.Output, m.Input} {
			if !seen[id] {
				seen[id] = true
				list = append(list, id)
			}
		}
	}
	// The packager of each packager format: the path draws the packager as a block.
	parent := map[string]string{}
	rows, err = q.Query(ctx, `SELECT d.to_entity::text, d.from_entity::text FROM entity_edge d
		JOIN entity p ON p.id = d.from_entity AND p.kind = 'packager' AND p.removed_at IS NULL
		WHERE d.kind = 'contains' AND d.to_entity = ANY($1::text[]::uuid[])`, list)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f, p string
		if err := rows.Scan(&f, &p); err != nil {
			rows.Close()
			return err
		}
		parent[f] = p
		if !seen[p] {
			seen[p] = true
			list = append(list, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ents := map[string]Member{}
	rows, err = q.Query(ctx, `SELECT e.id::text, e.vdcm_id::text, e.kind, e.native_id, e.name, e.sw_ref, e.protocol, e.attrs
		FROM entity e WHERE e.id = ANY($1::text[]::uuid[])`, list)
	if err != nil {
		return err
	}
	for rows.Next() {
		var kind string
		var m Member
		var attrs []byte
		if err := rows.Scan(&m.ID, &m.VDCMID, &kind, &m.NativeID, &m.Name, &m.SwRef, &m.Protocol, &attrs); err != nil {
			rows.Close()
			return err
		}
		m.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &m.Attrs)
		ents[m.ID] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	holders := map[string][]ServiceRef{}
	rows, err = q.Query(ctx, `SELECT m.entity_id::text, s.id::text, s.name FROM service_member m JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
		WHERE m.entity_id = ANY($1::text[]::uuid[]) ORDER BY s.name, s.id`, list)
	if err != nil {
		return err
	}
	for rows.Next() {
		var eid string
		var r ServiceRef
		if err := rows.Scan(&eid, &r.ID, &r.Name); err != nil {
			rows.Close()
			return err
		}
		holders[eid] = append(holders[eid], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range matches {
		outID := m.Output
		if p := parent[outID]; p != "" && ents[outID].Kind == vdcm.KindPackagerFormat {
			outID = p
		}
		o, okO := ents[outID]
		i, okI := ents[m.Input]
		if !okO || !okI || (ents[m.Output].Kind == vdcm.KindPackagerFormat && outID == m.Output) {
			continue // a packager format without its packager is not drawn
		}
		f := LoopbackFact{Output: o, Input: i, OutputServices: holders[outID], InputServices: holders[i.ID], Address: m.Address}
		for sid, in := range out {
			if memberOf[sid][o.ID] || memberOf[sid][m.Output] || memberOf[sid][i.ID] {
				in.Loopbacks = append(in.Loopbacks, f)
			}
		}
	}
	return nil
}

// addressOwners maps every address of a device that is not removed (its interfaces and its management host) to those devices.
func addressOwners(ctx context.Context, q querier) (map[string][]string, error) {
	rows, err := q.Query(ctx, `SELECT v.id::text, v.mgmt_host, coalesce(i.ip_addresses, '{}')
		FROM vdcm v LEFT JOIN vdcm_interface i ON i.vdcm_id = v.id WHERE v.removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sets := map[string]map[string]bool{}
	for rows.Next() {
		var id, host string
		var addrs []string
		if err := rows.Scan(&id, &host, &addrs); err != nil {
			return nil, err
		}
		for _, a := range correlation.CanonAddrs(append(addrs, host)) {
			if sets[a] == nil {
				sets[a] = map[string]bool{}
			}
			sets[a][id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(sets))
	for a, devs := range sets {
		for d := range devs {
			out[a] = append(out[a], d)
		}
		sort.Strings(out[a])
	}
	return out, nil
}

func loadDevices(ctx context.Context, q querier) ([]Device, error) {
	rows, err := q.Query(ctx, `SELECT v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
		(v.removed_at IS NULL AND v.enabled AND (v.rest_state = 'up' OR v.svc_metrics_state = 'up')),
		coalesce(v.ha_group_id::text, ''), v.ha_role, v.node_active, coalesce(v.ha_info->>'role', '')
		FROM vdcm v ORDER BY v.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Name, &d.Reachable, &d.GroupID, &d.Role, &d.NodeActive, &d.HARole); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// labelOnly reports whether no evidence of the link is a protocol key.
func labelOnly(ex correlation.Explanation) bool {
	if len(ex.Evidence) == 0 {
		return false
	}
	for _, ev := range ex.Evidence {
		if correlation.ProtocolKey(ev.Rule) { // the one list of wire key types
			return false
		}
	}
	return true
}

// linkKey picks the evidence that names the connection: the strongest key
// that is an address, else the strongest of all.
func linkKey(ex correlation.Explanation) string {
	best, bestAny := "", ""
	var bc, bac float64 = -1, -1
	for _, ev := range ex.Evidence {
		if ev.Confidence > bac {
			bac, bestAny = ev.Confidence, ev.Key
		}
		if ev.Rule != "channel_id" && ev.Confidence > bc {
			bc, best = ev.Confidence, ev.Key
		}
	}
	if best != "" {
		return best
	}
	return bestAny
}
