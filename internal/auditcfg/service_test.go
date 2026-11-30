package auditcfg

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// baselineDevice is a device on which the ten baseline alarms are all on,
// except "PAT Error", whose northbound flag is switched off.
func baselineDevice(t *testing.T) *fakeDevice {
	t.Helper()
	var x []map[string]any
	for _, it := range Baseline().Items {
		x = append(x, alarmEntry(it.AlarmID, it.Name, true, true))
	}
	x = append(x, alarmEntry(945, "SRT connection loss", true, false)) // not required: never reported
	d := newFakeDevice(t, x)
	d.set("Xgress", 34, true, false)
	return d
}

type rig struct {
	t      *testing.T
	dev    *fakeDevice
	reg    *memRegistry
	keys   *crypto.Keyring
	store  *memStore
	drift  *driftLog
	clk    *clock.Fake
	svc    *Service
	vdcm   *registry.VDCM
	audits []string
	mu     sync.Mutex
}

func newRig(t *testing.T, withPriv bool, profiles ...Profile) *rig {
	t.Helper()
	if len(profiles) == 0 {
		profiles = []Profile{Baseline()}
	}
	r := &rig{t: t, dev: baselineDevice(t), reg: newMemRegistry(), keys: testKeys(t), drift: newDriftLog(),
		clk: clock.NewFake(time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC))}
	r.store = newMemStore(profiles...)
	r.vdcm = r.reg.add(t, r.keys, r.dev, "v1", "Source 01", withPriv)
	r.svc = &Service{Store: r.store, Registry: r.reg, Reader: readerFor(r.reg, r.keys),
		Writer: PrivilegedWriters(r.reg, r.keys), Drift: r.drift, Clock: r.clk}
	return r
}

func (r *rig) rec() Recorder {
	return func(action, target string, before, after any) {
		b, _ := json.Marshal([]any{before, after})
		r.mu.Lock()
		r.audits = append(r.audits, action+" "+target+" "+string(b))
		r.mu.Unlock()
	}
}

