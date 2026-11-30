import { queryOptions } from '@tanstack/react-query'
import { API_BASE, ApiError, apiFetch, type Problem } from './client'

/*
 * Device software upgrade (API_SPEC §3.10b, internal/upgrade, docs/DESIGN_VDCM_UPGRADE.md). Engineers see packages, jobs,
 * plans, logs and the list of settings backups; uploading, the pre-flight (it signs in with the privileged credential),
 * starting, continuing, cancelling and downloading a backup need an administrator. No credential appears in these shapes.
 */

export type Strategy = 'single' | 'ha_rolling' | 'rolling' | 'bulk'
export type Switchover = 'gate' | 'rely_on_failover'
export type FailurePolicy = 'stop' | 'continue'

export interface UpgradeOptions {
  strategy: Strategy
  maxUnavailable?: number
  /** Absent: 300 s; 0: no soak. */
  soakSeconds?: number
  onFailure?: FailurePolicy
  switchover?: Switchover
  allowOpenAlarms?: boolean
  acknowledgeOnAir?: boolean
  cleanupDevice?: boolean
  rebootTimeoutSeconds?: number
}

export type PackageState = 'uploading' | 'ready' | 'failed'

export interface UpgradePackage {
  id: string
  fileName: string
  sizeBytes: number
  receivedBytes: number
  state: PackageState
  expectedSha256?: string
  sha256?: string
  version?: string
  error?: string
  createdBy: string
  createdAt: string
  completedAt?: string
  inUse?: string[]
}

export interface Storage {
  dir: string
  totalBytes: number
  freeBytes: number
  maxPackageBytes: number
  minFreeBytes: number
  maxChunkBytes: number
  usedBytes: number
  error?: string
  warning?: string
}

export type JobState = 'planned' | 'scheduled' | 'running' | 'paused' | 'succeeded' | 'failed' | 'cancelled'
export type TargetState = 'waiting' | 'running' | 'awaiting_switchover' | 'succeeded' | 'failed' | 'skipped' | 'cancelled'
export const PHASES = ['pending', 'preflight', 'backup', 'upload', 'install', 'restart', 'verify', 'soak', 'cleanup', 'done'] as const
export type Phase = (typeof PHASES)[number]

export interface UpgradeTarget {
  vdcmId: string
  name: string
  mgmtHost: string
  wave: number
  haGroupId?: string
  haGroupName?: string
  haRole: string
  wasActive: boolean | null
  needsSwitchover: boolean
  phase: Phase
  state: TargetState
  progress: number
  message?: string
  versionBefore?: string
  versionAfter?: string
  backupId?: string
  startedAt?: string
  finishedAt?: string
  phaseSince?: string
  devicePackage?: string
}

export type CheckStatus = 'pass' | 'warn' | 'fail' | 'unknown'

export interface PreflightCheck {
  id: string
  label: string
  status: CheckStatus
  message: string
}

export interface DevicePreflight {
  vdcmId: string
  name: string
  ok: boolean
  checks: PreflightCheck[]
  softwareVersion?: string
  osVersion?: string
}

export interface Preflight {
  at: string
  ok: boolean
  devices: DevicePreflight[]
}

export interface UpgradeJob {
  id: string
  name: string
  packageId: string
  package?: UpgradePackage
  options: UpgradeOptions
  state: JobState
  message?: string
  reason: string
  createdBy: string
  createdAt: string
  startedBy?: string
  startAt?: string
  startedAt?: string
  finishedAt?: string
  maintenanceWindowId?: string
  targets: UpgradeTarget[]
  preflight?: Preflight
  currentWave: number
}

export interface Plan {
  strategy: Strategy
  targets: UpgradeTarget[]
  waves: number
  /** A list; null only from a monitor older than 1.0.12, which sent null for "nothing to warn about". */
  warnings: string[] | null
}

export interface JobEvent {
  at: string
  vdcmId?: string
  level: 'info' | 'warning' | 'error'
  message: string
}

export interface Backup {
  id: string
  vdcmId: string
  jobId?: string
  fileName: string
  sizeBytes: number
  sha256: string
  version?: string
  createdBy: string
  createdAt: string
}

export interface JobRequest {
  name?: string
  packageId: string
  vdcmIds: string[]
  options: UpgradeOptions
  reason: string
}

