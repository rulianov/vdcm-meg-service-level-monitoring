package correlation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/service"
)

// Retired services forward what the operator attached to them (docs/ARCHITECTURE.md §7.5). The code lives in the service package
// (service.FollowForwards), so that the Syncer, which also retires services, moves masks, silences and windows the same way.

// ForwardResult counts the rows that were moved.
type ForwardResult = service.ForwardResult

// FollowForwards moves the masks, silences and maintenance windows that name a retired service to its live target.
func FollowForwards(ctx context.Context, tx pgx.Tx, now time.Time) (ForwardResult, error) {
	return service.FollowForwards(ctx, tx, now)
}
