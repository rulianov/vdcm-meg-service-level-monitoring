package live

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Bridge carries outbox events into a Hub. Every api replica runs one: it
// LISTENs for the feed's NOTIFY and also polls once a second, as the
// architecture's outbox rules say (docs/ARCHITECTURE.md §10.2), so a lost
// notification or a dropped LISTEN connection delays events by one second at
// most.
type Bridge struct {
	Pool     *pgxpool.Pool
	Hub      *Hub
	Log      *slog.Logger
	Interval time.Duration // fallback poll (default 1 s)

	cursor int64 // newest outbox seq read, including rows that were not ours
}

func (b *Bridge) interval() time.Duration {
	if b.Interval > 0 {
		return b.Interval
	}
	return time.Second
}

// Run loads the recent outbox into the hub and then follows it until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := b.Load(ctx); err != nil {
			if b.Log != nil && ctx.Err() == nil {
				b.Log.Warn("live bridge: loading the outbox", "error", err.Error())
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		break
	}
	wake := make(chan struct{}, 1)
	go b.listen(ctx, wake)
	tick := time.NewTicker(b.interval())
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-tick.C:
		}
		if err := b.Poll(ctx); err != nil && ctx.Err() == nil && b.Log != nil {
			b.Log.Warn("live bridge: reading the outbox", "error", err.Error())
		}
	}
}

// Load seeds the hub with the events of the last retention period. The resume
// floor is just before the oldest of them; with none it is the newest seq ever
// issued, so a client that was connected before this process started can only
// resume from there on.
func (b *Bridge) Load(ctx context.Context) error {
	// SHARE mode waits for an append that is in flight and holds new ones back for the few milliseconds
	// this takes. Without it the sequence can already count an event that is not committed yet: it would be
	// taken as the floor and its event lost (found by the replica integration test).
	tx, err := b.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE outbox IN SHARE MODE`); err != nil {
		return err
	}
	var seqLast int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(pg_sequence_last_value(pg_get_serial_sequence('outbox', 'seq')::regclass), 0)`).Scan(&seqLast); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT seq, payload, created_at FROM outbox
		WHERE created_at > now() - make_interval(secs => $1) ORDER BY seq`, b.Hub.cfg.Retention.Seconds())
	if err != nil {
		return err
	}
	evs, newest, _, err := scanEvents(rows)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	floor := seqLast
	if len(evs) > 0 {
		floor = evs[0].Seq - 1
	}
	b.Hub.Load(evs, floor)
	b.cursor = max(newest, floor)
	return nil
}

// Poll reads what the outbox has after the hub's newest seq.
func (b *Bridge) Poll(ctx context.Context) error {
	for {
		rows, err := b.Pool.Query(ctx, `SELECT seq, payload, created_at FROM outbox WHERE seq > $1 ORDER BY seq LIMIT 1000`, b.cursor)
		if err != nil {
			return err
		}
		evs, newest, n, err := scanEvents(rows)
		if err != nil {
			return err
		}
		for _, e := range evs {
			b.Hub.Ingest(*e)
		}
		b.cursor = max(b.cursor, newest)
		if n < 1000 {
			return nil
		}
	}
}

// scanEvents decodes outbox rows and returns the newest seq it saw. A row
// that is not one of ours is skipped but still counts for that seq.
func scanEvents(rows pgx.Rows) (events []*Event, newest int64, n int, err error) {
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		n++
		var seq int64
		var payload []byte
		var at time.Time
		if err := rows.Scan(&seq, &payload, &at); err != nil {
			return nil, 0, 0, err
		}
		newest = max(newest, seq)
		e := &Event{}
		if json.Unmarshal(payload, e) != nil || e.Type == "" {
			continue
		}
		e.Seq = seq
		if e.At.IsZero() {
			e.At = at
		}
		out = append(out, e)
	}
	return out, newest, n, rows.Err()
}

// listen keeps a LISTEN connection and pokes wake on every notification. It
// reconnects with a pause; the poll in Run covers the gaps.
func (b *Bridge) listen(ctx context.Context, wake chan<- struct{}) {
	poke := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	for ctx.Err() == nil {
		err := b.listenOnce(ctx, poke)
		if err != nil && ctx.Err() == nil && b.Log != nil {
			b.Log.Warn("live bridge: LISTEN connection lost, polling meanwhile", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (b *Bridge) listenOnce(ctx context.Context, poke func()) error {
	conn, err := pgx.ConnectConfig(ctx, b.Pool.Config().ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()
	if _, err := conn.Exec(ctx, `LISTEN `+notifyChannel); err != nil {
		return err
	}
	poke() // anything appended while we were not listening
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		poke()
	}
}
