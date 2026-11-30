package readiness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"vdcm-monitor/internal/auditcfg"
)

var ctx = context.Background()

func enableAll(reason string) EnableRequest {
	return EnableRequest{Items: []Item{ItemMetrics, ItemThumbnails, ItemAlarms}, Confirm: true, Reason: reason}
}

func TestStatusBeforeAnyCheckIsUnknownAndNeverContactsTheDevice(t *testing.T) {
	r := newRig(t)
	rd, err := r.svc.Status(ctx, r.vdcm(vdcmA))
	if err != nil {
		t.Fatal(err)
	}
	if rd.Overall != StateUnknown || len(rd.Items) != 3 || !rd.CanEnable {
		t.Fatalf("%+v", rd)
	}
	for _, it := range rd.Items {
		if it.State != StateUnknown || it.ReasonCode != ReasonNeverChecked || it.Reason == "" {
			t.Errorf("%+v", it)
		}
	}
	if n := len(r.devs[vdcmA].requestLog()); n != 0 {
		t.Fatalf("Status contacted the device: %v", r.devs[vdcmA].requestLog())
	}
}

func TestCheckReadsLiveWithTheReadCredentialAndWritesNothing(t *testing.T) {
	r := newRig(t)
	rd, err := r.svc.Check(ctx, r.vdcm(vdcmA))
	if err != nil {
		t.Fatal(err)
	}
	if !rd.Checked || rd.Overall != StateNeedsEnable {
		t.Fatalf("%+v", rd)
	}
	for _, want := range []Item{ItemAlarms, ItemThumbnails, ItemMetrics} {
		it := itemByName(rd.Items, want)
		if it.State != StateNeedsEnable || it.Source != "live" || it.CheckedAt == nil || it.Change == "" || it.Reason == "" {
			t.Errorf("%s: %+v", want, it)
		}
	}
	if a := itemByName(rd.Items, ItemAlarms); !strings.Contains(a.Reason, "5 of 10") {
		t.Errorf("alarms reason: %q", a.Reason)
	}
	if m := itemByName(rd.Items, ItemMetrics); m.Current != "ApiMetricsMode = Disabled" || !strings.Contains(m.Change, `{"ApiMetricsMode":"DataPreloadAndParse"}`) {
		t.Errorf("metrics: %+v", m)
	}
	if p := r.devs[vdcmA].patchLog(); len(p) != 0 {
		t.Fatalf("a check wrote to the device: %v", p)
	}
	for _, q := range r.devs[vdcmA].requestLog() {
		if !strings.HasPrefix(q, "guest GET ") {
			t.Errorf("a check must use the read credential and GET only: %q", q)
		}
	}
	// Status now shows the stored facts without another request.
	n := len(r.devs[vdcmA].requestLog())
	st, err := r.svc.Status(ctx, r.vdcm(vdcmA))
	if err != nil || st.Overall != StateNeedsEnable || len(r.devs[vdcmA].requestLog()) != n {
		t.Fatalf("%+v %v", st, err)
	}
	if itemByName(st.Items, ItemAlarms).Source != "audit" || itemByName(st.Items, ItemMetrics).Source != "rest_config" {
		t.Errorf("sources: %+v", st.Items)
	}
}

