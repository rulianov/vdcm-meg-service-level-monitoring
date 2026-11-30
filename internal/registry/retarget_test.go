package registry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// S-1 (docs/AUDIT_2026-11-13.md): the stored password must never follow a device to another endpoint. An update that
// changes the management host, a port, the TLS mode or the pinned fingerprint has to carry new credentials, which
// replace the stored ones.

const retargetOldPass = "very-secret-pass" // the password valid() registers

type rt struct {
	*rig
	id string
}

// retargetRig registers a device with a read and a privileged credential.
func retargetRig(t *testing.T, privileged bool) *rt {
	t.Helper()
	r := newRig(t)
	req := valid()
	req["tls"] = map[string]any{"mode": "pinned", "fingerprint": strings.Repeat("ab", 32)}
	if privileged {
		req["credentials"].(map[string]any)["privileged"] = map[string]any{"username": "root-rw", "password": "priv-old-secret"}
	}
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var b vdcmBody
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	r.auth.audits, r.changes = nil, 0
	return &rt{rig: r, id: b.ID}
}

func (x *rt) patch(body map[string]any) (int, string) {
	x.t.Helper()
	rec := x.do("engineer", "PATCH", "/api/v1/vdcms/"+x.id, body)
	return rec.Code, rec.Body.String()
}

func (x *rt) stored(kind string) (user, pass string) {
	x.t.Helper()
	c, err := x.h.Store.Credential(context.Background(), x.id, kind)
	if err != nil {
		x.t.Fatal(err)
	}
	pw, err := x.keys.Decrypt(c.SecretEnc)
	if err != nil {
		x.t.Fatal(err)
	}
	return c.Username, pw.Reveal()
}

func creds(user, pass string) map[string]any {
	return map[string]any{"username": user, "password": pass}
}

func (x *rt) expectRefused(what string, body map[string]any) {
	x.t.Helper()
	code, resp := x.patch(body)
	var p struct {
		Errors []struct{ Field, Code, Message string } `json:"errors"`
	}
	_ = json.Unmarshal([]byte(resp), &p)
	if code != 422 || len(p.Errors) != 1 || p.Errors[0].Field != "credentials" || p.Errors[0].Code != "credentials_required" ||
		!strings.Contains(p.Errors[0].Message, "different endpoint") {
		x.t.Fatalf("%s: want 422 on field credentials, got %d %s", what, code, resp)
	}
	// Nothing was stored, collected, audited or announced.
	got, _ := x.store.Get(context.Background(), x.id)
	if got.MgmtHost != "192.0.2.103" || got.RESTPort != 8443 || got.MetricsSvcPort != 9123 || got.MetricsHostPort != 9103 ||
		got.TLSMode != TLSPinned || got.TLSFingerprint != strings.Repeat("ab", 32) || got.Name != "Source 01" || !got.Enabled {
		x.t.Fatalf("%s: the device must be unchanged: %+v", what, got)
	}
	if _, pw := x.stored("read"); pw != retargetOldPass {
		x.t.Fatalf("%s: the stored password changed", what)
	}
	if len(x.auth.audits) != 0 || x.changes != 0 {
		x.t.Fatalf("%s: nothing may be audited or announced: %v", what, x.auth.audits)
	}
}

func TestRetargetWithoutCredentialsIsRefused(t *testing.T) {
	x := retargetRig(t, false)
	for name, body := range map[string]map[string]any{
		"host":                 {"mgmtHost": "192.0.2.108"},
		"host and name":        {"mgmtHost": "192.0.2.108", "name": "x", "enabled": false},
		"REST port":            {"restPort": 9443},
		"service metrics port": {"metricsServicePort": 9999},
		"host metrics port":    {"metricsHostPort": 9998},
		"TLS mode":             {"tls": map[string]any{"mode": "insecure"}},
		"fingerprint":          {"tls": map[string]any{"fingerprint": strings.Repeat("cd", 32)}},
		"username only":        {"mgmtHost": "192.0.2.108", "credentials": map[string]any{"read": map[string]any{"username": "guest"}}},
		"password only":        {"mgmtHost": "192.0.2.108", "credentials": map[string]any{"read": map[string]any{"password": "new-secret-pass"}}},
		"only the privileged":  {"mgmtHost": "192.0.2.108", "credentials": map[string]any{"privileged": creds("root", "pw")}},
		"empty credentials":    {"mgmtHost": "192.0.2.108", "credentials": map[string]any{}},
	} {
		x.expectRefused(name, body)
	}
}

