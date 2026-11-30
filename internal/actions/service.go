package actions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
)

// Audit action names (docs/API_SPEC.md §3.3).
const (
	AuditSwitch = "redundancy.switch"
)

// Errors that become a refusal before any device is contacted.
var (
	// ErrBusy: another action of the service, or on the device, is in flight.
	ErrBusy = errors.New("another redundancy action of this service or device is already running")
	// ErrNoAction: the action ID is not on the current path of the service.
	ErrNoAction = errors.New("no such action on the current path of the service")
	// ErrNoService: the service does not exist.
	ErrNoService = path.ErrNoService
)

// InvalidError is a request that is not acceptable as sent.
type InvalidError struct{ Field, Message string }

func (e *InvalidError) Error() string { return e.Field + ": " + e.Message }

// UnavailableError: the action exists but cannot run now.
type UnavailableError struct{ Code, Reason string }

func (e *UnavailableError) Error() string { return e.Reason }

// PathSource gives the current path of a service (path.Store).
type PathSource interface {
	Current(ctx context.Context, serviceID string) (path.Stored, error)
}

// FactsSource gives the entities and in-device edges of a service.
type FactsSource interface {
	Facts(ctx context.Context, serviceID string) (Facts, error)
}

// DeviceSource reads the registry (registry.Store).
type DeviceSource interface {
	Get(ctx context.Context, id string) (*registry.VDCM, error)
}

// DeviceWriter is the write session with one vDCM (*vdcm.Writer).
type DeviceWriter interface {
	SwitchServiceLeg(ctx context.Context, req vdcm.LegSwitchRequest) (vdcm.LegSwitch, error)
	SelectInputTS(ctx context.Context, req vdcm.InputSelectRequest) (vdcm.InputSelect, error)
	Close()
}

// WriterSource opens a privileged session. It returns vdcm.ErrNoPrivilegedCredential when there is none.
type WriterSource func(ctx context.Context, v *registry.VDCM) (DeviceWriter, error)

// Service lists and runs the redundancy actions of services.
type Service struct {
	Paths   PathSource
	Facts   FactsSource
	Devices DeviceSource
	Writers WriterSource
	// Audit records who did what (auth.Service.Audit); nil disables it.
	Audit func(ctx context.Context, p *auth.Principal, action, target string, before, after any)
	// Refreshed is told, after a switch was sent, which device changed: the hook that makes the monitor read it again
	// (the redundancy state at once, the inventory a moment later) so the stored path and the list of actions follow
	// the switch within seconds. It runs before Execute answers, so the list the client asks for next is current; ctx
	// carries the deadline of the execution.
	Refreshed func(ctx context.Context, vdcmID, serviceID string)
	Clock     clock.Clock
	Log       *slog.Logger
	// Timeout bounds one execution including the read-back; default 90 s.
	Timeout time.Duration

	svcLocks, devLocks sync.Map // id -> *sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func tryLock(m *sync.Map, id string) (unlock func(), ok bool) {
	v, _ := m.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
}

// computed is a plan with the path it came from.
type computed struct {
	stored  path.Stored
	actions []Action
}

func (s *Service) plan(ctx context.Context, serviceID string) (computed, error) {
	st, err := s.Paths.Current(ctx, serviceID)
	if err != nil {
		return computed{}, err
	}
	facts, err := s.Facts.Facts(ctx, serviceID)
	if err != nil {
		return computed{}, fmt.Errorf("read the service's entities: %w", err)
	}
	devs := map[string]DeviceStatus{}
	seen := map[string]bool{}
	note := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		v, err := s.Devices.Get(ctx, id)
		if err != nil || v == nil {
			return
		}
		devs[id] = DeviceStatus{Enabled: v.Enabled, RESTState: v.RESTState, HasPrivileged: v.HasPrivPass}
	}
	for _, stg := range st.Stages {
		for _, h := range stg.Hops {
			note(h.VDCM.ID)
		}
	}
	for _, m := range facts.Members {
		note(m.VDCMID)
	}
	acts := Plan(PlanInput{Graph: st.Graph, Facts: facts, Devices: devs, Carry: path.LiveCarry(st.Graph)})
	for i := range acts {
		acts[i].ServiceID = serviceID
	}
	return computed{stored: st, actions: acts}, nil
}

// List returns the actions of a service computed from its current path.
func (s *Service) List(ctx context.Context, serviceID string) (ListResponse, error) {
	c, err := s.plan(ctx, serviceID)
	if err != nil {
		return ListResponse{}, err
	}
	out := ListResponse{ServiceID: serviceID, PathVersion: c.stored.Version, ComputedAt: c.stored.ComputedAt.UTC(),
		Items: c.actions, Total: len(c.actions)}
	if !c.stored.LiveAt.IsZero() {
		t := c.stored.LiveAt.UTC()
		out.LiveAt = &t
	}
	return out, nil
}