export interface StartRequest {
  confirm: boolean
  reason?: string
  startAt?: string
  muteAlarms: boolean
}

export const upgradeKeys = {
  all: ['upgrade'] as const,
  storage: ['upgrade', 'storage'] as const,
  packages: ['upgrade', 'packages'] as const,
  jobs: (vdcmId?: string) => ['upgrade', 'jobs', vdcmId ?? ''] as const,
  job: (id: string) => ['upgrade', 'job', id] as const,
  events: (id: string) => ['upgrade', 'events', id] as const,
  backups: (vdcmId: string) => ['upgrade', 'backups', vdcmId] as const,
}

const ACTIVE: readonly JobState[] = ['running', 'scheduled', 'paused']
export const isActiveJob = (j: Pick<UpgradeJob, 'state'>) => ACTIVE.includes(j.state)

export const storageQuery = () =>
  queryOptions({
    queryKey: upgradeKeys.storage,
    queryFn: ({ signal }) => apiFetch<Storage>('/upgrade/storage', { signal }),
    staleTime: 15_000,
  })

export const packagesQuery = () =>
  queryOptions({
    queryKey: upgradeKeys.packages,
    queryFn: ({ signal }) =>
      apiFetch<{ items: UpgradePackage[] }>('/upgrade/packages', {
        signal,
      }).then((r) => r.items),
  })

export const jobsQuery = (vdcmId?: string) =>
  queryOptions({
    queryKey: upgradeKeys.jobs(vdcmId),
    queryFn: ({ signal }) =>
      apiFetch<{ items: UpgradeJob[] }>(`/upgrade/jobs${vdcmId === undefined ? '' : `?vdcmId=${encodeURIComponent(vdcmId)}`}`, { signal }).then((r) => r.items),
    // Live progress while a job runs; otherwise a slow refresh.
    refetchInterval: (q) => ((q.state.data ?? []).some(isActiveJob) ? 3_000 : 30_000),
  })

export const jobQuery = (id: string) =>
  queryOptions({
    queryKey: upgradeKeys.job(id),
    queryFn: ({ signal }) =>
      apiFetch<UpgradeJob>(`/upgrade/jobs/${encodeURIComponent(id)}`, {
        signal,
      }),
    refetchInterval: (q) => (q.state.data !== undefined && isActiveJob(q.state.data) ? 2_000 : false),
  })

export const eventsQuery = (id: string, live: boolean) =>
  queryOptions({
    queryKey: upgradeKeys.events(id),
    queryFn: ({ signal }) => apiFetch<{ items: JobEvent[] }>(`/upgrade/jobs/${encodeURIComponent(id)}/events`, { signal }).then((r) => r.items),
    refetchInterval: live ? 3_000 : false,
  })

export const backupsQuery = (vdcmId: string) =>
  queryOptions({
    queryKey: upgradeKeys.backups(vdcmId),
    queryFn: ({ signal }) => apiFetch<{ items: Backup[] }>(`/vdcms/${encodeURIComponent(vdcmId)}/backups`, { signal }).then((r) => r.items),
  })

export const backupDownloadUrl = (id: string) => `${API_BASE}/upgrade/backups/${encodeURIComponent(id)}/download`

export const previewPlan = (body: JobRequest, csrfToken: string) => apiFetch<Plan>('/upgrade/plan', { method: 'POST', body, csrfToken })
export const createJob = (body: JobRequest, csrfToken: string) => apiFetch<UpgradeJob>('/upgrade/jobs', { method: 'POST', body, csrfToken })
export const runPreflight = (id: string, csrfToken: string) =>
  apiFetch<UpgradeJob>(`/upgrade/jobs/${encodeURIComponent(id)}/preflight`, {
    method: 'POST',
    csrfToken,
  })
export const startJob = (id: string, body: StartRequest, csrfToken: string) =>
  apiFetch<UpgradeJob>(`/upgrade/jobs/${encodeURIComponent(id)}/start`, {
    method: 'POST',
    body,
    csrfToken,
  })
export const continueJob = (id: string, body: { force: boolean; acknowledgeOnAir: boolean }, csrfToken: string) =>
  apiFetch<UpgradeJob>(`/upgrade/jobs/${encodeURIComponent(id)}/continue`, {
    method: 'POST',
    body,
    csrfToken,
  })