func (r *rig) latest() *Stored {
	r.t.Helper()
	st, err := r.store.Latest(context.Background(), "v1", "p1")
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func finding(st *Stored, id int) Finding {
	for _, f := range st.Findings {
		if f.AlarmID == id {
			return f
		}
	}
	return Finding{}
}

// ---- detection -----------------------------------------------------------------

func TestRunDetectsNorthboundSwitchedOffForPATError(t *testing.T) {
	r := newRig(t, false)
	res, err := r.svc.Run(context.Background(), "v1", TriggerAPI)
	if err != nil || len(res) != 1 {
		t.Fatalf("%v %v", res, err)
	}
	st := r.latest()
	if st.Status != RunOK || st.Required != 10 || st.Drifted != 1 || st.Compliant != 9 || st.Trigger != TriggerAPI {
		t.Fatalf("%+v", st)
	}
	f := finding(st, 34)
	if f.Name != "PAT Error" || f.Status != StatusNorthboundOff || !f.Remediable || f.Actual == nil || !*f.Actual.Enable || *f.Actual.Northbound {
		t.Fatalf("PAT Error: %+v", f)
	}
	for _, f := range st.Findings {
		if f.AlarmID == 945 {
			t.Fatal("SRT connection loss must not be audited")
		}
	}
	// The drift alarm says so.
	d, ok := r.drift.raised["v1"]
	if !ok || d.Message() != "1 required alarm disabled" || len(d.Findings) != 1 {
		t.Fatalf("drift alarm: %+v", r.drift.calls)
	}
	// Nothing was written by an audit.
	if n := len(r.dev.patchLog()); n != 0 {
		t.Fatalf("audit sent %d PATCH requests", n)
	}
	for _, q := range r.dev.requests {
		if !strings.HasPrefix(q, "GET ") && q != "POST /api/authenticate" {
			t.Errorf("audit sent %s", q)
		}
	}
}

func TestDriftAlarmClearsWhenTheDeviceIsFixed(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	_, _ = r.svc.Run(ctx, "v1", TriggerLoop)
	r.dev.set("Xgress", 34, true, true)
	if _, err := r.svc.Run(ctx, "v1", TriggerLoop); err != nil {
		t.Fatal(err)
	}
	if _, still := r.drift.raised["v1"]; still || r.drift.cleared != 1 {
		t.Fatalf("calls: %v", r.drift.calls)
	}
	if st := r.latest(); st.Drifted != 0 || st.Compliant != 10 {
		t.Fatalf("%+v", st)
	}
}

func TestOnlyTheDefaultProfileDrivesTheDriftAlarm(t *testing.T) {
	other := Profile{Name: "extra", Items: []Item{req(17, "No ECMG Connection Available")}}
	other.Items[0].Scope = ScopeNode
	other.Items[0].Name = "Does Not Exist"
	base := Baseline()
	base.ID = "p1"
	r := newRig(t, false, base, other)
	if _, err := r.svc.Run(context.Background(), "v1", TriggerLoop); err != nil {
		t.Fatal(err)
	}
	if len(r.drift.calls) != 1 || !strings.HasPrefix(r.drift.calls[0], "raise 1 ") {
		t.Fatalf("calls: %v", r.drift.calls)
	}
	if st, err := r.store.Latest(context.Background(), "v1", "p2"); err != nil || st.Drifted != 1 {
		t.Fatalf("the second profile is audited too: %+v %v", st, err)
	}
}

func TestUnreadableFamiliesAreUnknownNotCompliant(t *testing.T) {
	// A profile with one alarm in the (unreadable) vMFP family and one in Xgress.
	p := Baseline()
	p.ID = "p1"
	p.Items = []Item{req(34, "PAT Error"), {AlarmID: 4, Name: "Link Loss", Scope: ScopeVMFP, Enable: true, Northbound: true}}
	r := newRig(t, false, p)
	r.dev.failGET["/api/v2/AlarmSettings/vMFP"] = 500
	if _, err := r.svc.Run(context.Background(), "v1", TriggerLoop); err != nil {
		t.Fatal(err)
	}
	st := r.latest()
	if st.Status != RunPartial || st.Drifted != 1 || st.Unknown != 1 || st.Compliant != 0 || st.Facts.MissingFamilies[0] != "vmfp" {
		t.Fatalf("%+v", st)
	}
	// Drift is still raised for what is known.
	if _, ok := r.drift.raised["v1"]; !ok {
		t.Fatal("drift alarm expected")
	}
	// With nothing drifted and something unknown the alarm is left as it is.
	r.dev.set("Xgress", 34, true, true)
	r.drift.calls = nil
	_, _ = r.svc.Run(context.Background(), "v1", TriggerLoop)
	if len(r.drift.calls) != 0 {
		t.Fatalf("an unknown result must not clear the alarm: %v", r.drift.calls)
	}
}

func TestUnreadableDeviceKeepsTheLastGoodResult(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	if _, err := r.svc.Run(ctx, "v1", TriggerLoop); err != nil {
		t.Fatal(err)
	}
	for _, p := range allFamilies {
		r.dev.failGET[p] = 403
	}
	r.drift.calls = nil
	_, err := r.svc.Run(ctx, "v1", TriggerLoop)
	if !errors.Is(err, vdcm.ErrForbidden) {
		t.Fatalf("err = %v", err)
	}
	st := r.latest()
	if st.Status != RunError || st.Error == "" || st.Drifted != 1 || len(st.Findings) != 10 || st.CheckedAt == nil {
		t.Fatalf("the last good findings must be kept: %+v", st)
	}
	if len(r.drift.calls) != 0 {
		t.Fatalf("a failed read must not touch the alarm: %v", r.drift.calls)
	}
}

func TestUnreachableDeviceIsAnErrorNotACompliantResult(t *testing.T) {
	r := newRig(t, false)
	r.dev.Close()
	_, err := r.svc.Run(context.Background(), "v1", TriggerLoop)
	if !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if st := r.latest(); st.Status != RunError {
		t.Fatalf("%+v", st)
	}
	if len(r.drift.calls) != 0 {
		t.Fatalf("%v", r.drift.calls)
	}
}

func TestRunRefusesToOverlap(t *testing.T) {
	r := newRig(t, false)
	unlock, ok := r.svc.lock("v1")
	if !ok {
		t.Fatal("lock")
	}
	defer unlock()
	if _, err := r.svc.Run(context.Background(), "v1", TriggerAPI); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoopRunsWhenDueOnly(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	loops := r.svc.Factory()(collectorTarget("v1"))
	if len(loops) != 1 || loops[0].Name != "alarm_audit" || loops[0].Class != "" || loops[0].Interval != CheckInterval {
		t.Fatalf("%+v", loops)
	}
	run := loops[0].Run
	if err := run(ctx); err != nil { // never audited: due
		t.Fatal(err)
	}
	if r.store.saves != 1 {
		t.Fatalf("saves = %d", r.store.saves)
	}
	r.clk.Advance(30 * time.Minute)
	if err := run(ctx); err != nil || r.store.saves != 1 {
		t.Fatalf("not due yet: saves = %d, err %v", r.store.saves, err)
	}
	r.clk.Advance(31 * time.Minute)
	if err := run(ctx); err != nil || r.store.saves != 2 {
		t.Fatalf("hourly: saves = %d, err %v", r.store.saves, err)
	}
	// A failed attempt is retried after five minutes, not an hour.
	r.dev.Close()
	r.clk.Advance(AuditInterval + time.Second)
	if err := run(ctx); !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if ok, _ := r.svc.due(ctx, "v1"); ok {
		t.Fatal("should wait after a failure")
	}
	r.clk.Advance(RetryInterval)
	if ok, _ := r.svc.due(ctx, "v1"); !ok {
		t.Fatal("should retry after the retry interval")
	}
}

// ---- remediation ---------------------------------------------------------------

func TestPlanShowsTheExactChange(t *testing.T) {
	r := newRig(t, true)
	p, _ := r.store.Profile(context.Background(), "")
	plan, res, err := r.svc.Plan(context.Background(), "v1", *p, nil)
	if err != nil || res.Drifted != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if len(plan.Changes) != 1 {
		t.Fatalf("%+v", plan.Changes)
	}
	c := plan.Changes[0]
	if c.Scope != "xgress" || c.AlarmID != 34 || c.Name != "PAT Error" ||
		!*c.Before.Enable || *c.Before.Northbound || !*c.After.Enable || !*c.After.Northbound {
		t.Fatalf("%+v", c)
	}
	// A plan never writes.
	if n := len(r.dev.patchLog()); n != 0 {
		t.Fatalf("%d PATCH", n)
	}
}

func TestRemediationSwitchesNorthboundOnWithAnAuditRowOfBeforeAndAfter(t *testing.T) {
	r := newRig(t, true)
	ctx := context.Background()
	_, _ = r.svc.Run(ctx, "v1", TriggerLoop)
	p, _ := r.store.Profile(ctx, "")
	plan, _, err := r.svc.Plan(ctx, "v1", *p, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Applied) != 1 || len(out.Failed) != 0 || !out.Applied[0].Verified || !*out.Applied[0].Actual.Northbound {
		t.Fatalf("%+v", out)
	}
	// The device holds the new value, and the write used the privileged account.
	if en, nb := r.dev.alarm("Xgress", 34); !en || !nb {
		t.Fatalf("device: enable %v northbound %v", en, nb)
	}
	patches := r.dev.patchLog()
	if len(patches) != 1 || patches[0].Login != adminLogin || patches[0].Path != "/api/v2/AlarmSettings/Xgress" ||
		patches[0].Body != `{"alarms":[{"alarmID":34,"enableNorthbound":true}]}` {
		t.Fatalf("patches: %+v", patches)
	}
	// One audit row with before and after.
	if len(r.audits) != 1 {
		t.Fatalf("audit rows: %q", r.audits)
	}
	row := r.audits[0]
	for _, want := range []string{ActionPatch, r.vdcm.MgmtHost, `"alarmId":34`, `"alarmName":"PAT Error"`,
		`[{"alarmId":34,"alarmName":"PAT Error","enable":true,"enableNorthbound":false,`, `"enableNorthbound":true,"scope":"xgress","vdcmId":"v1","vdcmName":"Source 01","verified":true}]`} {
		if !strings.Contains(row, want) {
			t.Errorf("audit row lacks %s:\n%s", want, row)
		}
	}
	// No secret in the audit row.
	for _, secret := range []string{adminPass, guestPass, "Bearer", "token"} {
		if strings.Contains(row, secret) {
			t.Errorf("audit row contains %q", secret)
		}
	}
	// The monitor re-read the device: compliant now, drift alarm cleared.
	if st := r.latest(); st.Drifted != 0 || st.Trigger != TriggerRemediation {
		t.Fatalf("%+v", st)
	}
	if _, still := r.drift.raised["v1"]; still {
		t.Fatal("drift alarm should be cleared")
	}
}

func TestRemediationIsRefusedWithoutAPrivilegedCredential(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	p, _ := r.store.Profile(ctx, "")
	plan, _, err := r.svc.Plan(ctx, "v1", *p, nil)
	if err != nil || len(plan.Changes) != 1 {
		t.Fatalf("%v %+v", err, plan)
	}
	if _, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec()); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("err = %v", err)
	}
	if n := len(r.dev.patchLog()); n != 0 || len(r.audits) != 0 {
		t.Fatalf("a refused remediation must send nothing: %d PATCH, audits %q", n, r.audits)
	}
	// Not even a login with the privileged account was attempted, and the read
	// credential was not used for anything but reads.
	for _, q := range r.dev.requests {
		if strings.HasPrefix(q, "PATCH") {
			t.Fatalf("%s", q)
		}
	}
	// No writer configured at all is a refusal as well.
	r.svc.Writer = nil
	if _, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec()); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("err = %v", err)
	}
}

