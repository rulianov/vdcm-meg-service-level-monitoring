package health

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"vdcm-monitor/internal/alarm"
)

// Thresholds are the limits the monitor-origin host alarms use. The defaults
// are deliberately loose: an alarm here means somebody should look, and a lab
// full of idle hardware must stay quiet. The configurable rule catalogue of
// docs/TASKS.md M5-04 supersedes them when it exists.
type Thresholds struct {
	// DiskWarnPercent and DiskMajorPercent are the used share of a filesystem.
	DiskWarnPercent  float64
	DiskMajorPercent float64
	// MemoryLowPercent is the available share of RAM below which memory_low is raised.
	MemoryLowPercent float64
	// TempMarginC is how far below its own critical limit a sensor may be
	// before temperature_high is raised; TempFallbackC applies to sensors
	// with no critical limit.
	TempMarginC   float64
	TempFallbackC float64
	// SkewWarn and SkewMajor are the clock skew against the monitor.
	SkewWarn  time.Duration
	SkewMajor time.Duration
	// UnsyncedGrace is how long after boot an unsynchronised clock is expected.
	UnsyncedGrace time.Duration
	// RestartWindow is how long a core process restart keeps its alarm;
	// CrashLoopRestarts within CrashLoopWindow raise it to major.
	RestartWindow     time.Duration
	CrashLoopRestarts int
	CrashLoopWindow   time.Duration
	// StoppedKeep is how long a core process that is missing keeps raising
	// process_down; after that it is taken to have been removed on purpose.
	StoppedKeep time.Duration
	// StaleAfter is how old the host summary may be before the host alarms
	// are left as they are (the metrics_stale alarm reports the cause).
	StaleAfter time.Duration
	// StatusStaleAfter is the same for the device status.
	StatusStaleAfter time.Duration
	// ErrorRate is the receive plus transmit error or drop rate per second
	// on one interface that raises interface_errors.
	ErrorRate float64
}

// DefaultThresholds returns the defaults.
func DefaultThresholds() Thresholds {
	return Thresholds{
		DiskWarnPercent: 90, DiskMajorPercent: 95,
		MemoryLowPercent: 5,
		TempMarginC:      2, TempFallbackC: 95,
		SkewWarn: 5 * time.Second, SkewMajor: 60 * time.Second,
		UnsyncedGrace:     15 * time.Minute,
		RestartWindow:     10 * time.Minute,
		CrashLoopRestarts: 3, CrashLoopWindow: time.Hour,
		StoppedKeep:      time.Hour,
		StaleAfter:       2 * time.Minute,
		StatusStaleAfter: 3 * time.Minute,
		ErrorRate:        10,
	}
}

// Keys of the alarms, below alarm.HostPrefix. A key with a "|" carries the
// thing it is about after it.
const (
	KeyBondDegraded   = "bond_degraded|"
	KeyInterfaceDown  = "interface_down|"
	KeyInterfaceErrs  = "interface_errors|"
	KeyDiskFull       = "disk_full|"
	KeyMemoryLow      = "memory_low"
	KeyTemperature    = "temperature_high"
	KeyMemoryErrors   = "memory_errors"
	KeyClockSkew      = "clock_skew"
	KeyTimeUnsynced   = "time_unsynced"
	KeyProcessRestart = "process_restart|"
	KeyProcessDown    = "process_down|"
	KeyLicenceExpiry  = "licence_expiring"
	KeyLicenceState   = "licence_state"
	KeyLicenceLease   = "licence_lease"
	KeyNodeFailure    = "node_operational_failure"
	KeyAppFailure     = "app_operational_failure|"
	KeyPortLinkLoss   = "port_link_loss|"
	KeyCAProxy        = "ca_proxy_disconnected|"
	KeyPackager       = "packager_alarmed|"
	KeyProcessingLoss = "processing_status|"
)

// Input is the current state Conditions evaluates.
type Input struct {
	Now time.Time
	// Host, Interfaces and Processes are nil until the first host scrape.
	Snapshot *Snapshot
	// Skew is the device clock minus the monitor clock from the last full
	// snapshot; nil when not measured.
	Skew *time.Duration
	// Restarts are the process restarts of the last hour, per process, as
	// observed (time of each).
	Restarts map[string][]time.Time
	App      *AppView
	Slow     *SlowView
}

