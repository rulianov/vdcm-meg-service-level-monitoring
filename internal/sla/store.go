package sla

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
)

// Subject kinds, as in state_interval.subject_type.
const (
	KindService = "service"
	KindVDCM    = "vdcm"
)

// VDCMRef is a vDCM a service runs on. Tags are the device's own tags (nil when it has none).
type VDCMRef struct {
	ID, Name, HAGroupID string
	Tags                []string
}

// Subject is a service or a vDCM with what reports group and filter by.
type Subject struct {
	ID, Name, Kind string
	ChannelID      string
	Tags           []string
	// VDCMs: for a service the devices on its path, for a vDCM itself.
	VDCMs []VDCMRef
	// Retired: the service was retired (a vDCM that was removed is not loaded).
	Retired bool
}

// HAGroupIDs lists the distinct HA groups of the subject's devices.
func (s Subject) HAGroupIDs() []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s.VDCMs {
		if v.HAGroupID != "" && !seen[v.HAGroupID] {
			seen[v.HAGroupID] = true
			out = append(out, v.HAGroupID)
		}
	}
	return out
}

// Store reads the history tables.
type Store struct{ Pool *pgxpool.Pool }

func vdcmName(prefix string) string {
	return fmt.Sprintf("coalesce(nullif(%[1]s.name,''), nullif(%[1]s.device_name,''), %[1]s.mgmt_host)", prefix)
}

// Subjects loads the services (not retired unless includeRetired) or vDCMs
// (not removed) with their devices and tags.
func (s *Store) Subjects(ctx context.Context, kind string, includeRetired bool) ([]Subject, error) {
	return s.subjects(ctx, kind, includeRetired, "")
}

// Subject loads one service (retired or not) or vDCM; false when it does not exist.
func (s *Store) Subject(ctx context.Context, kind, id string) (Subject, bool, error) {
	if !httpx.IsUUID(id) { // the query compares the uuid column itself; anything else names nothing
		return Subject{}, false, nil
	}
	subs, err := s.subjects(ctx, kind, true, id)
	if err != nil || len(subs) == 0 {
		return Subject{}, false, err
	}
	return subs[0], true, nil
}

// idFilter is the condition on one subject: none when id is empty (all of them), else the uuid column compared
// with parameter $n. The column itself is compared, not its text, so that the primary key serves the lookup.
func idFilter(col string, n int, id string) string {
	if id == "" {
		return "true"
	}
	return fmt.Sprintf("%s = $%d::uuid", col, n)
}

func (s *Store) subjects(ctx context.Context, kind string, includeRetired bool, id string) ([]Subject, error) {
	var out []Subject
	switch kind {
	case KindService:
		q := `SELECT s.id::text, s.name, s.channel_id, s.tags, s.retired_at IS NOT NULL,
			coalesce(jsonb_agg(DISTINCT jsonb_build_object('id', v.id::text, 'name', ` + vdcmName("v") + `, 'ha', coalesce(v.ha_group_id::text,''), 'tags', coalesce(to_jsonb(v.tags), '[]'::jsonb)))
			         FILTER (WHERE v.id IS NOT NULL), '[]'::jsonb)
			FROM service s
			LEFT JOIN service_member m ON m.service_id = s.id
			LEFT JOIN entity e ON e.id = m.entity_id
			LEFT JOIN vdcm v ON v.id = e.vdcm_id
			WHERE ($1 OR s.retired_at IS NULL) AND ` + idFilter("s.id", 2, id) + `
			GROUP BY s.id ORDER BY s.name, s.id`
		args := []any{includeRetired}
		if id != "" {
			args = append(args, id)
		}
		rows, err := s.Pool.Query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var sub Subject
			var refs []struct {
				ID   string   `json:"id"`
				Name string   `json:"name"`
				HA   string   `json:"ha"`
				Tags []string `json:"tags"`
			}
			if err := rows.Scan(&sub.ID, &sub.Name, &sub.ChannelID, &sub.Tags, &sub.Retired, &refs); err != nil {
				return nil, err
			}
			sub.Kind = KindService
			for _, r := range refs {
				sub.VDCMs = append(sub.VDCMs, VDCMRef{ID: r.ID, Name: r.Name, HAGroupID: r.HA, Tags: r.Tags})
			}
			sort.Slice(sub.VDCMs, func(i, j int) bool { return sub.VDCMs[i].Name < sub.VDCMs[j].Name })
			out = append(out, sub)
		}
		return out, rows.Err()
	case KindVDCM:
		var args []any
		if id != "" {
			args = append(args, id)
		}
		rows, err := s.Pool.Query(ctx, `SELECT v.id::text, `+vdcmName("v")+`, v.tags, coalesce(v.ha_group_id::text,'')
			FROM vdcm v WHERE v.removed_at IS NULL AND `+idFilter("v.id", 1, id)+` ORDER BY 2, v.id`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var sub Subject
			var ha string
			if err := rows.Scan(&sub.ID, &sub.Name, &sub.Tags, &ha); err != nil {
				return nil, err
			}
			sub.Kind = KindVDCM
			sub.VDCMs = []VDCMRef{{ID: sub.ID, Name: sub.Name, HAGroupID: ha, Tags: sub.Tags}}
			out = append(out, sub)
		}
		return out, rows.Err()
	}
	return nil, fmt.Errorf("unknown subject kind %q", kind)
}

// HAGroupNames maps HA group IDs to names.
func (s *Store) HAGroupNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name FROM ha_group`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// Origin is the start of the first coverage: availability is only known from
// then on. The bool is false when the monitor has not yet recorded any.
func (s *Store) Origin(ctx context.Context) (time.Time, bool, error) {
	var t *time.Time
	if err := s.Pool.QueryRow(ctx, `SELECT min(from_at) FROM sla_coverage`).Scan(&t); err != nil {
		return time.Time{}, false, err
	}
	if t == nil {
		return time.Time{}, false, nil
	}
	return t.UTC(), true, nil
}

// Coverage returns the coverage spans that overlap w.
func (s *Store) Coverage(ctx context.Context, w Span) ([]Span, error) {
	rows, err := s.Pool.Query(ctx, `SELECT from_at, to_at FROM sla_coverage WHERE to_at > $1 AND from_at < $2 ORDER BY from_at`, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Span
	for rows.Next() {
		var sp Span
		if err := rows.Scan(&sp.From, &sp.To); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// States returns the recorded states of the subjects that overlap w.
func (s *Store) States(ctx context.Context, kind string, ids []string, w Span) (map[string][]StateSpan, error) {
	out := map[string][]StateSpan{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT subject_id::text, state, from_at, to_at FROM state_interval
		WHERE subject_type=$1 AND subject_id = ANY($2::uuid[]) AND from_at < $4 AND (to_at IS NULL OR to_at > $3)
		ORDER BY subject_id, from_at`, kind, ids, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var st StateSpan
		var to *time.Time
		if err := rows.Scan(&id, &st.State, &st.From, &to); err != nil {
			return nil, err
		}
		if to != nil {
			st.To = *to
		}
		out[id] = append(out[id], st)
	}
	return out, rows.Err()
}

// FirstRecorded returns when the first state of each subject was recorded.
func (s *Store) FirstRecorded(ctx context.Context, kind string, ids []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT subject_id::text, min(from_at) FROM state_interval
		WHERE subject_type=$1 AND subject_id = ANY($2::uuid[]) GROUP BY 1`, kind, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t time.Time
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}