func TestEnableAllSwitchesEverythingOnWithExactWritesAndOneAuditEntry(t *testing.T) {
	r := newRig(t)
	dev := r.devs[vdcmA]
	res, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), enableAll("  MUX 01 shows no pictures  "))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "done" || res.Refused != nil || len(res.Items) != 3 {
		t.Fatalf("%+v", res)
	}
	for _, it := range res.Items {
		if it.Status != StatusDone || it.Message == "" {
			t.Errorf("%+v", it)
		}
	}
	// Items come back in display order, whatever the order of the request.
	if res.Items[0].Item != ItemAlarms || res.Items[1].Item != ItemThumbnails || res.Items[2].Item != ItemMetrics {
		t.Errorf("order: %v", res.Items)
	}
	if m := resultOf(res.Items, ItemMetrics); m.Before != "Disabled" || m.After != "DataPreloadAndParse" {
		t.Errorf("metrics: %+v", m)
	}
	if th := resultOf(res.Items, ItemThumbnails); th.Before != "disabled" || th.After != "enabled" {
		t.Errorf("thumbnails: %+v", th)
	}
	if a := resultOf(res.Items, ItemAlarms); len(a.Changes) != 5 || a.Changes[0].Before == a.Changes[0].After {
		t.Errorf("alarms: %+v", a)
	}
	if dev.alarmsOff() != 0 || !dev.thumbEnabled() || dev.restMode() != "DataPreloadAndParse" {
		t.Fatalf("device state: off=%d thumb=%v rest=%q", dev.alarmsOff(), dev.thumbEnabled(), dev.restMode())
	}
	if dev.rest["ComponentHandling"] != "Manual" || dev.rest["IGMP_Mode"] != "Managed" {
		t.Errorf("other RestConfig members changed: %v", dev.rest)
	}
	// One write per setting, all with the privileged credential, nothing else is written.
	var rest, thumb, alarms int
	for _, p := range dev.patchLog() {
		if !strings.HasPrefix(p, "admin PATCH ") {
			t.Errorf("a write must use the privileged credential: %q", p)
		}
		switch {
		case p == `admin PATCH /api/RestConfig {"ApiMetricsMode":"DataPreloadAndParse"}`:
			rest++
		case p == `admin PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail {"thumbnail":{"enable":true}}`:
			thumb++
		case strings.HasPrefix(p, "admin PATCH /api/v2/AlarmSettings/Xgress "):
			alarms++
		default:
			t.Errorf("unexpected write: %q", p)
		}
	}
	if rest != 1 || thumb != 1 || alarms != 1 {
		t.Errorf("writes: rest=%d thumb=%d alarms=%d", rest, thumb, alarms)
	}
	for _, q := range dev.requestLog() {
		if strings.HasPrefix(q, "guest ") && !strings.Contains(q, " GET ") {
			t.Errorf("the read credential wrote: %q", q)
		}
	}

	// The audit log: one summary per run, and the per-setting records, all with the reason, no secret.
	sum := r.auditRows(AuditAction)
	if len(sum) != 1 || sum[0].Actor != "alice" || sum[0].Target != r.vdcm(vdcmA).MgmtHost {
		t.Fatalf("summary entries: %+v", sum)
	}
	if sum[0].Before["reason"] != "MUX 01 shows no pictures" || sum[0].Before["vdcmId"] != vdcmA || sum[0].Before["vdcmName"] != "MUX 01" ||
		sum[0].After["status"] != "done" {
		t.Errorf("summary: %+v", sum[0])
	}
	if len(r.auditRows("rest_config.patch")) != 1 || len(r.auditRows("alarm_settings.patch")) != 6 {
		t.Errorf("per-setting records: rest=%d alarm+thumb=%d", len(r.auditRows("rest_config.patch")), len(r.auditRows("alarm_settings.patch")))
	}
	for _, row := range r.auditRows("") {
		raw, _ := json.Marshal(row)
		for _, secret := range []string{adminPass, guestPass, "Bearer"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("audit entry %s leaks %q: %s", row.Action, secret, raw)
			}
		}
		if row.Action != AuditAction && row.Before["reason"] != "MUX 01 shows no pictures" {
			t.Errorf("%s has no reason: %+v", row.Action, row.Before)
		}
	}
	// The hook fires once with the changed items; the stored state follows the device.
	if got := r.changes(); len(got) != 1 || got[0] != vdcmA+":alarms,thumbnails,metrics" {
		t.Errorf("OnChange: %v", got)
	}
	if res.Readiness == nil || res.Readiness.Overall != StateOK {
		t.Fatalf("readiness after: %+v", res.Readiness)
	}
}

