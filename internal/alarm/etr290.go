package alarm

import "sort"

// ETR290Priority says which ETR 290 priority group (1, 2 or 3) an alarm
// belongs to. It reads the classification table of this package, which is the
// only place that says what a P1, P2 or P3 alarm is; the graphs of the UI and
// the audit baseline are checked against it (internal/alarmtimeline tests).
//
// The stored category wins, so an operator who re-categorises an alarm in the
// policy moves it between groups. Without an ETR 290 category the alarm type
// decides. TS Loss (55) is classified as "loss" because it is service
// affecting, but it is the ETR 290 TS sync loss of priority 1
// (docs/OPEN_QUESTIONS.md C-8), so it is a P1 here too.
func ETR290Priority(category string, typeID int) (priority int, ok bool) {
	switch Category(category) {
	case CatETR290P1:
		return 1, true
	case CatETR290P2:
		return 2, true
	case CatETR290P3:
		return 3, true
	}
	return ETR290PriorityOfType(typeID)
}

// ETR290PriorityOfType is ETR290Priority for an alarm type without its stored category.
func ETR290PriorityOfType(typeID int) (priority int, ok bool) {
	if typeID == tsLossTypeID {
		return 1, true
	}
	e, found := byTypeID[typeID]
	if !found {
		return 0, false
	}
	switch e.cat {
	case CatETR290P1:
		return 1, true
	case CatETR290P2:
		return 2, true
	case CatETR290P3:
		return 3, true
	}
	return 0, false
}

// tsLossTypeID is the vDCM alarm ID of "TS Loss".
const tsLossTypeID = 55

// ETR290TypeIDs lists the alarm type IDs of one priority group, ascending.
func ETR290TypeIDs(priority int) []int {
	var out []int
	for id := range byTypeID {
		if p, ok := ETR290PriorityOfType(id); ok && p == priority {
			out = append(out, id)
		}
	}
	if priority == 1 {
		if _, listed := byTypeID[tsLossTypeID]; !listed {
			out = append(out, tsLossTypeID)
		}
	}
	sort.Ints(out)
	return out
}