func TestPrivilegedWritersNeverFallBackToTheReadCredential(t *testing.T) {
	r := newRig(t, true)
	ctx := context.Background()
	// Wrong master key: the privileged credential cannot be decrypted.
	other, _ := crypto.NewKeyring("k1", map[string][]byte{"k1": []byte(strings.Repeat("z", 32))})
	if _, err := PrivilegedWriters(r.reg, other)(ctx, r.vdcm); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("undecryptable: %v", err)
	}
	if _, err := PrivilegedWriters(r.reg, nil)(ctx, r.vdcm); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("no keys: %v", err)
	}
	// An empty stored credential.
	r.reg.mu.Lock()
	r.reg.creds["v1"]["privileged"] = registry.StoredCred{Username: "", SecretEnc: ""}
	r.reg.mu.Unlock()
	if _, err := PrivilegedWriters(r.reg, r.keys)(ctx, r.vdcm); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("empty: %v", err)
	}
	if len(r.dev.requests) != 0 {
		t.Fatalf("no request may be made: %v", r.dev.requests)
	}
}

func TestRemediationRecordsAWriteTheDeviceDidNotKeep(t *testing.T) {
	r := newRig(t, true)
	r.dev.ignoreWrites = true
	ctx := context.Background()
	p, _ := r.store.Profile(ctx, "")
	plan, _, _ := r.svc.Plan(ctx, "v1", *p, nil)
	out, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Applied) != 0 || len(out.Failed) != 1 || out.Failed[0].Actual == nil || *out.Failed[0].Actual.Northbound {
		t.Fatalf("%+v", out)
	}
	if len(r.audits) != 1 || !strings.Contains(r.audits[0], `"verified":false`) {
		t.Fatalf("%q", r.audits)
	}
	if st := r.latest(); st.Drifted != 1 {
		t.Fatalf("the re-audit must still see the drift: %+v", st)
	}
}

