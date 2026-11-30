package readiness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
)

// AuditAction is the audit-log action written once per real run.
const AuditAction = "vdcm.enable_monitoring"

// Service computes the readiness of vDCMs and switches the missing items on.
type Service struct {
	// Audit does the reading (Plan, Run) and the writing (Apply) of alarms and thumbnails, and
	// of the metrics exposure through its scope "metrics". Its Writer source is the privileged
	// credential; nothing here falls back to the read credential for a write.
	Audit    *auditcfg.Service
	Registry auditcfg.Registry
	Probe    *MetricsProbe
	// Record writes an audit-log entry (auth.Service.Audit); nil disables it.
	Record func(ctx context.Context, p *auth.Principal, action, target string, before, after any)
	// OnChange is called after a real run in which something was switched (done or unverified),
	// with the items: the API process drops what it remembers about the device's thumbnails and
	// asks for a new discovery.
	OnChange func(vdcmID string, items []Item)
	// WantedMetricsMode is the ApiMetricsMode written to a device where it is Disabled
	// (default WantedMetricsMode).
	WantedMetricsMode string
	// Timeout bounds one vDCM of a run (default 90 s); BulkTimeout the whole bulk call (default 100 s).
	Timeout     time.Duration
	BulkTimeout time.Duration
	// BulkParallel is how many vDCMs of a bulk call are handled at the same time (default 6).
	BulkParallel int
	Clock        clock.Clock
	Log          *slog.Logger

	locks sync.Map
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

func (s *Service) wantedMode() string {
	if vdcm.ValidEnabledMetricsMode(s.WantedMetricsMode) {
		return s.WantedMetricsMode
	}
	return WantedMetricsMode
}

func (s *Service) lock(id string) (func(), bool) {
	v, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	m := v.(*sync.Mutex)
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
}

func ref(v *registry.VDCM, detail bool) VDCMRef {
	r := VDCMRef{ID: v.ID, Name: auditcfg.DisplayName(v), MgmtHost: v.MgmtHost, Enabled: v.Enabled}
	if detail {
		has := v.HasPrivPass
		r.HasPrivilegedCredential = &has
	}
	return r
}

// canEnable says whether the monitor could write to the device now, from what the registry knows.
func (s *Service) canEnable(v *registry.VDCM, dryRun bool) *Refusal {
	switch {
	case !v.Enabled:
		return &Refusal{ReasonVDCMDisabled, "This device is disabled in the registry, so the monitor does not talk to it."}
	case v.RESTState != "up":
		state := v.RESTState
		if state == "" {
			state = "unknown"
		}
		return &Refusal{ReasonRESTDown, "The REST API of this device is not up (state: " + state + "), so nothing can be read or switched."}
	case s.Audit == nil || s.Audit.Writer == nil:
		return &Refusal{ReasonNoMasterKey, "Switching settings on is not available: the monitor has no master key to decrypt credentials."}
	case !dryRun && !v.HasPrivPass:
		return &Refusal{ReasonNoPrivileged, "No privileged (Rest user) credential is stored for this device. Add one on the device page; the read account is never used to write."}
	}
	return nil
}

// ---- state --------------------------------------------------------------------

// Status returns the readiness from stored facts only: the last alarm-settings audit and the last
// read of RestConfig. It never contacts the device.
func (s *Service) Status(ctx context.Context, v *registry.VDCM) (Readiness, error) {
	r := Readiness{VDCM: ref(v, true), Items: []ItemState{}}
	if rf := s.canEnable(v, false); rf != nil {
		r.CanEnableCode, r.CanEnableReason = rf.Code, rf.Message
	} else {
		r.CanEnable = true
	}
	var stored *auditcfg.Stored
	var prof *auditcfg.Profile
	p, err := s.Audit.Store.Profile(ctx, "")
	switch {
	case errors.Is(err, auditcfg.ErrNotFound):
	case err != nil:
		return r, err
	default:
		prof = p
		st, err := s.Audit.Store.Latest(ctx, v.ID, p.ID)
		switch {
		case errors.Is(err, auditcfg.ErrNotFound):
		case err != nil:
			return r, err
		default:
			stored = st
		}
	}
	var fact *MetricsFact
	if s.Probe != nil && s.Probe.Store != nil {
		fact, err = s.Probe.Store.Metrics(ctx, v.ID)
		if err != nil {
			return r, err
		}
	}
	r.Items = []ItemState{alarmsState(prof, stored), thumbnailState(stored), s.metricsState(fact)}
	r.Overall = overall(r.Items)
	return r, nil
}

func overall(items []ItemState) State {
	state := StateOK
	for _, it := range items {
		switch it.State {
		case StateNeedsEnable:
			return StateNeedsEnable
		case StateUnknown:
			state = StateUnknown
		}
	}
	return state
}

func isAlarmScope(scope string) bool {
	_, ok := vdcm.ParseAlarmScope(scope)
	return ok
}

const neverAudited = "The alarm settings of this device have not been read yet. Use Check now."

func alarmsState(prof *auditcfg.Profile, st *auditcfg.Stored) ItemState {
	is := ItemState{Item: ItemAlarms, Label: ItemAlarms.Label(), Source: "none", Wanted: "enable and enableNorthbound on every alarm of the audit profile"}
	if prof == nil {
		is.State, is.ReasonCode, is.Reason = StateNotSupported, ReasonNoProfile, "No default alarm-settings profile is defined, so the monitor does not know which alarms it needs."
		return is
	}
	is.Wanted = fmt.Sprintf("enable and enableNorthbound on the alarms of the profile %q", prof.Name)
	if st == nil || st.Status == auditcfg.RunNever {
		is.State, is.ReasonCode, is.Reason = StateUnknown, ReasonNeverChecked, neverAudited
		return is
	}
	is.Source, is.CheckedAt = "audit", st.CheckedAt
	if st.CheckedAt == nil {
		is.State, is.ReasonCode = StateUnknown, ReasonNotRead
		is.Reason = "The alarm settings could not be read" + suffix(st.Error) + ". Use Check now."
		return is
	}
	var required, drifted, fixable, unknown int
	for _, f := range st.Findings {
		if !isAlarmScope(f.Scope) {
			continue
		}
		required++
		switch {
		case f.Status == auditcfg.StatusCompliant:
		case f.Status == auditcfg.StatusUnknown:
			unknown++
		default:
			drifted++
			if f.Remediable {
				fixable++
			}
		}
	}
	is.Current = fmt.Sprintf("%d of %d required alarms are not enabled and sent northbound", drifted, required)
	switch {
	case fixable > 0:
		is.State, is.ReasonCode = StateNeedsEnable, reasonAlarmsOff
		is.Reason = fmt.Sprintf("%d of %d required alarms are off or not sent northbound, so the monitor never sees them.", fixable, required)
		is.Change = fmt.Sprintf("alarm settings: set enable and enableNorthbound on %d alarm(s) (PATCH /api/v2/AlarmSettings/...)", fixable)
	case drifted > 0:
		is.State, is.ReasonCode = StateNotSupported, ReasonNoProfile
		is.Reason = fmt.Sprintf("%d required alarms are missing on the device or differ in severity or debounce; the monitor does not change those.", drifted)
	case unknown > 0:
		is.State, is.ReasonCode = StateUnknown, reasonSomeUnreadable
		is.Reason = fmt.Sprintf("%d required alarms could not be judged because their settings could not be read.", unknown)
	default:
		is.State, is.ReasonCode = StateOK, reasonCompliant
		is.Current = fmt.Sprintf("all %d required alarms are enabled and sent northbound", required)
	}
	return is
}

func thumbnailState(st *auditcfg.Stored) ItemState {
	is := ItemState{Item: ItemThumbnails, Label: ItemThumbnails.Label(), Source: "none", Wanted: "thumbnail service enabled"}
	if st == nil || st.Status == auditcfg.RunNever || st.CheckedAt == nil {
		is.State, is.ReasonCode = StateUnknown, ReasonNeverChecked
		is.Reason = "The thumbnail setting of this device has not been read yet. Use Check now."
		return is
	}
	is.Source, is.CheckedAt = "audit", st.CheckedAt
	switch en := st.Facts.ThumbnailEnabled; {
	case en == nil:
		is.State, is.ReasonCode = StateUnknown, ReasonNotRead
		is.Reason = "The thumbnail configuration could not be read (Node Configuration, thumbnail). Use Check now."
	case *en:
		is.State, is.ReasonCode, is.Current = StateOK, reasonCompliant, "enabled"
	default:
		is.State, is.ReasonCode, is.Current = StateNeedsEnable, reasonThumbsOff, "disabled"
		is.Reason = "The thumbnail service is switched off on the device, so the monitor can show no pictures of its streams."
		is.Change = "PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail {\"thumbnail\":{\"enable\":true}}"
	}
	return is
}

func (s *Service) metricsState(f *MetricsFact) ItemState {
	mode := s.wantedMode()
	is := ItemState{Item: ItemMetrics, Label: ItemMetrics.Label(), Source: "none", Wanted: "REST metrics exposed (ApiMetricsMode other than Disabled; the monitor sets " + mode + ")"}
	if f == nil {
		is.State, is.ReasonCode = StateUnknown, ReasonNeverChecked
		is.Reason = "RestConfig of this device has not been read yet. Use Check now."
		return is
	}
	t := f.CheckedAt
	is.Source, is.CheckedAt = "rest_config", &t
	switch {
	case !f.Readable:
		is.State, is.ReasonCode = StateUnknown, ReasonNotRead
		is.Reason = "RestConfig could not be read" + suffix(f.Error) + ". Use Check now."
	case f.Mode == "":
		is.State, is.ReasonCode = StateNotSupported, ReasonOldRelease
		is.Reason = "This vDCM release does not report ApiMetricsMode (it was added in V22_02_00), so the setting cannot be changed."
	case f.Exposed():
		is.State, is.ReasonCode, is.Current = StateOK, reasonCompliant, "ApiMetricsMode = "+f.Mode
	default:
		is.State, is.ReasonCode, is.Current = StateNeedsEnable, reasonMetricsOff, "ApiMetricsMode = "+f.Mode
		is.Reason = "The REST metric calls (/metrics/system, /metrics/application) answer 409 while ApiMetricsMode is Disabled."
		is.Change = fmt.Sprintf("PATCH /api/RestConfig {\"ApiMetricsMode\":%q}", mode)
	}
	return is
}

func suffix(msg string) string {
	if msg == "" {
		return ""
	}
	return " (" + msg + ")"
}

// Check reads the device now with the read credential (the alarm-settings audit and RestConfig),
// stores both and returns the readiness. It writes nothing to the device.
func (s *Service) Check(ctx context.Context, v *registry.VDCM) (Readiness, error) {
	if !v.Enabled {
		return Readiness{}, &RefusedError{Refusal{ReasonVDCMDisabled, "This device is disabled in the registry, so the monitor does not talk to it."}}
	}
	if _, err := s.Audit.Run(ctx, v.ID, auditcfg.TriggerAPI); err != nil {
		return Readiness{}, err
	}
	if s.Probe != nil {
		_, _ = s.Probe.Read(ctx, v.ID) // the failure is stored and shown as the item's state
	}
	r, err := s.Status(ctx, v)
	if err != nil {
		return r, err
	}
	r.Checked = true
	for i := range r.Items {
		if r.Items[i].Source != "none" {
			r.Items[i].Source = "live"
		}
	}
	return r, nil
}

// ---- enabling -----------------------------------------------------------------

func (s *Service) validate(req EnableRequest) ([]Item, error) {
	if len(req.Items) == 0 {
		return nil, &InvalidError{"items", "choose at least one of alarms, thumbnails, metrics"}
	}
	seen := map[Item]bool{}
	for _, it := range req.Items {
		if !it.valid() {
			return nil, &InvalidError{"items", fmt.Sprintf("unknown item %q: use alarms, thumbnails or metrics", string(it))}
		}
		if seen[it] {
			return nil, &InvalidError{"items", fmt.Sprintf("%q is listed twice", string(it))}
		}
		seen[it] = true
	}
	reason := strings.TrimSpace(req.Reason)
	switch n := len([]rune(reason)); {
	case n < 3:
		return nil, &InvalidError{"reason", "give the reason (at least 3 characters); it goes to the audit log"}
	case n > 500:
		return nil, &InvalidError{"reason", "at most 500 characters"}
	case !req.DryRun && !req.Confirm:
		return nil, &InvalidError{"confirm", "send confirm: true to switch the settings on"}
	}
	var out []Item
	for _, it := range AllItems { // display order, whatever the request order
		if seen[it] {
			out = append(out, it)
		}
	}
	return out, nil
}

// HasAlarms reports whether the request switches alarms (which needs the administrator role).
func (r EnableRequest) HasAlarms() bool {
	for _, it := range r.Items {
		if it == ItemAlarms {
			return true
		}
	}
	return false
}

// Enable switches the chosen items of one vDCM on (or, with DryRun, reports what it would do). A
// request problem is an *InvalidError. Everything else, refusals included, is a RunResult.
func (s *Service) Enable(ctx context.Context, p *auth.Principal, v *registry.VDCM, req EnableRequest) (RunResult, error) {
	items, err := s.validate(req)
	if err != nil {
		return RunResult{}, err
	}
	return s.run(ctx, p, v, items, req), nil
}

func refused(v *registry.VDCM, dry bool, code, msg string) RunResult {
	return RunResult{VDCM: ref(v, true), DryRun: dry, Status: "refused", Refused: &Refusal{code, msg}, Items: []ItemResult{}}
}

func (s *Service) run(ctx context.Context, p *auth.Principal, v *registry.VDCM, items []Item, req EnableRequest) RunResult {
	if rf := s.canEnable(v, req.DryRun); rf != nil {
		return refused(v, req.DryRun, rf.Code, rf.Message)
	}
	unlock, ok := s.lock(v.ID)
	if !ok {
		return refused(v, req.DryRun, ReasonBusy, "Another switch-on or audit of this device is running. Try again in a moment.")
	}
	defer unlock()
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pr, err := s.prepare(ctx, v, items)
	if err != nil {
		code, msg := ReasonReadFailed, "The device could not be read: "+readError(err)
		if errors.Is(err, context.DeadlineExceeded) {
			code = ReasonTimeout
		}
		return refused(v, req.DryRun, code, msg)
	}
	res := RunResult{VDCM: ref(v, true), DryRun: req.DryRun, Items: []ItemResult{}}

	if req.DryRun {
		for _, it := range items {
			res.Items = append(res.Items, *pr.results[it])
		}
		res.Status = string(worst(res.Items))
		return res
	}

	reason := strings.TrimSpace(req.Reason)
	rec := func(action, target string, before, after any) {
		if s.Record != nil {
			s.Record(ctx, p, action, target, withReason(before, reason), withReason(after, reason))
		}
	}
	var out auditcfg.Outcome
	if len(pr.plan.Changes) > 0 {
		out, err = s.Audit.Apply(ctx, v, pr.plan, rec)
		switch {
		case errors.Is(err, auditcfg.ErrBusy):
			return refused(v, false, ReasonBusy, "An alarm-settings audit of this device is running. Try again in a moment.")
		case errors.Is(err, auditcfg.ErrNoPrivilegedCredential):
			return refused(v, false, ReasonNoPrivileged, "No usable privileged (Rest user) credential is stored for this device: "+err.Error())
		case err != nil:
			// Nothing was written: the session could not be opened.
			for _, it := range items {
				if r := pr.results[it]; r.Status == StatusPlanned {
					*r = ItemResult{Item: it, Label: it.Label(), Status: StatusFailed, Message: "The write session could not be opened: " + readError(err)}
				}
			}
			out = auditcfg.Outcome{}
		}
	} else if _, err := s.Audit.Run(ctx, v.ID, auditcfg.TriggerRemediation); err != nil {
		// Apply refreshes the stored audit itself; with nothing to apply it is refreshed here.
		s.log().Warn("audit after a switch-on without changes failed", "vdcm", v.ID, "error", err.Error())
	}
	pr.settle(out)
	for _, it := range items {
		res.Items = append(res.Items, *pr.results[it])
	}
	res.Status = string(worst(res.Items))

	changed := changedItems(res.Items)
	if pr.results[ItemMetrics] != nil && s.Probe != nil && len(pr.plan.Changes) > 0 {
		_, _ = s.Probe.Read(ctx, v.ID) // the stored fact follows what the device now says
	}
	if st, err := s.Status(ctx, v); err == nil {
		res.Readiness = &st
	}
	s.record(ctx, p, v, items, reason, res)
	if len(changed) > 0 && s.OnChange != nil {
		s.OnChange(v.ID, changed)
	}
	return res
}

// withReason adds the operator's reason to an audit record of a single setting.
func withReason(v any, reason string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	c := make(map[string]any, len(m)+2)
	for k, val := range m {
		c[k] = val
	}
	c["reason"], c["via"] = reason, "monitoring readiness"
	return c
}

func changedItems(rs []ItemResult) []Item {
	var out []Item
	for _, r := range rs {
		if r.Status == StatusDone || r.Status == StatusUnverified {
			out = append(out, r.Item)
		}
	}
	return out
}

// record writes the one audit entry of a real run: who (the audit log adds the user and address),
// which vDCM, which items, the result of each, and the reason. No credential is part of it.
func (s *Service) record(ctx context.Context, p *auth.Principal, v *registry.VDCM, items []Item, reason string, res RunResult) {
	if s.Record == nil {
		return
	}
	type itemOut struct {
		Item    Item   `json:"item"`
		Status  Status `json:"status"`
		Before  string `json:"before,omitempty"`
		After   string `json:"after,omitempty"`
		Message string `json:"message"`
	}
	results := make([]itemOut, 0, len(res.Items))
	for _, r := range res.Items {
		results = append(results, itemOut{r.Item, r.Status, r.Before, r.After, r.Message})
	}
	before := map[string]any{"vdcmId": v.ID, "vdcmName": auditcfg.DisplayName(v), "mgmtHost": v.MgmtHost, "items": items, "reason": reason}
	after := map[string]any{"status": res.Status, "results": results}
	s.Record(ctx, p, AuditAction, v.MgmtHost, before, after)
}

// ---- bulk ---------------------------------------------------------------------

// EnableMany runs Enable on several vDCMs, a few at a time, and carries on after a failure. The
// request is validated as a whole; each vDCM then has a result of its own.
func (s *Service) EnableMany(ctx context.Context, p *auth.Principal, req BulkRequest) (BulkResult, error) {
	items, err := s.validate(req.EnableRequest)
	if err != nil {
		return BulkResult{}, err
	}
	switch {
	case len(req.VDCMIDs) == 0:
		return BulkResult{}, &InvalidError{"vdcmIds", "choose at least one device"}
	case len(req.VDCMIDs) > MaxBulk:
		return BulkResult{}, &InvalidError{"vdcmIds", fmt.Sprintf("at most %d devices per call", MaxBulk)}
	}
	seen := map[string]bool{}
	for _, id := range req.VDCMIDs {
		if strings.TrimSpace(id) == "" {
			return BulkResult{}, &InvalidError{"vdcmIds", "an id is empty"}
		}
		if seen[id] {
			return BulkResult{}, &InvalidError{"vdcmIds", fmt.Sprintf("%q is listed twice", id)}
		}
		seen[id] = true
	}
	total := s.BulkTimeout
	if total <= 0 {
		total = 100 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()
	par := s.BulkParallel
	if par <= 0 {
		par = 6
	}
	results := make([]RunResult, len(req.VDCMIDs))
	sem := make(chan struct{}, par)
	var wg sync.WaitGroup
	for i, id := range req.VDCMIDs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = RunResult{VDCM: VDCMRef{ID: id}, DryRun: req.DryRun, Status: "refused", Items: []ItemResult{},
					Refused: &Refusal{ReasonTimeout, "The call ran out of time before this device was reached; nothing was done. Run it again for the devices that are left."}}
				return
			}
			v, err := s.Registry.Get(ctx, id)
			if err != nil || v == nil {
				results[i] = RunResult{VDCM: VDCMRef{ID: id}, DryRun: req.DryRun, Status: "refused", Items: []ItemResult{},
					Refused: &Refusal{ReasonNotFound, "No such device."}}
				return
			}
			results[i] = s.run(ctx, p, v, items, req.EnableRequest)
		}()
	}
	wg.Wait()
	out := BulkResult{DryRun: req.DryRun, Items: items, Results: results, Totals: BulkTotals{VDCMs: len(results)}}
	for _, r := range results {
		switch r.Status {
		case "refused":
			out.Totals.Refused++
		case string(StatusFailed):
			out.Totals.Failed++
		case string(StatusUnverified):
			out.Totals.Unverified++
		case string(StatusDone):
			out.Totals.Done++
		case string(StatusPlanned):
			out.Totals.Planned++
		default:
			out.Totals.Unchanged++
		}
	}
	return out, nil
}
