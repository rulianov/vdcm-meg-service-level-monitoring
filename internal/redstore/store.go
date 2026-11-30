// Owner: WP2. The A.5 Go API of docs/REDUNDANCY_REBUILD.md with the deltas of docs/REDUNDANCY_DELTAS.md 2.4 and 2.5.
//
// Package redstore is the PostgreSQL store of the redundancy groups, the conversion from discovery and the fast
// state loop. Only this package writes redundancy_group and redundancy_leg (collision rule 10).
//
// Rules in one place:
//   - A group is identified by redgroup.GroupID(owner entity, level). Its content_hash covers everything the topology
//     consists of (selection, policy, every leg's entity, raw id, sub, role, index, parent, alternate id and name) and
//     nothing else: not active, state, observed_at and not programme.
//   - ReplaceDevice (discovery) is the only writer of structure. ApplyState (fast loop) only updates active, state
//     and observed_at of legs and groups that already exist; it never creates or deletes a row and never repairs a
//     difference, it reports it.
//   - SetProgramme is the only writer of redundancy_leg.programme.
//   - A virtual leg (role "virtual", an alternate with no input) has a NULL entity_id in the table and EntityID "" in Go.
package redstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
)

// Queryer is the part of a pool or transaction the store uses.
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// ErrNoLeg is returned by SetProgramme when the group or position does not exist (for example after a rewrite).
var ErrNoLeg = errors.New("redstore: no such group leg")

// zeroUUID is what the device sends for "no input" (a virtual alternate).
const zeroUUID = "00000000-0000-0000-0000-000000000000"

// Filter selects groups; an empty field is no condition.
type Filter struct{ VDCMIDs, GroupIDs, OwnerEntityIDs, LegEntityIDs []string }

