package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/registry"
)

type fakePaths struct {
	in  *PlanInput
	err error
}

func (f *fakePaths) Current(_ context.Context, id string) (path.Stored, error) {
	if f.err != nil {
		return path.Stored{}, f.err
	}
	return path.Stored{ServiceID: id, Version: 7, ComputedAt: time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC), Graph: f.in.Graph}, nil
}

func (f *fakePaths) Facts(context.Context, string) (Facts, error) { return f.in.Facts, nil }

type fakeDevices struct{ byID map[string]*registry.VDCM }

func (f fakeDevices) Get(_ context.Context, id string) (*registry.VDCM, error) {
	if v, ok := f.byID[id]; ok {
		return v, nil
	}
	return nil, registry.ErrNotFound
}

// fakeWriter records requests and answers from canned results.
type fakeWriter struct {
	mu     sync.Mutex
	tsReq  []vdcm.InputSelectRequest
	legReq []vdcm.LegSwitchRequest
	ts     vdcm.InputSelect
	tsErr  error
	leg    vdcm.LegSwitch
	legErr error
	block  chan struct{} // when set, calls wait for it
	closed bool
}

func (w *fakeWriter) SelectInputTS(_ context.Context, r vdcm.InputSelectRequest) (vdcm.InputSelect, error) {
	if w.block != nil {
		<-w.block
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tsReq = append(w.tsReq, r)
	return w.ts, w.tsErr
}

func (w *fakeWriter) SwitchServiceLeg(_ context.Context, r vdcm.LegSwitchRequest) (vdcm.LegSwitch, error) {
	if w.block != nil {
		<-w.block
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.legReq = append(w.legReq, r)
	return w.leg, w.legErr
}

func (w *fakeWriter) Close() { w.mu.Lock(); w.closed = true; w.mu.Unlock() }

type auditRow struct {
	Actor, Action, Target string
	Before, After         map[string]any
}

type rig struct {
	t       *testing.T
	in      *PlanInput
	paths   *fakePaths
	writer  *fakeWriter
	svc     *Service
	audits  []auditRow
	refresh []string
	opened  []string
	openErr error
	mu      sync.Mutex
}

func newRig(t *testing.T) *rig {
	t.Helper()
	in := labFixture()
	r := &rig{t: t, in: &in, writer: &fakeWriter{}}
	r.paths = &fakePaths{in: &in}
	devs := map[string]*registry.VDCM{}
	for _, id := range []string{vSrc, vMux1, vMux2} {
		devs[id] = &registry.VDCM{ID: id, Name: id, Enabled: true, RESTState: "up", HasPrivPass: true}
	}
	r.svc = &Service{
		Paths: r.paths, Facts: r.paths, Devices: fakeDevices{devs},
		Writers: func(_ context.Context, v *registry.VDCM) (DeviceWriter, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.opened = append(r.opened, v.ID)
			if r.openErr != nil {
				return nil, r.openErr
			}
			return r.writer, nil
		},
		Audit: func(_ context.Context, p *auth.Principal, action, target string, before, after any) {
			conv := func(v any) map[string]any {
				b, _ := json.Marshal(auth.Redact(v))
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m
			}
			actor := "system"
			if p != nil {
				actor = p.Username
			}
			r.mu.Lock()
			r.audits = append(r.audits, auditRow{actor, action, target, conv(before), conv(after)})
			r.mu.Unlock()
		},
		Refreshed: func(_ context.Context, vdcmID, serviceID string) {
			r.mu.Lock()
			r.refresh = append(r.refresh, vdcmID+"/"+serviceID)
			r.mu.Unlock()
		},
		Timeout: 5 * time.Second,
	}
	return r
}

func (r *rig) action(title string) Action {
	r.t.Helper()
	l, err := r.svc.List(context.Background(), "svc-1")
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range l.Items {
		if a.Title == title {
			return a
		}
	}
	r.t.Fatalf("no action %q", title)
	return Action{}
}

var engineer = &auth.Principal{Username: "alice", Role: auth.RoleEngineer, IP: "10.0.0.9"}

func good(reason string) ExecuteRequest { return ExecuteRequest{Confirm: true, Reason: reason} }

const useMain = "Use input 233.32.1.8:50000 on MUX 01"

func tsResult(before, after int, verified bool) vdcm.InputSelect {
	st := func(a int) vdcm.TSBackupState {
		return vdcm.TSBackupState{MainSource: nM1, Active: a, Mode: "NonRevertive", Backups: []string{nB1}}
	}
	return vdcm.InputSelect{Before: st(before), After: st(after), Index: 0, Sent: true, Verified: verified,
		Payload: `{"sourcesBackupSettings":[{"sourceId":"` + nM1 + `","tsBackup":{"activeBackupTS":0}}]}`}
}

func TestExecuteInputSwitchDone(t *testing.T) {
	r := newRig(t)
	r.writer.ts = tsResult(1, 0, true)
	a := r.action(useMain)
	out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("planned MUX 01 maintenance"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != StatusDone || !out.Changed || out.DryRun || out.Before == nil || out.After == nil {
		t.Fatalf("%+v", out)
	}
	if out.Before.Active.Label != "IN 233.33.1.2:50000" || out.Before.Active.Role != "backup" || out.After.Active.Label != "IN 233.32.1.8:50000" || out.After.Active.Role != "main" {
		t.Errorf("before/after: %+v / %+v", out.Before.Active, out.After.Active)
	}
	if len(r.writer.tsReq) != 1 || r.writer.tsReq[0] != (vdcm.InputSelectRequest{Main: nM1, Target: nM1}) {
		t.Fatalf("request: %+v", r.writer.tsReq)
	}
	if !r.writer.closed || len(r.opened) != 1 || r.opened[0] != vMux1 {
		t.Errorf("writer: closed=%v opened=%v", r.writer.closed, r.opened)
	}
	if len(r.refresh) != 1 || r.refresh[0] != vMux1+"/svc-1" {
		t.Errorf("refresh hook: %v", r.refresh)
	}
	// Audit: who, service, device, action, from to, reason, result.
	if len(r.audits) != 1 {
		t.Fatalf("audits: %+v", r.audits)
	}
	au := r.audits[0]
	if au.Actor != "alice" || au.Action != AuditSwitch || au.Target != "svc-1" {
		t.Errorf("%+v", au)
	}
	if au.Before["vdcmId"] != vMux1 || au.Before["vdcmName"] != "MUX 01" || au.Before["reason"] != "planned MUX 01 maintenance" || au.Before["actionId"] != a.ID || au.Before["kind"] != KindActivateInput {
		t.Errorf("before: %+v", au.Before)
	}
	if au.After["status"] != StatusDone {
		t.Errorf("after: %+v", au.After)
	}
	raw, _ := json.Marshal(au)
	for _, bad := range []string{"password", "secret", "Bearer", "[redacted]", "REDACTED"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(bad)) {
			t.Errorf("audit record contains %q: %s", bad, raw)
		}
	}
}

func TestExecuteValidatesTheRequestBeforeAnything(t *testing.T) {
	r := newRig(t)
	a := r.action(useMain)
	for name, tc := range map[string]struct {
		req   ExecuteRequest
		field string
	}{
		"no confirm":       {ExecuteRequest{Reason: "because"}, "confirm"},
		"no confirm, bare": {ExecuteRequest{}, "confirm"},
		"long reason":      {ExecuteRequest{Confirm: true, Reason: strings.Repeat("x", 501)}, "reason"},
		"bad via":          {ExecuteRequest{Confirm: true, Via: "phone"}, "via"},
		"bad via, dry":     {ExecuteRequest{DryRun: true, Via: "x"}, "via"},
	} {
		_, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, tc.req)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Field != tc.field {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(r.opened) != 0 || len(r.audits) != 0 {
		t.Fatalf("nothing may happen: opened=%v audits=%v", r.opened, r.audits)
	}
}

// The reason is optional: nothing is asked for it any more, and the audit entry says where the request came from.
func TestExecuteWithoutReasonRecordsViaAndNoEmptyReason(t *testing.T) {
	r := newRig(t)
	r.writer.ts = tsResult(1, 0, true)
	a := r.action(useMain)
	for _, via := range []string{ViaPath, ViaPanel, ""} {
		r.audits = nil
		out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, ExecuteRequest{Confirm: true, Via: via})
		if err != nil || out.Status != StatusDone {
			t.Fatalf("via %q: %+v %v", via, out, err)
		}
		if len(r.audits) != 1 {
			t.Fatalf("audits: %+v", r.audits)
		}
		want := via
		if want == "" {
			want = ViaAPI
		}
		if got := r.audits[0].Before["via"]; got != want {
			t.Errorf("via %q: audit via = %v", via, got)
		}
		if _, ok := r.audits[0].Before["reason"]; ok {
			t.Errorf("an empty reason must not be written: %+v", r.audits[0].Before)
		}
		if r.audits[0].Actor != "alice" {
			t.Errorf("who: %+v", r.audits[0])
		}
	}
	// A reason that is given is trimmed and kept.
	r.audits = nil
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, ExecuteRequest{Confirm: true, Reason: "  maintenance  "}); err != nil {
		t.Fatal(err)
	}
	if r.audits[0].Before["reason"] != "maintenance" {
		t.Errorf("%+v", r.audits[0].Before)
	}
}

func TestExecuteDryRunSendsNothingAndIsNotAudited(t *testing.T) {
	r := newRig(t)
	res := tsResult(1, 1, false)
	res.Sent = false
	r.writer.ts = res
	a := r.action(useMain)
	out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, ExecuteRequest{DryRun: true})
	if err != nil || !out.DryRun || out.Changed || out.Status != StatusDone || !strings.Contains(out.Message, "Dry run") || out.Payload == "" {
		t.Fatalf("%+v %v", out, err)
	}
	if len(r.writer.tsReq) != 1 || !r.writer.tsReq[0].DryRun {
		t.Fatalf("the writer must be told it is a dry run: %+v", r.writer.tsReq)
	}
	if len(r.audits) != 0 || len(r.refresh) != 0 {
		t.Fatalf("audits=%v refresh=%v", r.audits, r.refresh)
	}
}

