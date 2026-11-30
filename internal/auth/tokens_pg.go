package auth

import "context"

// CreateToken implements Store.
func (s *PGStore) CreateToken(ctx context.Context, t *APIToken, hash, createdBy string) error {
	return s.pool.QueryRow(ctx, `INSERT INTO api_token (name, token_hash, role, created_by, expires_at)
		VALUES ($1,$2,$3,NULLIF($4,'')::uuid,$5) RETURNING id::text, created_at`,
		t.Name, hash, string(t.Role), createdBy, t.ExpiresAt).Scan(&t.ID, &t.CreatedAt)
}

// ListTokens implements Store.
func (s *PGStore) ListTokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT t.id::text, t.name, t.role, t.created_at, t.expires_at, t.last_used, coalesce(u.username,'')
		FROM api_token t LEFT JOIN app_user u ON u.id = t.created_by ORDER BY t.created_at, t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		var role string
		if err := rows.Scan(&t.ID, &t.Name, &role, &t.CreatedAt, &t.ExpiresAt, &t.LastUsed, &t.CreatedBy); err != nil {
			return nil, err
		}
		t.Role = Role(role)
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteToken implements Store.
func (s *PGStore) DeleteToken(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_token WHERE id::text=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
