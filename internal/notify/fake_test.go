package notify

import (
	"context"
	"sort"
	"sync"
	"time"
)

// memStore is an in-memory Store with the same semantics as PGStore.
type memStore struct {
	mu         sync.Mutex
	cursor     int64
	events     []AlarmEvent
	rules      []Rule
	channels   map[string]ChannelRecord
	supp       Suppressors
	items      []*memItem
	keys       map[string]bool
	deliveries []*Delivery
	attempts   []Attempt
	states     map[RuleAlarm]*memState
	acked      map[string]bool
	alarms     map[string]AlarmFacts // current state of alarms, for repeats
	commitErr  error
}

type memItem struct {
	StoredItem
	grouped bool
}

type memState struct {
	announced bool
	repeats   int
	next      *time.Time
}

func newMemStore() *memStore {
	return &memStore{channels: map[string]ChannelRecord{}, keys: map[string]bool{}, states: map[RuleAlarm]*memState{},
		acked: map[string]bool{}, alarms: map[string]AlarmFacts{}}
}

func (m *memStore) Cursor(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursor, nil
}

func (m *memStore) EventsAfter(_ context.Context, low int64, since time.Time, limit int) ([]AlarmEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AlarmEvent
	for _, e := range m.events {
		if e.ID > low && !e.At.Before(since) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) Rules(context.Context) ([]Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Rule
	for _, r := range m.rules {
		if r.Enabled {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) EnabledChannels(context.Context) (map[string]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for id, c := range m.channels {
		if c.Enabled {
			out[id] = true
		}
	}
	return out, nil
}

func (m *memStore) Suppressors(context.Context, time.Time) (Suppressors, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.supp, nil
}

func (m *memStore) Announced(_ context.Context, pairs []RuleAlarm) (map[RuleAlarm]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[RuleAlarm]bool{}
	for _, p := range pairs {
		if s := m.states[p]; s != nil && s.announced {
			out[p] = true
		}
	}
	return out, nil
}

func (m *memStore) Commit(_ context.Context, p Plan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.commitErr != nil {
		return m.commitErr
	}
	for _, it := range p.Items {
		m.addItem(it, false, nil)
	}
	for _, s := range p.Suppressed {
		if m.addItem(s.Item, true, &s.Delivery) {
			d := s.Delivery
			m.deliveries = append(m.deliveries, &d)
		}
	}
	for _, u := range p.States {
		st := m.states[u.RuleAlarm]
		if st == nil {
			st = &memState{}
			m.states[u.RuleAlarm] = st
		}
		st.announced = st.announced || u.Announced
		st.repeats, st.next = u.Repeats, u.NextRepeatAt
	}
	if p.Cursor > m.cursor {
		m.cursor = p.Cursor
	}
	return nil
}

func (m *memStore) addItem(it Item, grouped bool, _ *Delivery) bool {
	if m.keys[it.DedupeKey] {
		return false
	}
	m.keys[it.DedupeKey] = true
	m.items = append(m.items, &memItem{StoredItem: StoredItem{ID: int64(len(m.items) + 1), Item: it}, grouped: grouped})
	return true
}

func (m *memStore) FlushPending(_ context.Context, now time.Time, limit int, group func([]StoredItem) ([]FlushGroup, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ready := map[bucket]bool{}
	for _, it := range m.items {
		if !it.grouped && !it.ReadyAt.After(now) {
			ready[bucket{it.RuleID, it.ChannelID, it.Event}] = true
		}
	}
	var batch []StoredItem
	for _, it := range m.items {
		if !it.grouped && ready[bucket{it.RuleID, it.ChannelID, it.Event}] {
			batch = append(batch, it.StoredItem)
		}
	}
	if len(batch) == 0 {
		return nil
	}
	groups, err := group(batch)
	if err != nil {
		return err
	}
	for _, g := range groups {
		d := g.Delivery
		m.deliveries = append(m.deliveries, &d)
		for _, id := range g.ItemIDs {
			m.items[id-1].grouped = true
		}
	}
	return nil
}

func (m *memStore) RepeatCandidates(_ context.Context, now time.Time, limit int) ([]RepeatCandidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RepeatCandidate
	for k, s := range m.states {
		if s.next != nil && !s.next.After(now) {
			out = append(out, RepeatCandidate{RuleAlarm: k, Repeats: s.repeats, Alarm: m.alarms[k.AlarmID], Acked: m.acked[k.AlarmID]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AlarmID+out[i].RuleID < out[j].AlarmID+out[j].RuleID })
	return out, nil
}

func (m *memStore) Claim(_ context.Context, now time.Time, limit int, lease time.Duration) ([]Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Delivery
	for _, d := range m.deliveries {
		due := (d.Status == StatusQueued || d.Status == StatusFailed || d.Status == StatusSending) && !d.NextAttemptAt.After(now)
		if due && len(out) < limit {
			d.Status, d.NextAttemptAt = StatusSending, now.Add(lease)
			out = append(out, *d)
		}
	}
	return out, nil
}

func (m *memStore) Finish(_ context.Context, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deliveries {
		if d.ID != f.Delivery.ID {
			continue
		}
		d.Status = f.Status
		if !f.NextAttemptAt.IsZero() {
			d.NextAttemptAt = f.NextAttemptAt
		}
		d.LastError = f.LastError
		if !f.Attempt.At.IsZero() {
			d.Attempts++
			m.attempts = append(m.attempts, f.Attempt)
		}
		if f.Status == StatusSent {
			t := f.Attempt.At
			d.SentAt = &t
			d.LastError = ""
		}
	}
	return nil
}

func (m *memStore) Channel(_ context.Context, id string) (ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.channels[id]
	if !ok {
		return c, ErrNotFound
	}
	return c, nil
}

func (m *memStore) Purge(context.Context, time.Time) error { return nil }

// helpers for tests

func (m *memStore) deliveriesWhere(status string) []Delivery {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Delivery
	for _, d := range m.deliveries {
		if status == "" || d.Status == status {
			out = append(out, *d)
		}
	}
	return out
}

// recSender records what it is asked to send; fail makes it return an error.
type recSender struct {
	mu   sync.Mutex
	msgs []Message
	fail func(n int) error
	n    int
}

func (r *recSender) Send(_ context.Context, m Message) (SendInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	if r.fail != nil {
		if err := r.fail(r.n); err != nil {
			return SendInfo{}, err
		}
	}
	r.msgs = append(r.msgs, m)
	return SendInfo{HTTPStatus: 200}, nil
}

func (r *recSender) sent() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Message(nil), r.msgs...)
}
