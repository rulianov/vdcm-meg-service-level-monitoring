// Package audit reads the audit log (docs/ARCHITECTURE.md §11): list with
// filters, one entry with its before and after values, the facets the filter
// bar offers, and a CSV export. Writing is done by auth.Service.Audit, which
// redacts secrets before anything reaches the table; this package never writes
// audit rows except the record of an export.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Entry is one audit record. Before and After are only filled by Get and by
// the export; the list says whether they exist.
type Entry struct {
	ID        string          `json:"id"`
	At        time.Time       `json:"at"`
	Actor     string          `json:"actor"`
	IP        string          `json:"ip"`
	Action    string          `json:"action"`
	Category  string          `json:"category"`
	Target    string          `json:"target"`
	HasBefore bool            `json:"hasBefore"`
	HasAfter  bool            `json:"hasAfter"`
	Before    json.RawMessage `json:"before,omitempty"`
	After     json.RawMessage `json:"after,omitempty"`
}

// Category is the part of an action before its first dot: "vdcm" for
// "vdcm.create". The audit table has no separate target type; the action
// names the kind of thing that was changed.
func Category(action string) string {
	if i := strings.IndexByte(action, '.'); i > 0 {
		return action[:i]
	}
	return action
}

// Filter narrows a listing. Zero fields do not filter.
type Filter struct {
	Actor string // exact
	// Action is exact, or a prefix when it ends in "*".
	Action   string
	Category string // action prefix before the first dot
	Target   string // substring, case-insensitive
	Q        string // substring of actor, action or target, case-insensitive
	From     time.Time
	To       time.Time // exclusive
}

// Cursor is the position after the last entry of a page (keyset pagination, so
// that new rows arriving while someone reads do not shift the pages).
type Cursor struct {
	At time.Time
	ID string
}

// Facets are the values the filter bar offers.
type Facets struct {
	Actors     []string `json:"actors"`
	Actions    []string `json:"actions"`
	Categories []string `json:"categories"`
}

// Source is the persistence the handlers use; the PostgreSQL implementation is
// PGSource.
type Source interface {
	// List returns up to limit entries without before/after, newest first,
	// starting after cur when it is not nil.
	List(ctx context.Context, f Filter, cur *Cursor, limit int) ([]Entry, error)
	// Count returns the number of matches, but never counts beyond max.
	Count(ctx context.Context, f Filter, max int) (int, error)
	Get(ctx context.Context, id string) (*Entry, error)
	// Each calls fn for every match, newest first, with before and after,
	// reading at most max rows.
	Each(ctx context.Context, f Filter, max int, fn func(Entry) error) error
	Facets(ctx context.Context, since time.Time) (Facets, error)
}

// ErrNotFound is returned by Get.
var ErrNotFound = errors.New("audit entry not found")
