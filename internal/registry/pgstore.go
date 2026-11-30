package registry

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/correlation"
)

// PGStore is the PostgreSQL Store.
type PGStore struct{ pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

const selectCols = `v.id::text, v.name, v.mgmt_host, v.rest_port, v.metrics_svc_port, v.metrics_host_port,
	v.tls_mode, v.tls_fingerprint, v.ha_group_id::text, v.ha_role, coalesce(g.name,''), coalesce(g.type,''), v.tags, v.device_name, v.node_uuid, v.sw_version,
	v.enabled, v.rest_state, v.svc_metrics_state, v.host_metrics_state, v.reachability_since, v.node_active,
	v.health, v.last_discovery_at, v.created_at, v.updated_at,
	v.product, v.node_type,
	coalesce(r.username,''), r.vdcm_id IS NOT NULL, coalesce(p.username,''), p.vdcm_id IS NOT NULL`

const fromJoin = ` FROM vdcm v
	LEFT JOIN ha_group g ON g.id = v.ha_group_id
	LEFT JOIN vdcm_credential r ON r.vdcm_id = v.id AND r.kind='read'
	LEFT JOIN vdcm_credential p ON p.vdcm_id = v.id AND p.kind='privileged'`

func scan(row pgx.Row) (*VDCM, error) {
	var v VDCM
	err := row.Scan(&v.ID, &v.Name, &v.MgmtHost, &v.RESTPort, &v.MetricsSvcPort, &v.MetricsHostPort,
		&v.TLSMode, &v.TLSFingerprint, &v.HAGroupID, &v.HARole, &v.HAGroupName, &v.HAGroupType, &v.Tags, &v.DeviceName, &v.NodeUUID, &v.SWVersion,
		&v.Enabled, &v.RESTState, &v.SvcMetricsState, &v.HostMetricsState, &v.ReachabilitySince, &v.NodeActive,
		&v.Health, &v.LastDiscoveryAt, &v.CreatedAt, &v.UpdatedAt, &v.Product, &v.NodeType, &v.ReadUser, &v.HasReadPass, &v.PrivUser, &v.HasPrivPass)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if v.Tags == nil {
		v.Tags = []string{}
	}
	return &v, err
}

func unique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (s *PGStore) Create(ctx context.Context, v *VDCM, read CredInput, priv *CredInput) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := createTx(ctx, tx, v, read, priv); err != nil {
		return err
	}
	// The row is stored standalone; its place in an HA group comes from the one membership writer, in this transaction.
	if ch, ok := createMembership(v); ok {
		if _, err := correlation.ApplyMembershipTx(ctx, tx, []correlation.MembershipChange{ch}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func createTx(ctx context.Context, tx pgx.Tx, v *VDCM, read CredInput, priv *CredInput) error {
	if v.Tags == nil {
		v.Tags = []string{} // the column is NOT NULL
	}
	if v.Product == "" {
		v.Product = ProductVDCM
	}
	// ha_group_id and ha_role keep their defaults (no group, standalone): the membership writer sets them.
	err := tx.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, metrics_svc_port, metrics_host_port, tls_mode,
		tls_fingerprint, tags, enabled, product)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id::text, created_at`,
		v.Name, v.MgmtHost, v.RESTPort, v.MetricsSvcPort, v.MetricsHostPort, v.TLSMode, v.TLSFingerprint,
		v.Tags, v.Enabled, v.Product).Scan(&v.ID, &v.CreatedAt)
	if unique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	put := func(kind string, c CredInput) error {
		_, err := tx.Exec(ctx, `INSERT INTO vdcm_credential (vdcm_id, kind, username, secret_enc) VALUES ($1::uuid,$2,$3,$4)`,
			v.ID, kind, c.Username, c.SecretEnc)
		return err
	}
	if err := put("read", read); err != nil {
		return err
	}
	if priv != nil {
		if err := put("privileged", *priv); err != nil {
			return err
		}
	}
	return nil
}

func (s *PGStore) Get(ctx context.Context, id string) (*VDCM, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+selectCols+fromJoin+` WHERE v.id::text=$1 AND v.removed_at IS NULL`, id))
}

func (s *PGStore) List(ctx context.Context, f Filter) ([]VDCM, error) {
	q := `SELECT ` + selectCols + fromJoin + ` WHERE ($1 OR v.removed_at IS NULL)
		AND ($2 = '' OR v.health = $2) AND ($3 = '' OR v.ha_group_id::text = $3) AND (coalesce(cardinality($4::text[]), 0) = 0 OR EXISTS (SELECT 1 FROM unnest(v.tags) vt
			WHERE lower(btrim(vt)) = ANY(ARRAY(SELECT lower(btrim(k)) FROM unnest($4::text[]) k))))
		AND ($5 = '' OR CASE WHEN $7::bool THEN v.name ~* $5 OR v.mgmt_host ~* $5 OR v.device_name ~* $5
			ELSE v.name ILIKE '%'||$5||'%' OR v.mgmt_host ILIKE '%'||$5||'%' OR v.device_name ILIKE '%'||$5||'%' END)
		AND ($6 = '' OR v.product = $6)
		ORDER BY lower(coalesce(nullif(v.name,''), v.device_name, v.mgmt_host)), v.mgmt_host`
	rows, err := s.pool.Query(ctx, q, f.IncludeRemoved, f.Health, f.HAGroupID, f.Tags, f.Query, f.Product, f.QueryPattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VDCM{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func (s *PGStore) Update(ctx context.Context, id string, p Patch) (*VDCM, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Membership first: the membership writer takes the group lock before any device row is locked, the order the
	// groups API uses too.
	if ch, ok := p.membership(id); ok {
		if _, err := correlation.ApplyMembershipTx(ctx, tx, []correlation.MembershipChange{ch}); err != nil {
			return nil, membershipErr(err)
		}
	}
	if err := updateTx(ctx, tx, id, p); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// membershipErr: a device that is gone is ErrNotFound; a rule of the membership stays a *correlation.MembershipError.
func membershipErr(err error) error {
	var me *correlation.MembershipError
	if errors.As(err, &me) && len(me.Issues) > 0 && me.Issues[0].Code == correlation.IssueUnknownDevice {
		return ErrNotFound
	}
	return err
}

// updateTx writes everything of a patch except the HA membership (ha_group_id, ha_role), which only
// correlation.ApplyMembershipTx writes.
func updateTx(ctx context.Context, tx pgx.Tx, id string, p Patch) error {
	tag, err := tx.Exec(ctx, `UPDATE vdcm SET
		name = COALESCE($2, name), mgmt_host = COALESCE($3, mgmt_host), rest_port = COALESCE($4, rest_port),
		metrics_svc_port = COALESCE($5, metrics_svc_port), metrics_host_port = COALESCE($6, metrics_host_port),
		tls_mode = COALESCE($7, tls_mode), tls_fingerprint = COALESCE($8, tls_fingerprint),
		tags = COALESCE($9, tags), enabled = COALESCE($10, enabled),
		product = COALESCE($11, product), updated_at = CASE WHEN $12 THEN now() ELSE updated_at END
		WHERE id::text = $1 AND removed_at IS NULL`,
		id, p.Name, p.MgmtHost, p.RESTPort, p.MetricsSvcPort, p.MetricsHostPort, p.TLSMode, p.TLSFingerprint,
		p.Tags, p.Enabled, p.Product, touchesDefinition(p))
	if unique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	upsert := func(kind string, c *CredPatch) error {
		if c == nil {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO vdcm_credential (vdcm_id, kind, username, secret_enc)
			VALUES ($1::uuid, $2, coalesce($3,''), coalesce($4,''))
			ON CONFLICT (vdcm_id, kind) DO UPDATE SET username = COALESCE($3, vdcm_credential.username),
			  secret_enc = COALESCE($4, vdcm_credential.secret_enc), updated_at = now()`,
			id, kind, c.Username, c.SecretEnc)
		return err
	}
	if err := upsert("read", p.Read); err != nil {
		return err
	}
	if err := upsert("privileged", p.Priv); err != nil {
		return err
	}
	if p.RemovePriv {
		if _, err := tx.Exec(ctx, `DELETE FROM vdcm_credential WHERE vdcm_id::text=$1 AND kind='privileged'`, id); err != nil {
			return err
		}
	}
	return nil
}