// Load returns the groups, ordered by ID, legs by pos. A virtual leg (role "virtual", NULL entity_id) is returned with
// EntityID == "". LegEntityIDs selects the groups that have a leg on one of the entities; such a group is returned
// whole.
func Load(ctx context.Context, q Queryer, f Filter) ([]redgroup.Group, error) {
	var (
		where []string
		args  []any
	)
	add := func(cond string, v []string) {
		if len(v) == 0 {
			return
		}
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$$", fmt.Sprintf("$%d", len(args))))
	}
	add("g.vdcm_id = ANY($$::uuid[])", f.VDCMIDs)
	add("g.id = ANY($$::text[])", f.GroupIDs)
	add("g.owner_entity = ANY($$::uuid[])", f.OwnerEntityIDs)
	add("EXISTS (SELECT 1 FROM redundancy_leg x WHERE x.group_id = g.id AND x.entity_id = ANY($$::uuid[]))", f.LegEntityIDs)
	sql := `SELECT g.id, g.vdcm_id::text, g.owner_entity::text, g.level, g.selection, g.policy, g.observed_at,
		l.pos, l.entity_id::text, l.raw_id, l.sub, l.role, l.idx, l.parent, l.alternate_id, l.name, l.active, l.state, l.programme
		FROM redundancy_group g LEFT JOIN redundancy_leg l ON l.group_id = g.id`
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, " AND ")
	}
	sql += ` ORDER BY g.id COLLATE "C", l.pos`
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("redstore: load: %w", err)
	}
	defer rows.Close()
	var out []redgroup.Group
	for rows.Next() {
		var (
			g                            redgroup.Group
			level, sel                   string
			policy                       []byte
			pos, idx                     *int32
			ent                          *string
			rawID, sub, role, name, stat *string
			parent, altID                *int32
			active                       *bool
			programme                    *string
		)
		if err := rows.Scan(&g.ID, &g.VDCMID, &g.OwnerEntityID, &level, &sel, &policy, &g.ObservedAt,
			&pos, &ent, &rawID, &sub, &role, &idx, &parent, &altID, &name, &active, &stat, &programme); err != nil {
			return nil, fmt.Errorf("redstore: load: %w", err)
		}
		if n := len(out); n == 0 || out[n-1].ID != g.ID {
			g.Level, g.Selection = redgroup.Level(level), redgroup.Selection(sel)
			if len(policy) > 0 {
				if err := json.Unmarshal(policy, &g.Policy); err != nil {
					return nil, fmt.Errorf("redstore: policy of %s: %w", g.ID, err)
				}
			}
			out = append(out, g)
		}
		if pos == nil {
			continue // a group without legs
		}
		l := redgroup.Leg{Role: redgroup.Role(deref(role)), Index: int(deref32(idx)), RawID: deref(rawID), Sub: deref(sub),
			Name: deref(name), State: deref(stat), Programme: deref(programme), Active: active}
		if ent != nil {
			l.EntityID = *ent
		}
		if parent != nil {
			p := int(*parent)
			l.Parent = &p
		}
		if altID != nil {
			a := int(*altID)
			l.AlternateID = &a
		}
		cur := &out[len(out)-1]
		cur.Legs = append(cur.Legs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("redstore: load: %w", err)
	}
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func deref32(i *int32) int32 {
	if i == nil {
		return 0
	}
	return *i
}

// ContentHash is the hash of everything that makes up a group's topology: owner, level, selection, policy and, per leg,
// entity, raw id, sub, role, index, parent, alternate id and name. active, state, programme and observed_at are not in it.
func ContentHash(g redgroup.Group) string {
	type hleg struct {
		E  string `json:"e"`
		R  string `json:"r"`
		S  string `json:"s"`
		Ro string `json:"ro"`
		I  int    `json:"i"`
		P  int    `json:"p"` // -1 none
		A  int    `json:"a"` // -1 none
		N  string `json:"n"`
	}
	h := struct {
		V    int         `json:"v"`
		O    string      `json:"o"`
		L    string      `json:"l"`
		S    string      `json:"s"`
		Pol  interface{} `json:"pol"`
		Legs []hleg      `json:"legs"`
	}{V: 1, O: g.OwnerEntityID, L: string(g.Level), S: string(g.Selection), Pol: g.Policy}
	for _, l := range g.Legs {
		hl := hleg{E: l.EntityID, R: l.RawID, S: l.Sub, Ro: string(l.Role), I: l.Index, P: -1, A: -1, N: l.Name}
		if l.Parent != nil {
			hl.P = *l.Parent
		}
		if l.AlternateID != nil {
			hl.A = *l.AlternateID
		}
		h.Legs = append(h.Legs, hl)
	}
	b, _ := json.Marshal(h)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// validate checks a group before it is written.
func validate(g redgroup.Group) error {
	if g.OwnerEntityID == "" {
		return fmt.Errorf("group %q has no owner", g.ID)
	}
	if !g.Level.Valid() {
		return fmt.Errorf("group %s: level %q is not stored", g.ID, g.Level)
	}
	if g.Selection != redgroup.SelectionSelect && g.Selection != redgroup.SelectionMerge {
		return fmt.Errorf("group %s: selection %q", g.ID, g.Selection)
	}
	if len(g.Legs) == 0 {
		return fmt.Errorf("group %s has no legs", g.ID)
	}
	for i, l := range g.Legs {
		if l.EntityID == "" && l.Role != redgroup.RoleVirtual {
			return fmt.Errorf("group %s: leg %d (%s) has no entity", g.ID, i, l.Role)
		}
		if l.Parent != nil && (*l.Parent < 0 || *l.Parent >= len(g.Legs) || *l.Parent == i) {
			return fmt.Errorf("group %s: leg %d has parent %d out of range", g.ID, i, *l.Parent)
		}
	}
	return nil
}

// ReplaceDevice makes the stored groups of one device equal to groups, inside the caller's transaction (discovery
// apply). complete=false (inv.GroupsComplete false) keeps every stored group and writes nothing: a failed list never
// deletes. A group whose content_hash is unchanged only gets its legs' active/state and observed_at refreshed.
// It never touches redundancy_leg.programme of an unchanged leg: the programme value is excluded from content_hash
// and has one writer, SetProgramme. When a group's content did change, the programme of every leg that is still the
// same endpoint (entity, raw id, sub) is carried over.
// changed is true when a group was created, rewritten or deleted (not for a flag refresh).
func ReplaceDevice(ctx context.Context, tx pgx.Tx, vdcmID string, groups []redgroup.Group, complete bool, now time.Time) (changed bool, err error) {
	changed, _, err = ReplaceDeviceFlags(ctx, tx, vdcmID, groups, complete, now)
	return changed, err
}

// ReplaceDeviceFlags is ReplaceDevice that also counts the legs of unchanged groups whose active flag or state the
// refresh changed (flags): the carrying leg moved, which is no structural change but changes the path.
func ReplaceDeviceFlags(ctx context.Context, tx pgx.Tx, vdcmID string, groups []redgroup.Group, complete bool, now time.Time) (changed bool, flags int, err error) {
	if !complete {
		return false, 0, nil
	}
	want := make(map[string]redgroup.Group, len(groups))
	order := make([]string, 0, len(groups))
	for _, g := range groups {
		g.ID = redgroup.GroupID(g.OwnerEntityID, g.Level)
		g.VDCMID = vdcmID
		if err := validate(g); err != nil {
			return false, 0, fmt.Errorf("redstore: %w", err)
		}
		if _, dup := want[g.ID]; dup {
			continue // first one wins; the adapter never emits two for one owner and level
		}
		want[g.ID] = g
		order = append(order, g.ID)
	}
	sort.Strings(order)

	have := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT id, content_hash FROM redundancy_group WHERE vdcm_id = $1::uuid`, vdcmID)
	if err != nil {
		return false, 0, fmt.Errorf("redstore: read groups: %w", err)
	}
	for rows.Next() {
		var id, h string
		if err := rows.Scan(&id, &h); err != nil {
			rows.Close()
			return false, 0, fmt.Errorf("redstore: read groups: %w", err)
		}
		have[id] = h
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, 0, fmt.Errorf("redstore: read groups: %w", err)
	}

	// Deletions first: a group whose owner moved cannot clash with a new one (ids are owner-based), but a stale row
	// must go before a unique (owner, level) is reused.
	var drop []string
	for id := range have {
		if _, ok := want[id]; !ok {
			drop = append(drop, id)
		}
	}
	sort.Strings(drop)
	if len(drop) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM redundancy_group WHERE id = ANY($1::text[])`, drop); err != nil {
			return false, 0, fmt.Errorf("redstore: delete groups: %w", err)
		}
		changed = true
	}

	var refreshIDs []string
	for _, id := range order {
		g := want[id]
		hash := ContentHash(g)
		h, exists := have[id]
		switch {
		case exists && h == hash:
			refreshIDs = append(refreshIDs, id)
		case exists:
			if err := rewriteGroup(ctx, tx, g, hash, now); err != nil {
				return false, 0, err
			}
			changed = true
		default:
			if err := insertGroup(ctx, tx, g, hash, now); err != nil {
				return false, 0, err
			}
			changed = true
		}
	}
	for _, id := range refreshIDs {
		n, err := refreshFlags(ctx, tx, want[id], now)
		if err != nil {
			return false, 0, err
		}
		flags += n
	}
	return changed, flags, nil
}