func TestEnableIsIdempotent(t *testing.T) {
	r := newRig(t)
	if _, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), enableAll("first run")); err != nil {
		t.Fatal(err)
	}
	patches := len(r.devs[vdcmA].patchLog())
	res, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), enableAll("second run"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "unchanged" {
		t.Fatalf("%+v", res)
	}
	for _, it := range res.Items {
		if it.Status != StatusUnchanged {
			t.Errorf("%+v", it)
		}
	}
	if n := len(r.devs[vdcmA].patchLog()); n != patches {
		t.Fatalf("a second run wrote %d more times", n-patches)
	}
	if got := r.changes(); len(got) != 1 {
		t.Errorf("OnChange must not fire for an unchanged run: %v", got)
	}
	// Both runs are in the audit log, the second as unchanged.
	if rows := r.auditRows(AuditAction); len(rows) != 2 || rows[1].After["status"] != "unchanged" {
		t.Errorf("%+v", rows)
	}
}

func TestDryRunPlansWithoutWritingOrAuditing(t *testing.T) {
	r := newRig(t)
	res, err := r.svc.Enable(ctx, engineerP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemThumbnails, ItemMetrics}, Reason: "just looking", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Status != "planned" || len(res.Items) != 2 {
		t.Fatalf("%+v", res)
	}
	for _, it := range res.Items {
		if it.Status != StatusPlanned || !strings.HasPrefix(it.Message, "Would ") {
			t.Errorf("%+v", it)
		}
	}
	if len(r.devs[vdcmA].patchLog()) != 0 || len(r.auditRows("")) != 0 || len(r.changes()) != 0 {
		t.Fatalf("a dry run must not write, audit or fire hooks: %v %v", r.devs[vdcmA].patchLog(), r.auditRows(""))
	}
}

func TestOnlyTheChosenItemsAreTouched(t *testing.T) {
	r := newRig(t)
	dev := r.devs[vdcmA]
	res, err := r.svc.Enable(ctx, engineerP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "thumbnails only"})
	if err != nil || res.Status != "done" || len(res.Items) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if p := dev.patchLog(); len(p) != 1 || !strings.Contains(p[0], "Thumbnail") {
		t.Fatalf("writes: %v", p)
	}
	if dev.alarmsOff() != 5 || dev.restMode() != "Disabled" {
		t.Fatalf("other settings changed: off=%d rest=%q", dev.alarmsOff(), dev.restMode())
	}

	// Metrics only: the alarm families are not even read.
	r2 := newRig(t)
	res, err = r2.svc.Enable(ctx, engineerP, r2.vdcm(vdcmA), EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "metrics only"})
	if err != nil || res.Status != "done" {
		t.Fatalf("%+v %v", res, err)
	}
	// The alarm families are read only by the audit that follows the write, never to plan it.
	patchAt, alarmAt := -1, -1
	for i, q := range r2.devs[vdcmA].requestLog() {
		if strings.Contains(q, " PATCH ") && patchAt < 0 {
			patchAt = i
		}
		if strings.Contains(q, "AlarmSettings") && alarmAt < 0 {
			alarmAt = i
		}
	}
	if patchAt < 0 || (alarmAt >= 0 && alarmAt < patchAt) {
		t.Errorf("metrics only must not read the alarm settings before writing: patch at %d, first alarm read at %d", patchAt, alarmAt)
	}
	if p := r2.devs[vdcmA].patchLog(); len(p) != 1 || p[0] != `admin PATCH /api/RestConfig {"ApiMetricsMode":"DataPreloadAndParse"}` {
		t.Fatalf("writes: %v", p)
	}
}

