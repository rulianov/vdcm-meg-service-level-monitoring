package auth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the PostgreSQL implementation of Store.
type PGStore struct{ pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

const userCols = `id::text, username, display_name, email, role, coalesce(password_hash,''), oidc_subject,
	disabled, preferences, failed_logins, locked_until, created_at, last_login_at, password_changed_at`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	var role string
	var prefs []byte
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &u.PasswordHash, &u.OIDCSubject,
		&u.Disabled, &prefs, &u.FailedLogins, &u.LockedUntil, &u.CreatedAt, &u.LastLoginAt, &u.PasswordChangedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Role, u.Preferences = Role(role), prefs
	return &u, nil
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (s *PGStore) CountUsers(ctx context.Context) (n int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM app_user`).Scan(&n)
	return
}

func (s *PGStore) CreateUser(ctx context.Context, u *User) error {
	err := s.pool.QueryRow(ctx, `INSERT INTO app_user (username, display_name, email, role, password_hash)
		VALUES ($1,$2,$3,$4,NULLIF($5,'')) RETURNING id::text, created_at, preferences`,
		u.Username, u.DisplayName, u.Email, string(u.Role), u.PasswordHash).Scan(&u.ID, &u.CreatedAt, &u.Preferences)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *PGStore) UserByUsername(ctx context.Context, name string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE username=$1`, name))
}

func (s *PGStore) UserByID(ctx context.Context, id string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE id::text=$1`, id))
}

func (s *PGStore) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM app_user ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *PGStore) UpdateUser(ctx context.Context, id string, p UserPatch) (*User, error) {
	var role *string
	if p.Role != nil {
		r := string(*p.Role)
		role = &r
	}
	return scanUser(s.pool.QueryRow(ctx, `UPDATE app_user SET
		display_name = COALESCE($2, display_name), email = COALESCE($3, email), role = COALESCE($4, role),
		disabled = COALESCE($5, disabled), password_hash = COALESCE($6, password_hash),
		failed_logins = CASE WHEN $6::text IS NOT NULL THEN 0 ELSE failed_logins END,
		locked_until = CASE WHEN $6::text IS NOT NULL THEN NULL ELSE locked_until END,
		password_changed_at = CASE WHEN $6::text IS NOT NULL THEN now() ELSE password_changed_at END,
		updated_at = now()
		WHERE id::text = $1 RETURNING `+userCols,
		id, p.DisplayName, p.Email, role, p.Disabled, p.PasswordHash))
}

func (s *PGStore) DeleteUser(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM app_user WHERE id::text=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PGStore) SetPreferences(ctx context.Context, id string, prefs []byte) error {
	_, err := s.pool.Exec(ctx, `UPDATE app_user SET preferences=$2::jsonb, updated_at=now() WHERE id::text=$1`, id, string(prefs))
	return err
}

func (s *PGStore) RecordLoginFailure(ctx context.Context, id string, max int, lockUntil time.Time) (n int, err error) {
	err = s.pool.QueryRow(ctx, `UPDATE app_user SET failed_logins = failed_logins + 1,
		locked_until = CASE WHEN failed_logins + 1 >= $2 THEN $3::timestamptz ELSE locked_until END
		WHERE id::text=$1 RETURNING failed_logins`, id, max, lockUntil).Scan(&n)
	return
}

func (s *PGStore) ResetLoginFailures(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE app_user SET failed_logins=0, locked_until=NULL WHERE id::text=$1 AND (failed_logins<>0 OR locked_until IS NOT NULL)`, id)
	return err
}

func (s *PGStore) RecordLogin(ctx context.Context, id string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE app_user SET last_login_at=$2 WHERE id::text=$1`, id, at)
	return err
}

func (s *PGStore) CreateSession(ctx context.Context, sess *Session) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO session (id, user_id, csrf_token, created_at, expires_at, last_seen, remote_addr)
		VALUES ($1,$2::uuid,$3,$4,$5,$6,$7)`, sess.ID, sess.UserID, sess.CSRFToken, sess.CreatedAt, sess.ExpiresAt, sess.LastSeen, sess.RemoteIP)
	return err
}

func (s *PGStore) SessionByID(ctx context.Context, id string) (*Session, *User, error) {
	var sess Session
	var u User
	var role string
	var prefs []byte
	err := s.pool.QueryRow(ctx, `SELECT s.id, s.user_id::text, s.csrf_token, s.created_at, s.expires_at, s.last_seen, s.remote_addr,
		u.id::text, u.username, u.display_name, u.email, u.role, coalesce(u.password_hash,''), u.oidc_subject,
		u.disabled, u.preferences, u.failed_logins, u.locked_until, u.created_at, u.last_login_at, u.password_changed_at
		FROM session s JOIN app_user u ON u.id = s.user_id WHERE s.id=$1`, id).Scan(
		&sess.ID, &sess.UserID, &sess.CSRFToken, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeen, &sess.RemoteIP,
		&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &u.PasswordHash, &u.OIDCSubject,
		&u.Disabled, &prefs, &u.FailedLogins, &u.LockedUntil, &u.CreatedAt, &u.LastLoginAt, &u.PasswordChangedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	u.Role, u.Preferences = Role(role), prefs
	return &sess, &u, nil
}

func (s *PGStore) TouchSession(ctx context.Context, id string, lastSeen, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE session SET last_seen=$2, expires_at=$3 WHERE id=$1`, id, lastSeen, expiresAt)
	return err
}

func (s *PGStore) DeleteSession(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM session WHERE id=$1`, id)
	return err
}

func (s *PGStore) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM session WHERE user_id::text=$1`, userID)
	return err
}

func (s *PGStore) DeleteOtherSessions(ctx context.Context, userID, keep string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM session WHERE user_id::text=$1 AND id<>$2`, userID, keep)
	return err
}

func (s *PGStore) DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM session WHERE expires_at < $1`, now)
	return int(tag.RowsAffected()), err
}

func (s *PGStore) TokenByHash(ctx context.Context, hash string) (*APIToken, error) {
	var t APIToken
	var role string
	// last_used is written at most once a minute (as the session's last-seen is): an update per request makes every call with
	// one token queue on the same row lock and write a new row version each time.
	err := s.pool.QueryRow(ctx, `WITH touch AS (
			UPDATE api_token SET last_used=now()
			 WHERE token_hash=$1 AND (last_used IS NULL OR last_used < now() - interval '1 minute'))
		SELECT id::text, name, role, expires_at FROM api_token WHERE token_hash=$1`, hash).Scan(&t.ID, &t.Name, &role, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	t.Role = Role(role)
	return &t, err
}

func (s *PGStore) InsertAudit(ctx context.Context, e AuditEntry) error {
	enc := func(v any) any {
		if v == nil {
			return nil
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return string(b)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO audit_log (at, actor, actor_ip, action, target, before, after)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb)`, e.At, e.Actor, e.IP, e.Action, e.Target, enc(e.Before), enc(e.After))
	return err
}
