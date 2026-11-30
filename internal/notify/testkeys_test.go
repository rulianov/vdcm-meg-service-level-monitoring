package notify

import (
	"testing"

	"vdcm-monitor/internal/platform/crypto"
)

func testKeys(t *testing.T) *crypto.Keyring {
	t.Helper()
	k, err := crypto.NewKeyring("k1", map[string][]byte{"k1": []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func cryptoKeys(key string) (*crypto.Keyring, error) {
	return crypto.NewKeyring("k1", map[string][]byte{"k1": []byte(key)})
}
