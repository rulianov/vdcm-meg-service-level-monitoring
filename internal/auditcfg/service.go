package auditcfg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
)

// Triggers recorded with a result.
const (
	TriggerLoop        = "loop"
	TriggerAPI         = "api"
	TriggerRemediation = "remediation"
)

// ErrBusy is returned when an audit or remediation of the same vDCM is
// already running.
var ErrBusy = errors.New("an audit or remediation of this device is already running")

// SettingsReader reads the alarm settings with the read credential.
// *vdcm.Client implements it.
type SettingsReader interface {
	AlarmSettings(ctx context.Context) (vdcm.AlarmSettings, error)
}

// ReaderSource returns the shared read-only session of a vDCM.
type ReaderSource func(ctx context.Context, vdcmID string) (SettingsReader, error)

// SettingsWriter is the write path (vdcm.Writer implements it).
type SettingsWriter interface {
	PatchAlarmSettings(ctx context.Context, scope vdcm.AlarmScope, changes []vdcm.AlarmSettingChange) (vdcm.ChangeResult, error)
	SetThumbnailEnabled(ctx context.Context, enabled bool) (vdcm.ChangeResult, error)
	EnableRestMetrics(ctx context.Context, mode string) (vdcm.ChangeResult, error)
	Close()
}

// WriterSource opens a privileged session for a vDCM. It must return
// ErrNoPrivilegedCredential when there is none.
type WriterSource func(ctx context.Context, v *registry.VDCM) (SettingsWriter, error)

// Registry is the part of registry.Store the service uses.
type Registry interface {
	Get(ctx context.Context, id string) (*registry.VDCM, error)
}

// DriftAlarms raises and clears the monitor-origin alarm of a vDCM whose
// settings differ from the default profile.
type DriftAlarms interface {
	Raise(ctx context.Context, vdcmID string, d Drift) error
	Clear(ctx context.Context, vdcmID string) error
}

// Drift is what the drift alarm says.
type Drift struct {
	ProfileName string
	Drifted     int
	Required    int
	// AlarmsOnly is true when every drifted finding is an alarm (not an option).
	AlarmsOnly bool
	Findings   []Finding
}

// Message is the alarm text: "3 required alarms disabled".
func (d Drift) Message() string {
	if d.AlarmsOnly {
		if d.Drifted == 1 {
			return "1 required alarm disabled"
		}
		return fmt.Sprintf("%d required alarms disabled", d.Drifted)
	}
	if d.Drifted == 1 {
		return "1 alarm setting differs from the profile"
	}
	return fmt.Sprintf("%d alarm settings differ from the profile", d.Drifted)
}

// Service runs audits and remediations.
type Service struct {
	Store    Store
	Registry Registry
	Reader   ReaderSource
	Writer   WriterSource
	// Drift is optional; nil means no monitor alarm is raised.
	Drift DriftAlarms
	// AfterRun, when set, is called after a run that could read the device
	// (internal/readiness keeps the last read of RestConfig fresh with it). It
	// runs under the per-vDCM lock and must not call back into the service.
	AfterRun func(ctx context.Context, vdcmID string)
	Clock    clock.Clock
	Log      *slog.Logger

	locks sync.Map // vdcm id -> *sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// lock takes the per-vDCM lock without waiting.
func (s *Service) lock(id string) (unlock func(), ok bool) {
	v, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	m := v.(*sync.Mutex)
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
}

// Run audits one vDCM against every profile now, stores the results and keeps
// the drift alarm in step with the default profile. It returns the result for
// each profile. A device that cannot be read is an error and is stored as a
// failed attempt.
func (s *Service) Run(ctx context.Context, vdcmID, trigger string) ([]Result, error) {
	unlock, ok := s.lock(vdcmID)
	if !ok {
		return nil, ErrBusy
	}
	defer unlock()
	return s.runLocked(ctx, vdcmID, trigger)
}

func (s *Service) runLocked(ctx context.Context, vdcmID, trigger string) ([]Result, error) {
	profiles, err := s.Store.Profiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("load profiles: %w", err)
	}
	if len(profiles) == 0 {
		return nil, nil
	}
	at := s.now()
	settings, err := s.read(ctx, vdcmID)
	if err != nil {
		for _, p := range profiles {
			if serr := s.Store.SaveError(ctx, vdcmID, p.ID, errText(err), trigger, at); serr != nil {
				s.log().Warn("storing a failed audit", "vdcm", vdcmID, "error", serr.Error())
			}
		}
		return nil, err
	}
	if s.AfterRun != nil {
		s.AfterRun(ctx, vdcmID)
	}
	var out []Result
	var firstErr error
	for _, p := range profiles {
		r := Audit(settings, p)
		status := RunOK
		switch {
		case r.Required > 0 && r.Unknown == r.Required:
			// Nothing could be judged (every family of the profile was unreadable):
			// keep the last good findings and record the attempt as failed.
			msg := "none of the settings needed by the profile could be read"
			if len(r.Facts.MissingFamilies) > 0 {
				msg += " (unreadable: " + strings.Join(r.Facts.MissingFamilies, ", ") + ")"
			}
			if err := s.Store.SaveError(ctx, vdcmID, p.ID, msg, trigger, at); err != nil && firstErr == nil {
				firstErr = err
			}
			out = append(out, r)
			continue
		case r.Unknown > 0:
			status = RunPartial
		}
		if err := s.Store.SaveResult(ctx, vdcmID, r, status, trigger, at); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("store audit result: %w", err)
			}
			continue
		}
		out = append(out, r)
		if p.IsDefault {
			s.syncDriftAlarm(ctx, vdcmID, r)
		}
	}
	return out, firstErr
}

