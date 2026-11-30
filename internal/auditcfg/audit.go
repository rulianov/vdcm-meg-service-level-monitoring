package auditcfg

import (
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// severityRank orders the vDCM severities. An unknown severity has no rank and
// is not judged.
var severityRank = map[string]int{"cleared": 0, "information": 1, "info": 1, "warning": 2, "minor": 3, "major": 4, "critical": 5}

func rank(s string) (int, bool) {
	r, ok := severityRank[strings.ToLower(strings.TrimSpace(s))]
	return r, ok
}

// normName makes alarm names comparable: case and runs of white space do not matter.
func normName(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func bp(b bool) *bool { return &b }
func ip(i int) *int   { return &i }

// Audit compares the alarm settings read from a device with a profile. It is
// pure: the same inputs give the same findings, in the order of the profile's
// items followed by the option findings.
//
// An item is matched by scope, alarm ID and name (name comparison ignores case
// and spacing; an item without a name matches by ID alone). An alarm of the
// profile that the device does not have, or has under another name, is
// "missing". When the family could not be read the alarm is "unknown" and is
// neither compliant nor drifted.
func Audit(s vdcm.AlarmSettings, p Profile) Result {
	res := Result{ProfileID: p.ID, ProfileName: p.Name, Findings: []Finding{}}
	res.Facts.GenerateAlarms = ""
	if s.XgressOptions != nil {
		res.Facts.GenerateAlarms = s.XgressOptions.GenerateAlarms
	}
	if s.Thumbnail != nil {
		res.Facts.ThumbnailEnabled = bp(s.Thumbnail.Enabled)
	}
	if s.NodeOptions != nil {
		res.Facts.NodeSendNorthbound = bp(s.NodeOptions.SendNorthbound)
		if !s.NodeOptions.SendNorthbound {
			res.Facts.Notes = append(res.Facts.Notes, "the node-level northbound switch (alarmSettings.sendNorthbound) is off")
		}
	}
	for _, m := range s.Missing {
		res.Facts.MissingFamilies = append(res.Facts.MissingFamilies, string(m))
	}

	for _, it := range p.Items {
		res.Findings = append(res.Findings, auditItem(s, it))
	}
	if p.Options.ThumbnailEnabled != nil {
		res.Findings = append(res.Findings, auditThumbnail(s, *p.Options.ThumbnailEnabled))
	}
	if p.Options.GenerateAlarms != "" {
		res.Findings = append(res.Findings, auditGenerateAlarms(s, p.Options.GenerateAlarms))
	}

	for _, f := range res.Findings {
		res.Required++
		switch f.Status {
		case StatusCompliant:
			res.Compliant++
		case StatusUnknown:
			res.Unknown++
		default:
			res.Drifted++
		}
	}
	return res
}

func expectedOf(it Item) Setting {
	e := Setting{Enable: bp(it.Enable), Northbound: bp(it.Northbound), Severity: it.MinSeverity}
	e.DebounceBegin, e.DebounceEnd = it.MaxDebounceBegin, it.MaxDebounceEnd
	return e
}

func auditItem(s vdcm.AlarmSettings, it Item) Finding {
	f := Finding{Scope: it.Scope, AlarmID: it.AlarmID, Name: it.Name, Problems: []string{}, Expected: expectedOf(it)}
	sc, ok := vdcm.ParseAlarmScope(it.Scope)
	if !ok {
		f.Status = StatusUnknown
		f.Problems = append(f.Problems, "unknown_scope")
		return f
	}
	list, read := s.Family(sc)
	if !read {
		f.Status = StatusUnknown
		f.Problems = append(f.Problems, "family_not_read")
		return f
	}
	var found *vdcm.AlarmSetting
	for i := range list {
		if list[i].ID == it.AlarmID && (it.Name == "" || normName(list[i].Name) == normName(it.Name)) {
			found = &list[i]
			break
		}
	}
	if found == nil {
		f.Status = StatusMissing
		f.Problems = append(f.Problems, string(StatusMissing))
		return f
	}
	if f.Name == "" {
		f.Name = found.Name
	}
	a := Setting{Enable: bp(found.Enabled), Northbound: bp(found.Northbound), Severity: found.Severity,
		DebounceBegin: ip(found.DebounceBegin), DebounceEnd: ip(found.DebounceEnd)}
	f.Actual = &a

	var statuses []Status
	add := func(st Status, code string) {
		statuses = append(statuses, st)
		f.Problems = append(f.Problems, code)
	}
	switch {
	case it.Enable && !found.Enabled:
		add(StatusDisabled, "disabled")
	case !it.Enable && found.Enabled:
		add(StatusMismatch, "enabled_unexpectedly")
	}
	switch {
	case it.Northbound && !found.Northbound:
		add(StatusNorthboundOff, "northbound_off")
	case !it.Northbound && found.Northbound:
		add(StatusMismatch, "northbound_unexpected")
	}
	if it.MinSeverity != "" {
		if want, ok1 := rank(it.MinSeverity); ok1 {
			if got, ok2 := rank(found.Severity); ok2 && got < want {
				add(StatusSeverityLow, "severity_below_min")
			}
		}
	}
	if it.MaxDebounceBegin != nil && found.DebounceBegin > *it.MaxDebounceBegin {
		add(StatusDebounce, "debounce_begin_exceeded")
	}
	if it.MaxDebounceEnd != nil && found.DebounceEnd > *it.MaxDebounceEnd {
		add(StatusDebounce, "debounce_end_exceeded")
	}
	if len(statuses) == 0 {
		f.Status = StatusCompliant
		return f
	}
	f.Status = statuses[0] // the first problem in the order flags, severity, debounce
	// Only the two flags can be switched on, and only towards "on".
	f.Remediable = it.Enable && it.Northbound && (!found.Enabled || !found.Northbound)
	return f
}

func auditThumbnail(s vdcm.AlarmSettings, want bool) Finding {
	f := Finding{Scope: ScopeThumbnail, Name: "Thumbnails enabled", Problems: []string{}, Expected: Setting{ThumbnailEnabled: bp(want)}}
	if s.Thumbnail == nil {
		f.Status = StatusUnknown
		f.Problems = append(f.Problems, "thumbnail_config_not_read")
		return f
	}
	f.Actual = &Setting{ThumbnailEnabled: bp(s.Thumbnail.Enabled)}
	if s.Thumbnail.Enabled == want {
		f.Status = StatusCompliant
		return f
	}
	f.Status = StatusMismatch
	f.Problems = append(f.Problems, "thumbnail_enable_differs")
	f.Remediable = true
	return f
}

func auditGenerateAlarms(s vdcm.AlarmSettings, want string) Finding {
	f := Finding{Scope: ScopeOptions, Name: "generateAlarms", Problems: []string{}, Expected: Setting{GenerateAlarms: want}}
	if s.XgressOptions == nil {
		f.Status = StatusUnknown
		f.Problems = append(f.Problems, "xgress_options_not_read")
		return f
	}
	f.Actual = &Setting{GenerateAlarms: s.XgressOptions.GenerateAlarms}
	if strings.EqualFold(s.XgressOptions.GenerateAlarms, want) {
		f.Status = StatusCompliant
		return f
	}
	f.Status = StatusMismatch
	f.Problems = append(f.Problems, "generate_alarms_differs")
	// Reported only: PATCH of generateAlarms is not a documented write path.
	return f
}