func TestExecuteUnknownAndUnavailableActions(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", "act_nope", good("reason")); !errors.Is(err, ErrNoAction) {
		t.Fatalf("%v", err)
	}
	// Re-validation uses the path as it is now: the device became unreachable after the page was loaded.
	a := r.action(useMain)
	r.in.Graph.Stages[1].Hops[0].VDCM.Reachable = false
	_, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
	var un *UnavailableError
	if !errors.As(err, &un) || un.Code != ReasonDeviceUnreachable {
		t.Fatalf("%v", err)
	}
	r.in.Graph.Stages[1].Hops[0].VDCM.Reachable = true
	// Device-level hand-over is never executable.
	dev := r.action("Switch output to backup (MUX 02)")
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", dev.ID, good("reason")); !errors.As(err, &un) || un.Code != ReasonNotSupported {
		t.Fatalf("%v", err)
	}
	if len(r.opened) != 0 || len(r.audits) != 0 {
		t.Fatalf("a refusal must not open a session or write an audit record: %v %v", r.opened, r.audits)
	}
	// An unknown service.
	r.paths.err = path.ErrNoService
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason")); !errors.Is(err, path.ErrNoService) {
		t.Fatalf("%v", err)
	}
}

func TestExecuteNoPrivilegedCredential(t *testing.T) {
	r := newRig(t)
	a := r.action(useMain)
	r.openErr = vdcm.ErrNoPrivilegedCredential
	_, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
	var un *UnavailableError
	if !errors.As(err, &un) || un.Code != ReasonNoCredential {
		t.Fatalf("%v", err)
	}
	if len(r.audits) != 0 {
		t.Fatal("no audit for a refusal")
	}
}

