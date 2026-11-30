package auth

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDefaultPolicyKeepsTheFormerRules(t *testing.T) {
	// The same cases as TestPasswordPolicy plus the edges of each rule: the default policy is the
	// behaviour before the policy became a setting.
	d := DefaultPasswordPolicy()
	if d.MinLength != 12 || d.MaxLength != 256 || d.MinClasses != 3 || d.SkipClassesFrom != 20 ||
		!d.RejectCommon || !d.RejectUsernameInPassword || !d.RejectRepeatedChar ||
		d.RequireLowercase || d.RequireUppercase || d.RequireDigit || d.RequireSymbol {
		t.Fatalf("default policy changed: %+v", d)
	}
	if !d.Valid() {
		t.Fatalf("the default must be valid: %v", d.Problems())
	}
	for _, tc := range []struct {
		user, pw string
		ok       bool
	}{
		{"", "Tr0ub4dor&3x", true},
		{"", "Tr0ub4dor&3", false},             // 11 characters
		{"", "abcdefghijk1", false},            // 12, two classes
		{"", "abcdefghij1A", true},             // 12, three classes
		{"", "abcdefghijklmnopqrs1", true},     // 20 characters: a passphrase
		{"", "abcdefghijklmnopqr1", false},     // 19, two classes
		{"", "abcdefghijklmnopqrst", true},     // 20 lower case: passphrase
		{"", strings.Repeat("a", 12), false},   // repeated
		{"", strings.Repeat("ab", 128), true},  // 256 bytes
		{"", strings.Repeat("ab", 129), false}, // 258 bytes
		{"", "Administrator", false},           // common
		{"", "", false},                        // empty
		{"bob", "xx-BOB-2026-yyy", false},      // contains the name, any case
		{"  bob ", "xx-BOB-2026-yyy", false},   // the name is trimmed
		{"bo", "xx-BOB-2026-yyy", true},        // under three characters
		{"", "пароль-Очень-Длинный-1", true},   // letters beyond ASCII
		{"", "0123456789ab", false},            // lower + digit: two classes
		{"", "0123456789a_", true},             // lower + digit + symbol
		{"", "Short1!", false},                 // too short
		{"", strings.Repeat("é", 100), false},  // 200 bytes of one repeated character
		{"", strings.Repeat("é", 129), false},  // over 256 bytes
		{"", "password1234", false},            // common
		{"", "PASSWORD1234", false},            // common, case-insensitive
		{"", "correct horse battery", true},
		{"", "correct horse batter", true}, // 20 characters
		{"", "correct horse batte", false}, // 19, one class plus space = two
	} {
		err := ValidatePasswordFor(tc.user, tc.pw)
		if (err == nil) != tc.ok {
			t.Errorf("%q for %q: ok=%v err=%v", tc.pw, tc.user, tc.ok, err)
		}
		if err != nil && tc.pw != "" && strings.Contains(err.Error(), tc.pw) {
			t.Errorf("the message must not echo the password: %v", err)
		}
	}
}

func TestDefaultPolicyMessages(t *testing.T) {
	for pw, want := range map[string]string{
		"short":                    "password must be at least 12 characters",
		"alllowercaseonly":         "a password shorter than 20 characters must mix at least three of: lower case, upper case, digits, symbols",
		"aaaaaaaaaaaaaaaaaaaaaaaa": "password must not be one repeated character",
		"Password1234":             "password is too common",
	} {
		if err := ValidatePassword(pw); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", pw, err, want)
		}
	}
	if err := ValidatePasswordFor("alice", "xx-Alice-2026-yy"); err == nil || err.Error() != "password must not contain the user name" {
		t.Errorf("%v", err)
	}
}