// Conditions returns the monitor alarms that hold for a vDCM now and the key
// prefixes whose state cannot be told (no fresh data), which Reconcile leaves
// alone. See the Key constants for the alarms and DefaultThresholds for the
// limits.
func Conditions(in Input, th Thresholds) (desired []alarm.Condition, keep []string) {
	hostKeys := []string{KeyBondDegraded, KeyInterfaceDown, KeyInterfaceErrs, KeyDiskFull, KeyMemoryLow, KeyTemperature,
		KeyMemoryErrors, KeyClockSkew, KeyTimeUnsynced, KeyProcessRestart, KeyProcessDown}
	appKeys := []string{KeyNodeFailure, KeyAppFailure, KeyPortLinkLoss, KeyCAProxy, KeyPackager, KeyProcessingLoss}
	slowKeys := []string{KeyLicenceExpiry, KeyLicenceState, KeyLicenceLease}

	if in.Snapshot == nil || in.Now.Sub(in.Snapshot.Host.ObservedAt) > th.StaleAfter {
		keep = append(keep, hostKeys...)
	} else {
		desired = append(desired, hostConditions(in, th)...)
		if in.Skew == nil {
			keep = append(keep, KeyClockSkew) // not measured yet
		}
	}
	if in.App == nil || in.Now.Sub(in.App.ObservedAt) > th.StatusStaleAfter {
		keep = append(keep, appKeys...)
	} else {
		desired = append(desired, appConditions(in.App)...)
		keep = append(keep, unreadStatusKeys(in.App)...)
	}
	// Facts read hourly are good for a day.
	if in.Slow == nil || in.Slow.Licence == nil || in.Now.Sub(in.Slow.ObservedAt) > 24*time.Hour {
		keep = append(keep, slowKeys...)
	} else {
		desired = append(desired, licenceConditions(in.Now, in.Slow)...)
	}
	sort.Slice(desired, func(i, j int) bool { return desired[i].Key < desired[j].Key })
	return desired, keep
}

func cond(key, name string, sev alarm.Severity, cat alarm.Category, subject string, detail map[string]any) alarm.Condition {
	return alarm.Condition{Key: key, Name: name, Severity: sev, Category: cat, Subject: subject, Detail: detail}
}