// read reads the alarm settings. A device of which no family can be read is an
// error, so that a 403 on everything is reported and not shown as compliant.
func (s *Service) read(ctx context.Context, vdcmID string) (vdcm.AlarmSettings, error) {
	rd, err := s.Reader(ctx, vdcmID)
	if err != nil {
		return vdcm.AlarmSettings{}, err
	}
	as, err := rd.AlarmSettings(ctx)
	if err != nil {
		return vdcm.AlarmSettings{}, err
	}
	if len(as.Missing) == len(vdcm.AlarmScopes) {
		var first error = vdcm.ErrDecode
		if len(as.Failures) > 0 {
			first = as.Failures[0].Err
		}
		return vdcm.AlarmSettings{}, fmt.Errorf("no alarm settings family could be read: %w", first)
	}
	return as, nil
}

func errText(err error) string {
	s := err.Error()
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

// syncDriftAlarm raises the drift alarm when the default profile has drifted
// alarms and clears it when it has none and nothing is unknown.
func (s *Service) syncDriftAlarm(ctx context.Context, vdcmID string, r Result) {
	if s.Drift == nil {
		return
	}
	var err error
	switch {
	case r.Drifted > 0:
		d := Drift{ProfileName: r.ProfileName, Drifted: r.Drifted, Required: r.Required, AlarmsOnly: true, Findings: r.DriftedFindings()}
		for _, f := range d.Findings {
			if f.Scope == ScopeThumbnail || f.Scope == ScopeOptions {
				d.AlarmsOnly = false
			}
		}
		err = s.Drift.Raise(ctx, vdcmID, d)
	case r.Unknown == 0:
		err = s.Drift.Clear(ctx, vdcmID)
	}
	if err != nil {
		s.log().Warn("updating the alarm-settings drift alarm", "vdcm", vdcmID, "error", err.Error())
	}
}

// ---- remediation --------------------------------------------------------------

// ItemRef names one finding (scope and alarm ID) to restrict a remediation to.
type ItemRef struct {
	Scope   string `json:"scope"`
	AlarmID int    `json:"alarmId"`
}

// Change is one setting the remediation switches.
type Change struct {
	Scope   string  `json:"scope"`
	AlarmID int     `json:"alarmId"`
	Name    string  `json:"name"`
	Before  Setting `json:"before"`
	After   Setting `json:"after"`
}

// Skipped is a finding the monitor does not change, with the reason.
type Skipped struct {
	Scope   string `json:"scope"`
	AlarmID int    `json:"alarmId"`
	Name    string `json:"name"`
	Status  Status `json:"status"`
	Reason  string `json:"reason"`
}

// Plan is the exact set of changes a remediation would make, from a fresh read.
type Plan struct {
	Profile Profile   `json:"-"`
	Changes []Change  `json:"changes"`
	Skipped []Skipped `json:"skipped"`
}

// PlanChanges derives the plan from an audit result. Only the two flags (and
// the thumbnail switch) are ever switched, and only towards what the profile
// requires; everything else drifted is listed as skipped with the reason.
func PlanChanges(r Result, only []ItemRef) Plan {
	p := Plan{Changes: []Change{}, Skipped: []Skipped{}}
	want := map[ItemRef]bool{}
	for _, o := range only {
		want[ItemRef{Scope: strings.ToLower(o.Scope), AlarmID: o.AlarmID}] = true
	}
	for _, f := range r.DriftedFindings() {
		if len(want) > 0 && !want[ItemRef{Scope: f.Scope, AlarmID: f.AlarmID}] {
			continue
		}
		if !f.Remediable || f.Actual == nil {
			p.Skipped = append(p.Skipped, Skipped{Scope: f.Scope, AlarmID: f.AlarmID, Name: f.Name, Status: f.Status, Reason: skipReason(f)})
			continue
		}
		c := Change{Scope: f.Scope, AlarmID: f.AlarmID, Name: f.Name}
		switch f.Scope {
		case ScopeThumbnail:
			c.Before = Setting{ThumbnailEnabled: f.Actual.ThumbnailEnabled}
			c.After = Setting{ThumbnailEnabled: f.Expected.ThumbnailEnabled}
		default:
			c.Before = Setting{Enable: f.Actual.Enable, Northbound: f.Actual.Northbound}
			c.After = Setting{Enable: f.Expected.Enable, Northbound: f.Expected.Northbound}
		}
		p.Changes = append(p.Changes, c)
	}
	return p
}

func skipReason(f Finding) string {
	switch f.Status {
	case StatusMissing:
		return "the device has no such alarm"
	case StatusSeverityLow:
		return "severity is reported, not changed by the monitor"
	case StatusDebounce:
		return "debounce is reported, not changed by the monitor"
	}
	if f.Scope == ScopeOptions {
		return "not changed by the monitor: PATCH of this setting is not a documented write path"
	}
	return "not changed by the monitor"
}

// Plan reads the device now and returns what remediating the profile would change.
func (s *Service) Plan(ctx context.Context, vdcmID string, p Profile, only []ItemRef) (Plan, Result, error) {
	as, err := s.read(ctx, vdcmID)
	if err != nil {
		return Plan{}, Result{}, err
	}
	r := Audit(as, p)
	plan := PlanChanges(r, only)
	plan.Profile = p
	return plan, r, nil
}

// Recorder receives one audit record per change attempt (action, target,
// before, after). The HTTP layer binds it to the caller and the audit log.
type Recorder func(action, target string, before, after any)

// Actions written to the audit log.
const (
	ActionPatch       = "alarm_settings.patch"
	ActionPatchFailed = "alarm_settings.patch_failed"
	// ActionRestConfigPatch and its failure are the audit records of a change of RestConfig.ApiMetricsMode.
	ActionRestConfigPatch       = "rest_config.patch"
	ActionRestConfigPatchFailed = "rest_config.patch_failed"
)

// Applied is one change that was written, with the values read back.
type Applied struct {
	Change
	Actual   Setting `json:"actual"`
	Verified bool    `json:"verified"`
}

// Failed is a change that was not written or not kept.
type Failed struct {
	Change
	Actual *Setting `json:"actual,omitempty"`
	Error  string   `json:"error"`
}

// Outcome is the result of applying a plan.
type Outcome struct {
	Applied []Applied `json:"applied"`
	Failed  []Failed  `json:"failed"`
	// Skipped are planned changes the device no longer needed (already as
	// required, or the alarm is gone) when it came to writing.
	Skipped []Skipped `json:"skipped"`
}

// Apply performs the plan with the privileged credential and re-audits the
// device afterwards. It refuses with ErrNoPrivilegedCredential before sending
// anything when the vDCM has none. Every change (written, unverified or failed)
// is passed to rec. The caller has already checked the confirmation.
func (s *Service) Apply(ctx context.Context, v *registry.VDCM, plan Plan, rec Recorder) (Outcome, error) {
	out := Outcome{Applied: []Applied{}, Failed: []Failed{}, Skipped: []Skipped{}}
	if s.Writer == nil {
		return out, ErrNoPrivilegedCredential
	}
	unlock, ok := s.lock(v.ID)
	if !ok {
		return out, ErrBusy
	}
	defer unlock()
	if len(plan.Changes) == 0 {
		return out, nil
	}
	w, err := s.Writer(ctx, v)
	if err != nil {
		return out, err
	}
	defer w.Close()

	byScope := map[string][]Change{}
	var scopes []string
	for _, c := range plan.Changes {
		if _, seen := byScope[c.Scope]; !seen {
			scopes = append(scopes, c.Scope)
		}
		byScope[c.Scope] = append(byScope[c.Scope], c)
	}
	sort.Strings(scopes)
	for _, sc := range scopes {
		changes := byScope[sc]
		switch sc {
		case ScopeThumbnail:
			s.applyThumbnail(ctx, v, w, changes[0], rec, &out)
			continue
		case ScopeMetrics:
			s.applyMetrics(ctx, v, w, changes[0], rec, &out)
			continue
		}
		s.applyAlarms(ctx, v, w, sc, changes, rec, &out)
	}
	// Read the device again with the read credential: the monitor's own view.
	if _, err := s.runLocked(ctx, v.ID, TriggerRemediation); err != nil {
		s.log().Warn("audit after remediation failed", "vdcm", v.ID, "error", err.Error())
	}
	return out, nil
}

func recordedAlarm(v *registry.VDCM, c Change, st Setting, extra map[string]any) map[string]any {
	m := map[string]any{"vdcmId": v.ID, "vdcmName": v.Name, "scope": c.Scope, "alarmId": c.AlarmID, "alarmName": c.Name,
		"enable": st.Enable, "enableNorthbound": st.Northbound}
	for k, val := range extra {
		m[k] = val
	}
	return m
}

func (s *Service) applyAlarms(ctx context.Context, v *registry.VDCM, w SettingsWriter, sc string, changes []Change, rec Recorder, out *Outcome) {
	scope, _ := vdcm.ParseAlarmScope(sc)
	req := make([]vdcm.AlarmSettingChange, 0, len(changes))
	for _, c := range changes {
		ch := vdcm.AlarmSettingChange{ID: c.AlarmID}
		if c.After.Enable != nil && (c.Before.Enable == nil || *c.Before.Enable != *c.After.Enable) {
			ch.Enabled = c.After.Enable
		}
		if c.After.Northbound != nil && (c.Before.Northbound == nil || *c.Before.Northbound != *c.After.Northbound) {
			ch.Northbound = c.After.Northbound
		}
		req = append(req, ch)
	}
	res, err := w.PatchAlarmSettings(ctx, scope, req)
	got := map[int]vdcm.AlarmChange{}
	for _, ac := range res.Changed {
		got[ac.ID] = ac
	}
	skippedNow := map[int]string{}
	for _, id := range res.Unchanged {
		skippedNow[id] = "already as required when written"
	}
	for _, id := range res.NotFound {
		skippedNow[id] = "the device no longer has this alarm"
	}
	for _, c := range changes {
		ac, wrote := got[c.AlarmID]
		actual := Setting{Enable: bp(ac.After.Enabled), Northbound: bp(ac.After.Northbound)}
		switch {
		case wrote && err == nil:
			out.Applied = append(out.Applied, Applied{Change: c, Actual: actual, Verified: res.Verified})
			rec(ActionPatch, v.MgmtHost, recordedAlarm(v, c, c.Before, nil), recordedAlarm(v, c, actual, map[string]any{"verified": true}))
		case wrote: // sent, but the device did not keep it (or could not be re-read)
			out.Failed = append(out.Failed, Failed{Change: c, Actual: &actual, Error: errText(err)})
			rec(ActionPatch, v.MgmtHost, recordedAlarm(v, c, c.Before, nil), recordedAlarm(v, c, actual, map[string]any{"verified": false, "error": errText(err)}))
		case err != nil:
			out.Failed = append(out.Failed, Failed{Change: c, Error: errText(err)})
			rec(ActionPatchFailed, v.MgmtHost, recordedAlarm(v, c, c.Before, nil), map[string]any{"vdcmId": v.ID, "scope": c.Scope, "alarmId": c.AlarmID, "error": errText(err)})
		default:
			reason := skippedNow[c.AlarmID]
			if reason == "" {
				reason = "not written"
			}
			out.Skipped = append(out.Skipped, Skipped{Scope: c.Scope, AlarmID: c.AlarmID, Name: c.Name, Status: StatusCompliant, Reason: reason})
		}
	}
}

func (s *Service) applyThumbnail(ctx context.Context, v *registry.VDCM, w SettingsWriter, c Change, rec Recorder, out *Outcome) {
	want := c.After.ThumbnailEnabled
	if want == nil {
		out.Failed = append(out.Failed, Failed{Change: c, Error: "no target value"})
		return
	}
	res, err := w.SetThumbnailEnabled(ctx, *want)
	rb := func(st Setting, extra map[string]any) map[string]any {
		m := map[string]any{"vdcmId": v.ID, "vdcmName": v.Name, "scope": ScopeThumbnail, "thumbnailEnabled": st.ThumbnailEnabled}
		for k, val := range extra {
			m[k] = val
		}
		return m
	}
	if res.Thumbnail != nil && res.Thumbnail.Changed {
		actual := Setting{ThumbnailEnabled: bp(res.Thumbnail.After.Enabled)}
		if err == nil {
			out.Applied = append(out.Applied, Applied{Change: c, Actual: actual, Verified: res.Verified})
			rec(ActionPatch, v.MgmtHost, rb(c.Before, nil), rb(actual, map[string]any{"verified": true}))
			return
		}
		out.Failed = append(out.Failed, Failed{Change: c, Actual: &actual, Error: errText(err)})
		rec(ActionPatch, v.MgmtHost, rb(c.Before, nil), rb(actual, map[string]any{"verified": false, "error": errText(err)}))
		return
	}
	if err != nil {
		out.Failed = append(out.Failed, Failed{Change: c, Error: errText(err)})
		rec(ActionPatchFailed, v.MgmtHost, rb(c.Before, nil), map[string]any{"vdcmId": v.ID, "scope": ScopeThumbnail, "error": errText(err)})
		return
	}
	out.Skipped = append(out.Skipped, Skipped{Scope: c.Scope, AlarmID: c.AlarmID, Name: c.Name, Status: StatusCompliant, Reason: "already as required when written"})
}

func (s *Service) applyMetrics(ctx context.Context, v *registry.VDCM, w SettingsWriter, c Change, rec Recorder, out *Outcome) {
	want := c.After.RestMetricsMode
	if want == "" {
		out.Failed = append(out.Failed, Failed{Change: c, Error: "no target value"})
		return
	}
	res, err := w.EnableRestMetrics(ctx, want)
	rb := func(mode string, extra map[string]any) map[string]any {
		m := map[string]any{"vdcmId": v.ID, "vdcmName": v.Name, "scope": ScopeMetrics, "apiMetricsMode": mode}
		for k, val := range extra {
			m[k] = val
		}
		return m
	}
	if res.RestMetrics != nil && res.RestMetrics.Changed {
		actual := Setting{RestMetricsMode: res.RestMetrics.After}
		if err == nil {
			out.Applied = append(out.Applied, Applied{Change: c, Actual: actual, Verified: res.Verified})
			rec(ActionRestConfigPatch, v.MgmtHost, rb(c.Before.RestMetricsMode, nil), rb(actual.RestMetricsMode, map[string]any{"verified": true}))
			return
		}
		out.Failed = append(out.Failed, Failed{Change: c, Actual: &actual, Error: errText(err)})
		rec(ActionRestConfigPatch, v.MgmtHost, rb(c.Before.RestMetricsMode, nil), rb(actual.RestMetricsMode, map[string]any{"verified": false, "error": errText(err)}))
		return
	}
	if err != nil {
		out.Failed = append(out.Failed, Failed{Change: c, Error: errText(err)})
		rec(ActionRestConfigPatchFailed, v.MgmtHost, rb(c.Before.RestMetricsMode, nil), map[string]any{"vdcmId": v.ID, "scope": ScopeMetrics, "error": errText(err)})
		return
	}
	out.Skipped = append(out.Skipped, Skipped{Scope: c.Scope, AlarmID: c.AlarmID, Name: c.Name, Status: StatusCompliant, Reason: "already as required when written"})
}

// DisplayName is the name the typed confirmation must match: the registered
// name, else the device name, else the address (as the collector labels it).
func DisplayName(v *registry.VDCM) string {
	switch {
	case v.Name != "":
		return v.Name
	case v.DeviceName != "":
		return v.DeviceName
	}
	return v.MgmtHost
}
