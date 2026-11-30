package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PasswordPolicy is what a password must satisfy when it is SET (a user is
// created, an administrator sets or resets a password). It is an administrator
// setting (internal/appsettings, API_SPEC "Password policy"); DefaultPasswordPolicy
// is the behaviour before anybody changes it.
//
// It is never applied to a sign-in and never to a password already stored: a
// policy change is not retroactive and forces nothing. The hash of a password
// (Argon2id, see password.go) does not depend on the policy.
//
// No JSON name contains "pass": audit entries run through Redact, which masks
// any non-boolean field whose name looks like a secret, and these numbers are
// meant to be read in the audit log.
type PasswordPolicy struct {
	// MinLength is the fewest characters (runes), 1 to MaxPolicyMinLength.
	MinLength int `json:"minLength"`
	// MaxLength is the most bytes, MinLength to HardMaxLength. The bound keeps the hash input small.
	MaxLength int `json:"maxLength"`
	// MinClasses is how many of the four character classes (lower case, upper case, digit,
	// anything else) a password must mix, 0 to 4.
	MinClasses int `json:"minClasses"`
	// SkipClassesFrom is the length from which MinClasses no longer applies (a long passphrase
	// is strong by length); 0 means it always applies.
	SkipClassesFrom int `json:"skipClassesFrom"`
	// The classes that must always be present, whatever the length.
	RequireLowercase bool `json:"requireLowercase"`
	RequireUppercase bool `json:"requireUppercase"`
	RequireDigit     bool `json:"requireDigit"`
	RequireSymbol    bool `json:"requireSymbol"`
	// RejectCommon refuses the passwords on a short list of very common ones.
	RejectCommon bool `json:"rejectCommon"`
	// RejectUsernameInPassword refuses a password that contains the user name (three characters or more).
	RejectUsernameInPassword bool `json:"rejectUsernameInPassword"`
	// RejectRepeatedChar refuses a password made of one character repeated ("aaaaaaaaaaaa", and a single character).
	RejectRepeatedChar bool `json:"rejectRepeatedChar"`
}

// Limits of the policy fields.
const (
	// MaxPolicyMinLength is the largest MinLength an administrator can ask for.
	MaxPolicyMinLength = 128
	// HardMaxLength is the largest MaxLength: the bytes of a password that are hashed.
	HardMaxLength = 256
)

// DefaultPasswordPolicy is the behaviour that applies until an administrator saves another:
// 12 to 256 characters, three of four classes unless the password has 20 characters or more,
// no common password, no user name inside, not one repeated character.
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{
		MinLength: 12, MaxLength: HardMaxLength, MinClasses: 3, SkipClassesFrom: 20,
		RejectCommon: true, RejectUsernameInPassword: true, RejectRepeatedChar: true,
	}
}

// SimplePasswordPolicy is the preset for a lab where short passwords are wanted: one character
// is enough, no class is required and the lists are off. The user name check stays on.
func SimplePasswordPolicy() PasswordPolicy {
	return PasswordPolicy{MinLength: 1, MaxLength: HardMaxLength, RejectUsernameInPassword: true}
}

// PolicyProblem is one thing wrong with a policy.
type PolicyProblem struct{ Field, Message string }

// Problems lists what is wrong with the policy; empty means it can be saved.
func (p PasswordPolicy) Problems() []PolicyProblem {
	var out []PolicyProblem
	bad := func(f, m string) { out = append(out, PolicyProblem{f, m}) }
	if p.MinLength < 1 || p.MinLength > MaxPolicyMinLength {
		bad("minLength", fmt.Sprintf("between 1 and %d characters", MaxPolicyMinLength))
	}
	if p.MaxLength < 1 || p.MaxLength > HardMaxLength {
		bad("maxLength", fmt.Sprintf("between 1 and %d bytes", HardMaxLength))
	} else if p.MinLength >= 1 && p.MaxLength < p.MinLength {
		bad("maxLength", "not shorter than the minimum length")
	}
	if p.MinClasses < 0 || p.MinClasses > 4 {
		bad("minClasses", "between 0 and 4")
	}
	if p.SkipClassesFrom < 0 || p.SkipClassesFrom > HardMaxLength {
		bad("skipClassesFrom", fmt.Sprintf("0 (never) or a length up to %d", HardMaxLength))
	}
	return out
}

// Valid reports whether the policy can be used.
func (p PasswordPolicy) Valid() bool { return len(p.Problems()) == 0 }

