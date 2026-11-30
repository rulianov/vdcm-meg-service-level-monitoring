package correlation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The single writer of HA membership (docs/DESIGN_HA_SINGLE_PLACE.md, option B+).
//
// A device's place in an HA group is two columns of its row: vdcm.ha_group_id and vdcm.ha_role. They are one fact, so
// exactly one function writes them: ApplyMembershipTx. Every writer goes through it, inside its own transaction:
// the groups API (HAStore.Create, Update), POST and PATCH /vdcms, the Excel import and the removal of a device. The
// function judges the group as it will be after the change (ValidateGroup on every group the change touches, with
// the roles of all members merged), writes both columns together, and gives "leave the group" and "group deleted"
// one meaning: group NULL and role standalone.
//
// ResolveMembership is the pure half: it decides what the rows become and what is wrong, from a snapshot (HAState).
// The registry calls it too, before a write (to answer 422 with the group's own message) and in the dry run of an
// import (whole-group validation across all rows), so a request is judged the same way at every stage.

// HAGroupRef is a group in an HAState.
type HAGroupRef struct{ ID, Name, Type string }

// HAMemberRef is a device in an HAState: its group ("" when none) and its role.
type HAMemberRef struct{ ID, Name, Group, Role string }

// HAState is the part of the registry the membership rules need: every group, and every device that is in a group
// or declares a role (plus the devices a caller adds, for example the device being created). Removed devices are
// not in it.
type HAState struct {
	Groups  map[string]HAGroupRef
	Devices map[string]HAMemberRef
}

// MembershipChange asks for one device's place to change.
type MembershipChange struct {
	VDCMID string
	// Group is the group to join; "" when the request names none.
	Group string
	// Leave takes the device out of its group. It cannot be combined with Group.
	Leave bool
	// Role is the slot asked for; "" when the request names none:
	//   with Group      the free slot of a pair (the missing main or backup), member in a pool, or the role the device
	//                   has already when that fits;
	//   with Leave      standalone;
	//   with neither    nothing (the change is ignored).
	// "standalone" means leave the group. Without a group, any other role is a declaration: the device is main or
	// backup of an implicit pair that no group confirms.
	Role string
	// NoMove refuses a device that is in another group (the groups API answers 409): the device has to leave first.
	NoMove bool
}

// Issue codes of a MembershipIssue.
const (
	IssueUnknownGroup  = "unknown"   // the group does not exist
	IssueInvalid       = "invalid"   // the request breaks a rule
	IssueTaken         = "taken"     // the device is in another group
	IssueUnknownDevice = "no_device" // the device does not exist
)

// MembershipIssue is one thing wrong with a request. VDCMID is the device it is about (every changed device of the
// group for a rule of the whole group); Field is the API field ("ha.groupId" or "ha.role").
type MembershipIssue struct {
	VDCMID  string
	Group   string // group id, when the issue is about a group
	Field   string
	Code    string
	Message string
}

// MembershipError carries every issue of a request.
type MembershipError struct{ Issues []MembershipIssue }

func (e *MembershipError) Error() string {
	var msgs []string
	seen := map[string]bool{}
	for _, is := range e.Issues {
		if !seen[is.Message] {
			seen[is.Message] = true
			msgs = append(msgs, is.Message)
		}
	}
	return strings.Join(msgs, "; ")
}

// Is maps the first issue to the store errors the HTTP layer already knows.
func (e *MembershipError) Is(target error) bool {
	if len(e.Issues) == 0 {
		return false
	}
	switch e.Issues[0].Code {
	case IssueUnknownGroup:
		return target == ErrNoGroup
	case IssueTaken:
		return target == ErrMemberTaken
	case IssueUnknownDevice:
		return target == ErrNoVDCM
	}
	return target == ErrInvalid
}

// MembershipResult is what a resolved request does: the changed devices before and after, and the warnings per
// device (a declaration without a group).
type MembershipResult struct {
	Before   map[string]HAMemberRef
	After    map[string]HAMemberRef
	Warnings map[string][]string
}

// WarnDeclared is the warning for a device that declares a role without a group.
const (
	WarnDeclaredPair = "not in an HA group: the declared pair is not confirmed. Name, mode, notifications and joining services by name need a group; create one in the HA groups dialog"
	WarnDeclaredPool = "not in an HA group: the declared pool role is not confirmed. Create the group in the HA groups dialog"
)