func TestExecuteAlreadyActiveOnTheDeviceSendsNothing(t *testing.T) {
	r := newRig(t)
	res := tsResult(0, 0, true)
	res.Sent, res.AlreadyActive = false, true
	r.writer.ts = res
	a := r.action(useMain)
	out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
	if err != nil || out.Status != StatusDone || out.Changed || !strings.Contains(out.Message, "already active") {
		t.Fatalf("%+v %v", out, err)
	}
	if len(r.refresh) != 0 {
		t.Error("nothing changed: no refresh")
	}
	if len(r.audits) != 1 || r.audits[0].After["changed"] != false {
		t.Errorf("a real request is audited even when it changed nothing: %+v", r.audits)
	}
}

func TestExecuteTrustsTheDeviceOverAStalePlan(t *testing.T) {
	// The inventory (5 minutes old) says the backup input is active, but the
	// device has moved on: the action stays executable and the device decides.
	r := newRig(t)
	a := r.action("Use input 233.33.1.2:50000 on MUX 01")
	if a.Available || a.ReasonCode != ReasonAlreadyActive {
		t.Fatalf("%+v", a)
	}
	res := tsResult(0, 1, true)
	res.Index = 1
	r.writer.ts = res
	out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
	if err != nil || out.Status != StatusDone || !out.Changed {
		t.Fatalf("%+v %v", out, err)
	}
	if r.writer.tsReq[0].Target != nB1 {
		t.Fatalf("%+v", r.writer.tsReq)
	}
}

