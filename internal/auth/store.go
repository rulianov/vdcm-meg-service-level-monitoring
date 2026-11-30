package auth

import (
	"context"
	"time"
)

// Store is the persistence the auth service needs. The PostgreSQL
// implementation is in pgstore.go; tests use an in-memory one.
type Store interface {
	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, u *User) error
	UserByUsername(ctx context.Context, username string) (*User, error)
	UserByID(ctx context.Context, id string) (*User, error)
	ListUsers(ctx context.Context) ([]User, error)
	UpdateUser(ctx context.Context, id string, p UserPatch) (*User, error)
	DeleteUser(ctx context.Context, id string) error
	SetPreferences(ctx context.Context, id string, prefs []byte) error
	// RecordLoginFailure increments the failure counter and, when it reaches
	// max, locks the account until the given time. It returns the new count.
	RecordLoginFailure(ctx context.Context, id string, max int, lockUntil time.Time) (int, error)
	ResetLoginFailures(ctx context.Context, id string) error
	// RecordLogin stores the time of a successful sign-in.
	RecordLogin(ctx context.Context, id string, at time.Time) error

	CreateSession(ctx context.Context, s *Session) error
	// SessionByID returns the session and its user; ErrNotFound if absent.
	SessionByID(ctx context.Context, id string) (*Session, *User, error)
	TouchSession(ctx context.Context, id string, lastSeen, expiresAt time.Time) error
	DeleteSession(ctx context.Context, id string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	// DeleteOtherSessions ends every session of the user except keep.
	DeleteOtherSessions(ctx context.Context, userID, keep string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error)

	TokenByHash(ctx context.Context, hash string) (*APIToken, error)
	// CreateToken stores a token by the hash of its value; it sets t.ID and t.CreatedAt.
	// createdBy is the user ID of the administrator, "" for none.
	CreateToken(ctx context.Context, t *APIToken, hash, createdBy string) error
	ListTokens(ctx context.Context) ([]APIToken, error)
	// DeleteToken removes a token; ErrNotFound if there is none with this ID.
	DeleteToken(ctx context.Context, id string) error

	InsertAudit(ctx context.Context, e AuditEntry) error
}