// commonPasswords are rejected whatever their length or classes. The list is
// deliberately short: it catches the passwords that policies like this one
// make people choose, not every leaked one. The entries under 12 characters
// matter only once an administrator lowers the minimum length.
var commonPasswords = map[string]bool{
	"password1234": true, "password12345": true, "passw0rd1234": true, "qwertyuiop12": true,
	"123456789012": true, "1234567890123": true, "administrator": true, "welcome12345": true,
	"changeme1234": true, "letmein12345": true, "iloveyou1234": true, "abcdefghijkl": true,

	"password": true, "password1": true, "password123": true, "passw0rd": true, "p@ssw0rd": true,
	"123456": true, "1234567": true, "12345678": true, "123456789": true, "1234567890": true,
	"qwerty": true, "qwerty123": true, "qwertyuiop": true, "abc123": true, "111111": true,
	"letmein": true, "welcome": true, "admin": true, "admin123": true, "changeme": true,
	"iloveyou": true, "monkey": true, "dragon": true, "master": true, "login": true,
}

var classNames = map[int]string{1: "one", 2: "two", 3: "three", 4: "four"}

// Validate checks a password against the policy for the named user ("" when the password is not
// tied to a user). It does not look at what is already stored. The messages are safe to show and
// never echo the password; the first problem found is returned.
func (p PasswordPolicy) Validate(username, password string) error {
	n := utf8.RuneCountInString(password)
	minLen := max(p.MinLength, 1)
	if n < minLen {
		s := "s"
		if minLen == 1 {
			s = ""
		}
		return fmt.Errorf("password must be at least %d character%s", minLen, s)
	}
	if maxLen := p.MaxLength; len(password) > maxLen {
		return fmt.Errorf("password must be at most %d bytes", maxLen)
	}
	lower := strings.ToLower(password)
	if p.RejectUsernameInPassword {
		if u := strings.ToLower(strings.TrimSpace(username)); len(u) >= 3 && strings.Contains(lower, u) {
			return errors.New("password must not contain the user name")
		}
	}
	if p.RejectCommon && commonPasswords[lower] {
		return errors.New("password is too common")
	}
	if p.RejectRepeatedChar && strings.Count(password, string([]rune(password)[0])) == n {
		return errors.New("password must not be one repeated character")
	}
	var lo, up, dg, other bool
	for _, r := range password {
		switch {
		case unicode.IsLower(r):
			lo = true
		case unicode.IsUpper(r):
			up = true
		case unicode.IsDigit(r):
			dg = true
		default:
			other = true
		}
	}
	for _, c := range []struct {
		need, have bool
		what       string
	}{
		{p.RequireLowercase, lo, "a lower case letter"},
		{p.RequireUppercase, up, "an upper case letter"},
		{p.RequireDigit, dg, "a digit"},
		{p.RequireSymbol, other, "a symbol or space"},
	} {
		if c.need && !c.have {
			return fmt.Errorf("password must contain %s", c.what)
		}
	}
	if p.MinClasses > 0 && (p.SkipClassesFrom == 0 || n < p.SkipClassesFrom) {
		classes := 0
		for _, b := range []bool{lo, up, dg, other} {
			if b {
				classes++
			}
		}
		if classes < p.MinClasses {
			if p.SkipClassesFrom == 0 {
				return fmt.Errorf("a password must mix at least %s of: lower case, upper case, digits, symbols", classNames[p.MinClasses])
			}
			return fmt.Errorf("a password shorter than %d characters must mix at least %s of: lower case, upper case, digits, symbols", p.SkipClassesFrom, classNames[p.MinClasses])
		}
	}
	return nil
}

// PolicySource gives the password policy in force. It reads the administrator setting on every
// call, so a change applies at once (to every process). It must not fail: when the setting cannot be
// read it answers with DefaultPasswordPolicy, the strict one.
type PolicySource interface {
	PasswordPolicy(ctx context.Context) PasswordPolicy
}

// SetPolicySource makes the service apply the setting src serves to every password that is set.
// Call it before the service handles requests; without it the default policy applies.
func (s *Service) SetPolicySource(src PolicySource) { s.policy = src }

// PasswordPolicy returns the policy in force.
func (s *Service) PasswordPolicy(ctx context.Context) PasswordPolicy {
	if s.policy == nil {
		return DefaultPasswordPolicy()
	}
	p := s.policy.PasswordPolicy(ctx)
	if !p.Valid() {
		return DefaultPasswordPolicy()
	}
	return p
}

// ValidateNewPassword checks a password that is about to be SET for username against the policy
// in force. Sign-in never calls it.
func (s *Service) ValidateNewPassword(ctx context.Context, username, password string) error {
	return s.PasswordPolicy(ctx).Validate(username, password)
}
