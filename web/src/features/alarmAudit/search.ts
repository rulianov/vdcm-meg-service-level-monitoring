import { RUN_STATUSES, type RunStatus } from '@/api/alarmAudit'

/** URL state of the audit fleet page: shareable filters (UI_DESIGN §1.7). */
export interface AuditSearch {
  status?: RunStatus
  /** Only vDCMs with at least one drifted alarm. */
  drifted?: true
  /** Profile id; absent means the default profile. */
  profile?: string
}

const text = (v: unknown): string | undefined =>
  typeof v === 'string' && v.trim() !== '' ? v.trim() : typeof v === 'number' ? String(v) : undefined

export function validateAuditSearch(search: Record<string, unknown>): AuditSearch {
  const status = (RUN_STATUSES as readonly string[]).includes(String(search.status)) ? (String(search.status) as RunStatus) : undefined
  const drifted = search.drifted === true || search.drifted === 'true' || search.drifted === 1 || search.drifted === '1'
  const profile = text(search.profile)
  return {
    ...(status !== undefined && { status }),
    ...(drifted && { drifted: true as const }),
    ...(profile !== undefined && { profile }),
  }
}

/** URL state of one vDCM's audit page. */
export interface AuditDetailSearch {
  profile?: string
}

export function validateAuditDetailSearch(search: Record<string, unknown>): AuditDetailSearch {
  const profile = text(search.profile)
  return profile === undefined ? {} : { profile }
}