func TestRetargetWithCredentialsReplacesTheStoredOnes(t *testing.T) {
	x := retargetRig(t, false)
	code, resp := x.patch(map[string]any{"mgmtHost": "192.0.2.108", "credentials": map[string]any{"read": creds("other", "attacker-chosen-pass")}})
	if code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	var b vdcmBody
	_ = json.Unmarshal([]byte(resp), &b)
	if b.MgmtHost != "192.0.2.108" || b.Credentials.Read.Username != "other" || strings.Contains(resp, "attacker-chosen-pass") || strings.Contains(resp, retargetOldPass) {
		t.Fatalf("%s", resp)
	}
	user, pass := x.stored("read")
	if user != "other" || pass != "attacker-chosen-pass" {
		t.Fatalf("the new credential must be stored, got %q", user)
	}
	// The old password is gone from every stored credential.
	for kind, c := range x.store.creds[x.id] {
		if pw, _ := x.keys.Decrypt(c.SecretEnc); pw.Reveal() == retargetOldPass {
			t.Fatalf("the old password is still stored as %s", kind)
		}
	}
	if x.changes != 1 {
		t.Fatalf("collectors must be told: %d", x.changes)
	}
	audit := strings.Join(x.auth.audits, "\n")
	if !strings.Contains(audit, `"retargeted":true`) || strings.Contains(audit, "attacker-chosen-pass") || strings.Contains(audit, retargetOldPass) || strings.Contains(audit, "k1:") {
		t.Fatalf("audit: %s", audit)
	}
}

func TestEveryRetargetingFieldAcceptedWithCredentials(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"host":                 {"mgmtHost": "192.0.2.108"},
		"REST port":            {"restPort": 9443},
		"service metrics port": {"metricsServicePort": 9999},
		"host metrics port":    {"metricsHostPort": 9998},
		"TLS mode":             {"tls": map[string]any{"mode": "verify"}},
		"fingerprint":          {"tls": map[string]any{"fingerprint": strings.Repeat("cd", 32)}},
	} {
		x := retargetRig(t, false)
		body["credentials"] = map[string]any{"read": creds("guest", "fresh-pass-"+name)}
		if code, resp := x.patch(body); code != 200 {
			t.Fatalf("%s: %d %s", name, code, resp)
		}
		if _, pass := x.stored("read"); pass != "fresh-pass-"+name {
			t.Fatalf("%s: the new password must replace the old one", name)
		}
		if !strings.Contains(strings.Join(x.auth.audits, "\n"), `"retargeted":true`) {
			t.Fatalf("%s: audit %v", name, x.auth.audits)
		}
	}
}

func TestEqualValuesAreNotARetarget(t *testing.T) {
	x := retargetRig(t, true)
	for name, body := range map[string]map[string]any{
		"same host":               {"mgmtHost": "192.0.2.103"},
		"same host, spaces":       {"mgmtHost": "  192.0.2.103 "},
		"all current values":      {"mgmtHost": "192.0.2.103", "restPort": 8443, "metricsServicePort": 9123, "metricsHostPort": 9103, "tls": map[string]any{"mode": "pinned", "fingerprint": strings.Repeat("ab", 32)}},
		"fingerprint, other form": {"tls": map[string]any{"fingerprint": strings.ToUpper(strings.TrimSuffix(strings.Repeat("ab:", 32), ":"))}},
	} {
		if code, resp := x.patch(body); code != 200 {
			t.Fatalf("%s: %d %s", name, code, resp)
		}
	}
	if _, pass := x.stored("read"); pass != retargetOldPass {
		t.Fatal("the stored password must be untouched")
	}
	if strings.Contains(strings.Join(x.auth.audits, "\n"), `"retargeted":true`) {
		t.Fatalf("no retarget happened: %v", x.auth.audits)
	}
}

func TestRetargetedFieldsComparesNormalisedValues(t *testing.T) {
	cur := &VDCM{MgmtHost: "Lab-One.Example.Internal", RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: TLSPinned, TLSFingerprint: strings.Repeat("ab", 32)}
	with := func(f func(v *VDCM)) []string {
		m := *cur
		f(&m)
		return retargetedFields(cur, &m)
	}
	for name, got := range map[string][]string{
		"unchanged":        with(func(*VDCM) {}),
		"host, other case": with(func(v *VDCM) { v.MgmtHost = "LAB-ONE.example.INTERNAL" }),
		"host, final dot":  with(func(v *VDCM) { v.MgmtHost = "lab-one.example.internal." }),
		"fingerprint form": with(func(v *VDCM) { v.TLSFingerprint = strings.ToUpper(v.TLSFingerprint) }),
	} {
		if len(got) != 0 {
			t.Fatalf("%s: %v", name, got)
		}
	}
	if got := with(func(v *VDCM) { v.MgmtHost = "10.0.0.1" }); len(got) != 1 || got[0] != "management host" {
		t.Fatal(got)
	}
	if got := with(func(v *VDCM) { v.TLSMode = TLSVerify; v.TLSFingerprint = "" }); len(got) != 1 || got[0] != "TLS mode" {
		t.Fatalf("an unpinned device's fingerprint does not count: %v", got)
	}
	if got := with(func(v *VDCM) { v.RESTPort, v.MetricsSvcPort, v.MetricsHostPort = 1, 2, 3 }); len(got) != 3 {
		t.Fatal(got)
	}
	ip6 := &VDCM{MgmtHost: "2001:DB8::1", TLSMode: TLSInsecure}
	if got := retargetedFields(ip6, &VDCM{MgmtHost: "2001:db8:0:0:0:0:0:1", TLSMode: TLSInsecure}); len(got) != 0 {
		t.Fatalf("an IP literal is compared in its canonical form: %v", got)
	}
}

