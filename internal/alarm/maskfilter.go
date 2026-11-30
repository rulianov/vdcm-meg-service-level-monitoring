package alarm

import "vdcm-monitor/internal/mask"

// unmasked returns the conditions no active mask covers. Without a Masker it
// returns wanted itself.
func (m *Monitor) unmasked(vdcmID string, wanted []Condition) []Condition {
	if m.Masker == nil || len(wanted) == 0 {
		return wanted
	}
	var kept []Condition
	for i, c := range wanted {
		if _, masked := m.Masker.Masked(mask.FromCondition(vdcmID, c.EntityID, c.Name, c.Detail)); masked {
			if kept == nil { // first masked condition: copy what came before
				kept = append(make([]Condition, 0, len(wanted)), wanted[:i]...)
			}
			continue
		}
		if kept != nil {
			kept = append(kept, c)
		}
	}
	if kept == nil {
		return wanted
	}
	return kept
}