func hostConditions(in Input, th Thresholds) []alarm.Condition {
	var out []alarm.Condition
	snap := in.Snapshot
	h := snap.Host

	// Bonds: a bond that runs on fewer members than configured has lost its
	// redundancy; a bond or member that is down is reported with it.
	downBond := map[string]bool{}
	for _, b := range snap.Interfaces.Bonds {
		if !b.Degraded {
			continue
		}
		subject := fmt.Sprintf("Bond %s runs on %d of %d members", b.Name, b.Active, b.Configured)
		if len(b.MembersDown) > 0 {
			subject += " (down: " + strings.Join(b.MembersDown, ", ") + ")"
		}
		out = append(out, cond(KeyBondDegraded+b.Name, "bond_degraded", alarm.SevWarning, alarm.CatRedundancy, subject,
			map[string]any{"bond": b.Name, "active": b.Active, "configured": b.Configured, "membersDown": b.MembersDown}))
		downBond[b.Name] = true
	}
	for _, i := range snap.Interfaces.Interfaces {
		if i.Kind == "virtual" {
			continue
		}
		// Only a bond itself going down is an alarm of its own; a down member
		// is part of bond_degraded, and a down port that is not in a bond may
		// simply be unused.
		if i.Role == "master" && i.State == "down" {
			out = append(out, cond(KeyInterfaceDown+i.Name, "interface_down", alarm.SevMajor, alarm.CatEquipment,
				fmt.Sprintf("Bond %s is down", i.Name), map[string]any{"interface": i.Name, "role": i.Role}))
		}
		if i.State == "up" {
			errs := sumPtr(i.RxErrorsPerS, i.TxErrorsPerS, i.RxDropsPerS, i.TxDropsPerS)
			if errs >= th.ErrorRate {
				out = append(out, cond(KeyInterfaceErrs+i.Name, "interface_errors", alarm.SevWarning, alarm.CatEquipment,
					fmt.Sprintf("Interface %s: %.0f errors and drops per second", i.Name, errs),
					map[string]any{"interface": i.Name, "perSecond": math.Round(errs)}))
			}
		}
	}

	for _, d := range h.Disks {
		if d.ReadOnly || d.UsedPercent < th.DiskWarnPercent {
			continue
		}
		sev, cat := alarm.SevWarning, alarm.CatOther
		if d.UsedPercent >= th.DiskMajorPercent {
			sev, cat = alarm.SevMajor, alarm.CatEquipment
		}
		out = append(out, cond(KeyDiskFull+d.Mountpoint, "disk_full", sev, cat,
			fmt.Sprintf("Filesystem %s is %.0f %% full", d.Mountpoint, d.UsedPercent),
			map[string]any{"mountpoint": d.Mountpoint, "device": d.Device, "usedPercent": d.UsedPercent, "sizeBytes": d.SizeBytes, "availBytes": d.AvailBytes}))
	}

	if h.Memory.TotalBytes > 0 {
		avail := 100 * h.Memory.AvailableBytes / h.Memory.TotalBytes
		if avail < th.MemoryLowPercent {
			out = append(out, cond(KeyMemoryLow, "memory_low", alarm.SevWarning, alarm.CatOther,
				fmt.Sprintf("Only %.1f %% of the memory is available", avail),
				map[string]any{"availablePercent": math.Round(avail*10) / 10, "availableBytes": h.Memory.AvailableBytes, "totalBytes": h.Memory.TotalBytes}))
		}
	}

	if t := hotSensor(h.Temperatures, th); t != nil {
		out = append(out, cond(KeyTemperature, "temperature_high", alarm.SevWarning, alarm.CatEquipment,
			fmt.Sprintf("%s is at %.0f °C", sensorName(*t), t.Celsius),
			map[string]any{"chip": t.Chip, "sensor": t.Sensor, "label": t.Label, "celsius": t.Celsius, "critCelsius": t.CritC}))
	}

	if h.MemoryErrors != nil && h.MemoryErrors.Uncorrectable > 0 {
		out = append(out, cond(KeyMemoryErrors, "memory_errors", alarm.SevMajor, alarm.CatOther,
			fmt.Sprintf("%.0f uncorrectable memory errors since boot", h.MemoryErrors.Uncorrectable),
			map[string]any{"uncorrectable": h.MemoryErrors.Uncorrectable, "correctable": h.MemoryErrors.Correctable}))
	}

	if in.Skew != nil {
		abs := *in.Skew
		if abs < 0 {
			abs = -abs
		}
		if abs >= th.SkewWarn {
			sev := alarm.SevWarning
			if abs >= th.SkewMajor {
				sev = alarm.SevMajor
			}
			out = append(out, cond(KeyClockSkew, "clock_skew", sev, alarm.CatTiming,
				fmt.Sprintf("Device clock differs from the monitor by %s", in.Skew.Round(100*time.Millisecond)),
				map[string]any{"skewMs": in.Skew.Milliseconds()}))
		}
	}
	if h.TimeSync.Synced != nil && !*h.TimeSync.Synced {
		grace := h.UptimeSeconds == nil || time.Duration(*h.UptimeSeconds)*time.Second > th.UnsyncedGrace
		if grace {
			out = append(out, cond(KeyTimeUnsynced, "time_unsynced", alarm.SevWarning, alarm.CatTiming,
				"The kernel reports the clock as not synchronised", map[string]any{}))
		}
	}

	// Core processes: a restart in the last RestartWindow, a crash loop, or a
	// process that is gone.
	for name, times := range in.Restarts {
		if !CoreProcess(name) {
			continue
		}
		recent, loop := 0, 0
		var last time.Time
		for _, t := range times {
			if in.Now.Sub(t) <= th.RestartWindow {
				recent++
			}
			if in.Now.Sub(t) <= th.CrashLoopWindow {
				loop++
			}
			if t.After(last) {
				last = t
			}
		}
		if recent == 0 {
			continue
		}
		sev := alarm.SevWarning
		if loop >= th.CrashLoopRestarts {
			sev = alarm.SevMajor
		}
		out = append(out, cond(KeyProcessRestart+name, "process_restart", sev, alarm.CatEquipment,
			fmt.Sprintf("%s restarted %d time(s) in the last hour, last at %s", name, loop, last.UTC().Format("15:04:05 UTC")),
			map[string]any{"process": name, "restartsLastHour": loop, "lastRestart": last}))
	}
	for _, p := range snap.Processes.Processes {
		if !p.Core || p.Running || p.StoppedAt == nil || in.Now.Sub(*p.StoppedAt) > th.StoppedKeep {
			continue
		}
		out = append(out, cond(KeyProcessDown+p.Name, "process_down", alarm.SevMajor, alarm.CatEquipment,
			fmt.Sprintf("%s is not running (since %s)", p.Name, p.StoppedAt.UTC().Format("15:04:05 UTC")),
			map[string]any{"process": p.Name, "stoppedAt": p.StoppedAt}))
	}
	return out
}

