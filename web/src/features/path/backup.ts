import type { SharedPath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { functionShort } from '@/features/services/parts'
import type { SharedContext } from './model'

/*
 * The backup services of a service in its Path tab (docs/PROPOSAL_BACKUP_SERVICE.md). The relations come from the service
 * detail (`relations`); the chain of each backup comes from `GET /services/{id}/shared-path`.
 */

/**
 * The `relations` of a service detail response. They are on the response (and on its `service`, like the list summaries):
 * either place is read, so the path does not depend on which one the services api types carry.
 */
export function relationsOf(detail: unknown): ServiceRelation[] {
  const d = detail as { relations?: ServiceRelation[] | null; service?: { relations?: ServiceRelation[] | null } } | undefined
  return d?.relations ?? d?.service?.relations ?? []
}

/** The service is protected by another service: its path is the shared one, which draws the backup chain. */
export const hasBackup = (relations: readonly ServiceRelation[]): boolean => relations.some((r) => r.kind === 'backed_up_by')

/**
 * What the drawing needs besides the path: who owns a lane (a merged service), which backup services are drawn, and the
 * relations for the box of a backup that is not and for the end card of a backup service. `undefined` when none applies,
 * so a service without any of them is drawn as it always was.
 */
export function pathContext(data: SharedPath | undefined, relations: readonly ServiceRelation[], main: string | undefined): SharedContext | undefined {
  const backups = new Map((data?.backups ?? []).map((b) => [b.serviceId, b]))
  // A backup service is not an owner of a merged service, even when the response lists it among the services.
  const services = (data?.services ?? []).filter((s) => !backups.has(s.id))
  const owners = services.length > 1 ? new Map(services.map((s) => [s.id, { id: s.id, name: s.name, functions: s.functions.map(functionShort).join(' ') }])) : new Map()
  const related = relations
  if (owners.size === 0 && backups.size === 0 && related.length === 0) return undefined
  return {
    services: owners,
    ...(backups.size > 0 && { backups }),
    ...(related.length > 0 && { relations: related }),
    ...(main !== undefined && { main }),
  }
}

/** The services of the banner: the ones that are part of this service, not its backups. */
export function ownServices(data: SharedPath): SharedPath['services'] {
  const backups = new Set((data.backups ?? []).map((b) => b.serviceId))
  return data.services.filter((s) => !backups.has(s.id))
}
