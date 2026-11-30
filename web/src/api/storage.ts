import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Disk space (API_SPEC "Disk space"). Shapes follow internal/diskhealth/*.go.
 * GET /system/storage is for any signed-in user; settings and the cleanup are engineer (read, preview) and
 * administrator (change, real run).
 */

export type DiskLevel = 'ok' | 'low' | 'critical'

export interface DiskSlice {
  component: 'postgres' | 'victoriametrics' | 'other'
  bytes: number
}

export interface DiskGrowth {
  window: string
  /** Bytes per day the free space shrinks by; negative when it grows. */
  consumedPerDay: number
  points: number
  daysUntilFull: number | null
}

export interface DiskForecast {
  windows: DiskGrowth[]
  /** The shortest estimate of the windows; null when the free space is not shrinking or there is too little history. */
  daysUntilFull: number | null
  basis?: string
  /** Bytes per day by component over 24 hours; negative when it shrinks. */
  components?: Record<string, number>
  note: string
}

export interface Disk {
  id: string
  volumes: string[]
  method: 'statfs' | 'vm-metrics'
  path?: string
  totalBytes: number
  freeBytes: number
  usedBytes: number
  percentFree: number
  readOnly?: boolean
  /** Volumes put on this disk by the setting VDCM_MON_DISK_SHARED: their free space is this disk's, not measured on its own. */
  assumed?: string[]
  components: DiskSlice[]
  level: DiskLevel
  forecast?: DiskForecast
}

export interface TableSize {
  name: string
  bytes: number
  rows: number
}

export interface PostgresSizes {
  reachable: boolean
  databaseBytes: number
  clusterBytes: number
  walBytes: number
  walKnown: boolean
  topTables: TableSize[]
  error?: string
}

export interface VictoriaMetricsSizes {
  reachable: boolean
  dataBytes: number
  series: number
  retention?: string
  retentionDays?: number
  freeLimitBytes: number
  readOnly: boolean
  oldestSample: string | null
  error?: string
}

export interface Thresholds {
  warnPercentFree: number
  warnFreeGiB: number
  criticalPercentFree: number
  criticalFreeGiB: number
}

export interface Unmeasured {
  volume: string
  configured: boolean
  reason: string
}

export interface StorageAlarm {
  name: string
  severity: string
  subject: string
  openedAt: string
  state: string
}

export interface CleanupResult {
  rows: number
  bytes?: number
  tables: Record<string, number>
  notes: string[]
  unfinished?: boolean
}

export interface CleanupAction {
  id: number
  startedAt: string
  finishedAt: string | null
  trigger: 'auto' | 'manual'
  actor: string
  stage: string
  dryRun: boolean
  status: 'running' | 'ok' | 'error' | 'skipped'
  rows: number
  reason: string
  freeBeforeBytes: number | null
  result: CleanupResult
  error?: string
}

export interface StorageReport {
  checkedAt: string
  source: 'sampler' | 'on-demand'
  level: DiskLevel
  disks: Disk[]
  postgres: PostgresSizes
  victoriametrics: VictoriaMetricsSizes
  unmeasured: Unmeasured[]
  thresholds: Thresholds
  clearMarginPercent: number
  alarms: StorageAlarm[]
  issues: { code: string; severity: 'critical' | 'warning'; message: string }[]
  sampleSeconds: number
  cleanup: { enabled: boolean; dryRun: boolean; last: CleanupAction | null }
  notices: string[]
}

export interface CleanupSettings {
  enabled: boolean
  dryRun: boolean
  minMinutesBetweenStages: number
  stages: Record<string, boolean>
  pathKeepDays: number
  pathKeepVersions: number
  logsDays: number
  historyDays: number
  vacuumMaxTableMiB: number
}

export interface StorageSettings {
  thresholds: Thresholds
  unknownMinutes: number
  cleanup: CleanupSettings
}

export interface StageInfo {
  id: string
  title: string
  description: string
  keeps: string
  effect: string
  defaultOn: boolean
  enabled: boolean
}

export interface StorageSettingsResponse {
  settings: StorageSettings
  meta: { updatedAt: string | null; updatedBy?: string; custom: boolean }
  etag: string
  defaults: StorageSettings
  stages: StageInfo[]
  sampleSeconds: number
  clearMarginPercent: number
}

export interface CleanupResponse {
  enabled: boolean
  dryRun: boolean
  stages: StageInfo[]
  actions: CleanupAction[]
}