export const cancelJob = (id: string, csrfToken: string) =>
  apiFetch<UpgradeJob>(`/upgrade/jobs/${encodeURIComponent(id)}/cancel`, {
    method: 'POST',
    csrfToken,
  })
export const deletePackage = (id: string, csrfToken: string) =>
  apiFetch<undefined>(`/upgrade/packages/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    csrfToken,
  })
export const backupNow = (vdcmId: string, csrfToken: string) =>
  apiFetch<Backup>(`/vdcms/${encodeURIComponent(vdcmId)}/backups`, {
    method: 'POST',
    csrfToken,
  })

// ---- the chunked, resumable upload ------------------------------------------------------------------------------------

/** 8 MiB: well inside the server's 32 MiB per chunk and its read deadline on a slow link. */
export const CHUNK_BYTES = 8 << 20

export interface UploadProgress {
  sent: number
  total: number
  /** Attempts that failed and were retried (a dropped connection). */
  retries: number
}

export interface UploadOptions {
  csrfToken: string
  sha256?: string
  version?: string
  /** Resume this package instead of creating a new one (same file chosen again). */
  resumeId?: string
  onProgress?: (p: UploadProgress) => void
  /** Called once the package exists on the monitor (created or resumed), so a caller can cancel by deleting it. */
  onPackage?: (pkg: UpgradePackage) => void
  signal?: AbortSignal
  chunkBytes?: number
  /** Retries of one chunk after a network error (default 5), with a growing pause. */
  maxRetries?: number
  sleep?: (ms: number) => Promise<void>
}

const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

async function hexSha256(data: ArrayBuffer): Promise<string | undefined> {
  // WebCrypto exists only in a secure context (HTTPS or localhost); over plain HTTP the server's own checksum still runs.
  const subtle = (globalThis.crypto as Crypto | undefined)?.subtle
  if (subtle === undefined) return undefined
  const digest = await subtle.digest('SHA-256', data)
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, '0')).join('')
}

/** The offset the server says it stands at, from a 409 answer (`errors[0].message`). */
function serverOffset(problem: Problem | undefined): number | undefined {
  const e = problem?.errors?.find((x) => x.field === 'offset')
  const n = e === undefined ? NaN : Number(e.message)
  return Number.isFinite(n) && n >= 0 ? n : undefined
}

/**
 * Uploads a file of gigabytes in chunks: never more than one chunk is read into memory. A dropped connection is retried;
 * a chunk the server already has (a lost answer) is skipped by asking where the upload stands. The same file can be
 * resumed later (after a reload) with `resumeId`. The server computes the SHA-256 of the whole file and refuses the
 * package if it differs from `sha256`.
 */
export async function uploadPackage(file: Blob & { name: string }, options: UploadOptions): Promise<UpgradePackage> {
  const { csrfToken, signal, onProgress, onPackage } = options
  const chunk = options.chunkBytes ?? CHUNK_BYTES
  const maxRetries = options.maxRetries ?? 5
  const pause = options.sleep ?? wait
  let pkg: UpgradePackage
  if (options.resumeId !== undefined) {
    pkg = await apiFetch<UpgradePackage>(`/upgrade/packages/${encodeURIComponent(options.resumeId)}`, { signal })
    if (pkg.sizeBytes !== file.size || pkg.fileName !== file.name) throw new Error('This is not the file that upload was started with.')
  } else {
    pkg = await apiFetch<UpgradePackage>('/upgrade/packages', {
      method: 'POST',
      csrfToken,
      signal,
      body: {
        fileName: file.name,
        sizeBytes: file.size,
        sha256: options.sha256 ?? '',
        version: options.version ?? '',
      },
    })
  }
  onPackage?.(pkg)
  let offset = pkg.receivedBytes
  let retries = 0
  onProgress?.({ sent: offset, total: file.size, retries })
  while (pkg.state === 'uploading' && offset < file.size) {
    const part = file.slice(offset, Math.min(offset + chunk, file.size))
    const data = await part.arrayBuffer()
    const sum = await hexSha256(data)
    const headers: Record<string, string> = {
      'Content-Type': 'application/octet-stream',
      Accept: 'application/json',
      'X-CSRF-Token': csrfToken,
    }
    if (sum !== undefined) headers['X-Chunk-SHA256'] = sum
    let response: Response
    try {
      response = await fetch(`${API_BASE}/upgrade/packages/${encodeURIComponent(pkg.id)}/content?offset=${offset}`, {
        method: 'PUT',
        headers,
        body: data,
        credentials: 'same-origin',
        signal,
      })
    } catch (err) {
      if (signal?.aborted === true) throw err
      if (retries >= maxRetries) throw new Error(`The upload stopped at ${offset} of ${file.size} bytes: the connection keeps failing. Resume it later.`)
      retries++
      onProgress?.({ sent: offset, total: file.size, retries })
      await pause(Math.min(30_000, 1000 * 2 ** retries))
      // Ask where it stands: the chunk may have arrived even though the answer did not.
      pkg = await apiFetch<UpgradePackage>(`/upgrade/packages/${encodeURIComponent(pkg.id)}`, { signal })
      offset = pkg.receivedBytes
      continue
    }
    let problem: Problem | undefined
    if (!response.ok) {
      try {
        problem = (await response.json()) as Problem
      } catch {
        problem = undefined
      }
      const at = response.status === 409 ? serverOffset(problem) : undefined
      if (at !== undefined) {
        offset = at
        continue
      }
      throw new ApiError(response.status, problem)
    }
    pkg = (await response.json()) as UpgradePackage
    offset = pkg.receivedBytes
    onProgress?.({ sent: offset, total: file.size, retries })
  }
  return pkg
}

// ---- words --------------------------------------------------------------------------------------------------------

export const STRATEGY_LABEL: Record<Strategy, string> = {
  single: 'Single device',
  ha_rolling: 'HA-aware rolling',
  rolling: 'Rolling (batches)',
  bulk: 'Bulk (all at once)',
}

export const STRATEGY_HELP: Record<Strategy, string> = {
  single: 'One device: backup, upload, install, verify.',
  ha_rolling:
    'Recommended for pairs. The standby device of each pair first; after it is verified the job pauses until the services are switched to it, then the other device.',
  rolling: 'Devices in batches of a given size, standby devices first, never both devices of a pair in one batch. No switch-over pause.',
  bulk: 'Every device at the same time. Services on them go off air until the devices are back. Only when one-by-one is impossible.',
}

export const PHASE_LABEL: Record<Phase, string> = {
  pending: 'Waiting',
  preflight: 'Checks',
  backup: 'Backup',
  upload: 'Upload',
  install: 'Install',
  restart: 'Restart',
  verify: 'Verify',
  soak: 'Soak',
  cleanup: 'Cleanup',
  done: 'Done',
}

export const JOB_STATE_LABEL: Record<JobState, string> = {
  planned: 'Planned',
  scheduled: 'Scheduled',
  running: 'Running',
  paused: 'Paused',
  succeeded: 'Succeeded',
  failed: 'Failed',
  cancelled: 'Cancelled',
}

export const TARGET_STATE_LABEL: Record<TargetState, string> = {
  waiting: 'Waiting',
  running: 'Running',
  awaiting_switchover: 'Waiting for switch-over',
  succeeded: 'Upgraded',
  failed: 'Failed',
  skipped: 'Skipped',
  cancelled: 'Cancelled',
}

/** Bytes as people read them (decimal, like the file browser). */
export function formatBytes(n: number): string {
  if (n >= 1e9) return `${(n / 1e9).toFixed(2)} GB`
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)} MB`
  if (n >= 1e3) return `${(n / 1e3).toFixed(0)} kB`
  return `${n} B`
}

/** A version written in a package's file name ("vdcm-installer-online-26.1.3-100.el9.zip" -> "26.1.3"). */
export function versionFromFileName(name: string): string {
  const m = /(\d+)[._](\d+)[._](\d+)/.exec(name)
  return m === null ? '' : `${m[1]}.${m[2]}.${m[3]}`
}

/** Targets grouped by wave, in order. */
export function byWave<T extends { wave: number }>(targets: T[]): T[][] {
  const waves: T[][] = []
  for (const t of targets) (waves[t.wave] ??= []).push(t)
  return waves.filter((w) => w.length > 0)
}
