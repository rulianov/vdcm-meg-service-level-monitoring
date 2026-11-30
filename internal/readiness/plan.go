package readiness

import (
	"context"
	"errors"
	"fmt"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/registry"
)

// prepared is a run before anything is written: the plan for auditcfg.Apply and
// the result of every chosen item as far as it is known without writing.
type prepared struct {
	plan    auditcfg.Plan
	results map[Item]*ItemResult
	// alarmChanges are the planned alarm changes (for the per-alarm detail).
	alarmChanges []auditcfg.Change
	alarmTotal   int
}

func bp(b bool) *bool { return &b }

func onOff(b *bool) string {
	switch {
	case b == nil:
		return "unknown"
	case *b:
		return "enabled"
	}
	return "disabled"
}

func describeAlarm(st auditcfg.Setting) string {
	switch {
	case st.Enable == nil && st.Northbound == nil:
		return "unknown"
	case st.Enable != nil && !*st.Enable:
		return "off"
	case st.Northbound != nil && !*st.Northbound:
		return "enabled, not sent northbound"
	}
	return "enabled and sent northbound"
}

// prepare reads the device with the read credential (the alarm settings including the thumbnail
// switch, and RestConfig) and plans the changes. It fails only when the device cannot be read at
// all; an item that cannot be judged gets a failed result of its own.
func (s *Service) prepare(ctx context.Context, v *registry.VDCM, items []Item) (*prepared, error) {
	pr := &prepared{
		plan:    auditcfg.Plan{Changes: []auditcfg.Change{}, Skipped: []auditcfg.Skipped{}},
		results: map[Item]*ItemResult{},
	}
	want := map[Item]bool{}
	for _, it := range items {
		want[it] = true
		pr.results[it] = &ItemResult{Item: it, Label: it.Label()}
	}

	if want[ItemAlarms] || want[ItemThumbnails] {
		var prof auditcfg.Profile // empty: only the thumbnail switch is read
		noProfile := false
		if want[ItemAlarms] {
			p, err := s.Audit.Store.Profile(ctx, "")
			switch {
			case errors.Is(err, auditcfg.ErrNotFound):
				noProfile = true
			case err != nil:
				return nil, err
			default:
				prof = *p
			}
		}
		plan, res, err := s.Audit.Plan(ctx, v.ID, prof, nil)
		if err != nil {
			return nil, err
		}
		if want[ItemAlarms] {
			pr.planAlarms(plan, res, noProfile, prof.Name)
		}
		if want[ItemThumbnails] {
			pr.planThumbnails(res)
		}
	}
	if want[ItemMetrics] {
		s.planMetrics(ctx, v, pr)
	}
	return pr, nil
}

func (pr *prepared) planAlarms(plan auditcfg.Plan, res auditcfg.Result, noProfile bool, profile string) {
	r := pr.results[ItemAlarms]
	var unknown, notFixable int
	for _, f := range res.Findings {
		if !isAlarmScope(f.Scope) {
			continue
		}
		pr.alarmTotal++
		switch {
		case f.Status == auditcfg.StatusUnknown:
			unknown++
		case f.Status != auditcfg.StatusCompliant && !f.Remediable:
			notFixable++
		}
	}
	for _, c := range plan.Changes {
		if isAlarmScope(c.Scope) {
			pr.alarmChanges = append(pr.alarmChanges, c)
		}
	}
	switch {
	case noProfile:
		r.Status, r.Message = StatusFailed, "There is no default alarm-settings profile, so the monitor does not know which alarms to switch on."
	case len(pr.alarmChanges) > 0:
		pr.plan.Changes = append(pr.plan.Changes, pr.alarmChanges...)
		r.Status = StatusPlanned
		r.Before = fmt.Sprintf("%d of %d required alarms off or not sent northbound", len(pr.alarmChanges), pr.alarmTotal)
		r.After = "enable and enableNorthbound on"
		r.Message = fmt.Sprintf("Would set enable and enableNorthbound on %d alarm(s) of the profile %q.", len(pr.alarmChanges), profile)
		for _, c := range pr.alarmChanges {
			r.Changes = append(r.Changes, ChangeDetail{Scope: c.Scope, Name: c.Name, Before: describeAlarm(c.Before), After: "enabled and sent northbound"})
		}
	case unknown > 0:
		r.Status = StatusFailed
		r.Message = fmt.Sprintf("%d required alarms could not be judged because their settings could not be read; nothing was changed.", unknown)
	case notFixable > 0:
		r.Status = StatusUnchanged
		r.Message = fmt.Sprintf("No alarm that the monitor can switch on is off. %d required alarm(s) are missing on the device or differ in severity or debounce; the monitor does not change those.", notFixable)
	default:
		r.Status = StatusUnchanged
		r.Message = fmt.Sprintf("All %d required alarms are already enabled and sent northbound.", pr.alarmTotal)
	}
}