/*
 * The lists of every payload below are read with .length and .map. A Go list with nothing in it can reach the browser as
 * null (a fresh install has no history to fit a forecast to), and one null took the whole Admin page down: so each list is
 * made an empty one here, in one place, whatever the server sends.
 */
const list = <T,>(v: readonly T[] | null | undefined): T[] => (v ? [...v] : [])

interface LooseAction extends Omit<CleanupAction, 'result'> {
  result?: (Omit<CleanupResult, 'tables' | 'notes'> & { tables?: Record<string, number> | null; notes?: string[] | null }) | null
}

export function normaliseAction(a: LooseAction): CleanupAction {
  const r = a.result
  return { ...a, result: { ...(r ?? { rows: 0 }), rows: r?.rows ?? 0, tables: r?.tables ?? {}, notes: list(r?.notes) } }
}

interface LooseReport extends Omit<StorageReport, 'disks' | 'unmeasured' | 'alarms' | 'issues' | 'notices' | 'postgres' | 'cleanup'> {
  disks?: (Omit<Disk, 'volumes' | 'components' | 'forecast'> & {
    volumes?: string[] | null
    components?: DiskSlice[] | null
    forecast?: (Omit<DiskForecast, 'windows'> & { windows?: DiskGrowth[] | null }) | null
  })[] | null
  unmeasured?: Unmeasured[] | null
  alarms?: StorageAlarm[] | null
  issues?: StorageReport['issues'] | null
  notices?: string[] | null
  postgres: Omit<PostgresSizes, 'topTables'> & { topTables?: TableSize[] | null }
  cleanup?: (Omit<StorageReport['cleanup'], 'last'> & { last?: LooseAction | null }) | null
}

export function normaliseReport(r: LooseReport): StorageReport {
  return {
    ...r,
    disks: list(r.disks).map((d) => {
      const { forecast, ...rest } = d
      return { ...rest, volumes: list(d.volumes), components: list(d.components), ...(forecast ? { forecast: { ...forecast, windows: list(forecast.windows) } } : {}) }
    }),
    postgres: { ...r.postgres, topTables: list(r.postgres.topTables) },
    unmeasured: list(r.unmeasured),
    alarms: list(r.alarms),
    issues: list(r.issues),
    notices: list(r.notices),
    cleanup: { enabled: r.cleanup?.enabled ?? false, dryRun: r.cleanup?.dryRun ?? true, last: r.cleanup?.last ? normaliseAction(r.cleanup.last) : null },
  }
}

export const storageKeys = {
  report: ['system', 'storage'] as const,
  settings: ['admin', 'storage', 'settings'] as const,
  cleanup: ['admin', 'storage', 'cleanup'] as const,
}

export const STORAGE_REFETCH_MS = 30_000

export const storageQuery = () =>
  queryOptions({
    queryKey: storageKeys.report,
    queryFn: async ({ signal }) => normaliseReport(await apiFetch<LooseReport>('/system/storage', { signal })),
    refetchInterval: STORAGE_REFETCH_MS,
  })

export const storageSettingsQuery = () =>
  queryOptions({
    queryKey: storageKeys.settings,
    queryFn: ({ signal }) => apiFetch<StorageSettingsResponse>('/admin/storage/settings', { signal }),
  })

export const cleanupQuery = () =>
  queryOptions({
    queryKey: storageKeys.cleanup,
    queryFn: async ({ signal }) => {
      const r = await apiFetch<Omit<CleanupResponse, 'stages' | 'actions'> & { stages?: StageInfo[] | null; actions?: LooseAction[] | null }>('/admin/storage/cleanup', { signal })
      return { ...r, stages: list(r.stages), actions: list(r.actions).map(normaliseAction) }
    },
    // A real run is followed until it ends.
    refetchInterval: (query) => (query.state.data?.actions.some((a) => a.status === 'running') ? 3_000 : false),
  })

export const saveStorageSettings = (settings: StorageSettings, etag: string, csrfToken: string) =>
  apiFetch<StorageSettingsResponse>('/admin/storage/settings', { method: 'PUT', body: settings, ifMatch: etag, csrfToken })

/** `dryRun: true` is a preview and answers with the action; `false` starts a real run (202). */
export const runCleanup = async (stage: string, dryRun: boolean, csrfToken: string) =>
  normaliseAction(await apiFetch<LooseAction>('/admin/storage/cleanup', { method: 'POST', body: { stage, dryRun }, csrfToken }))
