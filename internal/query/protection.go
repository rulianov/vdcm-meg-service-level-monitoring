package query

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/service"
)

// protectionNotes says, per service id, why a protected service is not plainly OK: which hop is on its
// backup leg or takes its backup input. Such a service is WARNING without any alarm (the health rule in
// internal/service/health.go), and without these words the operator finds an empty issue list.
func protectionNotes(ctx context.Context, pool *pgxpool.Pool, ids []string, mode string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := pool.Query(ctx, `SELECT DISTINCT ON (service_id) service_id::text, graph FROM service_path
		WHERE service_id = ANY($1::uuid[]) ORDER BY service_id, version DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = notesOfGraph(raw, mode)
	}
	return out, rows.Err()
}

// notesOfGraph reads the notes from one stored path graph. They are the reasons path.ProtectionReasons
// finds under the mode, which is the rule of the protected flag, so a service that is not protected has none.
func notesOfGraph(raw []byte, mode string) []string {
	var g path.Graph
	if json.Unmarshal(raw, &g) != nil {
		return nil
	}
	notes := []string{}
	for _, r := range path.ProtectionReasons(g, mode) {
		h := g.Stages[r.Stage].Hops[r.Hop]
		switch r.Kind {
		case path.ReasonBackupLeg:
			notes = append(notes, fmt.Sprintf("%s is the backup leg and it is active", h.VDCM.Name))
		case path.ReasonBackupInput:
			notes = append(notes, fmt.Sprintf("%s takes its backup input %s", h.VDCM.Name, h.Inputs[r.Input].Entity.Label))
		}
	}
	return notes
}

// withNotes fills Notes of the protected services in the list that no alarm explains.
func (h *Handlers) withNotes(ctx context.Context, items []serviceSummary) {
	var ids []string
	for _, s := range items {
		if s.Protected {
			ids = append(ids, s.ID)
		}
	}
	notes, err := protectionNotes(ctx, h.Pool, ids, h.Protection.Mode(ctx))
	if err != nil {
		return // the list is still right without the explanation
	}
	// A main service whose backup service is on air says so (docs/PROPOSAL_BACKUP_SERVICE.md section 4). A failure
	// here leaves the other notes as they are.
	backup, err := service.BackupNotes(ctx, h.Pool, ids)
	if err != nil {
		backup = nil
	}
	for i := range items {
		n := append(append([]string(nil), notes[items[i].ID]...), backup[items[i].ID]...)
		if len(n) > 0 {
			items[i].Notes = n
		}
	}
}
