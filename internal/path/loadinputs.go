package path

import (
	"context"
	"time"
)

// LoadInputs reads the Input of the given non-retired services (all of them for nil ids) in the redundancy model, through
// a reader (a pool or a transaction), exactly as the store does when it refreshes. It only runs SELECTs. cmd/corrplan
// uses it to build the legacy and the groups graph of every service without writing anything (docs/REDUNDANCY_ROLLOUT.md).
func LoadInputs(ctx context.Context, q Queryer, ids []string, model string, now time.Time) (map[string]*Input, error) {
	return load(ctx, q, ids, model, now)
}