func sumPtr(ps ...*float64) float64 {
	var s float64
	for _, p := range ps {
		if p != nil {
			s += *p
		}
	}
	return s
}

func sensorName(t TempReading) string {
	if t.Label != "" {
		return t.Label + " (" + t.Chip + ")"
	}
	return t.Chip + "/" + t.Sensor
}

// hotSensor returns the sensor closest to (or past) its limit, if it is
// within the margin of its critical value.
func hotSensor(t TempView, th Thresholds) *TempReading {
	var best *TempReading
	var bestOver float64
	all := t.Top
	if t.Hottest != nil && len(all) == 0 {
		all = []TempReading{*t.Hottest}
	}
	for i := range all {
		r := all[i]
		limit := th.TempFallbackC
		if r.CritC != nil && *r.CritC > 0 {
			limit = *r.CritC - th.TempMarginC
		}
		over := r.Celsius - limit
		if (over >= 0 || r.CritFlag) && (best == nil || over > bestOver) {
			best, bestOver = &all[i], over
		}
	}
	return best
}

func appConditions(a *AppView) []alarm.Condition {
	var out []alarm.Condition
	if a.Node != nil && a.Node.OperationalFailure {
		out = append(out, cond(KeyNodeFailure, "node_operational_failure", alarm.SevMajor, alarm.CatEquipment,
			"The node reports an operational failure", map[string]any{"activeState": a.Node.ActiveState}))
	}
	if a.Xgress != nil && a.Xgress.OperationalFailure {
		out = append(out, cond(KeyAppFailure+"xgress", "app_operational_failure", alarm.SevMajor, alarm.CatEquipment,
			"The I/O application (Xgress) reports an operational failure", map[string]any{"application": "xgress"}))
	}
	if a.VMFP != nil && a.VMFP.OperationalFailure {
		out = append(out, cond(KeyAppFailure+"vmfp", "app_operational_failure", alarm.SevMajor, alarm.CatEquipment,
			"The processing application (vMFP) reports an operational failure", map[string]any{"application": "vmfp"}))
	}
	for _, p := range a.Ports {
		if p.LinkLoss {
			name := p.Name
			if name == "" {
				name = p.Interface
			}
			out = append(out, cond(KeyPortLinkLoss+fmt.Sprintf("%s|%d", p.Interface, p.Number), "port_link_loss", alarm.SevMajor, alarm.CatEquipment,
				fmt.Sprintf("Link loss on data port %s (%s)", name, p.Interface), map[string]any{"interface": p.Interface, "port": p.Number, "streaming": p.Streaming}))
		}
	}
	for _, p := range a.Proxies {
		if p.Connected {
			continue
		}
		var down []string
		for _, c := range p.Connections {
			if !proxyStateConnected(c.State) {
				down = append(down, c.Addr+" "+c.State)
			}
		}
		if len(down) == 0 {
			down = []string{p.State}
		}
		out = append(out, cond(KeyCAProxy+p.Kind+"|"+p.ID, "ca_proxy_disconnected", alarm.SevMinor, alarm.CatCA,
			fmt.Sprintf("%s %s: %s", p.Kind, p.Name, strings.Join(down, ", ")), map[string]any{"kind": p.Kind, "name": p.Name, "connections": down}))
	}
	for _, p := range a.Packagers {
		if !p.Alarmed {
			continue
		}
		c := cond(KeyPackager+p.Name, "packager_alarmed", alarm.SevMajor, alarm.CatPackager,
			fmt.Sprintf("Packager reports an alarm for %s", p.Name), map[string]any{"group": p.Name})
		c.EntityID = p.EntityID
		out = append(out, c)
	}
	for _, s := range a.Processing {
		out = append(out, processingConditions(s)...)
	}
	return out
}

func isFalse(b *bool) bool { return b != nil && !*b }
func isTrue(b *bool) bool  { return b != nil && *b }

