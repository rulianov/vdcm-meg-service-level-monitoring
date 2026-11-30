import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'
import { READ_REFETCH_MS } from './readApi'

/*
 * Alarm-settings audit API (API_SPEC §3.10). Shapes follow internal/auditcfg/http.go and model.go, which are the
 * source of truth until api/openapi.yaml exists. Roles: viewers read, engineers run an audit, admins remediate.
 *
 * TODO(M1-12 follow-up): replace these hand-written types with the generated client.
 *
 * No credential ever appears in these shapes: the API only says whether a privileged credential exists.
 */

/** Outcome of the latest audit attempt of a vDCM. `never` is reported for a vDCM that was never audited. */
export const RUN_STATUSES = ['ok', 'partial', 'error', 'never'] as const
export type RunStatus = (typeof RUN_STATUSES)[number]

/** Why one finding is not compliant. Unknown values from a newer backend are shown as they are. */
export type FindingStatus =
  | 'compliant'
  | 'disabled'
  | 'northbound_off'
  | 'severity_low'
  | 'debounce_exceeded'
  | 'missing'
  | 'unknown'
  | 'mismatch'

/** An alarm (or option) as expected or as found. Only the fields that apply are present. */
export interface AuditSetting {
  enable?: boolean
  enableNorthbound?: boolean
  severity?: string
  debounceBegin?: number
  debounceEnd?: number
  thumbnailEnabled?: boolean
  generateAlarms?: string
}

/** `node`, `xgress` and `vmfp` are alarm families; `thumbnail` and `options` are profile options. */
export interface Finding {
  scope: string
  alarmId: number
  name: string
  status: FindingStatus
  /** Every reason, e.g. `["disabled", "northbound_off"]`. */
  problems: string[]
  expected: AuditSetting
  /** null when the alarm was not found or its family was not read. */
  actual: AuditSetting | null
  /** Only the two flags (and the thumbnail switch) can be switched on by the monitor. */
  remediable: boolean
}

export interface AuditFacts {
  generateAlarms?: string
  thumbnailEnabled?: boolean
  nodeSendNorthbound?: boolean
  missingFamilies?: string[]
  notes?: string[]
}

export interface AuditProfile {
  id: string
  name: string
  description: string
  isDefault: boolean
  items: unknown[]
  options: { thumbnailEnabled?: boolean; generateAlarms?: string }
  updatedAt: string
}

export interface ProfileList {
  items: AuditProfile[]
  total: number
}

export interface SummaryRow {
  vdcmId: string
  name: string
  mgmtHost: string
  enabled: boolean
  hasPrivilegedCredential: boolean
  status: RunStatus
  error?: string
  /** Last successful audit; null when none succeeded yet. */
  checkedAt: string | null
  /** Last attempt, successful or not. */
  attemptedAt: string | null
  required: number
  compliant: number
  drifted: number
  unknown: number
}

export interface SummaryTotals {
  vdcms: number
  audited: number
  compliant: number
  drifted: number
  never: number
  errors: number
  driftedAlarms: number
}

export interface AuditSummary {
  profile: { id: string; name: string; required: number }
  items: SummaryRow[]
  totals: SummaryTotals
}

export interface AuditVdcmRef {
  id: string
  name: string
  mgmtHost: string
  hasPrivilegedCredential: boolean
}

/** GET /vdcms/{id}/alarm-audit, POST .../run and the `audit` member of a remediation. */
export interface VdcmAudit {
  vdcm: AuditVdcmRef
  profile: { id: string; name: string }
  vdcmId: string
  profileId: string
  profileName: string
  status: RunStatus
  /** Why the latest attempt failed. The findings below are then from the last good run (see `checkedAt`). */
  error?: string
  checkedAt: string | null
  attemptedAt: string | null
  trigger?: string
  required: number
  compliant: number
  drifted: number
  unknown: number
  facts: AuditFacts
  findings: Finding[]
}

export interface ItemRef {
  scope: string
  alarmId: number
}

