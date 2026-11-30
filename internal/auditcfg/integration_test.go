//go:build integration

package auditcfg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type pgRig struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	tag   string
	vdcm  string // vdcm.id of the test device
	other string // a second vDCM row that is never audited
}

func newPGRig(t *testing.T) *pgRig {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	r := &pgRig{t: t, ctx: ctx, pool: pool, tag: hex.EncodeToString(b)}
	// Both vDCMs in one statement (the tunnel makes each round trip slow).
	rows, err := pool.Query(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443), ($3,$4,8443) RETURNING id::text, name`,
		"audit-it-"+r.tag, fmt.Sprintf("10.251.%d.%d", b[0], b[1]), "audit-it-other-"+r.tag, fmt.Sprintf("10.251.%d.%d", b[2], b[3]))
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, name string
		_ = rows.Scan(&id, &name)
		if strings.HasPrefix(name, "audit-it-other-") {
			r.other = id
		} else {
			r.vdcm = id
		}
	}
	rows.Close()
	t.Cleanup(func() {
		// Rows of the test: vDCMs (cascades to results and alarms), profiles, audit entries.
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{r.vdcm, r.other})
		_, _ = pool.Exec(ctx, `DELETE FROM alarm_settings_profile WHERE name LIKE $1`, "it-profile-"+r.tag+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE actor = $1`, "it-admin-"+r.tag)
	})
	return r
}

