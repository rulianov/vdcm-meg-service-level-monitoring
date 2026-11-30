package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A backup service is a service that is the TS backup of another one: the xCoder of the main service takes its
// backup input from a stream that belongs to a different service (a different programme, on purpose).
// docs/PROPOSAL_BACKUP_SERVICE.md.
//
// The relation is derived and never stored: for each ts_backup edge (main source M to backup source B, one device),
// X is the live service that holds M (role not receiver) and Y the live service that holds B as receiver. When the
// backup carries the same programme as the main, B joins X itself (step 4a of the correlation), X equals Y, and
// there is no relation. The correlation, the engines and servicegroup do not know about it.

// BackupRelation says that Backup is the backup service of Main.
type BackupRelation struct {
	MainID   string // the service that is protected
	BackupID string // the service the backup input belongs to
	// MainEntity is the main source (M), BackupEntity the backup source (B) of the ts_backup edge.
	MainEntity   string
	BackupEntity string
	VDCMID       string // the device that has both inputs
	// Index is the 1-based backup index of the edge (N:1 backups are ordered by it).
	Index int
	// Active is the edge's flag: the backup TS is the one the device takes (activeBackupTS == index).
	Active bool
	// Kind is the relation kind: RelKindTSBackup, RelKindSvcAlternate or RelKindOutAlternate; "" means ts_backup.
	Kind string
	// GroupID is the redundancy group behind the relation ("" for legacy rows with no group).
	GroupID string
	// LegRole is the role of the backup leg in its group: "backup", "alternate" or "merged"; "" means "backup". A
	// switched alternate is program switching, not protection: BackupNotes leaves it out and the service detail shows
	// an INFO line from the path state instead.
	LegRole string
}

// Relation kinds (redgroup.Level.RelationKind plus RelKindSvcBackup). BackupRelationSQL returns the level text of the
// group as the kind (svc_alternate, out_alternate), except that a leg of role backup in a svc_alternate group is
// RelKindSvcBackup, a backup service of a processing service (docs/REDUNDANCY_DESIGN.md section 3, TEST_PLAN RED-C01);
// the role of the leg, "backup", "alternate" or "merged", is always in LegRole. (docs/REDUNDANCY_REBUILD.md A.7 says
// "g.level"; the design, the brief and the test plan name svc_backup, so the SQL emits it: one CASE to remove.)
const (
	RelKindTSBackup     = "ts_backup"
	RelKindSvcAlternate = "svc_alternate"
	RelKindSvcBackup    = "svc_backup"
	RelKindOutAlternate = "out_alternate"
)