func TestExecuteUnverifiedAndFailedMapping(t *testing.T) {
	cases := []struct {
		name    string
		res     vdcm.InputSelect
		err     error
		status  string
		changed bool
		msg     string
	}{
		{"unverified", func() vdcm.InputSelect { r := tsResult(1, 1, false); return r }(), fmt.Errorf("%w: activeBackupTS is 1, not 0", vdcm.ErrVerifyFailed), StatusUnverified, true, "did not show"},
		{"forbidden", vdcm.InputSelect{}, &vdcm.StatusError{Kind: vdcm.ErrForbidden, Status: 403, Path: "/api/v2/Sources/Backup"}, StatusFailed, false, "403"},
		{"unreachable", vdcm.InputSelect{}, fmt.Errorf("%w: dial tcp", vdcm.ErrUnreachable), StatusFailed, false, "cannot be reached"},
		{"validation", vdcm.InputSelect{}, &vdcm.StatusError{Kind: vdcm.ErrDecode, Status: 409, Body: `{"validation_issue":"backup not ready"}`}, StatusFailed, false, "backup not ready"},
		{"leg gone", vdcm.InputSelect{}, fmt.Errorf("%w: x", vdcm.ErrLegNotFound), StatusFailed, false, "no longer lists"},
		{"sent then failed", func() vdcm.InputSelect { r := tsResult(1, 1, false); return r }(), &vdcm.StatusError{Kind: vdcm.ErrEndpointFailed, Status: 500}, StatusFailed, true, "was sent but failed"},
	}
	for _, tc := range cases {
		r := newRig(t)
		r.writer.ts, r.writer.tsErr = tc.res, tc.err
		a := r.action(useMain)
		out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if out.Status != tc.status || out.Changed != tc.changed || !strings.Contains(out.Message, tc.msg) {
			t.Errorf("%s: %+v", tc.name, out)
		}
		if len(r.audits) != 1 || r.audits[0].After["status"] != tc.status {
			t.Errorf("%s: audits %+v", tc.name, r.audits)
		}
		if tc.changed != (len(r.refresh) == 1) {
			t.Errorf("%s: refresh %v", tc.name, r.refresh)
		}
	}
}

