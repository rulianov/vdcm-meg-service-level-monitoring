package correlation

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/auth"
)

// Dismissed HA suggestions (migration 00032, table ha_suggestion_dismissal).
//
// Sharing sources does not make two devices a pair: an engineer who knows better says "Not a pair" about a
// suggestion. The dismissal is kept per unordered set of devices (a pair in practice): its key is the suggestion id,
// which is the hash of the sorted device ids, so it does not depend on the evidence, on the order of the devices or
// on a restart. A dismissed set is never proposed again, even when its evidence changes, until the engineer restores
// it. The monitor never creates, changes or deletes a dismissal by itself.

// redactNote is the note as it leaves the package: the same scrubbing the audit row gets (a token, a password or a key in a URL or a query), and the
// redaction of the correlation answers (a URL query, a stream key). The stored text is what the engineer typed.
func redactNote(n string) string {
	if m, ok := auth.Redact(map[string]any{"note": n}).(map[string]any); ok {
		if v, ok := m["note"].(string); ok {
			n = v
		}
	}
	return RedactText(n)
}

// MaxDismissNote is the longest note of a dismissal, in characters.
const MaxDismissNote = 500

// ErrNoDismissal: the id is not a dismissed suggestion.
var ErrNoDismissal = errors.New("no such dismissed suggestion")

// DismissedMember is a device of a dismissed suggestion.
type DismissedMember struct {
	VDCMID string `json:"vdcmId"`
	Name   string `json:"name"`
}

// DismissedSuggestion is a suggestion an engineer marked "Not a pair".
type DismissedSuggestion struct {
	ID          string            `json:"id"`
	Members     []DismissedMember `json:"members"`
	Note        string            `json:"note"`
	DismissedBy string            `json:"dismissedBy"`
	DismissedAt time.Time         `json:"dismissedAt"`
}

// Dismiss records that the devices of s are not an HA group. Dismissing again changes the note. by is the user name.
func (s *HAStore) Dismiss(ctx context.Context, sg HASuggestion, by, note string) (DismissedSuggestion, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > MaxDismissNote {
		return DismissedSuggestion{}, ErrInvalid
	}
	ids := make([]string, 0, len(sg.Members))
	members := make([]DismissedMember, 0, len(sg.Members))
	for _, m := range sg.Members {
		ids = append(ids, m.VDCMID)
		members = append(members, DismissedMember{VDCMID: m.VDCMID, Name: m.Name})
	}
	sort.Strings(ids)
	sort.Slice(members, func(i, j int) bool { return members[i].VDCMID < members[j].VDCMID })
	raw, _ := json.Marshal(members)
	var d DismissedSuggestion
	var rawOut []byte
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO ha_suggestion_dismissal (id, vdcm_ids, members, note, dismissed_by) VALUES ($1,$2,$3::jsonb,$4,$5)
		ON CONFLICT (id) DO UPDATE SET note = EXCLUDED.note, dismissed_by = EXCLUDED.dismissed_by, dismissed_at = now()
		RETURNING id, members, note, dismissed_by, dismissed_at`, sg.ID, ids, string(raw), note, by).
		Scan(&d.ID, &rawOut, &d.Note, &d.DismissedBy, &d.DismissedAt)
	if err != nil {
		return DismissedSuggestion{}, err
	}
	_ = json.Unmarshal(rawOut, &d.Members)
	d.Note = redactNote(d.Note)
	return d, nil
}

// Restore forgets a dismissal: the suggestion may be proposed again when the evidence is still there.
func (s *HAStore) Restore(ctx context.Context, id string) (DismissedSuggestion, error) {
	var d DismissedSuggestion
	var raw []byte
	err := s.Pool.QueryRow(ctx, `DELETE FROM ha_suggestion_dismissal WHERE id = $1
		RETURNING id, members, note, dismissed_by, dismissed_at`, id).Scan(&d.ID, &raw, &d.Note, &d.DismissedBy, &d.DismissedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return DismissedSuggestion{}, ErrNoDismissal
	}
	if err != nil {
		return DismissedSuggestion{}, err
	}
	_ = json.Unmarshal(raw, &d.Members)
	d.Note = redactNote(d.Note)
	return d, nil
}

// Dismissed lists the dismissals, newest first. The device names are the current ones where the device still exists
// (the stored snapshot otherwise).
func (s *HAStore) Dismissed(ctx context.Context) ([]DismissedSuggestion, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, members, note, dismissed_by, dismissed_at FROM ha_suggestion_dismissal
		ORDER BY dismissed_at DESC, id`)
	if err != nil {
		return nil, err
	}
	out := []DismissedSuggestion{}
	for rows.Next() {
		var d DismissedSuggestion
		var raw []byte
		if err := rows.Scan(&d.ID, &raw, &d.Note, &d.DismissedBy, &d.DismissedAt); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal(raw, &d.Members)
		d.Note = redactNote(d.Note)
		if d.Members == nil {
			d.Members = []DismissedMember{}
		}
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names := map[string]string{}
	nrows, err := s.Pool.Query(ctx, `SELECT id::text, name FROM vdcm WHERE removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer nrows.Close()
	for nrows.Next() {
		var id, name string
		if err := nrows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	for i := range out {
		for j := range out[i].Members {
			if n, ok := names[out[i].Members[j].VDCMID]; ok {
				out[i].Members[j].Name = n
			}
		}
		sort.Slice(out[i].Members, func(a, b int) bool { return out[i].Members[a].Name < out[i].Members[b].Name })
	}
	return out, nrows.Err()
}

func (s *HAStore) dismissedIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM ha_suggestion_dismissal`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		m[id] = true
	}
	return m, rows.Err()
}