// processingConditions turns the status of one processing service or packager
// into alarms bound to its entity (docs/TASKS.md M3-07).
func processingConditions(s ProcessingStatus) []alarm.Condition {
	if s.Error != "" {
		return nil
	}
	var out []alarm.Condition
	add := func(what, name string, sev alarm.Severity, cat alarm.Category, text string) {
		c := cond(KeyProcessingLoss+s.EntityID+"|"+what, name, sev, cat, fmt.Sprintf("%s: %s", s.Name, text),
			map[string]any{"service": s.Name, "family": s.Family, "condition": what})
		c.EntityID = s.EntityID
		out = append(out, c)
	}
	if isFalse(s.InputPresent) {
		add("input_present", "processing_input_missing", alarm.SevMajor, alarm.CatLoss, "no input present")
	}
	if isTrue(s.ServiceLoss) {
		add("service_loss", "processing_service_loss", alarm.SevMajor, alarm.CatLoss, "service loss")
	}
	if isFalse(s.ProcessingActive) {
		// Category loss, not equipment: it is about this service, and an equipment
		// alarm of major severity would put the whole vDCM in ALARM.
		add("processing_active", "processing_inactive", alarm.SevMajor, alarm.CatLoss, "processing is not active")
	}
	for _, f := range s.Publish {
		if !strings.EqualFold(f.Publish, "enabled") {
			add("publish|"+f.Format, "packager_publish_off", alarm.SevMinor, alarm.CatPackager,
				fmt.Sprintf("publishing of %s is %s", f.Format, strings.ToLower(f.Publish)))
		}
	}
	return out
}

// licenceConditions is the licence alarm set. The licence state machine of the guide (p.93-97) is read when the
// catalogue v2 is on (licenceConditionsV2); with it off, the alarms are the ones below, unchanged.
func licenceConditions(now time.Time, sv *SlowView) []alarm.Condition {
	if alarm.UseCatalogueV2.Load() {
		return licenceConditionsV2(now, sv)
	}
	l := sv.Licence
	var out []alarm.Condition
	out = append(out, licenceExpiry(now, l)...)
	if l.State != "" && !strings.EqualFold(l.State, "authorized") {
		sev := alarm.SevWarning
		if strings.Contains(strings.ToLower(l.State), "compliance") || strings.EqualFold(l.State, "unlicensed") {
			sev = alarm.SevMajor
		}
		out = append(out, cond(KeyLicenceState, "licence_state", sev, alarm.CatLicence,
			"Licence state: "+l.State, map[string]any{"state": l.State}))
	}
	if l.EvalSecondsLeft != nil && strings.EqualFold(l.State, "authorized") &&
		time.Duration(*l.EvalSecondsLeft)*time.Second < LeaseWarning {
		out = append(out, licenceLease(*l.EvalSecondsLeft))
	}
	return out
}

// licenceExpiry is the alarm for the end of the licence file (the same in v1 and v2).
func licenceExpiry(now time.Time, l *LicenceView) []alarm.Condition {
	if l.ExpiresAt == nil {
		return nil
	}
	left := l.ExpiresAt.Sub(now)
	if left >= ExpiryWarning {
		return nil
	}
	sev := alarm.SevWarning
	if left < ExpiryCritical {
		sev = alarm.SevMajor
	}
	text := fmt.Sprintf("The licence file ends in %d days", int(left.Hours()/24))
	if left < 0 {
		text = fmt.Sprintf("The licence file ended %d days ago", int(-left.Hours()/24))
	}
	return []alarm.Condition{cond(KeyLicenceExpiry, "licence_expiring", sev, alarm.CatLicence, text,
		map[string]any{"expiresAt": l.ExpiresAt, "type": l.Type})}
}

func licenceLease(evalSecondsLeft int64) alarm.Condition {
	return cond(KeyLicenceLease, "licence_lease", alarm.SevWarning, alarm.CatLicence,
		fmt.Sprintf("Licence authorization period has %d hours left", evalSecondsLeft/3600),
		map[string]any{"evalSecondsLeft": evalSecondsLeft})
}

// licenceKind is the meaning of the state text of /license/status (guide p.93-95).
type licenceKind int

const (
	licUnknown     licenceKind = iota // a spelling the monitor does not know: today's warning
	licAuthorized                     // Authorized: fine
	licTemporary                      // Temporary License: "without limitations for a particular period" (p.94): fine
	licEvaluation                     // Evaluation: all features for 15 days
	licEvalExpired                    // Evaluation Period Expired: output streaming is disabled (p.94)
	licAuthExpired                    // Authorization Expired: configuration is blocked, streaming continues (p.95)
	licCompliance                     // Out Of Compliance: fully functional, with a countdown (p.94)
	licUnlicensed                     // unlicensed: today's major
)