// touchesDefinition: a patch that only changes the tags, the product label or the HA membership does not change how
// the device is polled, so it must not make the collectors restart the device's loops (updated_at is their cue).
func touchesDefinition(p Patch) bool {
	return p.Name != nil || p.MgmtHost != nil || p.RESTPort != nil || p.MetricsSvcPort != nil || p.MetricsHostPort != nil ||
		p.TLSMode != nil || p.TLSFingerprint != nil ||
		p.Enabled != nil || p.Read != nil || p.Priv != nil || p.RemovePriv
}

// SoftDelete marks the device removed and, in the same transaction, takes it out of its HA group (the membership
// writer: group NULL, role standalone). The group stays, with a vacancy; the history of the device is kept.
func (s *PGStore) SoftDelete(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := correlation.ApplyMembershipTx(ctx, tx, []correlation.MembershipChange{{VDCMID: id, Leave: true}}); err != nil {
		return membershipErr(err)
	}
	tag, err := tx.Exec(ctx, `UPDATE vdcm SET removed_at = now(), enabled = false, updated_at = now()
		WHERE id::text=$1 AND removed_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *PGStore) Credential(ctx context.Context, id, kind string) (*StoredCred, error) {
	var c StoredCred
	err := s.pool.QueryRow(ctx, `SELECT username, secret_enc FROM vdcm_credential WHERE vdcm_id::text=$1 AND kind=$2`, id, kind).
		Scan(&c.Username, &c.SecretEnc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

func (s *PGStore) HAGroupExists(ctx context.Context, id string) (ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ha_group WHERE id::text=$1)`, id).Scan(&ok)
	return
}