// BackupRelationSQL is the shared derivation, one row per (main, backup, backup input). Columns, in order: main_id,
// backup_id, main_entity, backup_entity, vdcm_id, idx, active, kind, group_id, leg_role. The first seven are the
// legacy ones; the last three are the relation kind, the redundancy group behind it ("" when the device has none
// stored) and the role of the backup leg. It has two branches:
//
//   - the legacy one, from the ts_backup edges: X is the live service that holds the main source M with a role other
//     than receiver and leg, Y the live service that holds the backup source B as receiver. It is the derivation
//     the model "legacy" has always had (its role filter only also leaves out leg, which only the groups model writes).
//   - the group one, from redundancy_group (written by discovery whatever the model): for a leg of role backup,
//     alternate or merged of a svc_alternate or out_alternate group (a virtual leg has no entity and is not a row),
//     X is the live service that holds the group's owner as a carry member (not receiver, not leg) and Y the live
//     service that holds the leg's source (the leg itself when it is not an input service) as anything but a leg.
//     The last NOT EXISTS keeps the legacy model clean: there service X holds the standby source itself as a carry
//     member (the union of alternates), so no relation appears; in the groups model it holds it as a leg and the
//     programme of the standby is another service, a receiver of which holds the source. A merged leg always
//     carries, so its active is true.
//
// The SQL has no placeholders, so it can be used as a subquery by the health, history and notification queries;
// LoadBackupRelations adds a filter.
const BackupRelationSQL = `
SELECT DISTINCT main_id, backup_id, main_entity, backup_entity, vdcm_id, idx, active, kind, group_id, leg_role FROM (
  SELECT mx.service_id::text AS main_id, my.service_id::text AS backup_id,
         ed.from_entity::text AS main_entity, ed.to_entity::text AS backup_entity, eb.vdcm_id::text AS vdcm_id,
         COALESCE((ed.attrs->>'index')::int, 1) AS idx, COALESCE(ed.active, false) AS active,
         'ts_backup'::text AS kind,
         COALESCE((SELECT g.id FROM redundancy_group g WHERE g.owner_entity = ed.from_entity AND g.level = 'input_ts'), '')::text AS group_id,
         'backup'::text AS leg_role
    FROM entity_edge ed
    JOIN entity eb ON eb.id = ed.to_entity AND eb.removed_at IS NULL
    JOIN service_member mx ON mx.entity_id = ed.from_entity AND mx.role NOT IN ('receiver','leg')
    JOIN service_member my ON my.entity_id = ed.to_entity AND my.role = 'receiver'
    JOIN service sx ON sx.id = mx.service_id AND sx.retired_at IS NULL
    JOIN service sy ON sy.id = my.service_id AND sy.retired_at IS NULL
   WHERE ed.kind = 'ts_backup' AND mx.service_id <> my.service_id
  UNION ALL
  SELECT mx.service_id::text, my.service_id::text, g.owner_entity::text,
         COALESCE(src.from_entity, l.entity_id)::text, g.vdcm_id::text,
         GREATEST(l.idx, 1), CASE WHEN l.role = 'merged' THEN true ELSE COALESCE(l.active, false) END,
         CASE WHEN g.level = 'svc_alternate' AND l.role = 'backup' THEN 'svc_backup' ELSE g.level END::text,
         g.id::text, l.role::text
    FROM redundancy_group g
    JOIN redundancy_leg l ON l.group_id = g.id AND l.role <> 'main' AND l.sub = ''
    JOIN entity el ON el.id = l.entity_id AND el.removed_at IS NULL
    LEFT JOIN entity_edge src ON src.to_entity = l.entity_id AND src.kind = 'contains'
                             AND EXISTS (SELECT 1 FROM entity s WHERE s.id = src.from_entity AND s.kind = 'source')
    JOIN service_member mx ON mx.entity_id = g.owner_entity AND mx.role NOT IN ('receiver','leg')
    JOIN service_member my ON my.entity_id = COALESCE(src.from_entity, l.entity_id) AND my.role <> 'leg'
    JOIN service sx ON sx.id = mx.service_id AND sx.retired_at IS NULL
    JOIN service sy ON sy.id = my.service_id AND sy.retired_at IS NULL
   WHERE g.level IN ('svc_alternate','out_alternate') AND mx.service_id <> my.service_id
     AND NOT EXISTS (SELECT 1 FROM service_member x2 WHERE x2.service_id = mx.service_id
                      AND x2.entity_id = COALESCE(src.from_entity, l.entity_id) AND x2.role <> 'leg')
) r`

