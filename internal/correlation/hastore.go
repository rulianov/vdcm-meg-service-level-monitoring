package correlation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Errors of the HA group store.
var (
	ErrNoGroup     = errors.New("no such HA group")
	ErrNoVDCM      = errors.New("no such device")
	ErrNameTaken   = errors.New("an HA group with this name exists")
	ErrMemberTaken = errors.New("a device is already in another HA group")
	ErrInvalid     = errors.New("invalid HA group")
)

// HAStore reads and writes ha_group and the membership columns of vdcm.
type HAStore struct{ Pool *pgxpool.Pool }

// MemberSpec is a member in a create or update request.
type MemberSpec struct {
	VDCMID string `json:"vdcmId"`
	Role   string `json:"role"`
}

// GroupSpec is a group in a create or update request.
type GroupSpec struct {
	Name string
	Type string
	// Mode is the operating mode of a pair; empty means active_standby.
	Mode    string
	Members []MemberSpec
	// Detected marks a group that was created by confirming a detection; an edit of the group by an operator clears
	// it again.
	Detected bool
}

const groupMembersSQL = `
SELECT v.ha_group_id::text, v.id::text, v.name, v.ha_role, v.node_active,
       (v.rest_state = 'up' OR v.svc_metrics_state = 'up'), coalesce(v.ha_info->>'role', '')
FROM vdcm v WHERE v.removed_at IS NULL AND v.ha_group_id IS NOT NULL ORDER BY v.name, v.id`

