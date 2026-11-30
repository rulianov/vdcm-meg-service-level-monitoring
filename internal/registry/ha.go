package registry

import (
	"context"
	"errors"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/correlation"
)

// HA membership in the registry (docs/DESIGN_HA_SINGLE_PLACE.md). A device's group and role are one fact; the
// registry never writes the two columns itself. The handlers and the import turn a request into a
// correlation.MembershipChange, judge it with correlation.ResolveMembership before anything is stored (422 with the
// group's own message), and the PostgreSQL store applies it with correlation.ApplyMembershipTx inside the
// transaction of the change, which judges it again against the locked state.

// HA states of a device (ha.state in the API).
const (
	HAStateStandalone = "standalone" // no group, no declared role
	HAStateMember     = "member"     // in an HA group
	HAStateDeclared   = "declared"   // a role without a group: an implicit pair that no group confirms
)

// HAStateOf says which of the three a device is in.
func HAStateOf(v *VDCM) string {
	switch {
	case v.HAGroupID != nil && *v.HAGroupID != "":
		return HAStateMember
	case v.HARole != "" && v.HARole != "standalone":
		return HAStateDeclared
	}
	return HAStateStandalone
}

// membership turns the HA part of a patch into a change: a group id is "join", a null group is "leave", a role
// is the role asked for ("standalone" leaves, any other role without a group declares it).
func (p Patch) membership(id string) (correlation.MembershipChange, bool) {
	if p.HAGroupID == nil && p.HARole == nil {
		return correlation.MembershipChange{}, false
	}
	ch := correlation.MembershipChange{VDCMID: id}
	if p.HAGroupID != nil {
		if *p.HAGroupID == nil {
			ch.Leave = true
		} else {
			ch.Group = **p.HAGroupID
		}
	}
	if p.HARole != nil {
		ch.Role = *p.HARole
	}
	return ch, true
}

// createMembership is the change that puts a new device where its definition says; none for a standalone device.
func createMembership(v *VDCM) (correlation.MembershipChange, bool) {
	group := ""
	if v.HAGroupID != nil {
		group = *v.HAGroupID
	}
	if group == "" && (v.HARole == "" || v.HARole == "standalone") {
		return correlation.MembershipChange{}, false
	}
	return correlation.MembershipChange{VDCMID: v.ID, Group: group, Role: v.HARole}, true
}

// newDeviceKey stands for the device of a create request in a membership state: it has no id yet.
const newDeviceKey = "new-device"

// haFieldErrors turns the issues of a membership error into field errors of the request.
func haFieldErrors(err error) []httpx.FieldError {
	var me *correlation.MembershipError
	if !errors.As(err, &me) {
		return []httpx.FieldError{{Field: "ha", Code: "invalid", Message: err.Error()}}
	}
	var out []httpx.FieldError
	seen := map[string]bool{}
	for _, is := range me.Issues {
		code := "invalid"
		switch is.Code {
		case correlation.IssueUnknownGroup:
			code = "unknown"
		case correlation.IssueTaken:
			code = "conflict"
		}
		field := is.Field
		if field == "vdcm" {
			field = "ha"
		}
		if k := field + "|" + is.Message; !seen[k] {
			seen[k] = true
			out = append(out, httpx.FieldError{Field: field, Code: code, Message: is.Message})
		}
	}
	return out
}

// resolveHA judges one device's membership change against the stored groups. self is the device as stored (a
// stand-in for a device that is being created). It returns the place the device gets, the warnings, and the field
// errors when the request is refused; an error of the store itself is the last result.
func (h *Handlers) resolveHA(ctx context.Context, self correlation.HAMemberRef, ch correlation.MembershipChange) (after correlation.HAMemberRef, warns []string, errs []httpx.FieldError, err error) {
	st, err := h.Store.HAState(ctx)
	if err != nil {
		return after, nil, nil, err
	}
	st.Devices[self.ID] = self
	ch.VDCMID = self.ID
	res, rerr := correlation.ResolveMembership(st, []correlation.MembershipChange{ch})
	if rerr != nil {
		return self, nil, haFieldErrors(rerr), nil
	}
	after = self
	if a, ok := res.After[self.ID]; ok {
		after = a
	}
	return after, res.Warnings[self.ID], nil, nil
}

func haProblemStatus(err error) (int, bool) {
	var me *correlation.MembershipError
	if !errors.As(err, &me) {
		return 0, false
	}
	if errors.Is(err, correlation.ErrMemberTaken) {
		return http.StatusConflict, true
	}
	return http.StatusUnprocessableEntity, true
}

// PatchMembership is the HA change a patch asks for (none when it names no group and no role). Stores other than
// PGStore (the in-memory ones of tests) use it with createMembership to apply a change the way PGStore does.
func PatchMembership(id string, p Patch) (correlation.MembershipChange, bool) {
	return p.membership(id)
}

// CreateMembership is the HA change that puts a new device where its definition says (none for a standalone one).
func CreateMembership(v *VDCM) (correlation.MembershipChange, bool) { return createMembership(v) }

// HAStateFrom builds the membership state of an in-memory registry: its groups and its devices.
func HAStateFrom(groups []HAGroup, vs []VDCM) correlation.HAState {
	st := correlation.HAState{Groups: map[string]correlation.HAGroupRef{}, Devices: map[string]correlation.HAMemberRef{}}
	for _, g := range groups {
		typ := g.Type
		if typ == "" {
			typ = correlation.HAPair
		}
		st.Groups[g.ID] = correlation.HAGroupRef{ID: g.ID, Name: g.Name, Type: typ}
	}
	for _, v := range vs {
		group := ""
		if v.HAGroupID != nil {
			group = *v.HAGroupID
		}
		st.Devices[v.ID] = correlation.HAMemberRef{ID: v.ID, Name: v.Name, Group: group, Role: v.HARole}
	}
	return st
}