export interface Change {
  scope: string
  alarmId: number
  name: string
  before: AuditSetting
  after: AuditSetting
}

export interface Skipped {
  scope: string
  alarmId: number
  name: string
  status: FindingStatus
  reason: string
}

export interface Applied extends Change {
  /** The values read back after the write. */
  actual: AuditSetting
  verified: boolean
}

export interface Failed extends Change {
  actual?: AuditSetting
  error: string
}

export interface Outcome {
  applied: Applied[]
  failed: Failed[]
  /** Planned changes that the device no longer needed when it came to writing. */
  skipped: Skipped[]
}

/** Body of POST .../remediate. `{}` is a dry run. */
export interface RemediateRequest {
  profileId?: string
  apply?: boolean
  /** Must equal `confirmWith` of the dry run when `apply` is true. */
  confirm?: string
  /** Restricts the remediation to some findings; absent or empty means all. */
  items?: ItemRef[]
}

/** 200 for a dry run or a fully applied remediation, 207 when some changes failed (then `outcome.failed` is not empty). */
export interface RemediateResponse {
  dryRun: boolean
  vdcm: AuditVdcmRef
  profile: { id: string; name: string }
  /** The exact text to type to apply. */
  confirmWith: string
  canApply: boolean
  reason?: string
  changes: Change[]
  skipped: Skipped[]
  /** Present after applying. */
  outcome?: Outcome
  /** The audit re-read after applying. */
  audit?: VdcmAudit
}

// ---- query keys and options -----------------------------------------------------------

export const auditKeys = {
  all: ['alarm-audit'] as const,
  profiles: () => ['alarm-audit', 'profiles'] as const,
  summary: (profileId: string | undefined) => ['alarm-audit', 'summary', profileId ?? ''] as const,
  summaries: () => ['alarm-audit', 'summary'] as const,
  detail: (vdcmId: string, profileId: string | undefined) => ['alarm-audit', 'detail', vdcmId, profileId ?? ''] as const,
}

const withProfile = (profileId: string | undefined) =>
  profileId === undefined || profileId === '' ? '' : `?profileId=${encodeURIComponent(profileId)}`

export const auditProfilesQuery = () =>
  queryOptions({
    queryKey: auditKeys.profiles(),
    queryFn: ({ signal }) => apiFetch<ProfileList>('/alarm-audit/profiles', { signal }),
  })

export const auditSummaryQuery = (profileId?: string) =>
  queryOptions({
    queryKey: auditKeys.summary(profileId),
    queryFn: ({ signal }) => apiFetch<AuditSummary>(`/alarm-audit/summary${withProfile(profileId)}`, { signal }),
    refetchInterval: READ_REFETCH_MS,
  })

export const vdcmAuditQuery = (vdcmId: string, profileId?: string) =>
  queryOptions({
    queryKey: auditKeys.detail(vdcmId, profileId),
    queryFn: ({ signal }) =>
      apiFetch<VdcmAudit>(`/vdcms/${encodeURIComponent(vdcmId)}/alarm-audit${withProfile(profileId)}`, { signal }),
    refetchInterval: READ_REFETCH_MS,
  })

// ---- mutations (all need the CSRF token) ----------------------------------------------

const auditPath = (vdcmId: string) => `/vdcms/${encodeURIComponent(vdcmId)}/alarm-audit`

/** Engineer and above. Reads the device now (up to a minute) and answers with the stored result. */
export const runAudit = (vdcmId: string, csrfToken: string, profileId?: string) =>
  apiFetch<VdcmAudit>(`${auditPath(vdcmId)}/run`, {
    method: 'POST',
    body: profileId === undefined || profileId === '' ? undefined : { profileId },
    csrfToken,
  })

/** Admin only, and only ever with the privileged credential held by the server. A dry run is `{}`. */
export const remediate = (vdcmId: string, body: RemediateRequest, csrfToken: string) =>
  apiFetch<RemediateResponse>(`${auditPath(vdcmId)}/remediate`, { method: 'POST', body, csrfToken })