func TestMetricsAlreadyExposedInAnyModeIsLeftAlone(t *testing.T) {
	r := newRig(t)
	r.devs[vdcmA].rest["ApiMetricsMode"] = "SingleRequest"
	res, err := r.svc.Enable(ctx, engineerP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "metrics only"})
	if err != nil || res.Status != "unchanged" || res.Items[0].After != "SingleRequest" {
		t.Fatalf("%+v %v", res, err)
	}
	if len(r.devs[vdcmA].patchLog()) != 0 {
		t.Fatal("wrote to a device that already exposes metrics")
	}
}

func TestItemsFailIndependently(t *testing.T) {
	r := newRig(t)
	dev := r.devs[vdcmA]
	delete(dev.rest, "ApiMetricsMode") // a release before V22_02_00
	res, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), enableAll("all of it"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" {
		t.Fatalf("%+v", res)
	}
	if m := resultOf(res.Items, ItemMetrics); m.Status != StatusFailed || !strings.Contains(m.Message, "Not supported") {
		t.Errorf("metrics: %+v", m)
	}
	if resultOf(res.Items, ItemAlarms).Status != StatusDone || resultOf(res.Items, ItemThumbnails).Status != StatusDone {
		t.Errorf("the other items must still be done: %+v", res.Items)
	}
	if dev.restMode() != "" {
		t.Error("RestConfig was written")
	}
	if got := r.changes(); len(got) != 1 || got[0] != vdcmA+":alarms,thumbnails" {
		t.Errorf("OnChange: %v", got)
	}
	st, _ := r.svc.Status(ctx, r.vdcm(vdcmA))
	if m := itemByName(st.Items, ItemMetrics); m.State != StateNotSupported || m.ReasonCode != ReasonOldRelease {
		t.Errorf("metrics state: %+v", m)
	}
}

func TestAWriteTheDeviceDoesNotKeepIsUnverified(t *testing.T) {
	r := newRig(t)
	dev := r.devs[vdcmA]
	dev.ignoreRest = true
	res, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemMetrics, ItemThumbnails}, Confirm: true, Reason: "verify me"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "unverified" {
		t.Fatalf("%+v", res)
	}
	if m := resultOf(res.Items, ItemMetrics); m.Status != StatusUnverified || m.After != "Disabled" {
		t.Errorf("metrics: %+v", m)
	}
	if resultOf(res.Items, ItemThumbnails).Status != StatusDone {
		t.Errorf("thumbnails: %+v", res.Items)
	}
	if rows := r.auditRows(AuditAction); len(rows) != 1 || rows[0].After["status"] != "unverified" {
		t.Errorf("%+v", rows)
	}
	if got := r.changes(); len(got) != 1 || !strings.Contains(got[0], "metrics") {
		t.Errorf("an unverified write may have changed the device, so the hook fires: %v", got)
	}
}

func TestReadAccountThatMayNotReadRestConfigDoesNotBlockTheSwitchOn(t *testing.T) {
	r := newRig(t)
	dev := r.devs[vdcmA]
	dev.restForbiddenForGuest = true
	chk, err := r.svc.Check(ctx, r.vdcm(vdcmA))
	if err != nil {
		t.Fatal(err)
	}
	if m := itemByName(chk.Items, ItemMetrics); m.State != StateUnknown || !strings.Contains(m.Reason, "403") {
		t.Errorf("metrics state: %+v", m)
	}
	res, err := r.svc.Enable(ctx, engineerP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "guest cannot see it"})
	if err != nil || res.Status != "done" || dev.restMode() != "DataPreloadAndParse" {
		t.Fatalf("%+v %v mode=%q", res, err, dev.restMode())
	}
	// The privileged account found the metrics already on elsewhere: nothing is written.
	r2 := newRig(t)
	r2.devs[vdcmA].restForbiddenForGuest = true
	r2.devs[vdcmA].rest["ApiMetricsMode"] = "DataPreload"
	res, err = r2.svc.Enable(ctx, engineerP, r2.vdcm(vdcmA), EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "already on"})
	if err != nil || res.Status != "unchanged" || len(r2.devs[vdcmA].patchLog()) != 0 {
		t.Fatalf("%+v %v %v", res, err, r2.devs[vdcmA].patchLog())
	}
}