func (pr *prepared) planThumbnails(res auditcfg.Result) {
	r := pr.results[ItemThumbnails]
	switch en := res.Facts.ThumbnailEnabled; {
	case en == nil:
		r.Status = StatusFailed
		r.Message = "The thumbnail configuration of the device could not be read; nothing was changed."
	case *en:
		r.Status, r.Before, r.After = StatusUnchanged, "enabled", "enabled"
		r.Message = "The thumbnail service is already enabled."
	default:
		r.Status, r.Before, r.After = StatusPlanned, "disabled", "enabled"
		r.Message = "Would enable the thumbnail service (thumbnail.enable = true in the node configuration)."
		pr.plan.Changes = append(pr.plan.Changes, auditcfg.Change{
			Scope: auditcfg.ScopeThumbnail, Name: "Thumbnail service",
			Before: auditcfg.Setting{ThumbnailEnabled: bp(false)}, After: auditcfg.Setting{ThumbnailEnabled: bp(true)}})
	}
}

func (s *Service) planMetrics(ctx context.Context, v *registry.VDCM, pr *prepared) {
	r := pr.results[ItemMetrics]
	if s.Probe == nil {
		r.Status, r.Message = StatusFailed, "Metrics exposure is not available: no read session for RestConfig is configured."
		return
	}
	mode := s.wantedMode()
	fact, err := s.Probe.Read(ctx, v.ID)
	forbidden := errors.Is(err, vdcm.ErrForbidden)
	switch {
	case err != nil && !forbidden:
		r.Status, r.Message = StatusFailed, "RestConfig could not be read"+suffix(fact.Error)+"; nothing was changed."
		return
	case err == nil && fact.Mode == "":
		r.Status = StatusFailed
		r.Message = "Not supported: this vDCM release does not report ApiMetricsMode (added in V22_02_00); nothing was changed."
		return
	case err == nil && fact.Exposed():
		r.Status, r.Before, r.After = StatusUnchanged, fact.Mode, fact.Mode
		r.Message = "The REST metric calls are already switched on (ApiMetricsMode = " + fact.Mode + ")."
		return
	}
	// Disabled, or the read account may not read RestConfig (the privileged account reads it again
	// before writing and writes nothing when the metrics turn out to be on).
	before := fact.Mode
	if forbidden {
		before = ""
	}
	r.Status, r.Before, r.After = StatusPlanned, orUnknown(before), mode
	r.Message = fmt.Sprintf("Would set ApiMetricsMode to %s in RestConfig (now: %s).", mode, orUnknown(before))
	pr.plan.Changes = append(pr.plan.Changes, auditcfg.Change{
		Scope: auditcfg.ScopeMetrics, Name: "REST metrics exposure",
		Before: auditcfg.Setting{RestMetricsMode: before}, After: auditcfg.Setting{RestMetricsMode: mode}})
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// settle turns what auditcfg.Apply did into the final result of each planned item.
func (pr *prepared) settle(out auditcfg.Outcome) {
	// Alarms: count the individual outcomes.
	if r := pr.results[ItemAlarms]; r != nil && r.Status == StatusPlanned {
		var done, unverified, failed int
		var firstErr string
		r.Changes = nil
		for _, a := range out.Applied {
			if !isAlarmScope(a.Scope) {
				continue
			}
			done++
			r.Changes = append(r.Changes, ChangeDetail{Scope: a.Scope, Name: a.Name, Before: describeAlarm(a.Before), After: describeAlarm(a.Actual)})
		}
		for _, f := range out.Failed {
			if !isAlarmScope(f.Scope) {
				continue
			}
			d := ChangeDetail{Scope: f.Scope, Name: f.Name, Before: describeAlarm(f.Before), Error: f.Error}
			if f.Actual != nil { // sent, but the device did not keep it
				unverified++
				d.After = describeAlarm(*f.Actual)
			} else {
				failed++
				d.After = d.Before
				if firstErr == "" {
					firstErr = f.Error
				}
			}
			r.Changes = append(r.Changes, d)
		}
		skipped := 0
		for _, k := range out.Skipped {
			if isAlarmScope(k.Scope) {
				skipped++
			}
		}
		total := len(pr.alarmChanges)
		r.After = fmt.Sprintf("%d of %d switched on", done, total)
		switch {
		case failed > 0:
			r.Status = StatusFailed
			r.Message = fmt.Sprintf("%d of %d alarm(s) could not be switched on: %s", failed, total, firstErr)
			if done > 0 || unverified > 0 {
				r.Message += fmt.Sprintf(" (%d done, %d not confirmed)", done, unverified)
			}
		case unverified > 0:
			r.Status = StatusUnverified
			r.Message = fmt.Sprintf("%d alarm(s) were written but the device did not show them as switched on when read back; %d done.", unverified, done)
		case done > 0:
			r.Status = StatusDone
			r.Message = fmt.Sprintf("%d alarm(s) switched on and confirmed by reading them back.", done)
			if skipped > 0 {
				r.Message += fmt.Sprintf(" %d were already on.", skipped)
			}
		default:
			r.Status = StatusUnchanged
			r.Message = "The device already had every alarm as required; nothing was written."
		}
	}
	settleSingle(pr.results[ItemThumbnails], auditcfg.ScopeThumbnail, out, func(a auditcfg.Setting) string { return onOff(a.ThumbnailEnabled) },
		"The thumbnail service is now enabled (read back from the device).",
		"The device already had the thumbnail service enabled; nothing was written.")
	settleSingle(pr.results[ItemMetrics], auditcfg.ScopeMetrics, out, func(a auditcfg.Setting) string { return orUnknown(a.RestMetricsMode) },
		"ApiMetricsMode is now switched on (read back from the device).",
		"The device already exposed the REST metrics; nothing was written.")
}

func settleSingle(r *ItemResult, scope string, out auditcfg.Outcome, show func(auditcfg.Setting) string, doneMsg, unchangedMsg string) {
	if r == nil || r.Status != StatusPlanned {
		return
	}
	for _, a := range out.Applied {
		if a.Scope == scope {
			r.Status, r.After, r.Message = StatusDone, show(a.Actual), doneMsg
			return
		}
	}
	for _, f := range out.Failed {
		if f.Scope != scope {
			continue
		}
		if f.Actual != nil {
			r.Status, r.After = StatusUnverified, show(*f.Actual)
			r.Message = "The device accepted the write but did not show the new value when read back: " + f.Error
		} else {
			r.Status = StatusFailed
			r.Message = "Not switched on: " + f.Error
		}
		return
	}
	for _, k := range out.Skipped {
		if k.Scope == scope {
			r.Status, r.After, r.Message = StatusUnchanged, r.Before, unchangedMsg
			return
		}
	}
	// Apply was never reached for this item (the session could not be opened); the caller set the result.
	r.Status, r.Message = StatusFailed, "The item was not written."
}

// worst is the status of a run: the most serious item.
func worst(rs []ItemResult) Status {
	rank := func(s Status) int {
		switch s {
		case StatusFailed:
			return 4
		case StatusUnverified:
			return 3
		case StatusDone, StatusPlanned:
			return 2
		}
		return 1
	}
	best, out := 0, StatusUnchanged
	for _, r := range rs {
		if k := rank(r.Status); k > best {
			best, out = k, r.Status
		}
	}
	return out
}