func policyJSON(p redgroup.Policy) []byte {
	b, err := json.Marshal(p)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}

func insertGroup(ctx context.Context, tx pgx.Tx, g redgroup.Group, hash string, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection, policy, observed_at, content_hash)
		VALUES ($1,$2::uuid,$3::uuid,$4,$5,$6::jsonb,$7,$8)`,
		g.ID, g.VDCMID, g.OwnerEntityID, string(g.Level), string(g.Selection), policyJSON(g.Policy), now, hash); err != nil {
		return fmt.Errorf("redstore: insert group %s: %w", g.ID, err)
	}
	return insertLegs(ctx, tx, g, nil)
}

func legIdentity(l redgroup.Leg) string { return l.EntityID + "|" + l.RawID + "|" + l.Sub }

func rewriteGroup(ctx context.Context, tx pgx.Tx, g redgroup.Group, hash string, now time.Time) error {
	prog := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT COALESCE(entity_id::text,''), raw_id, sub, programme FROM redundancy_leg WHERE group_id = $1 AND programme <> ''`, g.ID)
	if err != nil {
		return fmt.Errorf("redstore: read programmes of %s: %w", g.ID, err)
	}
	for rows.Next() {
		var l redgroup.Leg
		var p string
		if err := rows.Scan(&l.EntityID, &l.RawID, &l.Sub, &p); err != nil {
			rows.Close()
			return fmt.Errorf("redstore: read programmes of %s: %w", g.ID, err)
		}
		prog[legIdentity(l)] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("redstore: read programmes of %s: %w", g.ID, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE redundancy_group SET selection=$2, policy=$3::jsonb, observed_at=$4, content_hash=$5 WHERE id=$1`,
		g.ID, string(g.Selection), policyJSON(g.Policy), now, hash); err != nil {
		return fmt.Errorf("redstore: update group %s: %w", g.ID, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM redundancy_leg WHERE group_id = $1`, g.ID); err != nil {
		return fmt.Errorf("redstore: delete legs of %s: %w", g.ID, err)
	}
	return insertLegs(ctx, tx, g, prog)
}

