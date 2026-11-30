package registry

import (
	"encoding/json"
	"strings"
	"testing"
)

// The audit log is readable by administrators and exportable as CSV, so a
// credential must never get into it: not when a vDCM is created, not when its
// credentials are replaced or removed. fakeAuth records exactly what the
// handler passes to Audit, before any redaction that the real writer adds.
func TestCredentialChangesNeverReachTheAuditLog(t *testing.T) {
	r := newRig(t)
	req := valid()
	req["credentials"].(map[string]any)["privileged"] = map[string]any{"username": "root-rw", "password": "priv-secret-one"}
	var b vdcmBody
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)

	secrets := []string{"very-secret-pass", "priv-secret-one", "replaced-read-secret", "replaced-priv-secret"}
	patch := func(body map[string]any) {
		t.Helper()
		if rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, body); rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	patch(map[string]any{"credentials": map[string]any{"read": map[string]any{"username": "guest2", "password": "replaced-read-secret"}}})
	patch(map[string]any{"credentials": map[string]any{"privileged": map[string]any{"password": "replaced-priv-secret"}}})
	patch(map[string]any{"removePrivileged": true})
	patch(map[string]any{"name": "Renamed"})

	var updates int
	for _, a := range r.auth.audits {
		if strings.HasPrefix(a, "vdcm.update") {
			updates++
		}
		for _, s := range append(secrets, "k1:") { // k1: is the prefix of every stored ciphertext
			if strings.Contains(a, s) {
				t.Fatalf("audit entry leaks %q: %s", s, a)
			}
		}
	}
	if updates != 4 {
		t.Fatalf("every update must be audited, got %d in %v", updates, r.auth.audits)
	}
	// What the log may say: that credentials changed, not what they are.
	if !strings.Contains(strings.Join(r.auth.audits, "\n"), `"credentialsChanged":true`) {
		t.Fatalf("the update should record that credentials changed: %v", r.auth.audits)
	}
}