func TestPasswordPolicyCombinations(t *testing.T) {
	with := func(f func(*PasswordPolicy)) PasswordPolicy {
		p := PasswordPolicy{MinLength: 1, MaxLength: 256}
		f(&p)
		return p
	}
	for _, tc := range []struct {
		name   string
		p      PasswordPolicy
		user   string
		pw     string
		ok     bool
		errHas string
	}{
		{"min length 1 accepts one character", with(func(*PasswordPolicy) {}), "", "a", true, ""},
		{"min length 1 still refuses empty", with(func(*PasswordPolicy) {}), "", "", false, "at least 1 character"},
		{"a space is a password when nothing else is required", with(func(*PasswordPolicy) {}), "", " ", true, ""},
		{"min length 4", with(func(p *PasswordPolicy) { p.MinLength = 4 }), "", "abc", false, "at least 4 characters"},
		{"min length 4 met", with(func(p *PasswordPolicy) { p.MinLength = 4 }), "", "abcd", true, ""},
		{"min length counts characters not bytes", with(func(p *PasswordPolicy) { p.MinLength = 4 }), "", "éééé", true, ""},
		{"min length 128", with(func(p *PasswordPolicy) { p.MinLength = 128 }), "", strings.Repeat("a", 127), false, "at least 128"},
		{"min length 128 met", with(func(p *PasswordPolicy) { p.MinLength = 128 }), "", strings.Repeat("a", 128), true, ""},
		{"max length", with(func(p *PasswordPolicy) { p.MaxLength = 8 }), "", "abcdefghi", false, "at most 8 bytes"},
		{"max length met", with(func(p *PasswordPolicy) { p.MaxLength = 8 }), "", "abcdefgh", true, ""},
		{"max length counts bytes", with(func(p *PasswordPolicy) { p.MaxLength = 4 }), "", "ééé", false, "at most 4 bytes"},
		{"max length hard bound", with(func(*PasswordPolicy) {}), "", strings.Repeat("a", 257), false, "at most 256 bytes"},

		{"lowercase required", with(func(p *PasswordPolicy) { p.RequireLowercase = true }), "", "ABC123", false, "lower case"},
		{"lowercase present", with(func(p *PasswordPolicy) { p.RequireLowercase = true }), "", "ABc123", true, ""},
		{"uppercase required", with(func(p *PasswordPolicy) { p.RequireUppercase = true }), "", "abc123", false, "upper case"},
		{"uppercase present", with(func(p *PasswordPolicy) { p.RequireUppercase = true }), "", "abC123", true, ""},
		{"digit required", with(func(p *PasswordPolicy) { p.RequireDigit = true }), "", "abcDEF", false, "a digit"},
		{"digit present", with(func(p *PasswordPolicy) { p.RequireDigit = true }), "", "abcDE7", true, ""},
		{"symbol required", with(func(p *PasswordPolicy) { p.RequireSymbol = true }), "", "abcDEF123", false, "symbol"},
		{"symbol present", with(func(p *PasswordPolicy) { p.RequireSymbol = true }), "", "abc-123", true, ""},
		{"a space is a symbol", with(func(p *PasswordPolicy) { p.RequireSymbol = true }), "", "abc 123", true, ""},
		{"all four required", with(func(p *PasswordPolicy) {
			p.RequireLowercase, p.RequireUppercase, p.RequireDigit, p.RequireSymbol = true, true, true, true
		}), "", "aB3-", true, ""},
		{"all four required, one missing", with(func(p *PasswordPolicy) {
			p.RequireLowercase, p.RequireUppercase, p.RequireDigit, p.RequireSymbol = true, true, true, true
		}), "", "aB3x", false, "symbol"},
		{"required classes ignore the passphrase length", with(func(p *PasswordPolicy) { p.RequireDigit = true; p.SkipClassesFrom = 5 }), "", "abcdefghij", false, "a digit"},

		{"min classes 0 means none", with(func(p *PasswordPolicy) { p.MinClasses = 0 }), "", "aaaa", true, ""},
		{"min classes 1", with(func(p *PasswordPolicy) { p.MinClasses = 1 }), "", "aaaa", true, ""},
		{"min classes 2 refuses one", with(func(p *PasswordPolicy) { p.MinClasses = 2 }), "", "aaaa", false, "at least two of"},
		{"min classes 2 met", with(func(p *PasswordPolicy) { p.MinClasses = 2 }), "", "aaA", true, ""},
		{"min classes 4 refuses three", with(func(p *PasswordPolicy) { p.MinClasses = 4 }), "", "aA1", false, "at least four of"},
		{"min classes 4 met", with(func(p *PasswordPolicy) { p.MinClasses = 4 }), "", "aA1_", true, ""},
		{"skip from: long enough passes", with(func(p *PasswordPolicy) { p.MinClasses = 3; p.SkipClassesFrom = 10 }), "", "abcdefghij", true, ""},
		{"skip from: just under needs classes", with(func(p *PasswordPolicy) { p.MinClasses = 3; p.SkipClassesFrom = 10 }), "", "abcdefghi", false, "shorter than 10 characters must mix at least three"},
		{"skip from 0 never skips", with(func(p *PasswordPolicy) { p.MinClasses = 3 }), "", strings.Repeat("ab", 50), false, "a password must mix at least three"},

		{"common refused", with(func(p *PasswordPolicy) { p.RejectCommon = true }), "", "Password", false, "too common"},
		{"short common refused", with(func(p *PasswordPolicy) { p.RejectCommon = true }), "", "123456", false, "too common"},
		{"common allowed when the check is off", with(func(*PasswordPolicy) {}), "", "password", true, ""},
		{"common allowed, numeric", with(func(*PasswordPolicy) {}), "", "123456", true, ""},
		{"not on the list", with(func(p *PasswordPolicy) { p.RejectCommon = true }), "", "tr1cky", true, ""},

		{"user name refused", with(func(p *PasswordPolicy) { p.RejectUsernameInPassword = true }), "alice", "Alice1", false, "user name"},
		{"user name inside refused", with(func(p *PasswordPolicy) { p.RejectUsernameInPassword = true }), "alice", "xxALICExx", false, "user name"},
		{"user name allowed when the check is off", with(func(*PasswordPolicy) {}), "alice", "alice", true, ""},
		{"user name under three characters never matches", with(func(p *PasswordPolicy) { p.RejectUsernameInPassword = true }), "al", "al", true, ""},
		{"no user, no match", with(func(p *PasswordPolicy) { p.RejectUsernameInPassword = true }), "", "alice", true, ""},

		{"repeated refused", with(func(p *PasswordPolicy) { p.RejectRepeatedChar = true }), "", "aaaa", false, "repeated"},
		{"a single character counts as repeated", with(func(p *PasswordPolicy) { p.RejectRepeatedChar = true }), "", "a", false, "repeated"},
		{"repeated allowed when the check is off", with(func(*PasswordPolicy) {}), "", "aaaa", true, ""},
		{"two characters are not repeated", with(func(p *PasswordPolicy) { p.RejectRepeatedChar = true }), "", "aaab", true, ""},

		{"the simple preset takes a single character", SimplePasswordPolicy(), "alice", "1", true, ""},
		{"the simple preset takes 1234", SimplePasswordPolicy(), "alice", "1234", true, ""},
		{"the simple preset takes a common password", SimplePasswordPolicy(), "alice", "password", true, ""},
		{"the simple preset keeps the user name check", SimplePasswordPolicy(), "alice", "alice1", false, "user name"},
		{"the simple preset refuses empty", SimplePasswordPolicy(), "alice", "", false, "at least 1 character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if probs := tc.p.Problems(); len(probs) > 0 {
				t.Fatalf("the policy under test is invalid: %v", probs)
			}
			err := tc.p.Validate(tc.user, tc.pw)
			if (err == nil) != tc.ok {
				t.Fatalf("ok=%v err=%v", tc.ok, err)
			}
			if err != nil {
				if !strings.Contains(err.Error(), tc.errHas) {
					t.Fatalf("message %q lacks %q", err, tc.errHas)
				}
				if tc.pw != "" && len(tc.pw) > 3 && strings.Contains(err.Error(), tc.pw) {
					t.Fatalf("the message echoes the password: %v", err)
				}
			}
		})
	}
}

