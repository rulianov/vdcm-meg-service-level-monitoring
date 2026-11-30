package auditcfg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the persistence the audit needs.
type Store interface {
	// Profiles returns every profile, the default first.
	Profiles(ctx context.Context) ([]Profile, error)
	// Profile returns one profile, or the default one when id is empty.
	Profile(ctx context.Context, id string) (*Profile, error)
	// SaveResult replaces the findings and the run row of one vDCM and profile.
	SaveResult(ctx context.Context, vdcmID string, r Result, status RunStatus, trigger string, at time.Time) error
	// SaveError records a failed attempt and keeps the last good findings.
	SaveError(ctx context.Context, vdcmID, profileID, msg, trigger string, at time.Time) error
	// Latest returns the stored result, or ErrNotFound when never audited.
	Latest(ctx context.Context, vdcmID, profileID string) (*Stored, error)
	// LastAttempt returns when the vDCM was last audited (any profile) and how
	// that attempt ended; ok is false when it never was.
	LastAttempt(ctx context.Context, vdcmID string) (at time.Time, status RunStatus, ok bool, err error)
	// Summary lists every registered vDCM with its latest result for a profile.
	Summary(ctx context.Context, profileID string) ([]SummaryRow, error)
}

// SummaryRow is one vDCM in the fleet summary.
type SummaryRow struct {
	VDCMID                  string     `json:"vdcmId"`
	Name                    string     `json:"name"`
	MgmtHost                string     `json:"mgmtHost"`
	Enabled                 bool       `json:"enabled"`
	HasPrivilegedCredential bool       `json:"hasPrivilegedCredential"`
	Status                  RunStatus  `json:"status"`
	Error                   string     `json:"error,omitempty"`
	CheckedAt               *time.Time `json:"checkedAt"`
	AttemptedAt             *time.Time `json:"attemptedAt"`
	Required                int        `json:"required"`
	Compliant               int        `json:"compliant"`
	Drifted                 int        `json:"drifted"`
	Unknown                 int        `json:"unknown"`
}

// PGStore keeps profiles and results in PostgreSQL (alarm_settings_profile,
// alarm_settings_audit, alarm_settings_audit_run).
type PGStore struct{ Pool *pgxpool.Pool }

// NewPGStore returns a store on the pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{Pool: pool} }

const profileCols = `id::text, name, description, is_default, items, options, updated_at`

func scanProfile(row pgx.Row) (*Profile, error) {
	var p Profile
	var items, opts []byte
	if err := row.Scan(&p.ID, &p.Name, &p.Description, &p.IsDefault, &items, &opts, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Items = []Item{}
	if err := json.Unmarshal(items, &p.Items); err != nil {
		return nil, fmt.Errorf("profile %q: items: %w", p.Name, err)
	}
	if err := json.Unmarshal(opts, &p.Options); err != nil {
		return nil, fmt.Errorf("profile %q: options: %w", p.Name, err)
	}
	return &p, nil
}

// Profiles implements Store.
func (s *PGStore) Profiles(ctx context.Context) ([]Profile, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+profileCols+` FROM alarm_settings_profile ORDER BY is_default DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// Profile implements Store.
func (s *PGStore) Profile(ctx context.Context, id string) (*Profile, error) {
	q := `SELECT ` + profileCols + ` FROM alarm_settings_profile WHERE is_default`
	args := []any{}
	if id != "" {
		q = `SELECT ` + profileCols + ` FROM alarm_settings_profile WHERE id::text = $1`
		args = append(args, id)
	}
	p, err := scanProfile(s.Pool.QueryRow(ctx, q, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func jsonOrNull(v any) any {
	if v == nil {
		return nil
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// SaveResult implements Store.
func (s *PGStore) SaveResult(ctx context.Context, vdcmID string, r Result, status RunStatus, trigger string, at time.Time) error {
	facts, _ := json.Marshal(r.Facts)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b := &pgx.Batch{}
	b.Queue(`DELETE FROM alarm_settings_audit WHERE vdcm_id::text=$1 AND profile_id::text=$2`, vdcmID, r.ProfileID)
	for i, f := range r.Findings {
		var actual any
		if f.Actual != nil {
			actual = jsonOrNull(f.Actual)
		}
		exp, _ := json.Marshal(f.Expected)
		b.Queue(`INSERT INTO alarm_settings_audit (vdcm_id, profile_id, scope, alarm_id, alarm_name, compliant, expected, actual,
			checked_at, status, problems, position)
			VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6,$7::jsonb,$8::jsonb,$9,$10,$11,$12) ON CONFLICT DO NOTHING`,
			vdcmID, r.ProfileID, f.Scope, f.AlarmID, f.Name, f.Compliant(), string(exp), actual, at, string(f.Status), f.Problems, i)
	}
	b.Queue(`INSERT INTO alarm_settings_audit_run (vdcm_id, profile_id, status, checked_at, attempted_at, error, trigger,
		required, compliant, drifted, unknown, facts)
		VALUES ($1::uuid,$2::uuid,$3,$4,$4,'',$5,$6,$7,$8,$9,$10::jsonb)
		ON CONFLICT (vdcm_id, profile_id) DO UPDATE SET status=EXCLUDED.status, checked_at=EXCLUDED.checked_at,
		  attempted_at=EXCLUDED.attempted_at, error='', trigger=EXCLUDED.trigger, required=EXCLUDED.required,
		  compliant=EXCLUDED.compliant, drifted=EXCLUDED.drifted, unknown=EXCLUDED.unknown, facts=EXCLUDED.facts`,
		vdcmID, r.ProfileID, string(status), at, trigger, r.Required, r.Compliant, r.Drifted, r.Unknown, string(facts))
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("store audit result: %w", err)
	}
	return tx.Commit(ctx)
}

// SaveError implements Store.
func (s *PGStore) SaveError(ctx context.Context, vdcmID, profileID, msg, trigger string, at time.Time) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO alarm_settings_audit_run (vdcm_id, profile_id, status, attempted_at, error, trigger)
		VALUES ($1::uuid,$2::uuid,'error',$3,$4,$5)
		ON CONFLICT (vdcm_id, profile_id) DO UPDATE SET status='error', attempted_at=EXCLUDED.attempted_at,
		  error=EXCLUDED.error, trigger=EXCLUDED.trigger`, vdcmID, profileID, at, msg, trigger)
	return err
}

