// Package health serves /healthz (liveness) and /readyz (readiness).
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Check reports whether a dependency is usable. A nil error means ready.
type Check func(ctx context.Context) error

// Registry holds named readiness checks.
type Registry struct {
	mu     sync.RWMutex
	checks map[string]Check

	// CacheFor, when positive, makes /readyz reuse the last answer for that long, and makes concurrent callers share one
	// run of the checks. /readyz is public and its checks open connections (the schema check connects to PostgreSQL);
	// without a cache a loop of requests multiplies those connections. Set it before Register; zero (the default) runs the
	// checks on every request.
	CacheFor time.Duration

	cacheMu   sync.Mutex // held while the checks run, so that callers arriving meanwhile wait for the same answer
	cachedAt  time.Time
	cachedRes result
}

// New returns an empty registry.
func New() *Registry { return &Registry{checks: map[string]Check{}} }

// Add registers a readiness check.
func (r *Registry) Add(name string, c Check) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks[name] = c
}

// Register mounts the handlers on mux.
func (r *Registry) Register(mux *http.ServeMux) {
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/readyz", r.ready)
}

type result struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

func (r *Registry) ready(w http.ResponseWriter, req *http.Request) {
	res := r.result(req.Context())
	w.Header().Set("Content-Type", "application/json")
	if res.Status != "ok" {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(res)
}

// result runs the checks, or returns the cached answer while it is younger than CacheFor.
func (r *Registry) result(parent context.Context) result {
	if r.CacheFor > 0 {
		r.cacheMu.Lock()
		defer r.cacheMu.Unlock()
		if !r.cachedAt.IsZero() && time.Since(r.cachedAt) < r.CacheFor {
			return r.cachedRes
		}
	}
	res := r.run(parent)
	if r.CacheFor > 0 && parent.Err() == nil { // an answer cut short by a client that went away is not worth keeping
		r.cachedAt, r.cachedRes = time.Now(), res
	}
	return res
}

func (r *Registry) run(parent context.Context) result {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	r.mu.RLock()
	names := make([]string, 0, len(r.checks))
	for n := range r.checks {
		names = append(names, n)
	}
	r.mu.RUnlock()
	sort.Strings(names)

	res := result{Status: "ok", Checks: map[string]string{}}
	for _, n := range names {
		r.mu.RLock()
		c := r.checks[n]
		r.mu.RUnlock()
		if err := c(ctx); err != nil {
			res.Status = "unavailable"
			res.Checks[n] = err.Error()
		} else {
			res.Checks[n] = "ok"
		}
	}
	return res
}
