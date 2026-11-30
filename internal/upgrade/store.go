package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store persists packages, jobs, backups and the job log (migration 00035).
type Store interface {
	CreatePackage(ctx context.Context, p Package) (Package, error)
	Package(ctx context.Context, id string) (Package, error)
	Packages(ctx context.Context) ([]Package, error)
	SavePackage(ctx context.Context, p Package) error
	DeletePackage(ctx context.Context, id string) error

	CreateJob(ctx context.Context, j Job) (Job, error)
	Job(ctx context.Context, id string) (Job, error)
	Jobs(ctx context.Context, vdcmID string, limit int) ([]Job, error)
	// SaveJob writes the job's own fields (not its targets).
	SaveJob(ctx context.Context, j Job) error
	SaveTarget(ctx context.Context, jobID string, t Target) error
	// TargetRun and SaveTargetRun read and write the fields only the engine needs.
	TargetRun(ctx context.Context, jobID, vdcmID string) (TargetRun, error)
	SaveTargetRun(ctx context.Context, jobID, vdcmID string, r TargetRun) error
	// RequestCancel marks a job for cancellation (the engine stops at the next safe point).
	RequestCancel(ctx context.Context, id string) error
	CancelRequested(ctx context.Context, id string) (bool, error)
	// OpenJobsOf lists the jobs that are not final and include the device.
	OpenJobsOf(ctx context.Context, vdcmID, except string) ([]string, error)
	// Claim takes the lease of the jobs that should run now (running jobs whose lease is free, expired
	// or already ours, and scheduled jobs whose start time has come) and returns their ids.
	Claim(ctx context.Context, owner string, now time.Time, lease time.Duration) ([]string, error)
	Renew(ctx context.Context, id, owner string, until time.Time) (bool, error)
	Release(ctx context.Context, id, owner string) error

	// Mute and SaveMute keep whether the job mutes its devices' alarms and the window it made for it.
	Mute(ctx context.Context, id string) (bool, string, error)
	SaveMute(ctx context.Context, id string, mute bool, windowID string) error

	SaveBackup(ctx context.Context, b Backup, content []byte, keep int) (Backup, error)
	Backup(ctx context.Context, id string) (Backup, []byte, error)
	Backups(ctx context.Context, vdcmID string, limit int) ([]Backup, error)

	AddEvent(ctx context.Context, jobID string, e Event) error
	Events(ctx context.Context, jobID string, limit int) ([]Event, error)
}

// TargetRun is the engine's private state of a target.
type TargetRun struct {
	FollowURL        string
	InstallRequested bool
	UploadAttempts   int
	GateOverride     bool
}

// PGStore is the PostgreSQL Store.
type PGStore struct{ Pool *pgxpool.Pool }

var _ Store = PGStore{}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

const pkgCols = `id::text, file_name, size_bytes, received_bytes, expected_sha256, sha256, version, state, error, created_by, created_at, completed_at,
  coalesce((SELECT array_agg(j.id::text) FROM upgrade_job j WHERE j.package_id = p.id AND j.state NOT IN ('succeeded','failed','cancelled')), '{}')`

func scanPkg(row pgx.Row) (Package, error) {
	var p Package
	err := row.Scan(&p.ID, &p.FileName, &p.Size, &p.Received, &p.ExpectedSHA256, &p.SHA256, &p.Version, &p.State, &p.Error,
		&p.CreatedBy, &p.CreatedAt, &p.CompletedAt, &p.InUse)
	if len(p.InUse) == 0 {
		p.InUse = nil
	}
	return p, notFound(err)
}

// CreatePackage implements Store.
func (s PGStore) CreatePackage(ctx context.Context, p Package) (Package, error) {
	return scanPkg(s.Pool.QueryRow(ctx, `
WITH p AS (INSERT INTO upgrade_package (file_name, size_bytes, expected_sha256, version, created_by)
           VALUES ($1, $2, $3, $4, $5) RETURNING *)
SELECT `+pkgCols+` FROM p`, p.FileName, p.Size, p.ExpectedSHA256, p.Version, p.CreatedBy))
}

// Package implements Store.
func (s PGStore) Package(ctx context.Context, id string) (Package, error) {
	return scanPkg(s.Pool.QueryRow(ctx, `SELECT `+pkgCols+` FROM upgrade_package p WHERE id = $1::uuid`, id))
}

