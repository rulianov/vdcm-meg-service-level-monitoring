package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP guidance: at least m=19 MiB, t=2). They are
// variables only so that tests can lower the cost; stored hashes carry their
// own parameters, so changing them never invalidates existing passwords.
var (
	argonTime    uint32 = 2
	argonMemory  uint32 = 64 * 1024 // KiB
	argonThreads uint8  = 2
)

const (
	argonKeyLen  = 32
	argonSaltLen = 16
)

// HashPassword returns a PHC-encoded Argon2id hash.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks password against a PHC-encoded hash in constant time.
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	var mem, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil {
		return false, errors.New("malformed argon2 parameters")
	}
	if mem > 1<<20 || t > 10 || p == 0 {
		return false, errors.New("argon2 parameters out of range") // refuse a hash crafted to exhaust memory
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, t, mem, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash is verified against when a user does not exist, so that unknown
// users and wrong passwords take the same time.
var dummyHash, _ = HashPassword("dummy-password-for-timing")

// ValidatePassword enforces the default password policy for a password that
// is not tied to a user name (the bootstrap administrator, tests).
func ValidatePassword(p string) error { return ValidatePasswordFor("", p) }

// ValidatePasswordFor enforces the default policy (DefaultPasswordPolicy) for
// a password of the named user. Handlers use Service.ValidateNewPassword, which
// applies the policy an administrator has set.
func ValidatePasswordFor(username, p string) error {
	return DefaultPasswordPolicy().Validate(username, p)
}