func TestTagsAndOtherEditsNeedNoCredentials(t *testing.T) {
	x := retargetRig(t, true)
	code, resp := x.patch(map[string]any{"name": "Renamed", "enabled": false, "tags": []string{"lab"}, "product": "meg",
		"ha": map[string]any{"role": "main"}})
	if code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	if _, pass := x.stored("read"); pass != retargetOldPass {
		t.Fatal("password untouched")
	}
	if _, pass := x.stored("privileged"); pass != "priv-old-secret" {
		t.Fatal("privileged password untouched")
	}
	audit := strings.Join(x.auth.audits, "\n")
	if !strings.Contains(audit, `"retargeted":false`) {
		t.Fatalf("audit: %s", audit)
	}
}

func TestRetargetAlsoNeedsThePrivilegedCredential(t *testing.T) {
	x := retargetRig(t, true)
	read := map[string]any{"read": creds("guest", "fresh-read-pass")}
	// A privileged credential is stored: the read credential alone is not enough, the privileged password would follow.
	code, resp := x.patch(map[string]any{"mgmtHost": "192.0.2.108", "credentials": read})
	if code != 422 || !strings.Contains(resp, "credentials.privileged") {
		t.Fatalf("%d %s", code, resp)
	}
	if _, pass := x.stored("privileged"); pass != "priv-old-secret" {
		t.Fatal("untouched")
	}
	// Both fresh: fine, both replaced.
	code, resp = x.patch(map[string]any{"mgmtHost": "192.0.2.108", "credentials": map[string]any{
		"read": creds("guest", "fresh-read-pass"), "privileged": creds("root-rw", "fresh-priv-pass")}})
	if code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	if _, pass := x.stored("read"); pass != "fresh-read-pass" {
		t.Fatal("read replaced")
	}
	if _, pass := x.stored("privileged"); pass != "fresh-priv-pass" {
		t.Fatal("privileged replaced")
	}
}

func TestRetargetMayDropThePrivilegedCredentialInstead(t *testing.T) {
	x := retargetRig(t, true)
	code, resp := x.patch(map[string]any{"restPort": 9443, "removePrivileged": true,
		"credentials": map[string]any{"read": creds("guest", "fresh-read-pass")}})
	if code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	if _, err := x.store.Credential(context.Background(), x.id, "privileged"); err == nil {
		t.Fatal("the privileged credential must be gone, not sent to the new endpoint")
	}
	// removePrivileged alone does not cover the read credential.
	y := retargetRig(t, true)
	if code, _ := y.patch(map[string]any{"restPort": 9443, "removePrivileged": true}); code != 422 {
		t.Fatalf("%d", code)
	}
}

func TestRetargetCredentialSyntaxIsStillChecked(t *testing.T) {
	x := retargetRig(t, false)
	code, _ := x.patch(map[string]any{"mgmtHost": "192.0.2.108", "credentials": map[string]any{"read": creds("guest", "")}})
	if code != 422 {
		t.Fatalf("an empty password is not a credential: %d", code)
	}
	if _, pass := x.stored("read"); pass != retargetOldPass {
		t.Fatal("untouched")
	}
}

// POST /vdcms/test takes a definition and the credentials typed with it; it has no way to name a stored device, so the
// stored credentials can never be tested against an address the caller supplies.
func TestTestDefinitionNeverUsesStoredCredentials(t *testing.T) {
	x := retargetRig(t, false)
	body := valid()
	body["mgmtHost"] = "192.0.2.108"
	body["deviceId"] = x.id
	if rec := x.do("engineer", "POST", "/api/v1/vdcms/test", body); rec.Code != 400 {
		t.Fatalf("a device id is not part of the test request: %d %s", rec.Code, rec.Body)
	}
	delete(body, "deviceId")
	delete(body, "credentials")
	if rec := x.do("engineer", "POST", "/api/v1/vdcms/test", body); rec.Code != 422 {
		t.Fatalf("a definition without credentials is not tested: %d %s", rec.Code, rec.Body)
	}
	if len(x.tester.got) != 0 {
		t.Fatal("nothing may be tested")
	}
	body["credentials"] = map[string]any{"read": creds("typed", "typed-pass-123")}
	if rec := x.do("engineer", "POST", "/api/v1/vdcms/test", body); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(x.tester.got) != 1 || x.tester.got[0].Host != "192.0.2.108" || x.tester.got[0].Username != "typed" || x.tester.got[0].Password.Reveal() != "typed-pass-123" {
		t.Fatalf("%+v", x.tester.got)
	}
	// The stored test uses the stored definition only: host and credentials together.
	x.tester.got = nil
	if rec := x.do("engineer", "POST", "/api/v1/vdcms/"+x.id+"/test", nil); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	if got := x.tester.got[0]; got.Host != "192.0.2.103" || got.Password.Reveal() != retargetOldPass {
		t.Fatalf("%+v", got)
	}
}