// Packages implements Store.
func (s PGStore) Packages(ctx context.Context) ([]Package, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+pkgCols+` FROM upgrade_package p ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Package{}
	for rows.Next() {
		p, err := scanPkg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SavePackage implements Store.
func (s PGStore) SavePackage(ctx context.Context, p Package) error {
	_, err := s.Pool.Exec(ctx, `
UPDATE upgrade_package SET received_bytes = $2, sha256 = $3, state = $4, error = $5, completed_at = $6 WHERE id = $1::uuid`,
		p.ID, p.Received, p.SHA256, p.State, truncate(p.Error, 500), p.CompletedAt)
	return err
}

// DeletePackage implements Store. A package that a job refers to is not deleted (ErrConflict).
func (s PGStore) DeletePackage(ctx context.Context, id string) error {
	tag, err := s.Pool.Exec(ctx, `
DELETE FROM upgrade_package p WHERE id = $1::uuid
   AND NOT EXISTS (SELECT 1 FROM upgrade_job j WHERE j.package_id = p.id AND j.state NOT IN ('succeeded','failed','cancelled'))`, id)
	if err != nil {
		var fk interface{ SQLState() string }
		if errors.As(err, &fk) && fk.SQLState() == "23503" {
			return ErrConflict
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.Package(ctx, id); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

const jobCols = `id::text, name, package_id::text, options, state, message, reason, created_by, created_at, started_by, start_at, started_at,
  finished_at, coalesce(window_id::text,''), current_wave, preflight`

func scanJob(row pgx.Row) (Job, error) {
	var (
		j        Job
		opts, pf []byte
	)
	err := row.Scan(&j.ID, &j.Name, &j.PackageID, &opts, &j.State, &j.Message, &j.Reason, &j.CreatedBy, &j.CreatedAt, &j.StartedBy,
		&j.StartAt, &j.StartedAt, &j.FinishedAt, &j.WindowID, &j.CurrentWave, &pf)
	if err != nil {
		return j, notFound(err)
	}
	if err := json.Unmarshal(opts, &j.Options); err != nil {
		return j, err
	}
	if len(pf) > 0 {
		j.Preflight = &Preflight{}
		if err := json.Unmarshal(pf, j.Preflight); err != nil {
			return j, err
		}
	}
	return j, nil
}

const targetCols = `vdcm_id::text, wave, name, mgmt_host, ha_group_id, ha_group_name, ha_role, was_active, needs_switchover, phase, state,
  progress, message, version_before, version_after, coalesce(backup_id::text,''), device_package, started_at, finished_at, phase_since`

func scanTarget(row pgx.Row) (Target, error) {
	var t Target
	err := row.Scan(&t.VDCMID, &t.Wave, &t.Name, &t.MgmtHost, &t.HAGroupID, &t.HAGroupName, &t.HARole, &t.WasActive, &t.NeedsSwitchover,
		&t.Phase, &t.State, &t.Progress, &t.Message, &t.VersionBefore, &t.VersionAfter, &t.BackupID, &t.DevicePackage,
		&t.StartedAt, &t.FinishedAt, &t.PhaseSince)
	return t, err
}

func (s PGStore) targets(ctx context.Context, jobID string) ([]Target, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+targetCols+` FROM upgrade_target WHERE job_id = $1::uuid ORDER BY position`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Target{}
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateJob implements Store.
func (s PGStore) CreateJob(ctx context.Context, j Job) (Job, error) {
	opts, err := json.Marshal(j.Options)
	if err != nil {
		return j, err
	}
	pf, err := jsonOrNil(j.Preflight)
	if err != nil {
		return j, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return j, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `
INSERT INTO upgrade_job (name, package_id, options, state, reason, created_by, preflight)
VALUES ($1, $2::uuid, $3, $4, $5, $6, $7) RETURNING id::text, created_at`,
		j.Name, j.PackageID, opts, j.State, j.Reason, j.CreatedBy, pf).Scan(&j.ID, &j.CreatedAt); err != nil {
		return j, err
	}
	for i, t := range j.Targets {
		if _, err := tx.Exec(ctx, `
INSERT INTO upgrade_target (job_id, vdcm_id, position, wave, name, mgmt_host, ha_group_id, ha_group_name, ha_role, was_active,
                            needs_switchover, phase, state, version_before)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			j.ID, t.VDCMID, i, t.Wave, t.Name, t.MgmtHost, t.HAGroupID, t.HAGroupName, t.HARole, t.WasActive, t.NeedsSwitchover,
			t.Phase, t.State, t.VersionBefore); err != nil {
			return j, err
		}
	}
	return j, tx.Commit(ctx)
}

func jsonOrNil(v *Preflight) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// Job implements Store.
func (s PGStore) Job(ctx context.Context, id string) (Job, error) {
	j, err := scanJob(s.Pool.QueryRow(ctx, `SELECT `+jobCols+` FROM upgrade_job WHERE id = $1::uuid`, id))
	if err != nil {
		return j, err
	}
	j.Targets, err = s.targets(ctx, id)
	return j, err
}

