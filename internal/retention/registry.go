// Package retention applies the data retention periods of the monitor's own
// database, purges data of a service, a group of services or everything on
// request, and reports the retention of the metrics store.
//
// # Adding a table to retention
//
// Retention works through a registry. A package that owns time-bound data
// registers a Policy for it, once, from an init function:
//
//	func init() {
//	    retention.Register(retention.Policy{
//	        Key:         "notification_delivery",           // stable: it is the settings key and API id
//	        Title:       "Notification delivery log",
//	        Description: "Delivered and failed notifications.",
//	        DefaultDays: 180,                                // 0 would keep the data forever by default
//	        MinDays:     7,                                  // the shortest period an administrator may set
//	        Purge: func(ctx context.Context, env retention.Env) (retention.Batch, error) {
//	            // Delete at most env.Limit rows older than env.Cutoff using env.DB,
//	            // which is one short transaction, and say whether more are left.
//	            return retention.DeleteOldRows(ctx, env, "notification_delivery", "created_at", "")
//	        },
//	    })
//	}
//
// The daily job (Job) calls Purge repeatedly, each call in its own
// transaction with a lock timeout, until it reports nothing left or the time
// budget of the run is used up. The value of the period is read from the
// retention_setting table (days; 0 keeps the data forever) and falls back to
// DefaultDays. Policies show up in GET /api/v1/admin/retention without any
// other change. For partitioned tables also call RegisterPartitioned so the
// job keeps the monthly partitions of the table created ahead of time.
//
// A package whose rows belong to services can in the same way register a
// Purger, which the purge endpoint (POST /api/v1/admin/purge) runs when a
// service, a group of services or everything is purged.
//
// Register replaces a policy registered under the same key. Tests build their
// own registry with NewRegistry; Default is the one the binary uses.
package retention

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is what a purge function may use: it is a transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Env is passed to a purge function.
type Env struct {
	DB DB
	// Now is the time of the run (from the injected clock) and Cutoff the
	// moment before which data may be removed: Now minus the policy's period.
	Now    time.Time
	Cutoff time.Time
	// Limit bounds the rows one call may delete.
	Limit int
}

// Batch is the outcome of one purge call.
type Batch struct {
	Deleted int64
	// More says rows may be left to delete: the runner calls again.
	More bool
}

// Policy is one kind of data with a retention period.
type Policy struct {
	Key         string
	Title       string
	Description string
	// Group orders and groups policies in the UI (for example "alarms", "history", "notifications").
	Group string
	// DefaultDays is the period used until an administrator sets one; 0 keeps the data.
	DefaultDays int
	// MinDays is the shortest period that may be set (0 is always allowed and means forever).
	MinDays int
	Purge   func(ctx context.Context, env Env) (Batch, error)
}

// PurgeScope says what a purge removes. Exactly one of All and ServiceIDs applies.
type PurgeScope struct {
	All        bool
	ServiceIDs []string
}

// PurgeEnv is passed to the functions of a Purger.
type PurgeEnv struct {
	DB    DB
	Scope PurgeScope
	Limit int
}

// Purger removes the rows of one table (or one kind of data) that belong to a purge scope.
type Purger struct {
	Key   string
	Title string
	// Order runs purgers in ascending order: rows that refer to others go first.
	Order int
	// Count returns how many rows Delete would remove; estimated is true when it is a statistic, not a count.
	Count func(ctx context.Context, env PurgeEnv) (n int64, estimated bool, err error)
	// Delete removes at most env.Limit rows and says whether more are left.
	Delete func(ctx context.Context, env PurgeEnv) (Batch, error)
}

// Registry holds the policies, purgers and partitioned tables.
type Registry struct {
	mu          sync.RWMutex
	policies    map[string]Policy
	purgers     map[string]Purger
	partitioned map[string]bool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{policies: map[string]Policy{}, purgers: map[string]Purger{}, partitioned: map[string]bool{}}
}

// Default is the registry of the binary. The built-in policies of this
// package are registered into it; so are those of other packages.
var Default = NewRegistry()

// Register adds or replaces a policy in the default registry.
func Register(p Policy) { Default.Register(p) }

// RegisterPurger adds or replaces a purger in the default registry.
func RegisterPurger(p Purger) { Default.RegisterPurger(p) }

// RegisterPartitioned declares monthly partitioned tables in the default registry.
func RegisterPartitioned(tables ...string) { Default.RegisterPartitioned(tables...) }

// Register adds or replaces a policy. It panics on a policy that cannot work.
func (r *Registry) Register(p Policy) {
	if p.Key == "" || p.Purge == nil || p.Title == "" {
		panic(fmt.Sprintf("retention: policy %q needs a key, a title and a purge function", p.Key))
	}
	if p.DefaultDays < 0 || p.MinDays < 0 || (p.DefaultDays > 0 && p.DefaultDays < p.MinDays) {
		panic(fmt.Sprintf("retention: policy %q has inconsistent default and minimum", p.Key))
	}
	r.mu.Lock()
	r.policies[p.Key] = p
	r.mu.Unlock()
}

// RegisterPurger adds or replaces a purger.
func (r *Registry) RegisterPurger(p Purger) {
	if p.Key == "" || p.Delete == nil || p.Count == nil {
		panic(fmt.Sprintf("retention: purger %q needs a key, Count and Delete", p.Key))
	}
	r.mu.Lock()
	r.purgers[p.Key] = p
	r.mu.Unlock()
}

// RegisterPartitioned declares tables partitioned by month, named
// <table>_yYYYYmMM as ensure_month_partitions creates them.
func (r *Registry) RegisterPartitioned(tables ...string) {
	r.mu.Lock()
	for _, t := range tables {
		r.partitioned[t] = true
	}
	r.mu.Unlock()
}

// Policies returns the policies ordered by group and key.
func (r *Registry) Policies() []Policy {
	r.mu.RLock()
	out := make([]Policy, 0, len(r.policies))
	for _, p := range r.policies {
		out = append(out, p)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Policy returns one policy.
func (r *Registry) Policy(key string) (Policy, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.policies[key]
	return p, ok
}

// Purgers returns the purgers in run order.
func (r *Registry) Purgers() []Purger {
	r.mu.RLock()
	out := make([]Purger, 0, len(r.purgers))
	for _, p := range r.purgers {
		out = append(out, p)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Partitioned returns the declared partitioned tables, sorted.
func (r *Registry) Partitioned() []string {
	r.mu.RLock()
	out := make([]string, 0, len(r.partitioned))
	for t := range r.partitioned {
		out = append(out, t)
	}
	r.mu.RUnlock()
	sort.Strings(out)
	return out
}
