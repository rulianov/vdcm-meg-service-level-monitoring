package path

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Canonical is the byte form of a graph that is hashed and stored. Struct
// fields encode in declaration order and map keys sorted, so identical
// graphs give identical bytes.
func Canonical(g Graph) ([]byte, error) { return json.Marshal(g) }

// Hash is the SHA-256 of the canonical form. Storage compares it with the
// latest version's hash and writes a new version only when it differs.
func Hash(g Graph) (string, error) {
	b, err := Canonical(g)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