// Latest implements Store.
func (s *PGStore) Latest(ctx context.Context, vdcmID, profileID string) (*Stored, error) {
	st := Stored{VDCMID: vdcmID, ProfileID: profileID, Findings: []Finding{}}
	var facts []byte
	var status string
	err := s.Pool.QueryRow(ctx, `SELECT p.name, r.status, r.error, r.checked_at, r.attempted_at, r.trigger,
		r.required, r.compliant, r.drifted, r.unknown, r.facts
		FROM alarm_settings_audit_run r JOIN alarm_settings_profile p ON p.id = r.profile_id
		WHERE r.vdcm_id::text=$1 AND r.profile_id::text=$2`, vdcmID, profileID).
		Scan(&st.ProfileName, &status, &st.Error, &st.CheckedAt, &st.AttemptedAt, &st.Trigger,
			&st.Required, &st.Compliant, &st.Drifted, &st.Unknown, &facts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	st.Status = RunStatus(status)
	if err := json.Unmarshal(facts, &st.Facts); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT scope, alarm_id, alarm_name, status, problems, expected, actual
		FROM alarm_settings_audit WHERE vdcm_id::text=$1 AND profile_id::text=$2 ORDER BY position, scope, alarm_id`, vdcmID, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Finding
		var stt string
		var exp, act []byte
		if err := rows.Scan(&f.Scope, &f.AlarmID, &f.Name, &stt, &f.Problems, &exp, &act); err != nil {
			return nil, err
		}
		f.Status = Status(stt)
		if f.Problems == nil {
			f.Problems = []string{}
		}
		if err := json.Unmarshal(exp, &f.Expected); err != nil {
			return nil, err
		}
		if act != nil {
			f.Actual = &Setting{}
			if err := json.Unmarshal(act, f.Actual); err != nil {
				return nil, err
			}
		}
		f.Remediable = remediableFromStored(f)
		st.Findings = append(st.Findings, f)
	}
	return &st, rows.Err()
}

// remediableFromStored recomputes Finding.Remediable, which is not stored: it
// follows from the status and the expected values.
func remediableFromStored(f Finding) bool {
	switch f.Scope {
	case ScopeThumbnail:
		return f.Status == StatusMismatch
	case ScopeOptions:
		return false
	}
	if f.Actual == nil || f.Actual.Enable == nil || f.Actual.Northbound == nil || f.Expected.Enable == nil || f.Expected.Northbound == nil {
		return false
	}
	return *f.Expected.Enable && *f.Expected.Northbound && (!*f.Actual.Enable || !*f.Actual.Northbound)
}

// LastAttempt implements Store.
func (s *PGStore) LastAttempt(ctx context.Context, vdcmID string) (time.Time, RunStatus, bool, error) {
	var at time.Time
	var status string
	err := s.Pool.QueryRow(ctx, `SELECT attempted_at, status FROM alarm_settings_audit_run WHERE vdcm_id::text=$1
		ORDER BY attempted_at DESC LIMIT 1`, vdcmID).Scan(&at, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, "", false, nil
	}
	return at, RunStatus(status), err == nil, err
}

// Summary implements Store.
func (s *PGStore) Summary(ctx context.Context, profileID string) ([]SummaryRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT v.id::text, v.name, v.device_name, v.mgmt_host, v.enabled,
		EXISTS (SELECT 1 FROM vdcm_credential c WHERE c.vdcm_id = v.id AND c.kind = 'privileged'),
		r.status, r.error, r.checked_at, r.attempted_at,
		coalesce(r.required,0), coalesce(r.compliant,0), coalesce(r.drifted,0), coalesce(r.unknown,0)
		FROM vdcm v LEFT JOIN alarm_settings_audit_run r ON r.vdcm_id = v.id AND r.profile_id::text = $1
		WHERE v.removed_at IS NULL ORDER BY lower(v.name), v.mgmt_host`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SummaryRow{}
	for rows.Next() {
		var r SummaryRow
		var deviceName string
		var status, errMsg *string
		if err := rows.Scan(&r.VDCMID, &r.Name, &deviceName, &r.MgmtHost, &r.Enabled, &r.HasPrivilegedCredential,
			&status, &errMsg, &r.CheckedAt, &r.AttemptedAt, &r.Required, &r.Compliant, &r.Drifted, &r.Unknown); err != nil {
			return nil, err
		}
		if r.Name == "" {
			r.Name = deviceName
		}
		if r.Name == "" {
			r.Name = r.MgmtHost
		}
		r.Status = RunNever
		if status != nil {
			r.Status = RunStatus(*status)
		}
		if errMsg != nil {
			r.Error = *errMsg
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