// insertLegs writes every leg of g in one statement. programmes carries over verdicts by leg identity; the programme
// of a leg in g itself is ignored (SetProgramme is its only writer).
func insertLegs(ctx context.Context, tx pgx.Tx, g redgroup.Group, programmes map[string]string) error {
	n := len(g.Legs)
	pos, idx := make([]int32, n), make([]int32, n)
	ent, raw, sub, role, name, state, prog := make([]*string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	parent, alt := make([]*int32, n), make([]*int32, n)
	active := make([]*bool, n)
	for i, l := range g.Legs {
		pos[i], idx[i] = int32(i), int32(l.Index)
		if l.EntityID != "" {
			e := l.EntityID
			ent[i] = &e
		}
		raw[i], sub[i], role[i], name[i], state[i] = l.RawID, l.Sub, string(l.Role), l.Name, l.State
		if l.Parent != nil {
			p := int32(*l.Parent)
			parent[i] = &p
		}
		if l.AlternateID != nil {
			a := int32(*l.AlternateID)
			alt[i] = &a
		}
		active[i] = l.Active
		prog[i] = programmes[legIdentity(l)]
	}
	if _, err := tx.Exec(ctx, `INSERT INTO redundancy_leg (group_id, pos, entity_id, raw_id, sub, role, idx, parent, alternate_id, name, active, state, programme)
		SELECT $1, v.pos, v.ent::uuid, v.raw, v.sub, v.role, v.idx, v.parent, v.alt, v.name, v.active, v.state, v.prog
		FROM unnest($2::int[], $3::text[], $4::text[], $5::text[], $6::text[], $7::int[], $8::int[], $9::int[], $10::text[], $11::boolean[], $12::text[], $13::text[])
		  AS v(pos, ent, raw, sub, role, idx, parent, alt, name, active, state, prog)`,
		g.ID, pos, ent, raw, sub, role, idx, parent, alt, name, active, state, prog); err != nil {
		return fmt.Errorf("redstore: insert legs of %s: %w", g.ID, err)
	}
	return nil
}

// refreshFlags updates active, state and observed_at of an unchanged group; it never moves observed_at backwards. It
// returns how many legs changed.
func refreshFlags(ctx context.Context, q Queryer, g redgroup.Group, now time.Time) (int, error) {
	tag, err := q.Exec(ctx, `UPDATE redundancy_group SET observed_at = $2 WHERE id = $1 AND observed_at <= $2`, g.ID, now)
	if err != nil {
		return 0, fmt.Errorf("redstore: refresh group %s: %w", g.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return 0, nil // a newer reading is already stored
	}
	n := len(g.Legs)
	gid, pos, state, active := make([]string, n), make([]int32, n), make([]string, n), make([]*bool, n)
	for i, l := range g.Legs {
		gid[i], pos[i], state[i], active[i] = g.ID, int32(i), l.State, l.Active
	}
	return writeFlags(ctx, q, gid, pos, active, state)
}

// writeFlags updates only the legs whose active or state differ, so that a steady state writes no tuples. It returns
// how many legs it changed.
func writeFlags(ctx context.Context, q Queryer, gid []string, pos []int32, active []*bool, state []string) (int, error) {
	if len(gid) == 0 {
		return 0, nil
	}
	tag, err := q.Exec(ctx, `UPDATE redundancy_leg l SET active = v.active, state = v.state
		FROM unnest($1::text[], $2::int[], $3::boolean[], $4::text[]) AS v(gid, pos, active, state)
		WHERE l.group_id = v.gid AND l.pos = v.pos AND (l.active IS DISTINCT FROM v.active OR l.state IS DISTINCT FROM v.state)`,
		gid, pos, active, state)
	if err != nil {
		return 0, fmt.Errorf("redstore: write flags: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// FromInventory converts C1 groups to stored ones. ids maps a device Ref to the entity uuid (the map apply.go
// already has). A group whose owner, or any leg other than a merge/url leg and a virtual leg, has no id is skipped; the
// count is returned. A virtual leg (Role redgroup.RoleVirtual, zero Entity) is accepted without an id and gets
// EntityID "". A merge or url leg (Sub set) is a socket or URL of the owner: when its Entity is zero or unknown it points
// at the owner's entity. A group with an invalid level or selection, no legs, or a second group for the same owner and
// level is skipped too. The result is ordered by ID.
func FromInventory(vdcmID string, groups []vdcm.Group, ids map[vdcm.Ref]string, now time.Time) (out []redgroup.Group, skipped int) {
	seen := map[string]bool{}
	for _, g := range groups {
		owner, ok := ids[g.Owner]
		if !ok || owner == "" || !g.Level.Valid() || len(g.Legs) == 0 ||
			(g.Selection != redgroup.SelectionSelect && g.Selection != redgroup.SelectionMerge) {
			skipped++
			continue
		}
		sg := redgroup.Group{ID: redgroup.GroupID(owner, g.Level), VDCMID: vdcmID, OwnerEntityID: owner,
			Level: g.Level, Selection: g.Selection, Policy: copyPolicy(g.Policy), ObservedAt: now}
		if seen[sg.ID] {
			skipped++
			continue
		}
		ok = true
		for i, l := range g.Legs {
			leg := redgroup.Leg{RawID: l.RawID, Sub: l.Sub, Role: l.Role, Index: l.Index, Name: l.Name, State: l.State}
			if l.Active != nil {
				a := *l.Active
				leg.Active = &a
			}
			if l.Parent >= 0 && l.Parent < len(g.Legs) && l.Parent != i {
				p := l.Parent
				leg.Parent = &p
			}
			if l.AlternateID >= 0 {
				a := l.AlternateID
				leg.AlternateID = &a
			}
			switch {
			case l.Role == redgroup.RoleVirtual:
				// no entity
			case l.Entity != (vdcm.Ref{}) && ids[l.Entity] != "":
				leg.EntityID = ids[l.Entity]
			case l.Sub != "":
				leg.EntityID = owner
			default:
				ok = false
			}
			if !ok {
				break
			}
			sg.Legs = append(sg.Legs, leg)
		}
		if !ok {
			skipped++
			continue
		}
		seen[sg.ID] = true
		out = append(out, sg)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, skipped
}

func copyPolicy(p redgroup.Policy) redgroup.Policy {
	if p.DelayMainToBackupS != nil {
		v := *p.DelayMainToBackupS
		p.DelayMainToBackupS = &v
	}
	if p.DelayBackupToMainS != nil {
		v := *p.DelayBackupToMainS
		p.DelayBackupToMainS = &v
	}
	return p
}

// DropForEntities deletes every stored group that is owned by one of the entities or has a leg on one of them. Discovery
// calls it for the entities it has just marked removed, so that no group keeps a leg on an entity that is gone (a deleted
// leg row would leave a hole in the positions). It returns the number of groups deleted.
func DropForEntities(ctx context.Context, q Queryer, entityIDs []string) (int, error) {
	if len(entityIDs) == 0 {
		return 0, nil
	}
	tag, err := q.Exec(ctx, `DELETE FROM redundancy_group g WHERE g.owner_entity = ANY($1::uuid[])
		OR EXISTS (SELECT 1 FROM redundancy_leg l WHERE l.group_id = g.id AND l.entity_id = ANY($1::uuid[]))`, entityIDs)
	if err != nil {
		return 0, fmt.Errorf("redstore: drop groups of removed entities: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// StateResult is the outcome of ApplyState.
type StateResult struct {
	Updated    int      // groups whose legs and observed_at were refreshed
	Changed    int      // legs whose active flag or state differs from what was stored (the carrying leg moved)
	Mismatched []string // group IDs whose structure differs from the stored one: the caller triggers a discovery
}

// legKey is how a device leg is matched to a stored leg: (RawID, class(Role), parent RawID). class(main) ==
// class(alternate). A virtual leg has no usable RawID, so its alternate id is part of its key.
type legKey struct {
	raw, class, parent string
	alt                int
}

func roleClass(r redgroup.Role) string {
	if r == redgroup.RoleMain || r == redgroup.RoleAlternate {
		return "root"
	}
	return string(r)
}

func normRaw(s string) string {
	if s == zeroUUID {
		return ""
	}
	return s
}

// stateKeys are the keys of the legs of a device group, in position order.
func stateKeys(g vdcm.Group) []legKey {
	keys := make([]legKey, len(g.Legs))
	for i, l := range g.Legs {
		k := legKey{raw: normRaw(l.RawID), class: roleClass(l.Role), alt: -1}
		if l.Parent >= 0 && l.Parent < len(g.Legs) {
			k.parent = normRaw(g.Legs[l.Parent].RawID)
		}
		if l.Role == redgroup.RoleVirtual {
			k.alt = l.AlternateID
		}
		keys[i] = k
	}
	return keys
}

type storedState struct {
	id     string
	legs   int
	legPos map[legKey][]int // key -> positions, in order
}

// ApplyState writes the active flags and observed_at read by the fast loop. groups come from vdcm.RedundancyState
// (Entity zero, RawID set). Groups are matched by (owner native id, level); legs by (RawID, class(Role), parent RawID)
// where class(main)==class(alternate); a differing leg set is a mismatch. A group missing from groups is untouched.
// A group in groups that is not stored is a mismatch too. It never creates or deletes a row and never repairs one.
//
// complete does not change what is written: each of the device's three lists yields its own groups and a list that
// failed yields none, so the groups present are exact. A stored group absent from groups is neither updated nor
// reported (the discovery that follows its removal on the device deletes it); reporting it would turn any difference
// between the two builders into a discovery at every tick.
func ApplyState(ctx context.Context, q Queryer, vdcmID string, groups []vdcm.Group, complete bool, now time.Time) (StateResult, error) {
	_ = complete
	var res StateResult
	if len(groups) == 0 {
		return res, nil
	}
	levels := map[string]bool{}
	for _, g := range groups {
		levels[string(g.Level)] = true
	}
	lv := make([]string, 0, len(levels))
	for l := range levels {
		lv = append(lv, l)
	}
	sort.Strings(lv)

	// Stored groups of this device at those levels, keyed by (owner native id, level).
	stored := map[string]*storedState{}
	rows, err := q.Query(ctx, `SELECT g.id, e.native_id, g.level, l.pos, l.raw_id, l.role, l.alternate_id,
			(SELECT p.raw_id FROM redundancy_leg p WHERE p.group_id = l.group_id AND p.pos = l.parent)
		FROM redundancy_group g JOIN entity e ON e.id = g.owner_entity
		LEFT JOIN redundancy_leg l ON l.group_id = g.id
		WHERE g.vdcm_id = $1::uuid AND g.level = ANY($2::text[])
		ORDER BY g.id COLLATE "C", l.pos`, vdcmID, lv)
	if err != nil {
		return res, fmt.Errorf("redstore: read groups for state: %w", err)
	}
	for rows.Next() {
		var id, native, level string
		var pos, alt *int32
		var raw, role, parentRaw *string
		if err := rows.Scan(&id, &native, &level, &pos, &raw, &role, &alt, &parentRaw); err != nil {
			rows.Close()
			return res, fmt.Errorf("redstore: read groups for state: %w", err)
		}
		k := native + "\x00" + level
		s := stored[k]
		if s == nil {
			s = &storedState{id: id, legPos: map[legKey][]int{}}
			stored[k] = s
		}
		if pos == nil {
			continue
		}
		lk := legKey{raw: normRaw(deref(raw)), class: roleClass(redgroup.Role(deref(role))), parent: normRaw(deref(parentRaw)), alt: -1}
		if redgroup.Role(deref(role)) == redgroup.RoleVirtual && alt != nil {
			lk.alt = int(*alt)
		}
		s.legPos[lk] = append(s.legPos[lk], int(*pos))
		s.legs++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("redstore: read groups for state: %w", err)
	}

	var (
		gids     []string // legs to write
		poss     []int32
		actives  []*bool
		states   []string
		refresh  []string // groups to stamp
		unstored []vdcm.Group
		mism     = map[string]bool{}
	)
	for _, g := range groups {
		s := stored[g.Owner.NativeID+"\x00"+string(g.Level)]
		if s == nil {
			unstored = append(unstored, g)
			continue
		}
		pos, ok := matchLegs(s, g)
		if !ok {
			mism[s.id] = true
			continue
		}
		refresh = append(refresh, s.id)
		for i, l := range g.Legs {
			var a *bool
			if l.Active != nil {
				v := *l.Active
				a = &v
			}
			gids, poss, actives, states = append(gids, s.id), append(poss, int32(pos[i])), append(actives, a), append(states, l.State)
		}
	}

	if len(unstored) > 0 {
		if err := reportUnstored(ctx, q, vdcmID, unstored, mism); err != nil {
			return res, err
		}
	}

	if len(refresh) > 0 {
		// Stamp the groups first; a group already stamped with a newer time keeps its newer flags.
		fresh := map[string]bool{}
		rows, err := q.Query(ctx, `UPDATE redundancy_group SET observed_at = $2 WHERE id = ANY($1::text[]) AND observed_at <= $2 RETURNING id`, refresh, now)
		if err != nil {
			return res, fmt.Errorf("redstore: stamp groups: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return res, fmt.Errorf("redstore: stamp groups: %w", err)
			}
			fresh[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return res, fmt.Errorf("redstore: stamp groups: %w", err)
		}
		var fg []string
		var fp []int32
		var fa []*bool
		var fs []string
		for i := range gids {
			if fresh[gids[i]] {
				fg, fp, fa, fs = append(fg, gids[i]), append(fp, poss[i]), append(fa, actives[i]), append(fs, states[i])
			}
		}
		n, err := writeFlags(ctx, q, fg, fp, fa, fs)
		if err != nil {
			return res, err
		}
		res.Updated, res.Changed = len(fresh), n
	}
	for id := range mism {
		res.Mismatched = append(res.Mismatched, id)
	}
	sort.Strings(res.Mismatched)
	return res, nil
}

// matchLegs maps the legs of a device group to stored positions. ok is false when the two leg sets differ.
func matchLegs(s *storedState, g vdcm.Group) (pos []int, ok bool) {
	if len(g.Legs) != s.legs {
		return nil, false
	}
	used := map[legKey]int{}
	pos = make([]int, len(g.Legs))
	for i, k := range stateKeys(g) {
		ps := s.legPos[k]
		n := used[k]
		if n >= len(ps) {
			return nil, false
		}
		pos[i] = ps[n]
		used[k] = n + 1
	}
	return pos, true
}

// reportUnstored marks the device groups that have no stored group. The id is the stored form when the owner entity is
// known, so the caller can log it; otherwise "<kind>/<native id>:<level>".
func reportUnstored(ctx context.Context, q Queryer, vdcmID string, groups []vdcm.Group, into map[string]bool) error {
	natives := make([]string, 0, len(groups))
	for _, g := range groups {
		natives = append(natives, g.Owner.NativeID)
	}
	rows, err := q.Query(ctx, `SELECT kind, native_id, id::text FROM entity WHERE vdcm_id = $1::uuid AND removed_at IS NULL AND native_id = ANY($2::text[])`, vdcmID, natives)
	if err != nil {
		return fmt.Errorf("redstore: find owners: %w", err)
	}
	byRef := map[vdcm.Ref]string{}
	for rows.Next() {
		var kind, native, id string
		if err := rows.Scan(&kind, &native, &id); err != nil {
			rows.Close()
			return fmt.Errorf("redstore: find owners: %w", err)
		}
		byRef[vdcm.Ref{Kind: vdcm.Kind(kind), NativeID: native}] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("redstore: find owners: %w", err)
	}
	for _, g := range groups {
		if id, ok := byRef[g.Owner]; ok {
			into[redgroup.GroupID(id, g.Level)] = true
		} else {
			into[g.Owner.String()+":"+string(g.Level)] = true
		}
	}
	return nil
}

// WriteShadow stores shadow records (table redundancy_shadow) in one statement. A zero RunAt is the database time.
func WriteShadow(ctx context.Context, q Queryer, recs []redgroup.ShadowRecord) error {
	if len(recs) == 0 {
		return nil
	}
	n := len(recs)
	runAt, svc := make([]*time.Time, n), make([]*string, n)
	scope, subject, change, detail := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, r := range recs {
		if !r.RunAt.IsZero() {
			t := r.RunAt
			runAt[i] = &t
		}
		if r.ServiceID != "" {
			s := r.ServiceID
			svc[i] = &s
		}
		scope[i], subject[i], change[i] = r.Scope, r.Subject, r.Change
		d := r.Detail
		if d == nil {
			d = map[string]any{}
		}
		b, err := json.Marshal(d)
		if err != nil {
			return fmt.Errorf("redstore: shadow detail of %s: %w", r.Subject, err)
		}
		detail[i] = string(b)
	}
	if _, err := q.Exec(ctx, `INSERT INTO redundancy_shadow (run_at, scope, service_id, subject, change, detail)
		SELECT COALESCE(v.run_at, now()), v.scope, v.svc::uuid, v.subject, v.change, v.detail::jsonb
		FROM unnest($1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[]) AS v(run_at, scope, svc, subject, change, detail)`,
		runAt, scope, svc, subject, change, detail); err != nil {
		return fmt.Errorf("redstore: write shadow: %w", err)
	}
	return nil
}

// PruneShadow deletes shadow records older than olderThan (by the database clock) and returns how many.
func PruneShadow(ctx context.Context, q Queryer, olderThan time.Duration) (int, error) {
	tag, err := q.Exec(ctx, `DELETE FROM redundancy_shadow WHERE run_at < now() - ($1::bigint * interval '1 microsecond')`, olderThan.Microseconds())
	if err != nil {
		return 0, fmt.Errorf("redstore: prune shadow: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// SetProgramme records the programme verdict of one leg ("same", "other" or ""); it is the only writer of redundancy_leg.programme.
// It returns ErrNoLeg when the group or position does not exist.
func SetProgramme(ctx context.Context, q Queryer, groupID string, pos int, programme string) error {
	switch programme {
	case "", "same", "other":
	default:
		return fmt.Errorf("redstore: programme %q is not '', 'same' or 'other'", programme)
	}
	tag, err := q.Exec(ctx, `UPDATE redundancy_leg SET programme = $3 WHERE group_id = $1 AND pos = $2 AND programme <> $3`, groupID, pos, programme)
	if err != nil {
		return fmt.Errorf("redstore: set programme: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Unchanged is fine; a missing leg is not.
		var one int
		if err := q.QueryRow(ctx, `SELECT 1 FROM redundancy_leg WHERE group_id = $1 AND pos = $2`, groupID, pos).Scan(&one); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNoLeg
			}
			return fmt.Errorf("redstore: set programme: %w", err)
		}
	}
	return nil
}