func (r *pgRig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func TestMigrationSeedsTheBaselineProfile(t *testing.T) {
	r := newPGRig(t)
	st := NewPGStore(r.pool)
	p, err := st.Profile(r.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	b := Baseline()
	if p.Name != BaselineName || !p.IsDefault || !reflect.DeepEqual(p.Items, b.Items) || p.ID == "" {
		t.Fatalf("seeded profile: %+v", p)
	}
	if n := r.count(`SELECT count(*) FROM alarm_settings_profile WHERE is_default`); n != 1 {
		t.Fatalf("%d default profiles", n)
	}
	// A second default profile is refused by the database.
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm_settings_profile (name, is_default) VALUES ($1, true)`, "it-profile-"+r.tag+"-dup"); err == nil {
		t.Fatal("a second default profile must be refused")
	}
	if byID, err := st.Profile(r.ctx, p.ID); err != nil || byID.Name != p.Name {
		t.Fatalf("%v %v", byID, err)
	}
	if _, err := st.Profile(r.ctx, "00000000-0000-0000-0000-000000000000"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
}

func TestPGStoreRoundTrip(t *testing.T) {
	r := newPGRig(t)
	st := NewPGStore(r.pool)
	var pid string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm_settings_profile (name, items) VALUES ($1,'[]') RETURNING id::text`, "it-profile-"+r.tag).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Latest(r.ctx, r.vdcm, pid); err != ErrNotFound {
		t.Fatalf("never audited: %v", err)
	}
	if _, _, ok, err := st.LastAttempt(r.ctx, r.vdcm); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}

	yes, no := true, false
	res := Result{ProfileID: pid, ProfileName: "it-profile-" + r.tag, Required: 3, Compliant: 1, Drifted: 1, Unknown: 1,
		Facts: Facts{GenerateAlarms: "GroomedOnly", ThumbnailEnabled: &no, MissingFamilies: []string{"vmfp"}},
		Findings: []Finding{
			{Scope: "xgress", AlarmID: 34, Name: "PAT Error", Status: StatusNorthboundOff, Problems: []string{"northbound_off"},
				Expected: Setting{Enable: &yes, Northbound: &yes}, Actual: &Setting{Enable: &yes, Northbound: &no, Severity: "Major"}, Remediable: true},
			{Scope: "xgress", AlarmID: 2, Name: "Sync Byte Error", Status: StatusCompliant, Problems: []string{},
				Expected: Setting{Enable: &yes, Northbound: &yes}, Actual: &Setting{Enable: &yes, Northbound: &yes}},
			{Scope: "vmfp", AlarmID: 4, Name: "Link Loss", Status: StatusUnknown, Problems: []string{"family_not_read"},
				Expected: Setting{Enable: &yes, Northbound: &yes}},
		}}
	at := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	if err := st.SaveResult(r.ctx, r.vdcm, res, RunPartial, TriggerAPI, at); err != nil {
		t.Fatal(err)
	}
	got, err := st.Latest(r.ctx, r.vdcm, pid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunPartial || got.Required != 3 || got.Drifted != 1 || got.Unknown != 1 || got.Trigger != TriggerAPI ||
		got.CheckedAt == nil || !got.CheckedAt.Equal(at) || got.ProfileName != res.ProfileName ||
		got.Facts.GenerateAlarms != "GroomedOnly" || got.Facts.MissingFamilies[0] != "vmfp" {
		t.Fatalf("%+v", got)
	}
	// The order of the profile is kept, and the unrecorded Remediable is recomputed.
	if len(got.Findings) != 3 || got.Findings[0].AlarmID != 34 || got.Findings[1].AlarmID != 2 || got.Findings[2].AlarmID != 4 {
		t.Fatalf("%+v", got.Findings)
	}
	if !reflect.DeepEqual(got.Findings[0], res.Findings[0]) || !reflect.DeepEqual(got.Findings[1], res.Findings[1]) {
		t.Fatalf("findings changed in storage:\n%+v\n%+v", got.Findings, res.Findings)
	}
	if got.Findings[2].Actual != nil || got.Findings[2].Status != StatusUnknown {
		t.Fatalf("%+v", got.Findings[2])
	}

	// A failed attempt keeps the findings and the counts.
	later := at.Add(time.Hour)
	if err := st.SaveError(r.ctx, r.vdcm, pid, "the vDCM cannot be reached", TriggerLoop, later); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Latest(r.ctx, r.vdcm, pid)
	if got.Status != RunError || got.Error == "" || len(got.Findings) != 3 || got.Drifted != 1 || !got.CheckedAt.Equal(at) || !got.AttemptedAt.Equal(later) {
		t.Fatalf("%+v", got)
	}
	if lat, status, ok, err := st.LastAttempt(r.ctx, r.vdcm); err != nil || !ok || status != RunError || !lat.Equal(later) {
		t.Fatalf("%v %v %v %v", lat, status, ok, err)
	}

	// A new result replaces the findings, also when the profile got shorter.
	res2 := Result{ProfileID: pid, ProfileName: res.ProfileName, Required: 1, Compliant: 1, Findings: res.Findings[1:2]}
	if err := st.SaveResult(r.ctx, r.vdcm, res2, RunOK, TriggerLoop, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Latest(r.ctx, r.vdcm, pid)
	if got.Status != RunOK || got.Error != "" || len(got.Findings) != 1 || got.Drifted != 0 {
		t.Fatalf("%+v", got)
	}

	// The fleet summary lists both vDCMs: the audited one and the one never audited.
	rows, err := st.Summary(r.ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SummaryRow{}
	for _, row := range rows {
		byID[row.VDCMID] = row
	}
	if a := byID[r.vdcm]; a.Status != RunOK || a.Required != 1 || a.Name != "audit-it-"+r.tag || a.CheckedAt == nil {
		t.Fatalf("%+v", a)
	}
	if o := byID[r.other]; o.Status != RunNever || o.CheckedAt != nil || o.Name != "audit-it-other-"+r.tag {
		t.Fatalf("%+v", o)
	}
	// Removing the vDCM removes its results (cascade).
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM alarm_settings_audit_run WHERE vdcm_id::text=$1`, r.vdcm) +
		r.count(`SELECT count(*) FROM alarm_settings_audit WHERE vdcm_id::text=$1`, r.vdcm); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// driftAlarm returns the live drift alarm of the test vDCM.
func (r *pgRig) driftAlarm() (subject, severity, category, state string, found bool) {
	err := r.pool.QueryRow(r.ctx, `SELECT subject, severity, category, state FROM alarm
		WHERE vdcm_id::text=$1 AND origin='monitor' AND identity_key=$2 AND state<>'cleared'`, r.vdcm, DriftPrefix+DriftKey).
		Scan(&subject, &severity, &category, &state)
	return subject, severity, category, state, err == nil
}

// The whole chain against PostgreSQL: audit, drift alarm through alarm.Monitor,
// remediation with a row in the real audit log, drift alarm cleared.
func TestAuditDriftAlarmAndRemediationAgainstPostgres(t *testing.T) {
	r := newPGRig(t)
	dev := baselineDevice(t)
	reg, keys := newMemRegistry(), testKeys(t)
	v := reg.add(t, keys, dev, r.vdcm, "Source IT "+r.tag, true)

	monAlarms := &alarm.Monitor{Pool: r.pool, Clock: clock.Real{}}
	authSvc := auth.NewService(auth.NewPGStore(r.pool), clock.Real{}, auth.Config{}, nil)
	svc := &Service{Store: NewPGStore(r.pool), Registry: reg, Reader: readerFor(reg, keys), Writer: PrivilegedWriters(reg, keys),
		Drift: &MonitorDrift{Alarms: monAlarms}, Clock: clock.Real{}}
	ctx := r.ctx

	if _, err := svc.Run(ctx, r.vdcm, TriggerAPI); err != nil {
		t.Fatal(err)
	}
	// The stored result of the seeded profile: 1 of 10 drifted, PAT Error northbound off.
	base, _ := svc.Store.Profile(ctx, "")
	st, err := svc.Store.Latest(ctx, r.vdcm, base.ID)
	if err != nil || st.Drifted != 1 || st.Required != 10 || st.Status != RunOK {
		t.Fatalf("%+v %v", st, err)
	}
	if f := finding(st, 34); f.Status != StatusNorthboundOff || !f.Remediable || f.Name != "PAT Error" {
		t.Fatalf("%+v", f)
	}
	// The drift alarm is open at once (one audit, not two an hour apart).
	subject, sev, cat, state, ok := r.driftAlarm()
	if !ok || subject != "1 required alarm disabled" || sev != "warning" || cat != "config" || state != "open" {
		t.Fatalf("drift alarm: %q %q %q %q %v", subject, sev, cat, state, ok)
	}
	if n := r.count(`SELECT count(*) FROM alarm a JOIN alarm_event e ON e.alarm_id=a.id WHERE a.vdcm_id::text=$1 AND a.identity_key=$2 AND e.kind='raised'`,
		r.vdcm, DriftPrefix+DriftKey); n != 1 {
		t.Fatalf("raised events = %d", n)
	}
	// The monitor_state loop reconciles the "mon|" scope and must not clear it.
	for i := 0; i < 3; i++ {
		if _, err := monAlarms.Reconcile(ctx, r.vdcm, alarm.Scope{Prefix: alarm.MonitorPrefix, Source: "rule"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, _, ok := r.driftAlarm(); !ok {
		t.Fatal("the drift alarm was cleared by another scope")
	}
	// Running again changes nothing but the text when the count changes.
	dev.set("Xgress", 55, false, false)
	if _, err := svc.Run(ctx, r.vdcm, TriggerLoop); err != nil {
		t.Fatal(err)
	}
	if subject, _, _, _, _ := r.driftAlarm(); subject != "2 required alarms disabled" {
		t.Fatalf("subject = %q", subject)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND identity_key=$2`, r.vdcm, DriftPrefix+DriftKey); n != 1 {
		t.Fatalf("%d drift alarms", n)
	}

	// Remediation through the handlers, with the real audit log.
	mux := http.NewServeMux()
	(&Handlers{Service: svc, Registry: reg, Auth: &pgAuth{Service: authSvc, actor: "it-admin-" + r.tag}}).Register(mux)
	body := fmt.Sprintf(`{"apply":true,"confirm":%q}`, v.Name)
	rec := doReq(mux, "POST", "/api/v1/vdcms/"+r.vdcm+"/alarm-audit/remediate", body)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if en, nb := dev.alarm("Xgress", 34); !en || !nb {
		t.Fatal("PAT Error not switched on")
	}
	if en, nb := dev.alarm("Xgress", 55); !en || !nb {
		t.Fatal("TS Loss not switched on")
	}
	// Audit rows: one per change, with before and after, written by the caller.
	rows, err := r.pool.Query(ctx, `SELECT action, target, before::text, after::text FROM audit_log WHERE actor=$1 ORDER BY at, target`, "it-admin-"+r.tag)
	if err != nil {
		t.Fatal(err)
	}
	var audits [][4]string
	for rows.Next() {
		var a [4]string
		_ = rows.Scan(&a[0], &a[1], &a[2], &a[3])
		audits = append(audits, a)
	}
	rows.Close()
	if len(audits) != 2 {
		t.Fatalf("audit rows: %q", audits)
	}
	seen := map[float64]bool{}
	for _, a := range audits {
		var before, after map[string]any
		_ = json.Unmarshal([]byte(a[2]), &before)
		_ = json.Unmarshal([]byte(a[3]), &after)
		if a[0] != ActionPatch || a[1] != v.MgmtHost || before["enableNorthbound"] != false || after["enableNorthbound"] != true ||
			after["enable"] != true || after["verified"] != true || before["vdcmId"] != r.vdcm {
			t.Errorf("audit row: %q", a)
		}
		seen[before["alarmId"].(float64)] = true
		for _, secret := range []string{adminPass, guestPass, "Bearer"} {
			if strings.Contains(a[2]+a[3], secret) {
				t.Errorf("audit row contains %q", secret)
			}
		}
	}
	if !seen[34] || !seen[55] {
		t.Fatalf("%v", seen)
	}
	// Re-audited after the write: compliant, drift alarm cleared (with a cleared event).
	st, _ = svc.Store.Latest(ctx, r.vdcm, base.ID)
	if st.Drifted != 0 || st.Trigger != TriggerRemediation {
		t.Fatalf("%+v", st)
	}
	if _, _, _, _, ok := r.driftAlarm(); ok {
		t.Fatal("drift alarm still open")
	}
	if n := r.count(`SELECT count(*) FROM alarm a JOIN alarm_event e ON e.alarm_id=a.id WHERE a.vdcm_id::text=$1 AND a.identity_key=$2 AND e.kind='cleared'`,
		r.vdcm, DriftPrefix+DriftKey); n != 1 {
		t.Fatalf("cleared events = %d", n)
	}
	// The summary endpoint, on real rows.
	rec = doReq(mux, "GET", "/api/v1/alarm-audit/summary", "")
	var sum struct {
		Items []SummaryRow `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	var mine, other *SummaryRow
	for i := range sum.Items {
		switch sum.Items[i].VDCMID {
		case r.vdcm:
			mine = &sum.Items[i]
		case r.other:
			other = &sum.Items[i]
		}
	}
	if mine == nil || mine.Drifted != 0 || mine.Required != 10 || mine.Status != RunOK {
		t.Fatalf("%+v", mine)
	}
	if other == nil || other.Status != RunNever {
		t.Fatalf("%+v", other)
	}
}