func TestZeroMinLengthStillRefusesEmpty(t *testing.T) {
	// Only a stored value can be invalid; Validate must never accept an empty password whatever it holds.
	if err := (PasswordPolicy{MaxLength: 256}).Validate("", ""); err == nil {
		t.Fatal("an empty password must always be refused")
	}
}

func TestPasswordPolicyProblems(t *testing.T) {
	ok := func(f func(*PasswordPolicy)) PasswordPolicy { p := DefaultPasswordPolicy(); f(&p); return p }
	for _, tc := range []struct {
		name  string
		p     PasswordPolicy
		field string // "" = valid
	}{
		{"default", DefaultPasswordPolicy(), ""},
		{"simple", SimplePasswordPolicy(), ""},
		{"min 1", ok(func(p *PasswordPolicy) { p.MinLength = 1 }), ""},
		{"min 128", ok(func(p *PasswordPolicy) { p.MinLength = 128 }), ""},
		{"min 0", ok(func(p *PasswordPolicy) { p.MinLength = 0 }), "minLength"},
		{"min negative", ok(func(p *PasswordPolicy) { p.MinLength = -3 }), "minLength"},
		{"min 129", ok(func(p *PasswordPolicy) { p.MinLength = 129 }), "minLength"},
		{"max 256", ok(func(p *PasswordPolicy) { p.MaxLength = 256 }), ""},
		{"max 257", ok(func(p *PasswordPolicy) { p.MaxLength = 257 }), "maxLength"},
		{"max 0", ok(func(p *PasswordPolicy) { p.MaxLength = 0 }), "maxLength"},
		{"max below min", ok(func(p *PasswordPolicy) { p.MinLength = 20; p.MaxLength = 19 }), "maxLength"},
		{"max equal to min", ok(func(p *PasswordPolicy) { p.MinLength = 20; p.MaxLength = 20 }), ""},
		{"classes 5", ok(func(p *PasswordPolicy) { p.MinClasses = 5 }), "minClasses"},
		{"classes -1", ok(func(p *PasswordPolicy) { p.MinClasses = -1 }), "minClasses"},
		{"skip -1", ok(func(p *PasswordPolicy) { p.SkipClassesFrom = -1 }), "skipClassesFrom"},
		{"skip 257", ok(func(p *PasswordPolicy) { p.SkipClassesFrom = 257 }), "skipClassesFrom"},
		{"the zero value", PasswordPolicy{}, "minLength"},
	} {
		probs := tc.p.Problems()
		switch {
		case tc.field == "" && len(probs) > 0:
			t.Errorf("%s: unexpected %v", tc.name, probs)
		case tc.field != "" && (len(probs) == 0 || probs[0].Field != tc.field):
			t.Errorf("%s: want a problem with %s, got %v", tc.name, tc.field, probs)
		}
		if tc.field == "" != tc.p.Valid() {
			t.Errorf("%s: Valid disagrees with Problems", tc.name)
		}
	}
}