// Execute runs (or, with DryRun, rehearses) one action. Request problems and
// refusals come back as errors (InvalidError, UnavailableError, ErrNoAction,
// ErrBusy, ErrNoService); once the device has been contacted the answer is an
// Outcome whatever happened, and a real execution is written to the audit log.
func (s *Service) Execute(ctx context.Context, p *auth.Principal, serviceID, actionID string, req ExecuteRequest) (Outcome, error) {
	reason := strings.TrimSpace(req.Reason)
	via := strings.TrimSpace(req.Via)
	switch {
	case len([]rune(reason)) > 500:
		return Outcome{}, &InvalidError{"reason", "at most 500 characters"}
	case via != "" && via != ViaPath && via != ViaPanel:
		return Outcome{}, &InvalidError{"via", `must be "path" or "panel" when given`}
	case !req.DryRun && !req.Confirm:
		return Outcome{}, &InvalidError{"confirm", "send confirm: true to execute the action"}
	}
	if via == "" {
		via = ViaAPI
	}
	unlockSvc, ok := tryLock(&s.svcLocks, serviceID)
	if !ok {
		return Outcome{}, ErrBusy
	}
	defer unlockSvc()

	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Re-validate against the path as it is now, not as the page last showed it.
	c, err := s.plan(ctx, serviceID)
	if err != nil {
		return Outcome{}, err
	}
	var act *Action
	for i := range c.actions {
		if c.actions[i].ID == actionID {
			act = &c.actions[i]
		}
	}
	if act == nil {
		return Outcome{}, ErrNoAction
	}
	// "Already active" is the monitor's view, which lags the device by up to an
	// inventory interval (5 minutes). The device decides: an action that is
	// already active there sends nothing (idempotent), one that is not goes on.
	if !act.Available && act.ReasonCode != ReasonAlreadyActive {
		return Outcome{}, &UnavailableError{act.ReasonCode, act.Reason}
	}
	v, err := s.Devices.Get(ctx, act.VDCMID)
	if err != nil || v == nil {
		return Outcome{}, &UnavailableError{ReasonDeviceUnreachable, "The device is not in the registry."}
	}
	unlockDev, ok := tryLock(&s.devLocks, act.VDCMID)
	if !ok {
		return Outcome{}, ErrBusy
	}
	defer unlockDev()
	if s.Writers == nil {
		return Outcome{}, &UnavailableError{ReasonNoCredential, "Redundancy actions are not enabled: the monitor has no master key."}
	}
	w, err := s.Writers(ctx, v)
	if errors.Is(err, vdcm.ErrNoPrivilegedCredential) {
		return Outcome{}, &UnavailableError{ReasonNoCredential, "No usable privileged (Rest user) credential is stored for " + act.VDCMName + "."}
	}
	if err != nil {
		return Outcome{}, &UnavailableError{ReasonDeviceUnreachable, "The write session could not be prepared: " + errText(err)}
	}
	defer w.Close()

	out := s.run(ctx, w, *act, req.DryRun)
	out.At = s.now()
	if !req.DryRun {
		s.record(ctx, p, serviceID, c.stored.Version, reason, via, out)
		if out.Changed && s.Refreshed != nil {
			s.Refreshed(ctx, act.VDCMID, serviceID)
		}
	}
	return out, nil
}

func (s *Service) run(ctx context.Context, w DeviceWriter, a Action, dry bool) Outcome {
	out := Outcome{Action: a, DryRun: dry}
	var err error
	switch a.plan.mechanism {
	case mechTS:
		var r vdcm.InputSelect
		r, err = w.SelectInputTS(ctx, vdcm.InputSelectRequest{Main: a.plan.ownerNative, Target: a.plan.targetNative, DryRun: dry})
		out.Before, out.After = tsState(r.Before, a), tsState(r.After, a)
		out.Payload, out.Changed, out.Warnings = r.Payload, r.Sent, r.Warnings
		finish(&out, err, r.AlreadyActive, r.Sent, r.Verified, dry)
	case mechOutput, mechProcessing:
		kind := vdcm.KindOutputService
		if a.plan.mechanism == mechProcessing {
			kind = vdcm.KindProcessingService
		}
		var r vdcm.LegSwitch
		r, err = w.SwitchServiceLeg(ctx, vdcm.LegSwitchRequest{Owner: vdcm.Ref{Kind: kind, NativeID: a.plan.ownerNative}, Target: a.plan.targetNative, DryRun: dry})
		if len(r.Before) > 0 {
			out.Before = legState(r.Before, a)
		}
		if len(r.After) > 0 {
			out.After = legState(r.After, a)
		}
		out.Payload, out.Changed = r.Payload, r.Sent
		finish(&out, err, r.AlreadyActive, r.Sent, r.Verified, dry)
	default:
		out.Status, out.Message = StatusFailed, "This kind of action cannot be executed."
	}
	return out
}

