// Package crypto holds secret handling: a redacting Secret type and AES-256-GCM
// envelope encryption for credentials stored in the database.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Secret is a string that never prints, logs or serialises its value.
type Secret string

const redacted = "***"

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Reveal returns the plain value. Call it only at the point of use.
func (s Secret) Reveal() string { return string(s) }

// Keyring encrypts and decrypts secrets. Each ciphertext records the ID of the
// key that produced it, so keys can be rotated by adding a new primary key and
// re-encrypting stored values.
type Keyring struct {
	primary string
	keys    map[string][]byte
}

// NewKeyring builds a keyring. primary names the key used for new encryptions;
// every key must be 32 bytes.
func NewKeyring(primary string, keys map[string][]byte) (*Keyring, error) {
	if _, ok := keys[primary]; !ok {
		return nil, fmt.Errorf("primary key %q not in keyring", primary)
	}
	for id, k := range keys {
		if len(k) != 32 {
			return nil, fmt.Errorf("key %q has %d bytes, want 32", id, len(k))
		}
	}
	return &Keyring{primary: primary, keys: keys}, nil
}

// Encrypt returns "keyID:base64(nonce||ciphertext)".
func (k *Keyring) Encrypt(plain Secret) (string, error) {
	gcm, err := newGCM(k.keys[k.primary])
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	// The key ID is authenticated so that it cannot be swapped.
	sealed := gcm.Seal(nonce, nonce, []byte(plain), []byte(k.primary))
	return k.primary + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. It fails if the data was tampered with.
func (k *Keyring) Decrypt(enc string) (Secret, error) {
	var id, b64 string
	for i := 0; i < len(enc); i++ {
		if enc[i] == ':' {
			id, b64 = enc[:i], enc[i+1:]
			break
		}
	}
	if id == "" {
		return "", errors.New("malformed ciphertext")
	}
	key, ok := k.keys[id]
	if !ok {
		return "", fmt.Errorf("unknown key id %q", id)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", fmt.Errorf("malformed ciphertext: %w", err)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(id))
	if err != nil {
		return "", errors.New("decryption failed")
	}
	return Secret(plain), nil
}

// NeedsRotation reports whether enc was produced with a non-primary key.
func (k *Keyring) NeedsRotation(enc string) bool {
	return len(enc) < len(k.primary)+1 || enc[:len(k.primary)+1] != k.primary+":"
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// LoadMasterKey reads a 32-byte key from a file. The file may hold the raw 32
// bytes, or the key as hex or base64 text (with optional trailing newline).
func LoadMasterKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read master key: %w", err)
	}
	if len(raw) == 32 {
		return raw, nil
	}
	text := strings.TrimSpace(string(raw))
	if b, err := hex.DecodeString(text); err == nil && len(b) == 32 {
		return b, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(text); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, errors.New("master key must be 32 bytes (raw, hex or base64)")
}

// KeyringFromFile builds a keyring whose single key "k1" comes from the file.
func KeyringFromFile(path string) (*Keyring, error) {
	k, err := LoadMasterKey(path)
	if err != nil {
		return nil, err
	}
	return NewKeyring("k1", map[string][]byte{"k1": k})
}