func TestPolicyJSONNamesAreNotMaskedByTheAuditRedaction(t *testing.T) {
	// An audit entry of a policy change must show the numbers: no field name may look like a secret.
	b, _ := json.Marshal(Redact(DefaultPasswordPolicy()))
	if strings.Contains(string(b), RedactedValue) {
		t.Fatalf("a policy field was masked: %s", b)
	}
}

type staticPolicy struct{ p PasswordPolicy }

func (s staticPolicy) PasswordPolicy(context.Context) PasswordPolicy { return s.p }

func TestServiceAppliesTheLivePolicyOnEverySet(t *testing.T) {
	e := newEnv(t, Config{})
	ctx := context.Background()
	if err := e.svc.ValidateNewPassword(ctx, "bob", "1234"); err == nil {
		t.Fatal("without a source the default policy applies")
	}
	src := &swapPolicy{p: DefaultPasswordPolicy()}
	e.svc.SetPolicySource(src)
	if err := e.svc.ValidateNewPassword(ctx, "bob", "1234"); err == nil {
		t.Fatal("the default refuses a simple password")
	}
	src.p = SimplePasswordPolicy()
	if err := e.svc.ValidateNewPassword(ctx, "bob", "1234"); err != nil {
		t.Fatalf("the policy is read at every call, so the change applies at once: %v", err)
	}
	src.p = PasswordPolicy{MinLength: -4} // an invalid value from a source falls back to the strict default
	if err := e.svc.ValidateNewPassword(ctx, "bob", "1234"); err == nil {
		t.Fatal("an invalid policy must not weaken the check")
	}
	if got := e.svc.PasswordPolicy(ctx); got != DefaultPasswordPolicy() {
		t.Fatalf("%+v", got)
	}
}

