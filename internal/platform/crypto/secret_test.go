package crypto

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestSecretNeverPrints(t *testing.T) {
	s := Secret("hunter2")
	for name, out := range map[string]string{
		"String": s.String(),
		"%v":     fmt.Sprintf("%v", s),
		"%+v":    fmt.Sprintf("%+v", s),
		"%#v":    fmt.Sprintf("%#v", s),
		"%s":     fmt.Sprintf("%s", s),
	} {
		if strings.Contains(out, "hunter2") {
			t.Errorf("%s leaked the secret: %q", name, out)
		}
	}
	b, err := json.Marshal(struct{ P Secret }{s})
	if err != nil || strings.Contains(string(b), "hunter2") {
		t.Errorf("json leaked the secret: %s (%v)", b, err)
	}
	if s.Reveal() != "hunter2" {
		t.Error("Reveal must return the value")
	}
}

func TestRoundTrip(t *testing.T) {
	kr, err := NewKeyring("k1", map[string][]byte{"k1": key(1)})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := kr.Encrypt("guest")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "guest") {
		t.Fatal("ciphertext contains plain text")
	}
	got, err := kr.Decrypt(enc)
	if err != nil || got.Reveal() != "guest" {
		t.Fatalf("got %q, %v", got.Reveal(), err)
	}
	enc2, _ := kr.Encrypt("guest")
	if enc == enc2 {
		t.Fatal("nonce must differ between encryptions")
	}
}

func TestTamperedCiphertextFails(t *testing.T) {
	kr, _ := NewKeyring("k1", map[string][]byte{"k1": key(1)})
	enc, _ := kr.Encrypt("secret")
	raw := []byte(enc)
	raw[len(raw)-3] ^= 0x01
	if _, err := kr.Decrypt(string(raw)); err == nil {
		t.Fatal("tampered ciphertext must not decrypt")
	}
}

func TestKeyIDIsAuthenticated(t *testing.T) {
	kr, _ := NewKeyring("k1", map[string][]byte{"k1": key(1), "k2": key(1)})
	enc, _ := kr.Encrypt("secret")
	swapped := "k2" + strings.TrimPrefix(enc, "k1")
	if _, err := kr.Decrypt(swapped); err == nil {
		t.Fatal("swapping the key id must fail authentication")
	}
}

func TestRotation(t *testing.T) {
	old, _ := NewKeyring("k1", map[string][]byte{"k1": key(1)})
	enc, _ := old.Encrypt("secret")

	rotated, _ := NewKeyring("k2", map[string][]byte{"k1": key(1), "k2": key(2)})
	if !rotated.NeedsRotation(enc) {
		t.Fatal("value under the old key should need rotation")
	}
	plain, err := rotated.Decrypt(enc)
	if err != nil || plain.Reveal() != "secret" {
		t.Fatalf("old value must stay readable: %v", err)
	}
	enc2, _ := rotated.Encrypt(plain)
	if rotated.NeedsRotation(enc2) {
		t.Fatal("re-encrypted value should use the primary key")
	}
}

func TestKeyringValidation(t *testing.T) {
	if _, err := NewKeyring("k1", map[string][]byte{"k1": []byte("short")}); err == nil {
		t.Fatal("short key must be rejected")
	}
	if _, err := NewKeyring("missing", map[string][]byte{"k1": key(1)}); err == nil {
		t.Fatal("missing primary must be rejected")
	}
}

func TestLoadMasterKeyFormats(t *testing.T) {
	want := key(7)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, data := range map[string][]byte{
		"raw":    want,
		"hex":    []byte(hex.EncodeToString(want) + "\n"),
		"base64": []byte(base64.StdEncoding.EncodeToString(want) + "\n"),
	} {
		got, err := LoadMasterKey(write(name, data))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := LoadMasterKey(write("short", []byte("too short"))); err == nil {
		t.Error("a short key must be rejected")
	}
	if _, err := LoadMasterKey(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing file must be an error")
	}
	if _, err := KeyringFromFile(write("k", want)); err != nil {
		t.Error(err)
	}
}