// HAState reads the HA groups and the devices in a group or with a declared role.
func (s *PGStore) HAState(ctx context.Context) (correlation.HAState, error) {
	return correlation.LoadHAState(ctx, s.pool)
}

// ApplyBatch runs every operation in one transaction: either all of them are
// stored or none is. A failing operation is reported as *BatchError. The HA
// membership of all rows is applied together, after the rows themselves, so a
// file that swaps two devices between main and backup is judged as a whole.
func (s *PGStore) ApplyBatch(ctx context.Context, ops []BatchOp) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, op := range ops {
		if hasMembership(op) {
			if err := correlation.LockHAGroups(ctx, tx); err != nil {
				return err
			}
			break
		}
	}
	var changes []correlation.MembershipChange
	opOf := map[string]int{} // device id -> operation index
	for i, op := range ops {
		switch {
		case op.Create != nil:
			err = createTx(ctx, tx, op.Create.V, op.Create.Read, op.Create.Priv)
			if err == nil {
				opOf[op.Create.V.ID] = i
				if ch, ok := createMembership(op.Create.V); ok {
					changes = append(changes, ch)
				}
			}
		case op.Update != nil:
			err = updateTx(ctx, tx, op.Update.ID, op.Update.Patch)
			if err == nil {
				opOf[op.Update.ID] = i
				if ch, ok := op.Update.Patch.membership(op.Update.ID); ok {
					changes = append(changes, ch)
				}
			}
		}
		if err != nil {
			return &BatchError{Index: i, Err: err}
		}
	}
	if _, err := correlation.ApplyMembershipTx(ctx, tx, changes); err != nil {
		var me *correlation.MembershipError
		if errors.As(err, &me) && len(me.Issues) > 0 {
			return &BatchError{Index: opOf[me.Issues[0].VDCMID], Err: err}
		}
		return err
	}
	return tx.Commit(ctx)
}

func hasMembership(op BatchOp) bool {
	switch {
	case op.Create != nil:
		_, ok := createMembership(op.Create.V)
		return ok
	case op.Update != nil:
		_, ok := op.Update.Patch.membership(op.Update.ID)
		return ok
	}
	return false
}

// HAGroups lists the HA groups, for matching them by name.
func (s *PGStore) HAGroups(ctx context.Context) ([]HAGroup, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, name, type FROM ha_group ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HAGroup{}
	for rows.Next() {
		var g HAGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.Type); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