func TestRefusals(t *testing.T) {
	r := newRig(t)
	req := EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "needed"}
	for name, tc := range map[string]struct {
		edit func(id string)
		code string
	}{
		"disabled":      {func(id string) { r.reg.edit(id, func(v *registryVDCM) { v.Enabled = false }) }, ReasonVDCMDisabled},
		"rest down":     {func(id string) { r.reg.edit(id, func(v *registryVDCM) { v.RESTState = "down" }) }, ReasonRESTDown},
		"no privileged": {func(id string) { r.reg.edit(id, func(v *registryVDCM) { v.HasPrivPass = false }) }, ReasonNoPrivileged},
	} {
		id := map[string]string{"disabled": vdcmA, "rest down": vdcmB, "no privileged": vdcmC}[name]
		if id == vdcmC {
			r.addDevice(vdcmC, "MUX 03", true)
		}
		tc.edit(id)
		res, err := r.svc.Enable(ctx, adminP, r.vdcm(id), req)
		if err != nil || res.Status != "refused" || res.Refused == nil || res.Refused.Code != tc.code || res.Refused.Message == "" {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		if n := len(r.devs[id].requestLog()); n != 0 {
			t.Errorf("%s: a refused run contacted the device: %v", name, r.devs[id].requestLog())
		}
	}
	if len(r.auditRows("")) != 0 {
		t.Errorf("a refused run wrote audit entries: %+v", r.auditRows(""))
	}
	// A dry run needs no privileged credential (it only reads), but still an enabled vDCM that is up.
	dry := req
	dry.DryRun = true
	if res, _ := r.svc.Enable(ctx, adminP, r.vdcm(vdcmC), dry); res.Refused != nil || res.Status != "planned" {
		t.Errorf("dry run without a privileged credential: %+v", res)
	}
	if res, _ := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), dry); res.Refused == nil || res.Refused.Code != ReasonVDCMDisabled {
		t.Errorf("dry run on a disabled vDCM: %+v", res)
	}
	// The master key is missing: no writer source.
	r.svc.Audit.Writer = nil
	r.reg.edit(vdcmB, func(v *registryVDCM) { v.RESTState = "up" })
	if res, _ := r.svc.Enable(ctx, adminP, r.vdcm(vdcmB), req); res.Refused == nil || res.Refused.Code != ReasonNoMasterKey {
		t.Errorf("no master key: %+v", res)
	}
}

func TestOneRunInFlightPerVDCM(t *testing.T) {
	r := newRig(t)
	unlock, ok := r.svc.lock(vdcmA)
	if !ok {
		t.Fatal("could not take the lock")
	}
	res, err := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "second one"})
	if err != nil || res.Refused == nil || res.Refused.Code != ReasonBusy {
		t.Fatalf("%+v %v", res, err)
	}
	if len(r.devs[vdcmA].requestLog()) != 0 {
		t.Fatal("a busy refusal contacted the device")
	}
	unlock()
	if res, _ := r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "after"}); res.Status != "done" {
		t.Fatalf("%+v", res)
	}
	// A running audit of the same vDCM is also a reason to wait: the write goes through the audit lock.
	dev := r.devs[vdcmA]
	dev.gate, dev.gateHit = make(chan struct{}), make(chan struct{})
	dev.mu.Lock()
	dev.thumb["enable"] = false
	dev.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := r.svc.Audit.Run(ctx, vdcmA, auditcfg.TriggerLoop); done <- err }()
	<-dev.gateHit
	res, _ = r.svc.Enable(ctx, adminP, r.vdcm(vdcmA), EnableRequest{Items: []Item{ItemThumbnails}, Confirm: true, Reason: "during audit"})
	close(dev.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if res.Refused == nil || res.Refused.Code != ReasonBusy {
		t.Fatalf("while an audit runs: %+v", res)
	}
	if dev.thumbEnabled() {
		t.Fatal("wrote while the audit held the lock")
	}
}

