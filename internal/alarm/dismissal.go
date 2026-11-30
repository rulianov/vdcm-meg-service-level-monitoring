package alarm

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A dismissal (table alarm_dismissal) is what an operator's delete of an alarm that is still active leaves behind: the
// ingestion must not raise a new alarm for the same identity on the same device while the condition holds, or the
// delete would be undone at the next poll. It ends when the condition ends (a clear message from the device, or the
// condition missing from MissedPollsToClear complete reads, the rule that clears an alarm).

type dbQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// loadDismissals returns the held identities of a device and origin (below prefix, "" for all) with their miss counter.
func loadDismissals(ctx context.Context, q dbQuerier, vdcmID, origin, prefix string) (map[string]int, error) {
	rows, err := q.Query(ctx, `SELECT identity_key, missed_polls FROM alarm_dismissal
		WHERE vdcm_id = $1::uuid AND origin = $2 AND starts_with(identity_key, $3)`, vdcmID, origin, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	held := map[string]int{}
	for rows.Next() {
		var key string
		var missed int
		if err := rows.Scan(&key, &missed); err != nil {
			return nil, err
		}
		held[key] = missed
	}
	return held, rows.Err()
}

// queueSettle queues the bookkeeping of one complete observation: a held identity that the observation still carries
// resets its counter, one that it does not carry counts a miss and is released at MissedPollsToClear. It returns how
// many identities stay held, so that a caller that skips idle work knows there is still some. held is updated.
func queueSettle(b *pgx.Batch, vdcmID, origin string, held map[string]int, present map[string]bool) int {
	var reset, miss, release []string
	for key, missed := range held {
		switch {
		case present[key]:
			if missed != 0 {
				reset = append(reset, key)
				held[key] = 0
			}
		case missed+1 >= MissedPollsToClear:
			release = append(release, key)
			delete(held, key)
		default:
			miss = append(miss, key)
			held[key] = missed + 1
		}
	}
	if len(reset) > 0 {
		b.Queue(`UPDATE alarm_dismissal SET missed_polls = 0 WHERE vdcm_id = $1::uuid AND origin = $2 AND identity_key = ANY($3)`, vdcmID, origin, reset)
	}
	if len(miss) > 0 {
		b.Queue(`UPDATE alarm_dismissal SET missed_polls = missed_polls + 1 WHERE vdcm_id = $1::uuid AND origin = $2 AND identity_key = ANY($3)`, vdcmID, origin, miss)
	}
	if len(release) > 0 {
		b.Queue(`DELETE FROM alarm_dismissal WHERE vdcm_id = $1::uuid AND origin = $2 AND identity_key = ANY($3)`, vdcmID, origin, release)
	}
	return len(held)
}