// Queryer is the part of a pool or transaction the loaders use.
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadBackupRelations returns the relations in which any of the services is the main or the backup; with no ids it
// returns all of them. The result is ordered by main, index and backup so that it is stable.
func LoadBackupRelations(ctx context.Context, q Queryer, serviceIDs ...string) ([]BackupRelation, error) {
	sql := `SELECT main_id, backup_id, main_entity, backup_entity, vdcm_id, idx, active, kind, group_id, leg_role FROM (` + BackupRelationSQL + `) r`
	var args []any
	if len(serviceIDs) > 0 {
		sql += ` WHERE main_id = ANY($1::text[]) OR backup_id = ANY($1::text[])`
		args = append(args, serviceIDs)
	}
	sql += ` ORDER BY main_id, idx, backup_id, backup_entity, kind, group_id`
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("service: backup relations: %w", err)
	}
	defer rows.Close()
	var out []BackupRelation
	for rows.Next() {
		var r BackupRelation
		if err := rows.Scan(&r.MainID, &r.BackupID, &r.MainEntity, &r.BackupEntity, &r.VDCMID, &r.Index, &r.Active, &r.Kind, &r.GroupID, &r.LegRole); err != nil {
			return nil, fmt.Errorf("service: backup relations: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DerivedImpactSQL lists the alarm_impact rows that exist only because a service is on air with its backup service:
// the incident engine writes an impact 'service' for the protected service on every alarm of the active backup
// chain, although the alarm is not bound to a member of it. Two kinds of alarm: one on an entity that is not a
// service_member of the service, and one on a device itself (entity_id NULL: the device cannot be reached) when the
// service has no member on that device; the device is one of the chain (docs/PROPOSAL_BACKUP_SERVICE.md section 5).
// Columns: alarm_id, entity_id (NULL for an alarm on a device), service_id (all text), then alarm_uuid and
// service_uuid, the same two ids as native uuid. It has no placeholders. The health, the cause of a state interval,
// the notification rules and the alarm lists of a service read it next to service_member, so they all see the same
// set. A reader that needs the entity must expect NULL; the others use the ids only.
//
// A reader that filters or joins on an id must use alarm_uuid and service_uuid: they are the columns of alarm_impact
// as they are, so the planner reaches the rows through the primary key (alarm_id, service_id) and alarm_impact_service_idx.
// Comparing the text columns with another column's id::text (or a uuid column with them after a ::uuid cast) hides
// the key from the planner and reads every row of alarm_impact (audit P-1). The text columns are for readers that
// only print or collect the ids. Both forms always hold the same values (uuid::text is the canonical lower-case form).
const DerivedImpactSQL = `
SELECT ai.alarm_id::text AS alarm_id, a.entity_id::text AS entity_id, ai.service_id::text AS service_id,
       ai.alarm_id AS alarm_uuid, ai.service_id AS service_uuid
  FROM alarm_impact ai
  JOIN alarm a ON a.id = ai.alarm_id
 WHERE ai.impact = 'service'
   AND ((a.entity_id IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
     OR (a.entity_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
                          WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))`

// DerivedImpactOver is DerivedImpactSQL reading its alarms from the relation alarms and its impact rows from the
// relation impacts instead of the tables alarm and alarm_impact: a reader that has already narrowed both to the alarms
// it cares about (a CTE of the live alarms and their impact rows) gets the same rows for those alarms, without the
// planner having to find its way back to them through the whole tables. The relations must have the columns the
// definition reads: alarm id, entity_id and vdcm_id; alarm_id, service_id and impact.
func DerivedImpactOver(alarms, impacts string) string {
	s := strings.Replace(DerivedImpactSQL, "FROM alarm_impact ai", "FROM "+impacts+" ai", 1)
	return strings.Replace(s, "JOIN alarm a ON", "JOIN "+alarms+" a ON", 1)
}

// BackupActiveNote is the protection note of a main service whose backup service is on air: the backup carries a
// different programme, so the operator who sees the main WARNING understands why (device is the one that takes the
// backup input). It is the note of a ts_backup relation.
func BackupActiveNote(backupName, device string) string {
	return BackupActiveNoteKind(RelKindTSBackup, backupName, device)
}

// BackupActiveNoteKind is the protection note for a relation of the given kind (docs/REDUNDANCY_REBUILD.md A.7): the
// ts_backup text for "" and ts_backup, "Running on an alternate programme: on air with %s (%s)" for svc_alternate,
// svc_backup and out_alternate.
func BackupActiveNoteKind(kind, backupName, device string) string {
	switch kind {
	case RelKindSvcAlternate, RelKindSvcBackup, RelKindOutAlternate:
		return fmt.Sprintf("Running on an alternate programme: on air with %s (%s)", backupName, device)
	}
	return fmt.Sprintf("Carrying a different programme: on air with %s (%s)", backupName, device)
}

// BackupNotes returns, by main service id, the notes for the services in mainIDs whose backup relation is active
// (the edge flag, or the leg's active flag of the group; the engine also asks that the main's path carries the input,
// which every service that gets protection notes does, being protected): one note per backup service, in backup-index
// order, the text by the relation kind (BackupActiveNoteKind). Only a leg of role backup or merged is noted: it
// explains a WARNING. A switched alternate is program switching, not protection; the service detail shows an INFO
// line from the path state instead. A service with no active relation has no entry. A backup that has an issue while
// on standby is deliberately not noted: it never touches the health of the main, so there is nothing to explain.
func BackupNotes(ctx context.Context, q Queryer, mainIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(mainIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT r.main_id, r.kind, sy.name, v.name FROM (`+BackupRelationSQL+`) r
		JOIN service sy ON sy.id::text = r.backup_id JOIN vdcm v ON v.id::text = r.vdcm_id
		WHERE r.main_id = ANY($1::text[]) AND r.active AND r.leg_role IN ('backup','merged') ORDER BY r.main_id, r.idx, sy.name, v.name`, mainIDs)
	if err != nil {
		return nil, fmt.Errorf("service: backup notes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var main, kind, backup, device string
		if err := rows.Scan(&main, &kind, &backup, &device); err != nil {
			return nil, fmt.Errorf("service: backup notes: %w", err)
		}
		note := BackupActiveNoteKind(kind, backup, device)
		if !slices.Contains(out[main], note) { // twin edges on the two devices of an HA pair say it once
			out[main] = append(out[main], note)
		}
	}
	return out, rows.Err()
}
