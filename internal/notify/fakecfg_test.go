package notify

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/maintenance"
)

// memConfig is an in-memory Config (and WindowStore and Labeler) for the handler tests.
type memConfig struct {
	mu         sync.Mutex
	seq        int
	channels   map[string]ChannelRecord
	rules      []Rule
	silences   []Silence
	deliveries []DeliveryRow
	attempts   map[string][]Attempt
	windows    []maintenance.Window
	known      map[string]Ref
	clock      func() time.Time
}

func newMemConfig() *memConfig {
	return &memConfig{channels: map[string]ChannelRecord{}, attempts: map[string][]Attempt{}, known: map[string]Ref{}, clock: time.Now}
}

func (m *memConfig) id() string {
	m.seq++
	return "00000000-0000-4000-8000-" + strings.Repeat("0", 12-len(itoa(m.seq))) + itoa(m.seq)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func (m *memConfig) Channels(context.Context) ([]ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ChannelRecord{}
	for _, c := range m.channels {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *memConfig) Channel(_ context.Context, id string) (ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.channels[id]
	if !ok {
		return c, ErrNotFound
	}
	return c, nil
}

func (m *memConfig) nameTaken(name, except string) bool {
	for _, c := range m.channels {
		if c.Name == name && c.ID != except {
			return true
		}
	}
	return false
}

func (m *memConfig) CreateChannel(_ context.Context, c ChannelRecord) (ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nameTaken(c.Name, "") {
		return c, ErrNameTaken
	}
	c.ID, c.CreatedAt, c.UpdatedAt = m.id(), m.clock(), m.clock()
	m.channels[c.ID] = c
	return c, nil
}

func (m *memConfig) UpdateChannel(_ context.Context, c ChannelRecord) (ChannelRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.channels[c.ID]; !ok {
		return c, ErrNotFound
	}
	if m.nameTaken(c.Name, c.ID) {
		return c, ErrNameTaken
	}
	c.UpdatedAt = m.clock()
	m.channels[c.ID] = c
	return c, nil
}

func (m *memConfig) DeleteChannel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.channels[id]; !ok {
		return ErrNotFound
	}
	delete(m.channels, id)
	for i := range m.rules {
		var keep []string
		for _, c := range m.rules[i].ChannelIDs {
			if c != id {
				keep = append(keep, c)
			}
		}
		m.rules[i].ChannelIDs = keep
	}
	return nil
}

func (m *memConfig) Rules(context.Context) ([]Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Rule{}, m.rules...), nil
}

func (m *memConfig) Rule(_ context.Context, id string) (Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rules {
		if r.ID == id {
			return r, nil
		}
	}
	return Rule{}, ErrNotFound
}

func (m *memConfig) CreateRule(_ context.Context, r Rule) (Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID, r.Position = m.id(), len(m.rules)
	m.rules = append(m.rules, r)
	return r, nil
}

func (m *memConfig) UpdateRule(_ context.Context, r Rule) (Rule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rules {
		if m.rules[i].ID == r.ID {
			m.rules[i] = r
			return r, nil
		}
	}
	return r, ErrNotFound
}

func (m *memConfig) DeleteRule(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rules {
		if m.rules[i].ID == id {
			m.rules = append(m.rules[:i], m.rules[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (m *memConfig) ReorderRules(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(ids) != len(m.rules) {
		return errors.New("the order must list every rule exactly once")
	}
	by := map[string]Rule{}
	for _, r := range m.rules {
		by[r.ID] = r
	}
	var out []Rule
	for i, id := range ids {
		r, ok := by[id]
		if !ok {
			return errors.New("unknown rule or listed twice")
		}
		delete(by, id)
		r.Position = i
		out = append(out, r)
	}
	m.rules = out
	return nil
}

func (m *memConfig) Silences(_ context.Context, since time.Time) ([]Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Silence{}
	for _, s := range m.silences {
		if s.End.After(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memConfig) Silence(_ context.Context, id string) (Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.silences {
		if s.ID == id {
			return s, nil
		}
	}
	return Silence{}, ErrNotFound
}

func (m *memConfig) CreateSilence(_ context.Context, s Silence) (Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.ID = m.id()
	m.silences = append(m.silences, s)
	return s, nil
}

func (m *memConfig) UpdateSilence(_ context.Context, s Silence) (Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, old := range m.silences {
		if old.ID == s.ID {
			s.CreatedBy = old.CreatedBy
			m.silences[i] = s
			return s, nil
		}
	}
	return Silence{}, ErrNotFound
}

func (m *memConfig) EndSilence(_ context.Context, id string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.silences {
		if s.ID != id {
			continue
		}
		if s.ActiveAt(now) {
			m.silences[i].End = now
			return true, nil
		}
		m.silences = append(m.silences[:i], m.silences[i+1:]...)
		return false, nil
	}
	return false, ErrNotFound
}

func (m *memConfig) Deliveries(_ context.Context, f DeliveryFilter) (DeliveryPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DeliveryRow
	for _, d := range m.deliveries {
		if f.ChannelID != "" && d.ChannelID != f.ChannelID {
			continue
		}
		if len(f.Statuses) > 0 && !has(f.Statuses, d.Status) {
			continue
		}
		if !f.From.IsZero() && d.CreatedAt.Before(f.From) {
			continue
		}
		out = append(out, d)
	}
	page := DeliveryPage{Total: len(out), Items: []DeliveryRow{}}
	for i := f.Offset; i < len(out) && i < f.Offset+f.Limit; i++ {
		page.Items = append(page.Items, out[i])
	}
	return page, nil
}

func (m *memConfig) DeliveryDetail(_ context.Context, id string) (Delivery, []Attempt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deliveries {
		if d.ID == id {
			return d.Delivery, m.attempts[id], nil
		}
	}
	return Delivery{}, nil, ErrNotFound
}

func (m *memConfig) RecordTest(_ context.Context, d Delivery, a Attempt) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.Attempts = 1
	m.deliveries = append(m.deliveries, DeliveryRow{Delivery: d, ChannelName: m.channels[d.ChannelID].Name})
	m.attempts[d.ID] = append(m.attempts[d.ID], a)
	return nil
}

// WindowStore

func (m *memConfig) List(context.Context) ([]maintenance.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]maintenance.Window{}, m.windows...), nil
}

func (m *memConfig) Get(_ context.Context, id string) (maintenance.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.windows {
		if w.ID == id {
			return w, nil
		}
	}
	return maintenance.Window{}, maintenance.ErrNotFound
}

func (m *memConfig) Create(_ context.Context, w maintenance.Window) (maintenance.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.ID, w.CreatedAt = m.id(), m.clock()
	m.windows = append(m.windows, w)
	return w, nil
}

func (m *memConfig) Update(_ context.Context, w maintenance.Window) (maintenance.Window, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.windows {
		if m.windows[i].ID == w.ID {
			m.windows[i] = w
			return w, nil
		}
	}
	return w, maintenance.ErrNotFound
}

func (m *memConfig) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.windows {
		if m.windows[i].ID == id {
			m.windows = append(m.windows[:i], m.windows[i+1:]...)
			return nil
		}
	}
	return maintenance.ErrNotFound
}

// Labeler

func (m *memConfig) Lookup(_ context.Context, ids []string) (map[string]Ref, error) {
	out := map[string]Ref{}
	for _, id := range ids {
		if r, ok := m.known[id]; ok {
			out[id] = r
		}
	}
	return out, nil
}
