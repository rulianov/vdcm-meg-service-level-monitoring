package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// memStore is an in-memory Store for tests.
type memStore struct {
	mu       sync.Mutex
	users    map[string]*User
	sessions map[string]*Session
	tokens   map[string]*APIToken
	audit    []AuditEntry
	seq      int
}

func newMemStore() *memStore {
	return &memStore{users: map[string]*User{}, sessions: map[string]*Session{}, tokens: map[string]*APIToken{}}
}

func (m *memStore) CountUsers(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.users), nil
}

func (m *memStore) CreateUser(_ context.Context, u *User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.users {
		if x.Username == u.Username {
			return ErrConflict
		}
	}
	m.seq++
	u.ID = fmt.Sprintf("u%d", m.seq)
	u.CreatedAt = time.Unix(1_700_000_000, 0)
	u.Preferences = json.RawMessage(`{}`)
	c := *u
	m.users[u.ID] = &c
	return nil
}

func (m *memStore) find(f func(*User) bool) *User {
	for _, u := range m.users {
		if f(u) {
			c := *u
			return &c
		}
	}
	return nil
}

func (m *memStore) UserByUsername(_ context.Context, n string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u := m.find(func(u *User) bool { return u.Username == n }); u != nil {
		return u, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) UserByID(_ context.Context, id string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok {
		c := *u
		return &c, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) ListUsers(context.Context) ([]User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []User
	for _, u := range m.users {
		out = append(out, *u)
	}
	return out, nil
}

func (m *memStore) UpdateUser(_ context.Context, id string, p UserPatch) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return nil, ErrNotFound
	}
	if p.DisplayName != nil {
		u.DisplayName = *p.DisplayName
	}
	if p.Email != nil {
		u.Email = *p.Email
	}
	if p.Role != nil {
		u.Role = *p.Role
	}
	if p.Disabled != nil {
		u.Disabled = *p.Disabled
	}
	if p.PasswordHash != nil {
		now := time.Unix(1_700_000_100, 0)
		u.PasswordHash, u.FailedLogins, u.LockedUntil, u.PasswordChangedAt = *p.PasswordHash, 0, nil, &now
	}
	c := *u
	return &c, nil
}

func (m *memStore) DeleteUser(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[id]; !ok {
		return ErrNotFound
	}
	delete(m.users, id)
	return nil
}

func (m *memStore) SetPreferences(_ context.Context, id string, prefs []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok {
		u.Preferences = prefs
	}
	return nil
}

func (m *memStore) RecordLoginFailure(_ context.Context, id string, max int, until time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[id]
	u.FailedLogins++
	if u.FailedLogins >= max {
		u.LockedUntil = &until
	}
	return u.FailedLogins, nil
}

func (m *memStore) ResetLoginFailures(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok {
		u.FailedLogins, u.LockedUntil = 0, nil
	}
	return nil
}

func (m *memStore) RecordLogin(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok {
		u.LastLoginAt = &at
	}
	return nil
}

func (m *memStore) CreateSession(_ context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := *s
	m.sessions[s.ID] = &c
	return nil
}

func (m *memStore) SessionByID(_ context.Context, id string) (*Session, *User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, nil, ErrNotFound
	}
	u := m.users[s.UserID]
	if u == nil {
		return nil, nil, ErrNotFound
	}
	sc, uc := *s, *u
	return &sc, &uc, nil
}

func (m *memStore) TouchSession(_ context.Context, id string, seen, exp time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[id]; ok {
		s.LastSeen, s.ExpiresAt = seen, exp
	}
	return nil
}

func (m *memStore) DeleteSession(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

func (m *memStore) DeleteUserSessions(_ context.Context, uid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.UserID == uid {
			delete(m.sessions, id)
		}
	}
	return nil
}

func (m *memStore) DeleteOtherSessions(_ context.Context, uid, keep string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.UserID == uid && id != keep {
			delete(m.sessions, id)
		}
	}
	return nil
}

func (m *memStore) DeleteExpiredSessions(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, s := range m.sessions {
		if now.After(s.ExpiresAt) {
			delete(m.sessions, id)
			n++
		}
	}
	return n, nil
}

func (m *memStore) TokenByHash(_ context.Context, h string) (*APIToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tokens[h]; ok {
		c := *t
		return &c, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) InsertAudit(_ context.Context, e AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audit = append(m.audit, e)
	return nil
}

func (m *memStore) actions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.audit {
		out = append(out, e.Action)
	}
	return out
}
