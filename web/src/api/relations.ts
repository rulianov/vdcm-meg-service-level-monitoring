/*
 * A service that is the backup of another service (docs/PROPOSAL_BACKUP_SERVICE.md, internal/service/relations.go).
 * The server derives it from the TS-backup link; nothing is stored. It comes as `relations` on `GET /services/{id}`
 * and on every item of the service list.
 *
 * Seen from the service the response is about (S):
 *  - `backed_up_by`: S is protected; `serviceId`, `name`, `health`, `alarmCount` and `worstIssue` describe the backup service.
 *  - `backup_of`: S is the backup; they describe the protected (main) service.
 * `active` is true while the device takes the backup input. `via` is the backup input the relation goes through.
 * A backup with the same programme name as its main is not a relation: it is part of the main's own path.
 *
 * The redundancy rebuild generalises it to every level (docs/REDUNDANCY_REBUILD.md A.7, REDUNDANCY_DELTAS.md 2.8): `level` says which
 * (a TS backup, a service alternate, an output alternate) and `legRole` the role of the other service's leg. Both are optional, so a
 * relation of the legacy model is read as before.
 */

export type RelationKind = 'backed_up_by' | 'backup_of'

export interface RelationIssue {
  name: string
  severity: string
  category: string
}

/** The redundancy level a relation comes from: `ts_backup`, `svc_alternate` or `out_alternate` (absent on a relation of the legacy model: a TS backup). */
export type RelationLevel = 'ts_backup' | 'svc_alternate' | 'out_alternate'
/** The role of the backup leg in its group: `backup`, `alternate` or `merged` (absent means `backup`). */
export type RelationLegRole = 'backup' | 'alternate' | 'merged'

export interface ServiceRelation {
  kind: RelationKind
  /** The kind of relation the other service has: the redundancy level of the group behind it. Absent: a TS backup. */
  level?: RelationLevel | (string & {})
  /** The role of the backup leg in its group. Absent: `backup`. An `alternate` is another programme the device can switch to, not protection. */
  legRole?: RelationLegRole | (string & {})
  serviceId: string
  name: string
  health: string
  alarmCount: number
  worstIssue?: RelationIssue
  active: boolean
  index: number
  via: { entityId: string; vdcmId: string; vdcmName: string; label: string }
}

/** `GET /services/{id}/shared-path`: the services whose chain is drawn as a backup of the anchor (`backups`, omitted when none). */
export interface SharedBackup {
  serviceId: string
  name: string
  health: string
  active: boolean
  viaEntityId: string
}
