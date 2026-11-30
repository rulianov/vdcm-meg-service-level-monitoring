package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// ErrNotFound is returned for an unknown channel, rule, silence or delivery.
var ErrNotFound = errors.New("not found")

// newID returns a random UUID (version 4).
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// ChannelRecord is a stored channel with its secrets still encrypted.
type ChannelRecord struct {
	ID        string
	Name      string
	Type      string
	Enabled   bool
	Config    ChannelConfig
	SecretEnc string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// RuleAlarm identifies the pair a notification_alarm_state row is about.
type RuleAlarm struct{ RuleID, AlarmID string }

// StateUpdate changes notification_alarm_state.
type StateUpdate struct {
	RuleAlarm
	Announced    bool // only ever set, never cleared
	Repeats      int
	NextRepeatAt *time.Time // nil: no more reminders
}

// SuppressedItem is an item that was muted at once: logged, never queued.
type SuppressedItem struct {
	Item     Item
	Delivery Delivery
}

// Plan is the outcome of evaluating a batch of events, committed in one
// transaction together with the new cursor, so that a crash neither loses nor
// repeats a decision.
type Plan struct {
	Cursor     int64 // 0: leave the cursor
	Items      []Item
	Suppressed []SuppressedItem
	States     []StateUpdate
}

// StoredItem is a pending item read back for grouping.
type StoredItem struct {
	ID int64
	Item
}

// FlushGroup turns pending items into one delivery.
type FlushGroup struct {
	Delivery Delivery
	ItemIDs  []int64
}

// RepeatCandidate is an alarm whose reminder is due.
type RepeatCandidate struct {
	RuleAlarm
	Repeats int
	Alarm   AlarmFacts // current state
	Acked   bool       // an unstale acknowledgement covers the alarm
}

// Finish records the outcome of one send attempt.
type Finish struct {
	Delivery      Delivery
	Attempt       Attempt
	Status        string
	NextAttemptAt time.Time
	LastError     string
}

// Store is what the notifier needs from the database. PGStore implements it;
// the tests use an in-memory one.
type Store interface {
	// Cursor returns the id of the last alarm event evaluated. A notifier that
	// starts for the first time begins at the current end of alarm_event, so
	// installing it does not replay history.
	Cursor(ctx context.Context) (int64, error)
	// EventsAfter returns up to limit alarm events with id > low and at >= since,
	// oldest first, with their alarms.
	EventsAfter(ctx context.Context, low int64, since time.Time, limit int) ([]AlarmEvent, error)
	// Rules returns the enabled rules in order.
	Rules(ctx context.Context) ([]Rule, error)
	// EnabledChannels returns the IDs of the enabled channels.
	EnabledChannels(ctx context.Context) (map[string]bool, error)
	// Suppressors returns the windows and silences that can be in force at t.
	Suppressors(ctx context.Context, t time.Time) (Suppressors, error)
	// Announced says for which pairs a message about the alarm was queued.
	Announced(ctx context.Context, pairs []RuleAlarm) (map[RuleAlarm]bool, error)
	// Commit stores a plan atomically. Items whose dedupe key exists are skipped.
	Commit(ctx context.Context, p Plan) error

	// FlushPending hands the pending items that are ready at now to group, inside
	// one transaction, and stores the deliveries it returns and marks the items.
	FlushPending(ctx context.Context, now time.Time, limit int, group func([]StoredItem) ([]FlushGroup, error)) error
	// RepeatCandidates returns the reminders due at now.
	RepeatCandidates(ctx context.Context, now time.Time, limit int) ([]RepeatCandidate, error)

	// Claim takes up to limit deliveries due at now for sending and leases them
	// until now+lease: a notifier that dies mid-send lets them be sent again.
	Claim(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]Delivery, error)
	// Finish records an attempt and the delivery's new status.
	Finish(ctx context.Context, f Finish) error
	// Channel returns one channel.
	Channel(ctx context.Context, id string) (ChannelRecord, error)
	// Purge removes old items and attempts.
	Purge(ctx context.Context, now time.Time) error
}