func TestExecuteOutputLegAndProcessing(t *testing.T) {
	r := newRig(t)
	live := func(active string) []vdcm.LiveLeg {
		return []vdcm.LiveLeg{
			{Source: nIS2, Role: vdcm.LegAlternate, AltID: 0, Active: active == nIS2},
			{Source: nIB2, Role: vdcm.LegBackup, AltID: 0, BackupIndex: 1, Active: active == nIB2},
		}
	}
	r.writer.leg = vdcm.LegSwitch{Before: live(nIS2), After: live(nIB2), Sent: true, Verified: true, Payload: `{"activeAlternateId":0}`}
	a := r.action("Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02")
	out, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("failover test"))
	if err != nil || out.Status != StatusDone {
		t.Fatalf("%+v %v", out, err)
	}
	req := r.writer.legReq[0]
	if req.Owner != (vdcm.Ref{Kind: vdcm.KindOutputService, NativeID: nOS2}) || req.Target != nIB2 {
		t.Fatalf("%+v", req)
	}
	if out.Before.Active.Role != "main" || out.After.Active.Role != "backup" || out.After.Active.Label != "IN 233.33.1.2:50000" {
		t.Errorf("%+v / %+v", out.Before, out.After)
	}
	p := r.action("Switch processing Transcode HD to backup input 233.33.1.2:50000 on MUX 02")
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", p.ID, good("failover test")); err != nil {
		t.Fatal(err)
	}
	if got := r.writer.legReq[1].Owner; got != (vdcm.Ref{Kind: vdcm.KindProcessingService, NativeID: nPS2}) {
		t.Fatalf("%+v", got)
	}
}

func TestOneActionInFlightPerServiceAndPerDevice(t *testing.T) {
	r := newRig(t)
	r.writer.block = make(chan struct{})
	r.writer.ts = tsResult(1, 0, true)
	a := r.action(useMain)
	started := make(chan struct{})
	done := make(chan error, 1)
	r.svc.Writers = func(_ context.Context, v *registry.VDCM) (DeviceWriter, error) {
		close(started)
		return r.writer, nil
	}
	go func() {
		_, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason"))
		done <- err
	}()
	<-started
	// Same service: refused.
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason")); !errors.Is(err, ErrBusy) {
		t.Fatalf("same service: %v", err)
	}
	// Another service on the same device: refused by the device lock.
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-2", a.ID, good("reason")); !errors.Is(err, ErrBusy) {
		t.Fatalf("same device: %v", err)
	}
	close(r.writer.block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The lock is released afterwards.
	r.svc.Writers = func(_ context.Context, v *registry.VDCM) (DeviceWriter, error) { return r.writer, nil }
	if _, err := r.svc.Execute(context.Background(), engineer, "svc-1", a.ID, good("reason")); err != nil {
		t.Fatal(err)
	}
}

func TestListCarriesPathVersionAndEveryAction(t *testing.T) {
	r := newRig(t)
	l, err := r.svc.List(context.Background(), "svc-1")
	if err != nil || l.PathVersion != 7 || l.Total != len(l.Items) || l.Total != 7 || l.ServiceID != "svc-1" {
		t.Fatalf("%+v %v", l, err)
	}
	r.paths.err = path.ErrNoService
	if _, err := r.svc.List(context.Background(), "svc-1"); !errors.Is(err, path.ErrNoService) {
		t.Fatal(err)
	}
}

func TestErrTextNeverLeaksAndIsBounded(t *testing.T) {
	long := strings.Repeat("x", 500)
	msg := errText(&vdcm.StatusError{Kind: vdcm.ErrDecode, Status: 409, Body: long[:200]})
	if len(msg) > 260 || !strings.Contains(msg, "409") {
		t.Errorf("%d: %s", len(msg), msg)
	}
	if got := errText(vdcm.ErrAuth); !strings.Contains(got, "401") {
		t.Error(got)
	}
	if got := errText(context.DeadlineExceeded); !strings.Contains(got, "in time") {
		t.Error(got)
	}
}
