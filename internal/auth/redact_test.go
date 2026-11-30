package auth

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactMasksSecretsAtAnyDepthAndKeepsFlags(t *testing.T) {
	in := map[string]any{
		"name":          "Source 01",
		"password":      "hunter2",
		"readUser":      "guest",
		"hasPrivileged": true,
		"credentials": map[string]any{
			"read": map[string]any{"username": "guest", "password": "very-secret-pass"},
		},
		"list":               []any{map[string]any{"apiKey": "abc"}, "plain"},
		"secretEnc":          "k1:ciphertext",
		"Authorization":      "Bearer abc",
		"credentialsChanged": true,
	}
	got, _ := json.Marshal(Redact(in))
	for _, leak := range []string{"hunter2", "very-secret-pass", "abc", "k1:ciphertext", "Bearer"} {
		if strings.Contains(string(got), leak) {
			t.Errorf("%q survived redaction: %s", leak, got)
		}
	}
	for _, keep := range []string{"Source 01", `"readUser":"guest"`, `"hasPrivileged":true`, `"credentialsChanged":true`, "plain"} {
		if !strings.Contains(string(got), keep) {
			t.Errorf("%q was lost: %s", keep, got)
		}
	}
	if string(got) == "" || Redact(nil) != nil {
		t.Fatal("nil stays nil")
	}
}

func TestServiceAuditAppliesRedaction(t *testing.T) {
	e := newEnv(t, Config{})
	e.svc.Audit(context.Background(), nil, "x.test", "t", map[string]any{"password": "p1"}, map[string]any{"token": "t1", "ok": 1})
	if len(e.store.audit) != 1 {
		t.Fatalf("%d entries", len(e.store.audit))
	}
	b, _ := json.Marshal(e.store.audit[0])
	if strings.Contains(string(b), "p1") || strings.Contains(string(b), "t1") {
		t.Fatalf("the writer must redact: %s", b)
	}
}

func TestRedactScrubsSecretsInsideValues(t *testing.T) {
	in := map[string]any{
		"message":   "POST https://admin:s3cr3t-pw@hooks.example/x failed",
		"url":       "https://hooks.example/services/T000/B000?sig=SUPERSECRET&x=1",
		"error":     "401 for Authorization: Bearer abcdef0123456789.tok",
		"note":      "keeps this text, an e-mail like a@b.example and key=value-free prose",
		"nested":    []any{"https://u:p4ss@h/y"},
		"dsn":       "postgres://monitor:pw@db/monitor",
		"signature": "abc",
	}
	got, _ := json.Marshal(Redact(in))
	for _, leak := range []string{"s3cr3t-pw", "SUPERSECRET", "abcdef0123456789", "p4ss", "postgres://monitor:pw", `"abc"`} {
		if strings.Contains(string(got), leak) {
			t.Errorf("%q survived: %s", leak, got)
		}
	}
	for _, keep := range []string{"hooks.example", "keeps this text", "a@b.example", "x=1", "failed"} {
		if !strings.Contains(string(got), keep) {
			t.Errorf("%q was lost: %s", keep, got)
		}
	}
}

// The audit of a channel update names the secrets that changed and the day one expires; their field names contain "secret" but
// the values are harmless. Anything else under those names, or under any other secret-looking name, is still masked.
func TestRedactKeepsSecretNamesAndExpiryDates(t *testing.T) {
	in := map[string]any{
		"secretsChanged": []string{"clientSecret", "password"},
		"config":         map[string]any{"secretExpiresAt": "2027-05-01"},
		"secretsSet":     map[string]any{"clientSecret": true},
	}
	got, _ := json.Marshal(Redact(in))
	for _, keep := range []string{`"secretsChanged":["clientSecret","password"]`, `"secretExpiresAt":"2027-05-01"`, `"clientSecret":true`} {
		if !strings.Contains(string(got), keep) {
			t.Errorf("%q was masked: %s", keep, got)
		}
	}
	bad := map[string]any{"secretsChanged": []string{"hunter2-is-my-password!"}, "secretExpiresAt": "hunter", "clientSecret": "abc"}
	got, _ = json.Marshal(Redact(bad))
	if strings.Contains(string(got), "hunter") || strings.Contains(string(got), `"abc"`) {
		t.Errorf("a value of the wrong shape survived: %s", got)
	}
}