// Jobs implements Store: newest first, optionally only those that include a device.
func (s PGStore) Jobs(ctx context.Context, vdcmID string, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Pool.Query(ctx, `
SELECT `+jobCols+` FROM upgrade_job j
 WHERE $1 = '' OR EXISTS (SELECT 1 FROM upgrade_target t WHERE t.job_id = j.id AND t.vdcm_id::text = $1)
 ORDER BY created_at DESC LIMIT $2`, vdcmID, limit)
	if err != nil {
		return nil, err
	}
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Targets, err = s.targets(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []Job{}
	}
	return out, nil
}

// SaveJob implements Store.
func (s PGStore) SaveJob(ctx context.Context, j Job) error {
	pf, err := jsonOrNil(j.Preflight)
	if err != nil {
		return err
	}
	opts, err := json.Marshal(j.Options)
	if err != nil {
		return err
	}
	var win any
	if j.WindowID != "" {
		win = j.WindowID
	}
	_, err = s.Pool.Exec(ctx, `
UPDATE upgrade_job SET name = $2, options = $3, state = $4, message = $5, started_by = $6, start_at = $7, started_at = $8,
       finished_at = $9, window_id = $10::uuid, current_wave = $11, preflight = $12, reason = $13
 WHERE id = $1::uuid`,
		j.ID, j.Name, opts, j.State, truncate(j.Message, 1000), j.StartedBy, j.StartAt, j.StartedAt, j.FinishedAt, win, j.CurrentWave, pf, j.Reason)
	return err
}

// SaveTarget implements Store.
func (s PGStore) SaveTarget(ctx context.Context, jobID string, t Target) error {
	var backup any
	if t.BackupID != "" {
		backup = t.BackupID
	}
	_, err := s.Pool.Exec(ctx, `
UPDATE upgrade_target SET wave = $3, needs_switchover = $4, phase = $5, state = $6, progress = $7, message = $8, version_before = $9,
       version_after = $10, backup_id = $11::uuid, device_package = $12, started_at = $13, finished_at = $14, phase_since = $15, was_active = $16
 WHERE job_id = $1::uuid AND vdcm_id = $2::uuid`,
		jobID, t.VDCMID, t.Wave, t.NeedsSwitchover, t.Phase, t.State, t.Progress, truncate(t.Message, 1000), t.VersionBefore, t.VersionAfter,
		backup, t.DevicePackage, t.StartedAt, t.FinishedAt, t.PhaseSince, t.WasActive)
	return err
}

// TargetRun implements Store.
func (s PGStore) TargetRun(ctx context.Context, jobID, vdcmID string) (TargetRun, error) {
	var r TargetRun
	err := s.Pool.QueryRow(ctx, `
SELECT follow_url, install_requested, upload_attempts, gate_override FROM upgrade_target WHERE job_id = $1::uuid AND vdcm_id = $2::uuid`,
		jobID, vdcmID).Scan(&r.FollowURL, &r.InstallRequested, &r.UploadAttempts, &r.GateOverride)
	return r, notFound(err)
}

// SaveTargetRun implements Store.
func (s PGStore) SaveTargetRun(ctx context.Context, jobID, vdcmID string, r TargetRun) error {
	_, err := s.Pool.Exec(ctx, `
UPDATE upgrade_target SET follow_url = $3, install_requested = $4, upload_attempts = $5, gate_override = $6
 WHERE job_id = $1::uuid AND vdcm_id = $2::uuid`, jobID, vdcmID, r.FollowURL, r.InstallRequested, r.UploadAttempts, r.GateOverride)
	return err
}

// RequestCancel implements Store.
func (s PGStore) RequestCancel(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE upgrade_job SET cancel_requested = true WHERE id = $1::uuid`, id)
	return err
}

// CancelRequested implements Store.
func (s PGStore) CancelRequested(ctx context.Context, id string) (bool, error) {
	var b bool
	err := s.Pool.QueryRow(ctx, `SELECT cancel_requested FROM upgrade_job WHERE id = $1::uuid`, id).Scan(&b)
	return b, notFound(err)
}

// OpenJobsOf implements Store.
func (s PGStore) OpenJobsOf(ctx context.Context, vdcmID, except string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `
SELECT j.id::text FROM upgrade_job j JOIN upgrade_target t ON t.job_id = j.id
 WHERE t.vdcm_id = $1::uuid AND j.state IN ('scheduled','running','paused') AND j.id::text <> $2`, vdcmID, except)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Claim implements Store.
func (s PGStore) Claim(ctx context.Context, owner string, now time.Time, lease time.Duration) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `
UPDATE upgrade_job SET lease_owner = $1, lease_until = $3,
       state = CASE WHEN state = 'scheduled' THEN 'running' ELSE state END
 WHERE id IN (SELECT id FROM upgrade_job
               WHERE (state = 'running' OR (state = 'scheduled' AND start_at <= $2))
                 AND (lease_owner = $1 OR lease_until IS NULL OR lease_until < $2)
               FOR UPDATE SKIP LOCKED)
RETURNING id::text`, owner, now, now.Add(lease))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Renew implements Store.
func (s PGStore) Renew(ctx context.Context, id, owner string, until time.Time) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE upgrade_job SET lease_until = $3 WHERE id = $1::uuid AND lease_owner = $2`, id, owner, until)
	return tag.RowsAffected() == 1, err
}

