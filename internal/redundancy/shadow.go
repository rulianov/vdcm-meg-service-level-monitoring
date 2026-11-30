package redundancy

import (
	"sort"
	"time"

	"vdcm-monitor/internal/redgroup"
)

// ShadowCompare is the shadow comparison of what the legacy model raises (legacy) and what the group model would raise
// (groups): one record per alarm (scope "alarm": same, raise, clear; an alarm is the same when name and entity are the
// same, the keys differ between the models) and one per group (scope "state": same when the alarms of the group's legs
// are the same names in both models, differs when not). Nothing is raised from here. Records are sorted, so equal input
// gives equal output.
func ShadowCompare(now time.Time, legacy, groups []Finding, st map[string]redgroup.GroupState, f Facts) []redgroup.ShadowRecord {
	recs := redgroup.CompareAlarms(now, alarmRefs(legacy), alarmRefs(groups))

	ids := make([]string, 0, len(st))
	for id := range st {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		gs := st[id]
		ents := map[string]bool{}
		if gf, ok := f.GroupFacts[id]; ok {
			for _, l := range gf.Group.Legs {
				if l.EntityID != "" {
					ents[l.EntityID] = true
				}
			}
		}
		var oldNames, newNames []string
		for _, fd := range legacy {
			if ents[fd.EntityID] {
				oldNames = append(oldNames, fd.Name)
			}
		}
		for _, fd := range groups {
			if g, _ := fd.Detail["groupId"].(string); g == id {
				newNames = append(newNames, fd.Name)
			}
		}
		sort.Strings(oldNames)
		sort.Strings(newNames)
		recs = append(recs, redgroup.StateRecord(now, "", id, gs, equalStrings(oldNames, newNames)))
	}
	return recs
}

func alarmRefs(fs []Finding) []redgroup.AlarmRef {
	out := make([]redgroup.AlarmRef, 0, len(fs))
	for _, f := range fs {
		r := redgroup.AlarmRef{Name: f.Name, Key: f.Key, Entity: f.EntityID}
		if len(f.Services) > 0 {
			r.ServiceID = f.Services[0].ID
		}
		out = append(out, r)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