func TestRemediationFailureIsAuditedAndNotRetried(t *testing.T) {
	r := newRig(t, true)
	// The privileged account is wrong on the device: the write is refused with 401 at login.
	r.reg.mu.Lock()
	enc, _ := r.keys.Encrypt(crypto.Secret("not-the-password"))
	r.reg.creds["v1"]["privileged"] = registry.StoredCred{Username: adminLogin, SecretEnc: enc}
	r.reg.mu.Unlock()
	ctx := context.Background()
	p, _ := r.store.Profile(ctx, "")
	plan, _, _ := r.svc.Plan(ctx, "v1", *p, nil)
	out, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Failed) != 1 || len(out.Applied) != 0 || !strings.Contains(out.Failed[0].Error, "authentication") {
		t.Fatalf("%+v", out)
	}
	if len(r.audits) != 1 || !strings.HasPrefix(r.audits[0], ActionPatchFailed) || strings.Contains(r.audits[0], "not-the-password") {
		t.Fatalf("%q", r.audits)
	}
	if n := len(r.dev.patchLog()); n != 0 {
		t.Fatalf("%d PATCH", n)
	}
}

func TestRemediationCanBeRestrictedToSomeItems(t *testing.T) {
	r := newRig(t, true)
	r.dev.set("Xgress", 55, false, false)
	ctx := context.Background()
	p, _ := r.store.Profile(ctx, "")
	plan, res, _ := r.svc.Plan(ctx, "v1", *p, []ItemRef{{Scope: "xgress", AlarmID: 55}})
	if res.Drifted != 2 || len(plan.Changes) != 1 || plan.Changes[0].AlarmID != 55 {
		t.Fatalf("%+v", plan)
	}
	out, _ := r.svc.Apply(ctx, r.vdcm, plan, r.rec())
	if len(out.Applied) != 1 {
		t.Fatalf("%+v", out)
	}
	if en, nb := r.dev.alarm("Xgress", 55); !en || !nb {
		t.Fatal("TS Loss not switched on")
	}
	if _, nb := r.dev.alarm("Xgress", 34); nb {
		t.Fatal("PAT Error was not selected and must stay as it was")
	}
	// A disabled alarm gets both flags in one entry.
	if p := r.dev.patchLog()[0].Body; p != `{"alarms":[{"alarmID":55,"enable":true,"enableNorthbound":true}]}` {
		t.Fatalf("%s", p)
	}
}