type swapPolicy struct{ p PasswordPolicy }

func (s *swapPolicy) PasswordPolicy(context.Context) PasswordPolicy { return s.p }

func TestRelaxedPolicyAppliesToCreateResetAndPatchButNotToLogin(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("root", RoleAdmin, goodPW)
	e.addUser("carol", RoleViewer, goodPW) // an existing strong password
	src := &swapPolicy{p: DefaultPasswordPolicy()}
	e.svc.SetPolicySource(src)
	cookie, csrf := e.login("root", goodPW)
	as := func(method, path string, body any) int {
		return e.do(method, path, body, withCookie(cookie), withCSRF(csrf)).Code
	}
	create := map[string]any{"username": "dave", "role": "viewer", "password": "1234"}

	if c := as("POST", "/api/v1/users", create); c != 422 {
		t.Fatalf("create with a simple password before relaxing: %d", c)
	}
	src.p = SimplePasswordPolicy()
	if c := as("POST", "/api/v1/users", create); c != 201 {
		t.Fatalf("create with a simple password after relaxing: %d", c)
	}
	if _, err := e.svc.store.UserByUsername(context.Background(), "dave"); err != nil {
		t.Fatal(err)
	}
	carol, _ := e.svc.store.UserByUsername(context.Background(), "carol")
	if c := as("POST", "/api/v1/users/"+carol.ID+"/reset-password", map[string]string{"password": "x"}); c != 200 {
		t.Fatalf("reset to a one-character password: %d", c)
	}
	if c := as("PATCH", "/api/v1/users/"+carol.ID, map[string]any{"password": "y"}); c != 200 {
		t.Fatalf("patch to a one-character password: %d", c)
	}
	// The policy still has a floor: an empty password is refused, and so is the user name.
	if c := as("POST", "/api/v1/users/"+carol.ID+"/reset-password", map[string]string{"password": ""}); c != 422 {
		t.Fatalf("empty: %d", c)
	}
	if c := as("POST", "/api/v1/users/"+carol.ID+"/reset-password", map[string]string{"password": "carol-1"}); c != 422 {
		t.Fatalf("user name: %d", c)
	}

	// Tightening again applies at once, and never touches a stored password or a sign-in.
	src.p = DefaultPasswordPolicy()
	if c := as("POST", "/api/v1/users/"+carol.ID+"/reset-password", map[string]string{"password": "1"}); c != 422 {
		t.Fatalf("after tightening: %d", c)
	}
	e2 := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "dave", "password": "1234"})
	if e2.Code != 200 {
		t.Fatalf("a password set under the relaxed policy still signs in under the strict one: %d %s", e2.Code, e2.Body)
	}
	if e.do("POST", "/api/v1/auth/login", map[string]string{"username": "root", "password": goodPW}).Code != 200 {
		t.Fatal("an existing strong password still signs in")
	}
}