// finish turns the adapter's answer into a status and a sentence.
func finish(out *Outcome, err error, already, sent, verified, dry bool) {
	target := out.Action.To.Label
	switch {
	case err == nil && dry:
		out.Status = StatusDone
		if already {
			out.Message = "Dry run: " + target + " is active already; nothing would be sent."
		} else {
			out.Message = "Dry run: nothing was sent. The device accepts the target as a leg of this service."
		}
	case err == nil && already:
		out.Status = StatusDone
		out.Message = target + " was already active on the device; nothing was sent."
	case err == nil && verified:
		out.Status = StatusDone
		out.Message = "The device now shows " + target + " as the active input."
	case errors.Is(err, vdcm.ErrVerifyFailed) && sent:
		out.Status = StatusUnverified
		out.Message = "The device accepted the request but did not show " + target + " as active while it was read back. Check the device; the alarms of the switch may still be settling."
	case errors.Is(err, vdcm.ErrLegNotFound), errors.Is(err, vdcm.ErrLegAmbiguous):
		out.Status = StatusFailed
		out.Message = "The device no longer lists " + target + " as a distinct leg of this service; its configuration changed since the path was computed. Nothing was sent."
	default:
		out.Status = StatusFailed
		out.Message = errText(err)
		if sent {
			out.Message = "The request was sent but failed: " + out.Message
		}
	}
}

// errText describes an adapter error without anything secret: status codes
// and the device's own validation text (at most 200 characters).
func errText(err error) string {
	var se *vdcm.StatusError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, vdcm.ErrAuth):
		return "The device rejected the privileged account (HTTP 401). Check the credential on the device page."
	case errors.Is(err, vdcm.ErrForbidden):
		return "The device refused the switch (HTTP 403): the stored account is not allowed to write; a \"Rest user\" account is needed."
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		return "The device cannot be reached."
	case errors.Is(err, vdcm.ErrNotSupported):
		return "This vDCM release does not offer the call (HTTP 404/405/410)."
	case errors.Is(err, vdcm.ErrBusy):
		return "The device is busy (HTTP 429/503); nothing was changed. Try again shortly."
	case errors.Is(err, context.DeadlineExceeded):
		return "The device did not answer in time."
	case errors.As(err, &se):
		msg := fmt.Sprintf("The device answered HTTP %d.", se.Status)
		if b := strings.TrimSpace(se.Body); b != "" {
			msg += " " + b
		}
		return msg
	case errors.Is(err, vdcm.ErrInvalidChange):
		return "The request is not valid: " + err.Error()
	}
	return "The switch failed: " + err.Error()
}

// record writes the audit entry of a real execution: who, which service and
// device, from and to, where the request came from, the reason (only when one was given) and the result. No credentials or tokens
// are ever part of it.
func (s *Service) record(ctx context.Context, p *auth.Principal, serviceID string, pathVersion int, reason, via string, out Outcome) {
	if s.Audit == nil {
		return
	}
	a := out.Action
	before := map[string]any{
		"serviceId": serviceID, "pathVersion": pathVersion, "actionId": a.ID, "kind": a.Kind, "level": a.Level,
		"vdcmId": a.VDCMID, "vdcmName": a.VDCMName, "entity": a.Entity.Label, "entityId": a.Entity.EntityID,
		"from": a.From, "to": a.To, "via": via,
	}
	if reason != "" { // the reason is optional: no empty key
		before["reason"] = reason
	}
	if out.Before != nil {
		before["state"] = out.Before
	}
	after := map[string]any{"status": out.Status, "changed": out.Changed, "message": out.Message, "payload": out.Payload}
	if out.After != nil {
		after["state"] = out.After
	}
	s.Audit(ctx, p, AuditSwitch, serviceID, before, after)
}

// ---- state views ---------------------------------------------------------------

func (a Action) legAt(native, fallbackRole string) Leg {
	if l, ok := a.plan.legs[native]; ok {
		return l
	}
	return Leg{Role: fallbackRole, Label: native}
}

func tsState(st vdcm.TSBackupState, a Action) *State {
	if st.MainSource == "" {
		return nil
	}
	s := &State{Detail: fmt.Sprintf("activeBackupTS=%d, mode=%s", st.Active, st.Mode)}
	add := func(native, role string, active bool) {
		l := a.legAt(native, role)
		l.Role = role
		s.Legs = append(s.Legs, l)
		if active {
			s.Active = l
		}
	}
	add(st.MainSource, roleMain, st.Active == 0)
	for i, b := range st.Backups {
		add(b, roleBackup, st.Active == i+1)
	}
	return s
}

func legState(legs []vdcm.LiveLeg, a Action) *State {
	s := &State{}
	var active []string
	for _, l := range legs {
		role := roleAlternate
		if l.Role == vdcm.LegBackup {
			role = roleBackup
		}
		lg := a.legAt(l.Source, role)
		s.Legs = append(s.Legs, lg)
		if l.Active {
			s.Active = lg
			active = append(active, l.Source)
		}
	}
	s.Detail = "active: " + strings.Join(active, ",")
	return s
}