// licenceKindOf reads the state text by tokens, ignoring case, spaces, camel case and punctuation, so that
// "Evaluation Period Expired", "evaluationPeriodExpired" and "evaluation_period_expired" are one state. The lab
// spelling is only "authorized" (lowercase); every other spelling is [A] (docs/REDUNDANCY_DELTAS.md 4.1).
func licenceKindOf(state string) licenceKind {
	var b strings.Builder
	for _, r := range strings.ToLower(state) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	has := func(t string) bool { return strings.Contains(s, t) }
	switch {
	case s == "authorized":
		return licAuthorized
	case has("evaluation") && has("expired"):
		return licEvalExpired
	case has("authorization") && has("expired"):
		return licAuthExpired
	case has("compliance"):
		return licCompliance
	case has("evaluation"):
		return licEvaluation
	case has("temporary"):
		return licTemporary
	case s == "unlicensed":
		return licUnlicensed
	}
	return licUnknown
}

// licenceNeeded says whether the device needs a licence at all: a DCM in a container needs none, managed locally or
// through a licence server (guide p.96). hostData.deployMode is bareMetal, virtualized or container (API doc).
func licenceNeeded(l *LicenceView) bool { return !strings.EqualFold(l.DeployMode, "container") }

// licenceConditionsV2 reads the licence state machine of the guide (p.93-97): what each state means for the service.
//
//	Evaluation Period Expired  critical  output streaming is disabled
//	Authorization Expired      major     configuration is blocked; streaming continues
//	Out Of Compliance          warning   fully functional; major when the oocTimeLeft countdown is under LeaseWarning
//	Evaluation                 warning
//	Temporary License          no state alarm; the lease alarm when little time is left
//	Authorized                 none
//	any other spelling         warning (unlicensed: major), as in v1
//
// A container raises no licence alarm at all.
func licenceConditionsV2(now time.Time, sv *SlowView) []alarm.Condition {
	l := sv.Licence
	if !licenceNeeded(l) {
		return nil
	}
	out := licenceExpiry(now, l)
	state := func(sev alarm.Severity, text string, detail map[string]any) {
		if detail == nil {
			detail = map[string]any{}
		}
		detail["state"] = l.State
		out = append(out, cond(KeyLicenceState, "licence_state", sev, alarm.CatLicence, "Licence state: "+l.State+text, detail))
	}
	kind := licenceKindOf(l.State)
	switch kind {
	case licEvalExpired:
		state(alarm.SevCritical, ": output streaming is disabled until a licence is installed", nil)
	case licAuthExpired:
		state(alarm.SevMajor, ": configuration changes are blocked until the licence is restored", nil)
	case licCompliance:
		sev, text, detail := alarm.SevWarning, "", map[string]any{}
		if l.OOCSecondsLeft != nil {
			left := time.Duration(*l.OOCSecondsLeft) * time.Second
			detail["oocSecondsLeft"] = *l.OOCSecondsLeft
			text = fmt.Sprintf(": %s of out-of-compliance time left", licenceLeft(left))
			if left < LeaseWarning {
				sev = alarm.SevMajor
			}
		}
		state(sev, text, detail)
	case licEvaluation:
		text, detail := "", map[string]any{}
		if l.EvalSecondsLeft != nil {
			detail["evalSecondsLeft"] = *l.EvalSecondsLeft
			text = fmt.Sprintf(": %s of evaluation left", licenceLeft(time.Duration(*l.EvalSecondsLeft)*time.Second))
		}
		state(alarm.SevWarning, text, detail)
	case licUnlicensed:
		state(alarm.SevMajor, "", nil)
	case licUnknown:
		if l.State != "" {
			state(alarm.SevWarning, "", nil)
		}
	}
	if l.EvalSecondsLeft != nil && (kind == licAuthorized || kind == licTemporary) &&
		time.Duration(*l.EvalSecondsLeft)*time.Second < LeaseWarning {
		out = append(out, licenceLease(*l.EvalSecondsLeft))
	}
	return out
}

func licenceLeft(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	return fmt.Sprintf("%d hours", int(d.Hours()))
}

// unreadStatusKeys lists the alarms whose source could not be read this time
// (the call failed on its own): they are left as they are instead of being
// cleared for want of a reading.
func unreadStatusKeys(a *AppView) []string {
	var keep []string
	if a.Node == nil {
		keep = append(keep, KeyNodeFailure)
	}
	if a.Xgress == nil {
		keep = append(keep, KeyAppFailure+"xgress", KeyPortLinkLoss)
	}
	if a.VMFP == nil {
		keep = append(keep, KeyAppFailure+"vmfp")
	}
	for _, w := range a.Warnings {
		if strings.Contains(w, "Proxies") {
			keep = append(keep, KeyCAProxy)
			break
		}
	}
	return keep
}