// Changed lists the devices whose group or role differs after the request, sorted.
func (r MembershipResult) Changed() []string {
	var out []string
	for id, a := range r.After {
		if b := r.Before[id]; b.Group != a.Group || b.Role != a.Role {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

var validRoleWord = map[string]bool{"standalone": true, "main": true, "backup": true, "member": true, "spare": true}

func memberLabel(d HAMemberRef) string {
	if d.Name != "" {
		return d.Name
	}
	return d.ID
}

// ResolveMembership applies the changes to a copy of the state, in the order given, fills in the default roles, and
// validates every group the changes touch as it will be afterwards. It returns the resulting places of the changed
// devices, or a *MembershipError. A change whose request names nothing (no group, no leave, no role) is ignored.
func ResolveMembership(st HAState, changes []MembershipChange) (MembershipResult, error) {
	res := MembershipResult{Before: map[string]HAMemberRef{}, After: map[string]HAMemberRef{}, Warnings: map[string][]string{}}
	work := make(map[string]HAMemberRef, len(st.Devices))
	for id, d := range st.Devices {
		work[id] = d
	}
	var issues []MembershipIssue
	add := func(is MembershipIssue) { issues = append(issues, is) }
	type pending struct{ ch MembershipChange }
	var defaults []pending
	changed := map[string]bool{}

	for _, ch := range changes {
		cur, ok := work[ch.VDCMID]
		if !ok {
			add(MembershipIssue{VDCMID: ch.VDCMID, Field: "vdcm", Code: IssueUnknownDevice, Message: "no such device: " + ch.VDCMID})
			continue
		}
		if ch.Role != "" && !validRoleWord[ch.Role] {
			add(MembershipIssue{VDCMID: ch.VDCMID, Field: "ha.role", Code: IssueInvalid, Message: "must be standalone, main, backup, member or spare"})
			continue
		}
		if ch.Group == "" && !ch.Leave && ch.Role == "" {
			continue
		}
		if _, seen := res.Before[ch.VDCMID]; !seen {
			res.Before[ch.VDCMID] = cur
		}
		changed[ch.VDCMID] = true
		switch {
		case ch.Group != "" && ch.Leave:
			add(MembershipIssue{VDCMID: ch.VDCMID, Field: "ha.groupId", Code: IssueInvalid, Message: "a device cannot join a group and leave its group in one request"})
		case ch.Group != "":
			g, ok := st.Groups[ch.Group]
			if !ok {
				add(MembershipIssue{VDCMID: ch.VDCMID, Group: ch.Group, Field: "ha.groupId", Code: IssueUnknownGroup, Message: "no such HA group"})
				continue
			}
			switch {
			case ch.Role == "standalone":
				add(MembershipIssue{VDCMID: ch.VDCMID, Group: g.ID, Field: "ha.role", Code: IssueInvalid,
					Message: "role standalone cannot have a group: to take the device out of the group send role standalone without a group (or clearGroup)"})
			case ch.NoMove && cur.Group != "" && cur.Group != ch.Group:
				add(MembershipIssue{VDCMID: ch.VDCMID, Group: g.ID, Field: "ha.groupId", Code: IssueTaken,
					Message: fmt.Sprintf("%s is already in another HA group: %v", memberLabel(cur), ErrMemberTaken)})
			case ch.Role == "":
				work[ch.VDCMID] = HAMemberRef{ID: cur.ID, Name: cur.Name, Group: g.ID, Role: cur.Role} // role filled in below
				defaults = append(defaults, pending{ch})
			default:
				work[ch.VDCMID] = HAMemberRef{ID: cur.ID, Name: cur.Name, Group: g.ID, Role: ch.Role}
			}
		case ch.Leave:
			role := ch.Role
			if role == "" {
				role = "standalone"
			}
			work[ch.VDCMID] = HAMemberRef{ID: cur.ID, Name: cur.Name, Role: role}
		default: // a role without a group
			if ch.Role == "standalone" {
				work[ch.VDCMID] = HAMemberRef{ID: cur.ID, Name: cur.Name, Role: "standalone"}
			} else {
				work[ch.VDCMID] = HAMemberRef{ID: cur.ID, Name: cur.Name, Group: cur.Group, Role: ch.Role}
			}
		}
	}

	// The default roles, after every explicit one, so that a request that names both mains and leaves the backup
	// open gets the right slot whatever the order.
	sort.Slice(defaults, func(i, j int) bool {
		a, b := work[defaults[i].ch.VDCMID], work[defaults[j].ch.VDCMID]
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		return a.ID < b.ID
	})
	failed := map[string]bool{} // devices that found no slot: they are not placed, so they do not count in the group
	for _, p := range defaults {
		d := work[p.ch.VDCMID]
		g := st.Groups[d.Group]
		role, ok := defaultRole(g.Type, work, d)
		if !ok {
			failed[d.ID] = true
			add(MembershipIssue{VDCMID: d.ID, Group: g.ID, Field: "ha.role", Code: IssueInvalid,
				Message: fmt.Sprintf("HA group %q: the pair already has a main and a backup; name the role or free a slot first", g.Name)})
			continue
		}
		d.Role = role
		work[d.ID] = d
	}

	// Validate every group a change put a device into or changed a role in, as it is now.
	touched := map[string]bool{}
	for id := range changed {
		if d := work[id]; d.Group != "" && !failed[id] {
			touched[d.Group] = true
		}
	}
	gids := make([]string, 0, len(touched))
	for g := range touched {
		gids = append(gids, g)
	}
	sort.Strings(gids)
	for _, gid := range gids {
		g, ok := st.Groups[gid]
		if !ok {
			continue
		}
		roles := map[string]string{}
		for id, d := range work {
			if d.Group == gid && !failed[id] {
				roles[id] = d.Role
			}
		}
		var msg string
		if err := ValidateGroup(g.Type, roles); err != nil {
			msg = err.Error()
		}
		if msg == "" && g.Type == HAPool {
			// A pool's roles are member and spare. main and backup stay readable on a pool stored by an older
			// release, but nothing new is written with them.
			for id, role := range roles {
				if changed[id] && (role == "main" || role == "backup") {
					msg = fmt.Sprintf("member %s: a pool uses the roles member and spare", id)
					break
				}
			}
		}
		if msg == "" {
			continue
		}
		rep := make([]string, 0, 2*len(roles))
		for id := range roles {
			rep = append(rep, "member "+id+":", "member "+memberLabel(work[id])+":")
		}
		msg = fmt.Sprintf("HA group %q: %s (it would have %s)", g.Name, strings.NewReplacer(rep...).Replace(msg), rosterText(roles, work))
		for id := range changed {
			if work[id].Group == gid && !failed[id] {
				add(MembershipIssue{VDCMID: id, Group: gid, Field: "ha.role", Code: IssueInvalid, Message: msg})
			}
		}
	}
	if len(issues) > 0 {
		sort.SliceStable(issues, func(i, j int) bool { return issues[i].VDCMID < issues[j].VDCMID })
		return res, &MembershipError{Issues: issues}
	}
	for id := range changed {
		d := work[id]
		res.After[id] = d
		if d.Group == "" && d.Role != "standalone" {
			w := WarnDeclaredPair
			if d.Role == "member" || d.Role == "spare" {
				w = WarnDeclaredPool
			}
			res.Warnings[id] = append(res.Warnings[id], w)
		}
	}
	return res, nil
}

// rosterText lists a group's members with their roles, "main A, backup B", main first.
func rosterText(roles map[string]string, work map[string]HAMemberRef) string {
	type m struct{ role, name string }
	var ms []m
	for id, role := range roles {
		ms = append(ms, m{role, memberLabel(work[id])})
	}
	sort.Slice(ms, func(i, j int) bool {
		if ri, rj := roleRank(ms[i].role), roleRank(ms[j].role); ri != rj {
			return ri < rj
		}
		return ms[i].name < ms[j].name
	})
	parts := make([]string, len(ms))
	for i, x := range ms {
		parts[i] = x.name + " as " + x.role
	}
	return strings.Join(parts, ", ")
}

// defaultRole is the slot a device gets when it joins a group without naming a role. A pair gives the free slot (the
// role the device declared when that slot is free; main for a pair that has nobody); a pool gives member, or spare
// for a device that declared itself a spare or backup. The second result is false when a pair has no free slot.
func defaultRole(typ string, work map[string]HAMemberRef, d HAMemberRef) (string, bool) {
	if typ == HAPool {
		if d.Role == "member" || d.Role == "spare" {
			return d.Role, true
		}
		if d.Role == "backup" {
			return "spare", true
		}
		return "member", true
	}
	mains, backups := 0, 0
	for id, o := range work {
		if id == d.ID || o.Group != d.Group {
			continue
		}
		switch o.Role {
		case "main":
			mains++
		case "backup", "spare":
			backups++
		}
	}
	switch {
	case d.Role == "main" && mains == 0:
		return "main", true
	case (d.Role == "backup" || d.Role == "spare") && backups == 0:
		return "backup", true
	case mains == 0:
		return "main", true
	case backups == 0:
		return "backup", true
	}
	return "", false
}

// ---- database ----------------------------------------------------------------------

// haQuerier is what the state loader needs; a pool, a connection or a transaction.
type haQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// LoadHAState reads the groups, the devices in a group or declaring a role, and the named devices (any role).
func LoadHAState(ctx context.Context, q haQuerier, vdcmIDs ...string) (HAState, error) {
	st := HAState{Groups: map[string]HAGroupRef{}, Devices: map[string]HAMemberRef{}}
	rows, err := q.Query(ctx, `SELECT id::text, name, type FROM ha_group`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var g HAGroupRef
		if err := rows.Scan(&g.ID, &g.Name, &g.Type); err != nil {
			rows.Close()
			return st, err
		}
		st.Groups[g.ID] = g
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	if vdcmIDs == nil {
		vdcmIDs = []string{}
	}
	drows, err := q.Query(ctx, `SELECT id::text, coalesce(nullif(name,''), nullif(device_name,''), mgmt_host), coalesce(ha_group_id::text,''), ha_role
		FROM vdcm WHERE removed_at IS NULL AND (ha_group_id IS NOT NULL OR ha_role <> 'standalone' OR id::text = ANY($1))`, vdcmIDs)
	if err != nil {
		return st, err
	}
	defer drows.Close()
	for drows.Next() {
		var d HAMemberRef
		if err := drows.Scan(&d.ID, &d.Name, &d.Group, &d.Role); err != nil {
			return st, err
		}
		st.Devices[d.ID] = d
	}
	return st, drows.Err()
}

// LockHAGroups takes the lock every membership writer takes first, so that two changes of membership run one after
// the other (and cannot deadlock on the order of their rows). Groups are few; the lock is on all of them.
func LockHAGroups(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT id FROM ha_group ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	rows.Close()
	return rows.Err()
}

// ApplyMembershipTx is the one writer of vdcm.ha_group_id and vdcm.ha_role. It locks the groups, reads the state,
// resolves and validates the changes together, and writes the devices whose place changed, both columns in one
// statement. The caller owns the transaction; on an error nothing of the request is stored once it rolls back.
func ApplyMembershipTx(ctx context.Context, tx pgx.Tx, changes []MembershipChange) (MembershipResult, error) {
	if len(changes) == 0 {
		return MembershipResult{}, nil
	}
	if err := LockHAGroups(ctx, tx); err != nil {
		return MembershipResult{}, err
	}
	ids := make([]string, 0, len(changes))
	for _, c := range changes {
		ids = append(ids, c.VDCMID)
	}
	st, err := LoadHAState(ctx, tx, ids...)
	if err != nil {
		return MembershipResult{}, err
	}
	res, err := ResolveMembership(st, changes)
	if err != nil {
		return res, err
	}
	for _, id := range res.Changed() {
		a := res.After[id]
		var group any
		if a.Group != "" {
			group = a.Group
		}
		tag, err := tx.Exec(ctx, `UPDATE vdcm SET ha_group_id=$2::uuid, ha_role=$3 WHERE id::text=$1 AND removed_at IS NULL`, id, group, a.Role)
		if err != nil {
			return res, err
		}
		if tag.RowsAffected() != 1 {
			return res, &MembershipError{Issues: []MembershipIssue{{VDCMID: id, Field: "vdcm", Code: IssueUnknownDevice, Message: "no such device: " + id}}}
		}
	}
	return res, nil
}

// ClearGroupTx is what deleting a group means: every device that points at it, removed ones included, becomes
// standalone (group NULL, role standalone). It returns the devices that were in it. The caller deletes the group row.
func ClearGroupTx(ctx context.Context, tx pgx.Tx, group string) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE vdcm SET ha_group_id=NULL, ha_role='standalone' WHERE ha_group_id::text=$1 RETURNING id::text`, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, rows.Err()
}

// SetMembership applies a request in a transaction of its own (the groups API, scripts and tests).
func (s *HAStore) SetMembership(ctx context.Context, changes []MembershipChange) (MembershipResult, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return MembershipResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	res, err := ApplyMembershipTx(ctx, tx, changes)
	if err != nil {
		return res, err
	}
	return res, tx.Commit(ctx)
}

// IsMembershipError reports whether err is a rule of the membership (a 422 or a 409 for the caller).
func IsMembershipError(err error) bool {
	var me *MembershipError
	return errors.As(err, &me)
}