func TestRemediationOfThumbnailsWhenTheProfileRequiresThem(t *testing.T) {
	yes := true
	p := Baseline()
	p.ID = "p1"
	p.Options.ThumbnailEnabled = &yes
	r := newRig(t, true, p)
	ctx := context.Background()
	plan, _, err := r.svc.Plan(ctx, "v1", p, []ItemRef{{Scope: ScopeThumbnail}})
	if err != nil || len(plan.Changes) != 1 || plan.Changes[0].Scope != ScopeThumbnail {
		t.Fatalf("%v %+v", err, plan)
	}
	out, err := r.svc.Apply(ctx, r.vdcm, plan, r.rec())
	if err != nil || len(out.Applied) != 1 || !out.Applied[0].Verified {
		t.Fatalf("%v %+v", err, out)
	}
	patches := r.dev.patchLog()
	if len(patches) != 1 || patches[0].Path != "/api/v2/AppSettings/Node/Configuration/Thumbnail" || patches[0].Body != `{"thumbnail":{"enable":true}}` {
		t.Fatalf("%+v", patches)
	}
	if len(r.audits) != 1 || !strings.Contains(r.audits[0], `"thumbnailEnabled":true`) {
		t.Fatalf("%q", r.audits)
	}
}

func TestPlanChangesSkipsWhatTheMonitorDoesNotChange(t *testing.T) {
	yes := true
	zero := 0
	s := xgress(as(34, "PAT Error", true, false), vdcm.AlarmSetting{ID: 3, Name: "CC Error", Enabled: true, Northbound: true, Severity: "Information", DebounceBegin: 9})
	p := profile(req(34, "PAT Error"), req(99, "Not On Device"),
		Item{AlarmID: 3, Name: "CC Error", Scope: ScopeXgress, Enable: true, Northbound: true, MinSeverity: "Major", MaxDebounceBegin: &zero})
	p.Options = Options{GenerateAlarms: "All", ThumbnailEnabled: &yes}
	s.XgressOptions = &vdcm.XgressOptions{GenerateAlarms: "GroomedOnly"}
	s.Thumbnail = &vdcm.ThumbnailConfig{}
	plan := PlanChanges(Audit(s, p), nil)
	if len(plan.Changes) != 2 || plan.Changes[0].AlarmID != 34 || plan.Changes[1].Scope != ScopeThumbnail {
		t.Fatalf("changes: %+v", plan.Changes)
	}
	reasons := map[string]string{}
	for _, sk := range plan.Skipped {
		reasons[sk.Name] = sk.Reason
	}
	if len(plan.Skipped) != 3 || !strings.Contains(reasons["Not On Device"], "no such alarm") ||
		!strings.Contains(reasons["CC Error"], "reported") || !strings.Contains(reasons["generateAlarms"], "not a documented write path") {
		t.Fatalf("skipped: %+v", plan.Skipped)
	}
}

func TestDriftMessage(t *testing.T) {
	for _, tc := range []struct {
		d    Drift
		want string
	}{
		{Drift{Drifted: 1, AlarmsOnly: true}, "1 required alarm disabled"},
		{Drift{Drifted: 8, AlarmsOnly: true}, "8 required alarms disabled"},
		{Drift{Drifted: 1}, "1 alarm setting differs from the profile"},
		{Drift{Drifted: 3}, "3 alarm settings differ from the profile"},
	} {
		if got := tc.d.Message(); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
