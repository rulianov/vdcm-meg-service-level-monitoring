// Owner: WP5 (wave-0 stub by WP9). The shadow record of docs/REDUNDANCY_REBUILD.md A.4.
package redgroup

import (
	"fmt"
	"sort"
	"time"
)

// ShadowRecord is one line of the shadow comparison (table redundancy_shadow, JSON lines of corrplan).
//
// Change values per scope: membership: same|keep|create|retire|forward; path: same|topology; state: same|differs;
// alarm: same|raise|clear; relation: same|add|remove.
//
// Detail keys: membership: membersBefore, membersAfter, devices, forwardTo; path: hashBefore, hashAfter, groups, diff;
// state: state, legs; alarm: name, key, entity; relation: kind, main, backup.
type ShadowRecord struct {
	RunAt     time.Time      `json:"runAt"`
	Scope     string         `json:"scope"`             // membership | path | state | alarm | relation
	ServiceID string         `json:"service,omitempty"` // the stored (legacy) service id, "" for a service only the new model has
	Subject   string         `json:"subject"`           // service name, group id, relation key
	Change    string         `json:"change"`
	Detail    map[string]any `json:"detail,omitempty"`
}

// AlarmRef identifies one alarm of either model for the shadow comparison. The two models do not use the same keys
// (the legacy key is "lost|<entity>", the group key "lost|<group>|<entity>"), so the comparison identifies an alarm by
// its name and entity.
type AlarmRef struct {
	Name      string
	Key       string
	Entity    string
	ServiceID string // the first service the alarm lists, "" when none
}

// CompareAlarms is the shadow comparison of the alarms the legacy model raises (legacy) and the alarms the group model
// would raise (groups): scope "alarm", Change "same" (in both), "raise" (only the new model raises it) or "clear" (only
// the legacy model has it). The records are sorted by name, entity and key, so equal input gives equal output.
func CompareAlarms(now time.Time, legacy, groups []AlarmRef) []ShadowRecord {
	type id struct{ name, entity string }
	oldBy, newBy := map[id]AlarmRef{}, map[id]AlarmRef{}
	var ids []id
	seen := map[id]bool{}
	for _, a := range legacy {
		k := id{a.Name, a.Entity}
		if _, dup := oldBy[k]; !dup {
			oldBy[k] = a
		}
		if !seen[k] {
			seen[k] = true
			ids = append(ids, k)
		}
	}
	for _, a := range groups {
		k := id{a.Name, a.Entity}
		if _, dup := newBy[k]; !dup {
			newBy[k] = a
		}
		if !seen[k] {
			seen[k] = true
			ids = append(ids, k)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].name != ids[j].name {
			return ids[i].name < ids[j].name
		}
		return ids[i].entity < ids[j].entity
	})
	out := make([]ShadowRecord, 0, len(ids))
	for _, k := range ids {
		o, inOld := oldBy[k]
		n, inNew := newBy[k]
		rec := ShadowRecord{RunAt: now, Scope: "alarm", Subject: k.name + " " + k.entity}
		switch {
		case inOld && inNew:
			rec.Change, rec.ServiceID = "same", o.ServiceID
			rec.Detail = map[string]any{"name": k.name, "key": n.Key, "entity": k.entity}
			if o.Key != n.Key {
				rec.Detail["legacyKey"] = o.Key
			}
		case inNew:
			rec.Change, rec.ServiceID = "raise", n.ServiceID
			rec.Detail = map[string]any{"name": k.name, "key": n.Key, "entity": k.entity}
		default:
			rec.Change, rec.ServiceID = "clear", o.ServiceID
			rec.Detail = map[string]any{"name": k.name, "key": o.Key, "entity": k.entity}
		}
		out = append(out, rec)
	}
	return out
}

// StateRecord is the shadow record of one group's state (scope "state"): Change "same" when the legacy model and the
// group model agree about the alarms of the group, "differs" when they do not. Detail has "state" and "legs" (the
// health of each leg, in position order).
func StateRecord(now time.Time, serviceID, subject string, st GroupState, agree bool) ShadowRecord {
	legs := make([]string, 0, len(st.Legs))
	for _, l := range st.Legs {
		legs = append(legs, fmt.Sprintf("%d:%s", l.Pos, l.Health))
	}
	change := "differs"
	if agree {
		change = "same"
	}
	return ShadowRecord{RunAt: now, Scope: "state", ServiceID: serviceID, Subject: subject, Change: change,
		Detail: map[string]any{"state": string(st.State), "legs": legs}}
}
