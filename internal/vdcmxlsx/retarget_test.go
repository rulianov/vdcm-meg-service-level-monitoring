package vdcmxlsx

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// An import row that points an existing device's credentials at a different endpoint (S-1) must carry new
// credentials. The host and REST port identify a row, so only the metrics ports, the TLS mode and the fingerprint
// can change here.
func TestImportRowThatRetargetsNeedsCredentials(t *testing.T) {
	r := newRig(t)
	v := r.seed("Dev", "10.0.0.1", 8443, "guest", "old-secret")
	oldEnc := r.store.creds[v.ID]["read"].SecretEnc
	cols := []string{"Management host", "Metrics service port", "Metrics host port", "TLS mode", "Username", "Password"}
	file := func(row ...string) []byte { return workbook(t, [][]string{cols, row}) }
	apply := "?dryRun=false&confirm=true"

	for name, row := range map[string][]string{
		"service metrics port":    {"10.0.0.1", "9999", "", "", "", ""},
		"host metrics port":       {"10.0.0.1", "", "9998", "", "", ""},
		"tls mode":                {"10.0.0.1", "", "", "verify", "", ""},
		"tls mode, password only": {"10.0.0.1", "", "", "verify", "", "fresh"},
		"tls mode, user only":     {"10.0.0.1", "", "", "verify", "guest", ""},
	} {
		code, plan, body := r.importFile("admin", "", "a.xlsx", file(row...))
		p := rowOf(plan, 2)
		if code != 200 || p.Action != "error" || len(p.Errors) != 1 || p.Errors[0].Field != "username" ||
			!strings.Contains(p.Errors[0].Message, "different endpoint") {
			t.Fatalf("%s: %d %+v", name, code, p)
		}
		if code, _, _ := r.importFile("admin", apply, "a.xlsx", file(row...)); code == 200 {
			t.Fatalf("%s: a file with an error must not apply", name)
		}
		got := r.store.vdcms[v.ID]
		if got.MetricsSvcPort != 9123 || got.MetricsHostPort != 9103 || got.TLSMode != registry.TLSPinned ||
			r.store.creds[v.ID]["read"].SecretEnc != oldEnc {
			t.Fatalf("%s: nothing may change: %+v", name, got)
		}
		_ = body
	}

	// Same values written again are no change at all, with or without credentials.
	if p := rowOf(planOf(t, r, file("10.0.0.1", "9123", "9103", "pinned", "", "")), 2); p.Action != "unchanged" {
		t.Fatalf("%+v", p)
	}
	// A host written in another spelling is the same device.
	if p := rowOf(planOf(t, r, file("10.0.0.1", "9123", "", "", "", "")), 2); p.Action != "unchanged" || p.Retargeted {
		t.Fatalf("%+v", p)
	}

	// With both parts the row is accepted, the credential is replaced and the audit counts the retarget.
	plan := planOf(t, r, file("10.0.0.1", "9999", "", "verify", "guest", "fresh-secret"))
	if p := rowOf(plan, 2); p.Action != "update" || !p.Retargeted {
		t.Fatalf("%+v", p)
	}
	code, _, body := r.importFile("admin", apply, "a.xlsx", file("10.0.0.1", "9999", "", "verify", "guest", "fresh-secret"))
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	got := r.store.vdcms[v.ID]
	enc := r.store.creds[v.ID]["read"].SecretEnc
	if got.MetricsSvcPort != 9999 || got.TLSMode != registry.TLSVerify || enc == oldEnc {
		t.Fatalf("%+v", got)
	}
	if pw, err := r.keys.Decrypt(enc); err != nil || pw != crypto.Secret("fresh-secret") {
		t.Fatalf("the new password must be stored: %v", err)
	}
	if audit := strings.Join(r.auth.audits, "\n"); !strings.Contains(audit, `"retargeted":1`) || strings.Contains(audit, "fresh-secret") {
		t.Fatalf("audit: %s", audit)
	}
}

func TestImportRetargetNeedsThePrivilegedCredentialToo(t *testing.T) {
	r := newRig(t)
	v := r.seed("Dev", "10.0.0.1", 8443, "guest", "old-secret")
	enc, _ := r.keys.Encrypt(crypto.Secret("old-priv"))
	r.store.creds[v.ID]["privileged"] = registry.StoredCred{Username: "root", SecretEnc: enc}
	r.store.vdcms[v.ID].PrivUser, r.store.vdcms[v.ID].HasPrivPass = "root", true

	cols := []string{"Management host", "TLS mode", "Username", "Password", "Privileged username", "Privileged password"}
	p := rowOf(planOf(t, r, workbook(t, [][]string{cols, {"10.0.0.1", "verify", "guest", "fresh", "", ""}})), 2)
	if p.Action != "error" || !strings.Contains(p.Errors[0].Message, "privileged") {
		t.Fatalf("a stored privileged credential must be re-entered too: %+v", p)
	}
	p = rowOf(planOf(t, r, workbook(t, [][]string{cols, {"10.0.0.1", "verify", "guest", "fresh", "root", "fresh-priv"}})), 2)
	if p.Action != "update" || !p.Retargeted {
		t.Fatalf("%+v", p)
	}
}

// Tags and the like are not retargeting: no credentials needed.
func TestImportTagsOnlyRowNeedsNoCredentials(t *testing.T) {
	r := newRig(t)
	r.seed("Dev", "10.0.0.1", 8443, "guest", "old-secret")
	p := rowOf(planOf(t, r, workbook(t, [][]string{{"Management host", "Tags", "Name"}, {"10.0.0.1", "a; b", "Renamed"}})), 2)
	if p.Action != "update" || p.Retargeted {
		t.Fatalf("%+v", p)
	}
}

func planOf(t *testing.T, r *rig, data []byte) importResponse {
	t.Helper()
	code, plan, body := r.importFile("admin", "", "a.xlsx", data)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	return plan
}