// List returns the groups with their members and derived state.
func (s *HAStore) List(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, id string) ([]HAGroupState, error) {
	rows, err := q.Query(ctx, `SELECT id::text, name, type, mode, detected FROM ha_group WHERE ($1 = '' OR id::text = $1) ORDER BY name, id`, id)
	if err != nil {
		return nil, err
	}
	var groups []HAGroupState
	idx := map[string]int{}
	for rows.Next() {
		var g HAGroupState
		if err := rows.Scan(&g.ID, &g.Name, &g.Type, &g.Mode, &g.Detected); err != nil {
			rows.Close()
			return nil, err
		}
		g.Members = []HAMember{}
		idx[g.ID] = len(groups)
		groups = append(groups, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	mrows, err := q.Query(ctx, groupMembersSQL)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid string
		var m HAMember
		if err := mrows.Scan(&gid, &m.VDCMID, &m.Name, &m.Role, &m.Active, &m.Reachable, &m.DeviceRole); err != nil {
			return nil, err
		}
		if i, ok := idx[gid]; ok {
			groups[i].Members = append(groups[i].Members, m)
		}
	}
	if err := mrows.Err(); err != nil {
		return nil, err
	}
	var devs []HADevice
	if len(groups) > 0 {
		if devs, err = loadHADevices(ctx, q); err != nil {
			return nil, err
		}
	}
	for i := range groups {
		groups[i] = Summarise(groups[i])
		groups[i].Warnings = GroupWarnings(groups[i], devs)
	}
	return groups, nil
}

func validate(spec GroupSpec) error {
	if strings.TrimSpace(spec.Name) == "" || len(spec.Name) > 120 {
		return fmt.Errorf("%w: name is required, at most 120 characters", ErrInvalid)
	}
	if spec.Mode != "" && !ValidMode(spec.Mode) {
		return fmt.Errorf("%w: mode must be active_standby or active_active", ErrInvalid)
	}
	if spec.Mode == HAModeActiveActive && spec.Type != HAPair {
		return fmt.Errorf("%w: only a pair (1:1) can be active_active; a pool is always active_standby", ErrInvalid)
	}
	roles := map[string]string{}
	for _, m := range spec.Members {
		if _, dup := roles[m.VDCMID]; dup {
			return fmt.Errorf("%w: device %s is listed twice", ErrInvalid, m.VDCMID)
		}
		roles[m.VDCMID] = m.Role
	}
	if err := ValidateGroup(spec.Type, roles); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// Create stores a group and puts the vDCMs in it, through the membership writer (ApplyMembershipTx): a device that
// is in another group is refused (ErrMemberTaken), a device that only declared a role takes the role given here.
func (s *HAStore) Create(ctx context.Context, spec GroupSpec) (string, error) {
	if err := validate(spec); err != nil {
		return "", err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := LockHAGroups(ctx, tx); err != nil {
		return "", err
	}
	var id string
	if spec.Mode == "" {
		spec.Mode = HAModeActiveStandby
	}
	if err := tx.QueryRow(ctx, `INSERT INTO ha_group (name, type, mode, detected) VALUES ($1,$2,$3,$4) RETURNING id::text`, strings.TrimSpace(spec.Name), spec.Type, spec.Mode, spec.Detected).Scan(&id); err != nil {
		if isUnique(err) {
			return "", ErrNameTaken
		}
		return "", err
	}
	changes := make([]MembershipChange, 0, len(spec.Members))
	for _, m := range spec.Members {
		changes = append(changes, MembershipChange{VDCMID: m.VDCMID, Group: id, Role: m.Role, NoMove: true})
	}
	if _, err := ApplyMembershipTx(ctx, tx, changes); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// Update renames a group and replaces its members; nil name, type, mode or members leave them alone. Only a pair
// can be active_active: a request that asks for it on a pool is refused, and one that turns a pair into a pool
// without naming a mode resets it to active_standby.
func (s *HAStore) Update(ctx context.Context, id string, name *string, typ *string, mode *string, members *[]MemberSpec) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := LockHAGroups(ctx, tx); err != nil {
		return err
	}
	var cur GroupSpec
	if err := tx.QueryRow(ctx, `SELECT name, type, mode FROM ha_group WHERE id::text=$1`, id).Scan(&cur.Name, &cur.Type, &cur.Mode); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoGroup
		}
		return err
	}
	if name != nil {
		cur.Name = *name
	}
	if typ != nil {
		cur.Type = *typ
		if cur.Type == HAPool && mode == nil {
			cur.Mode = HAModeActiveStandby // a pool has no active/active mode: moving a pair to a pool resets it
		}
	}
	if mode != nil {
		if !ValidMode(*mode) {
			return fmt.Errorf("%w: mode must be active_standby or active_active", ErrInvalid)
		}
		cur.Mode = *mode
	}
	var stored []string // the members now, by id
	rows, err := tx.Query(ctx, `SELECT id::text, ha_role FROM vdcm WHERE ha_group_id::text=$1 AND removed_at IS NULL ORDER BY id`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var m MemberSpec
		if err := rows.Scan(&m.VDCMID, &m.Role); err != nil {
			rows.Close()
			return err
		}
		stored = append(stored, m.VDCMID)
		if members == nil {
			cur.Members = append(cur.Members, m)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if members != nil {
		cur.Members = *members
	}
	if err := validate(cur); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE ha_group SET name=$2, type=$3, mode=$4, detected=false WHERE id::text=$1`, id, strings.TrimSpace(cur.Name), cur.Type, cur.Mode); err != nil {
		if isUnique(err) {
			return ErrNameTaken
		}
		return err
	}
	if members != nil {
		// The list is the new membership: the listed devices are in (with the role given), the others leave. The group
		// row stays, so its id (and with it the service identities that depend on it) does not change.
		want := map[string]bool{}
		var changes []MembershipChange
		for _, m := range *members {
			want[m.VDCMID] = true
			changes = append(changes, MembershipChange{VDCMID: m.VDCMID, Group: id, Role: m.Role, NoMove: true})
		}
		for _, v := range stored {
			if !want[v] {
				changes = append(changes, MembershipChange{VDCMID: v, Leave: true})
			}
		}
		if _, err := ApplyMembershipTx(ctx, tx, changes); err != nil {
			return err
		}
		// Devices that were removed while they held a place in the group (older data) are cleaned up with it.
		if _, err := tx.Exec(ctx, `UPDATE vdcm SET ha_group_id=NULL, ha_role='standalone' WHERE ha_group_id::text=$1 AND removed_at IS NOT NULL`, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Delete removes a group. Its members become standalone (group NULL and role standalone, ClearGroupTx), and nothing
// else: this is the one meaning of "the group went away". The caller audits it with the members it read before.
func (s *HAStore) Delete(ctx context.Context, id string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := LockHAGroups(ctx, tx); err != nil {
		return err
	}
	if _, err := ClearGroupTx(ctx, tx, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM ha_group WHERE id::text=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoGroup
	}
	return tx.Commit(ctx)
}

// Suggestions proposes groups from the devices' redundancy configuration and the declared roles (overlapping outputs
// are evidence only), without the ones an engineer dismissed.
func (s *HAStore) Suggestions(ctx context.Context) ([]HASuggestion, error) {
	all, err := s.AllSuggestions(ctx)
	if err != nil {
		return nil, err
	}
	dismissed, err := s.dismissedIDs(ctx)
	if err != nil {
		return nil, err
	}
	return DropDismissed(all, dismissed), nil
}

// AllSuggestions is Suggestions including the dismissed ones (the dismiss call looks the suggestion up here).
func (s *HAStore) AllSuggestions(ctx context.Context) ([]HASuggestion, error) {
	devs, outKeys, err := s.loadForSuggestions(ctx)
	if err != nil {
		return nil, err
	}
	return Suggest(devs, outKeys), nil
}

// Peers returns the redundancy partners of a device (PeersOf).
func (s *HAStore) Peers(ctx context.Context, id string) ([]string, error) {
	devs, err := s.loadDevices(ctx)
	if err != nil {
		return nil, err
	}
	return PeersOf(devs, id), nil
}

func (s *HAStore) loadDevices(ctx context.Context) ([]HADevice, error) {
	return loadHADevices(ctx, s.Pool)
}

func loadHADevices(ctx context.Context, q haQuerier) ([]HADevice, error) {
	rows, err := q.Query(ctx, `SELECT v.id::text, v.name, coalesce(v.ha_group_id::text,''), v.ha_role, v.ha_info, v.node_active, v.mgmt_host,
		(v.rest_state = 'up' OR v.svc_metrics_state = 'up'),
		coalesce((SELECT array_agg(a) FROM vdcm_interface i, unnest(i.ip_addresses) a WHERE i.vdcm_id=v.id), '{}')
		FROM vdcm v WHERE v.removed_at IS NULL ORDER BY v.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var devs []HADevice
	for rows.Next() {
		var d HADevice
		var info []byte
		var host string
		var addrs []string
		if err := rows.Scan(&d.ID, &d.Name, &d.HAGroup, &d.Role, &info, &d.Active, &host, &d.Reachable, &addrs); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(info, &d.Info)
		d.Addrs = canonAddrs(append(addrs, host))
		devs = append(devs, d)
	}
	return devs, rows.Err()
}

func (s *HAStore) loadForSuggestions(ctx context.Context) ([]HADevice, map[string]map[string]bool, error) {
	devs, err := s.loadDevices(ctx)
	if err != nil {
		return nil, nil, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rules, err := loadRules(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	krows, err := tx.Query(ctx, `SELECT e.id::text, e.vdcm_id::text, e.kind, e.name, e.attrs, k.key_type, k.key_value, k.direction, k.attrs
		FROM entity e JOIN vdcm v ON v.id=e.vdcm_id JOIN correlation_key k ON k.entity_id=e.id
		WHERE e.removed_at IS NULL AND v.removed_at IS NULL AND e.kind IN ('output_ts','output_ltts','packager') AND k.direction='out'
		ORDER BY e.id`)
	if err != nil {
		return nil, nil, err
	}
	defer krows.Close()
	byID := map[string]*Entity{}
	var ents []*Entity
	for krows.Next() {
		var id, vid, kind, name string
		var eattrs, kattrs []byte
		var k Key
		if err := krows.Scan(&id, &vid, &kind, &name, &eattrs, &k.Type, &k.Value, &k.Direction, &kattrs); err != nil {
			return nil, nil, err
		}
		e := byID[id]
		if e == nil {
			e = &Entity{ID: id, VDCMID: vid, Kind: vdcm.Kind(kind), Name: name}
			_ = json.Unmarshal(eattrs, &e.Attrs)
			byID[id] = e
			ents = append(ents, e)
		}
		_ = json.Unmarshal(kattrs, &k.Attrs)
		if !k.Derived() {
			e.Keys = append(e.Keys, k)
		}
	}
	if err := krows.Err(); err != nil {
		return nil, nil, err
	}
	flat := make([]Entity, len(ents))
	for i, e := range ents {
		flat[i] = *e
	}
	return devs, OutputKeys(flat, NewRuleSet(rules)), nil
}