func TestRequestValidation(t *testing.T) {
	r := newRig(t)
	v := r.vdcm(vdcmA)
	for name, req := range map[string]EnableRequest{
		"no items":       {Confirm: true, Reason: "reason"},
		"unknown item":   {Items: []Item{"reboot"}, Confirm: true, Reason: "reason"},
		"duplicate item": {Items: []Item{ItemMetrics, ItemMetrics}, Confirm: true, Reason: "reason"},
		"no reason":      {Items: []Item{ItemMetrics}, Confirm: true},
		"short reason":   {Items: []Item{ItemMetrics}, Confirm: true, Reason: " ab "},
		"long reason":    {Items: []Item{ItemMetrics}, Confirm: true, Reason: strings.Repeat("x", 501)},
		"no confirm":     {Items: []Item{ItemMetrics}, Reason: "reason"},
	} {
		_, err := r.svc.Enable(ctx, adminP, v, req)
		var inv *InvalidError
		if !errors.As(err, &inv) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(r.devs[vdcmA].requestLog()) != 0 {
		t.Fatal("an invalid request reached the device")
	}
	// A dry run needs a reason but no confirmation.
	if _, err := r.svc.Enable(ctx, adminP, v, EnableRequest{Items: []Item{ItemMetrics}, Reason: "reason", DryRun: true}); err != nil {
		t.Errorf("dry run: %v", err)
	}
}

func TestBulkContinuesAfterAFailure(t *testing.T) {
	r := newRig(t)
	r.addDevice(vdcmC, "MUX 03", false) // no privileged credential
	delete(r.devs[vdcmB].rest, "ApiMetricsMode")
	const ghost = "99999999-9999-9999-9999-999999999999"
	res, err := r.svc.EnableMany(ctx, adminP, BulkRequest{
		VDCMIDs:       []string{vdcmA, vdcmB, vdcmC, ghost},
		EnableRequest: EnableRequest{Items: []Item{ItemThumbnails, ItemMetrics}, Confirm: true, Reason: "fleet fix"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 4 {
		t.Fatalf("%+v", res)
	}
	got := map[string]RunResult{}
	for _, x := range res.Results {
		got[x.VDCM.ID] = x
	}
	if got[vdcmA].Status != "done" || got[vdcmB].Status != "failed" || got[vdcmC].Status != "refused" || got[ghost].Status != "refused" {
		t.Fatalf("%+v", res.Results)
	}
	if got[vdcmC].Refused.Code != ReasonNoPrivileged || got[ghost].Refused.Code != ReasonNotFound {
		t.Errorf("%+v %+v", got[vdcmC].Refused, got[ghost].Refused)
	}
	if resultOf(got[vdcmB].Items, ItemThumbnails).Status != StatusDone {
		t.Errorf("the failing metrics item must not stop the thumbnails: %+v", got[vdcmB].Items)
	}
	if res.Totals != (BulkTotals{VDCMs: 4, Done: 1, Failed: 1, Refused: 2}) {
		t.Errorf("totals: %+v", res.Totals)
	}
	if !r.devs[vdcmA].thumbEnabled() || r.devs[vdcmC].thumbEnabled() || len(r.devs[vdcmC].requestLog()) != 0 {
		t.Error("the vDCM without a privileged credential was touched")
	}
	if rows := r.auditRows(AuditAction); len(rows) != 2 { // A and B ran; C and the ghost were refused
		t.Errorf("one audit entry per run vDCM: %d", len(rows))
	}
	// Dry run over the same set: nothing is written.
	before := len(r.devs[vdcmA].patchLog())
	dry, err := r.svc.EnableMany(ctx, engineerP, BulkRequest{VDCMIDs: []string{vdcmA, vdcmC},
		EnableRequest: EnableRequest{Items: []Item{ItemAlarms}, Reason: "preview", DryRun: true}})
	if err != nil || !dry.DryRun || dry.Totals.Planned != 2 || len(r.devs[vdcmA].patchLog()) != before {
		t.Fatalf("%+v %v", dry, err)
	}
}

func TestBulkRequestLimits(t *testing.T) {
	r := newRig(t)
	ok := EnableRequest{Items: []Item{ItemMetrics}, Confirm: true, Reason: "reason"}
	var many []string
	for i := 0; i < MaxBulk+1; i++ {
		many = append(many, strings.Repeat("a", 8)+"-0000-0000-0000-"+strings.Repeat("0", 11)+string(rune('a'+i%26)))
	}
	for name, ids := range map[string][]string{"none": nil, "too many": many, "duplicate": {vdcmA, vdcmA}, "empty id": {vdcmA, " "}} {
		if _, err := r.svc.EnableMany(ctx, adminP, BulkRequest{VDCMIDs: ids, EnableRequest: ok}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// Exactly MaxBulk is accepted (the unknown ids are refused one by one).
	ids := make([]string, 0, MaxBulk)
	for i := 0; i < MaxBulk; i++ {
		ids = append(ids, "00000000-0000-0000-0000-0000000000"+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	res, err := r.svc.EnableMany(ctx, adminP, BulkRequest{VDCMIDs: ids, EnableRequest: ok})
	if err != nil || res.Totals.Refused != MaxBulk {
		t.Fatalf("%+v %v", res.Totals, err)
	}
}

func TestStatusReasonsForAlarmsAndOldDevices(t *testing.T) {
	r := newRig(t)
	// No default profile at all.
	r.store.profile = auditcfg.Profile{}
	st, err := r.svc.Status(ctx, r.vdcm(vdcmA))
	if err != nil {
		t.Fatal(err)
	}
	if a := itemByName(st.Items, ItemAlarms); a.State != StateNotSupported || a.ReasonCode != ReasonNoProfile {
		t.Errorf("%+v", a)
	}
	// A required alarm the device lacks cannot be switched on: not "needs enable".
	r = newRig(t)
	r.devs[vdcmA].mu.Lock()
	r.devs[vdcmA].families["/api/v2/AlarmSettings/Xgress"] = r.devs[vdcmA].families["/api/v2/AlarmSettings/Xgress"][3:]
	for _, a := range r.devs[vdcmA].families["/api/v2/AlarmSettings/Xgress"] {
		a["enable"], a["enableNorthbound"] = true, true
	}
	r.devs[vdcmA].mu.Unlock()
	chk, err := r.svc.Check(ctx, r.vdcm(vdcmA))
	if err != nil {
		t.Fatal(err)
	}
	if a := itemByName(chk.Items, ItemAlarms); a.State != StateNotSupported || !strings.Contains(a.Reason, "missing") {
		t.Errorf("%+v", a)
	}
	if chk.Overall != StateNeedsEnable { // thumbnails and metrics still need it
		t.Errorf("overall: %v", chk.Overall)
	}
}

func TestCheckMapsAnUnreadableDeviceToAnError(t *testing.T) {
	r := newRig(t)
	r.devs[vdcmA].Close()
	if _, err := r.svc.Check(ctx, r.vdcm(vdcmA)); err == nil {
		t.Fatal("a device that cannot be reached must be an error, not an empty readiness")
	}
	// Disabled vDCM: refused with the code.
	r.reg.edit(vdcmB, func(v *registryVDCM) { v.Enabled = false })
	_, err := r.svc.Check(ctx, r.vdcm(vdcmB))
	var rf *RefusedError
	if !errors.As(err, &rf) || rf.Code != ReasonVDCMDisabled {
		t.Fatalf("err = %v", err)
	}
}
