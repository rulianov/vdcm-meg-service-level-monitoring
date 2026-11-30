// Package auth implements local users, server-side sessions, CSRF protection,
// role-based access control, API tokens and the audit log (docs/ARCHITECTURE.md §11).
package auth

import (
	"encoding/json"
	"errors"
	"time"
)

// Role is a user's access level; each role includes the ones below it.
type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleEngineer Role = "engineer"
	RoleAdmin    Role = "admin"
)

var roleRank = map[Role]int{RoleViewer: 1, RoleOperator: 2, RoleEngineer: 3, RoleAdmin: 4}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { _, ok := roleRank[r]; return ok }

// AtLeast reports whether r grants everything min grants.
func (r Role) AtLeast(min Role) bool { return roleRank[r] >= roleRank[min] && roleRank[r] > 0 }

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
)

// User is a person (or the bootstrap admin) who can sign in.
type User struct {
	ID           string
	Username     string
	DisplayName  string
	Email        string
	Role         Role
	PasswordHash string // PHC-encoded Argon2id; empty for OIDC-only users
	OIDCSubject  *string
	Disabled     bool
	Preferences  json.RawMessage
	FailedLogins int
	LockedUntil  *time.Time
	CreatedAt    time.Time
	// LastLoginAt is the last successful sign-in; PasswordChangedAt the last
	// time an administrator (or the bootstrap) set the password. Both are nil
	// until the event happens.
	LastLoginAt       *time.Time
	PasswordChangedAt *time.Time
}

// Session is a signed-in browser session. ID is the SHA-256 of the cookie value.
type Session struct {
	ID        string
	UserID    string
	CSRFToken string
	CreatedAt time.Time
	ExpiresAt time.Time
	LastSeen  time.Time
	RemoteIP  string
}

// APIToken authenticates automation. Only the hash is stored.
type APIToken struct {
	ID        string
	Name      string
	Role      Role
	ExpiresAt *time.Time
	// Set when listing: creation time, last use and the creating user.
	CreatedAt time.Time
	LastUsed  *time.Time
	CreatedBy string
}

// UserPatch changes selected fields of a user; nil fields are left alone.
type UserPatch struct {
	DisplayName  *string
	Email        *string
	Role         *Role
	Disabled     *bool
	PasswordHash *string
}

// AuditEntry records who did what (docs/ARCHITECTURE.md §11).
type AuditEntry struct {
	At     time.Time
	Actor  string
	IP     string
	Action string
	Target string
	Before any
	After  any
}

// Principal is the authenticated caller attached to a request.
type Principal struct {
	UserID   string // empty for API tokens
	Username string // user name, or "token:<name>"
	Role     Role
	Session  *Session // nil for API tokens
	IP       string
}

// IsToken reports whether the caller authenticated with an API token.
func (p Principal) IsToken() bool { return p.Session == nil }