// Release implements Store.
func (s PGStore) Release(ctx context.Context, id, owner string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE upgrade_job SET lease_owner = '', lease_until = NULL WHERE id = $1::uuid AND lease_owner = $2`, id, owner)
	return err
}

// Mute implements Store.
func (s PGStore) Mute(ctx context.Context, id string) (bool, string, error) {
	var (
		mute bool
		win  string
	)
	err := s.Pool.QueryRow(ctx, `SELECT mute_alarms, coalesce(muted_window_id::text,'') FROM upgrade_job WHERE id = $1::uuid`, id).Scan(&mute, &win)
	return mute, win, notFound(err)
}

// SaveMute implements Store.
func (s PGStore) SaveMute(ctx context.Context, id string, mute bool, windowID string) error {
	var win any
	if windowID != "" {
		win = windowID
	}
	_, err := s.Pool.Exec(ctx, `UPDATE upgrade_job SET mute_alarms = $2, muted_window_id = $3::uuid WHERE id = $1::uuid`, id, mute, win)
	return err
}

// SaveBackup implements Store and keeps the newest keep backups of the device (keep <= 0: all).
func (s PGStore) SaveBackup(ctx context.Context, b Backup, content []byte, keep int) (Backup, error) {
	var job any
	if b.JobID != "" {
		job = b.JobID
	}
	err := s.Pool.QueryRow(ctx, `
INSERT INTO upgrade_backup (vdcm_id, job_id, file_name, size_bytes, sha256, version, content, created_by)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8) RETURNING id::text, created_at`,
		b.VDCMID, job, b.FileName, b.Size, b.SHA256, b.Version, content, b.CreatedBy).Scan(&b.ID, &b.CreatedAt)
	if err != nil {
		return b, err
	}
	if keep > 0 {
		_, err = s.Pool.Exec(ctx, `
DELETE FROM upgrade_backup WHERE vdcm_id = $1::uuid AND id NOT IN (
  SELECT id FROM upgrade_backup WHERE vdcm_id = $1::uuid ORDER BY created_at DESC LIMIT $2)`, b.VDCMID, keep)
	}
	return b, err
}

const backupCols = `id::text, vdcm_id::text, coalesce(job_id::text,''), file_name, size_bytes, sha256, version, created_by, created_at`

func scanBackup(row pgx.Row, extra ...any) (Backup, error) {
	var b Backup
	dst := append([]any{&b.ID, &b.VDCMID, &b.JobID, &b.FileName, &b.Size, &b.SHA256, &b.Version, &b.CreatedBy, &b.CreatedAt}, extra...)
	return b, notFound(row.Scan(dst...))
}

// Backup implements Store.
func (s PGStore) Backup(ctx context.Context, id string) (Backup, []byte, error) {
	var content []byte
	b, err := scanBackup(s.Pool.QueryRow(ctx, `SELECT `+backupCols+`, content FROM upgrade_backup WHERE id = $1::uuid`, id), &content)
	return b, content, err
}

// Backups implements Store.
func (s PGStore) Backups(ctx context.Context, vdcmID string, limit int) ([]Backup, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Pool.Query(ctx, `
SELECT `+backupCols+` FROM upgrade_backup WHERE $1 = '' OR vdcm_id::text = $1 ORDER BY created_at DESC LIMIT $2`, vdcmID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AddEvent implements Store.
func (s PGStore) AddEvent(ctx context.Context, jobID string, e Event) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO upgrade_event (job_id, vdcm_id, at, level, message) VALUES ($1::uuid, $2, $3, $4, $5)`,
		jobID, e.VDCMID, e.At, e.Level, truncate(e.Message, 2000))
	return err
}

// Events implements Store: the newest limit events, oldest first.
func (s PGStore) Events(ctx context.Context, jobID string, limit int) ([]Event, error) {
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	rows, err := s.Pool.Query(ctx, `
SELECT at, vdcm_id, level, message FROM (
  SELECT id, at, vdcm_id, level, message FROM upgrade_event WHERE job_id = $1::uuid ORDER BY id DESC LIMIT $2) e ORDER BY id`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.At, &e.VDCMID, &e.Level, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
