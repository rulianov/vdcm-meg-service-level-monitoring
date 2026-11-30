import { queryOptions } from '@tanstack/react-query'
import type { HealthState } from '@/domain/health'
import { apiFetch } from './client'
import { READ_REFETCH_MS } from './readApi'

/*
 * vDCM host and application health (API_SPEC §3.5). Shapes follow internal/health (model.go, http.go), which is
 * the source of truth until api/openapi.yaml exists. Every route is a viewer read; a vDCM that has not been
 * scraped yet answers 200 with empty lists and a null `observedAt`.
 *
 * TODO(M1-12 follow-up): replace these hand-written types with the generated client.
 */

export interface TempReading {
  chip: string
  /** Human-readable chip name (`coretemp`, `i350bb`), when the host gives one. */
  chipName?: string
  sensor: string
  label?: string
  celsius: number
  critCelsius?: number
  maxCelsius?: number
  critAlarm?: boolean
}

export interface DiskView {
  mountpoint: string
  device: string
  fstype: string
  sizeBytes: number
  availBytes: number
  usedPercent: number
  readOnly?: boolean
}

export interface HostView {
  observedAt: string
  bootTime?: string
  uptimeSeconds?: number
  os?: string
  kernel?: string
  hostname?: string
  cpu: { cores?: number; coresEstimated?: boolean; busyPercent?: number; busyCores?: number; modes?: Record<string, number> }
  load: { load1: number; load5: number; load15: number; perCore?: number }
  memory: {
    totalBytes: number
    availableBytes: number
    usedPercent: number
    swapTotalBytes?: number
    swapFreeBytes?: number
  }
  disks: DiskView[]
  temperatures: {
    sensors: number
    /** The hottest of ALL sensors (a NIC or a power supply included). */
    hottest?: TempReading
    /** The hottest sensor of the CPU chips only; absent when the host reports none. */
    cpu?: TempReading
    top?: TempReading[]
  }
  timeSync: {
    synced?: boolean
    estimatedErrorSeconds?: number
    maxErrorSeconds?: number
    chronyOffsetSeconds?: number
    sources?: { remoteIp: string; offsetSeconds: number }[]
  }
  memoryErrors?: { correctable: number; uncorrectable: number }
}

export interface HealthReason {
  /** The health state this reason causes. */
  level: 'ALARM' | 'WARNING' | 'UNKNOWN'
  kind: 'reachability' | 'alarm' | 'state'
  text: string
  alarmId?: string
  severity?: string
  since?: string
}

export interface HostEvent {
  id?: number
  at: string
  /** process_restart, process_stopped or reboot; a newer backend may add kinds. */
  kind: string
  subject?: string
  detail?: Record<string, unknown>
}

export interface RestTimeSync {
  type: string
  servers: { server: string; selected: boolean; stratum?: string; reach?: string; offset?: string; offsetSeconds?: number }[]
}

export interface VdcmHealth {
  vdcmId: string
  name: string
  health: HealthState
  reasons: HealthReason[]
  /** null until the first host scrape. */
  host: HostView | null
  clock?: { skewMs: number; checkedAt: string }
  hostStale: boolean
  interfaces?: { total: number; up?: number; down?: number; degraded?: number }
  processes?: { total: number; running?: number; stopped?: number; restarts24h?: number }
  licence?: { state?: string; type?: string; expiresAt?: string; expiresInSeconds?: number; expiringSoon: boolean }
  timeSyncDevice?: RestTimeSync
  application?: {
    nodeState?: string
    operationalFailure: boolean
    portsLinkLoss: number
    proxiesDown: number
    packagersAlarmed: number
    processingProblems: number
  }
  events: HostEvent[]
  lastReboot?: HostEvent
  observed: { host: string | null; application: string | null; licence: string | null }
}

export interface InterfaceView {
  name: string
  /** up, down or unknown. */
  state: string
  /** physical, bond or virtual. */
  kind: string
  /** master (a bond), member (enslaved to a bond) or standalone. */
  role: string
  bond?: string
  speedMbps?: number
  duplex?: string
  mac?: string
  mtu?: number
  carrier?: boolean
  carrierChanges: number
  rxBytes: number
  txBytes: number
  rxErrors: number
  txErrors: number
  rxDrops: number
  txDrops: number
  rxBps?: number
  txBps?: number
  rxErrorsPerS?: number
  txErrorsPerS?: number
  rxDropsPerS?: number
  txDropsPerS?: number
  carrierChangesPerMin?: number
}

export interface BondView {
  name: string
  activeMembers: number
  configuredMembers: number
  degraded: boolean
  members?: string[]
  membersDown?: string[]
}

export interface VdcmInterfaces {
  vdcmId: string
  observedAt: string | null
  stale: boolean
  interfaces: InterfaceView[]
  bonds: BondView[]
}

export interface ProcessRow {
  name: string
  count: number
  threads: number
  running: boolean
  rssBytes: number
  vmsBytes: number
  /** Cumulative user + system CPU time as the host exposes it (unit not documented). */
  cpuTime: number
  cpuRate?: number
  core: boolean
  upSince?: string
  upSinceExact: boolean
  stoppedAt?: string
  lastRestartAt?: string
  restarts24h: number
  restarts7d: number
}

export interface VdcmProcesses {
  vdcmId: string
  observedAt: string | null
  stale: boolean
  processes: ProcessRow[]
  events: HostEvent[]
  lastReboot?: HostEvent
  bootTime?: string
}

export interface LicenceFunction {
  name: string
  tag: string
  count: number
  entitlement: number
  available: number
}

export interface LicenceView {
  observedAt: string
  mode?: string
  state?: string
  type?: string
  serverId?: string
  serverVersion?: string
  hostId?: string
  deployMode?: string
  expiresInSeconds?: number
  expiresAt?: string
  expiringSoon: boolean
  evalSecondsLeft?: number
  oocSecondsLeft?: number
  functions: LicenceFunction[]
}

export interface VdcmLicences {
  vdcmId: string
  observedAt: string | null
  licence: LicenceView | null
  warnings?: string[]
}

export interface ProcessingStatus {
  entityId: string
  name: string
  kind: string
  family: string
  inputPresent?: boolean
  processingActive?: boolean
  serviceLoss?: boolean
  serviceInBackup?: boolean
  serviceInAlarm?: boolean
  publish?: { format: string; publish: string }[]
  at: string
  error?: string
}

export interface AppView {
  observedAt: string
  node?: { active: boolean; activeState: string; activeForSeconds: number; operationalFailure: boolean; operationalFailureNow: boolean }
  xgress?: { operationalFailure: boolean }
  vmfp?: { operationalFailure: boolean }
  ports?: { interface: string; number: number; name: string; streaming: string; linkLoss: boolean }[]
  proxies?: {
    kind: string
    id: string
    name: string
    type?: string
    state?: string
    connections?: { addr: string; state: string }[]
    connected: boolean
  }[]
  packagers?: { name: string; alarmed: boolean; entityId?: string }[]
  processing?: ProcessingStatus[]
  processingPolledAt?: string
  warnings?: string[]
}

export interface VdcmApplication {
  vdcmId: string
  observedAt: string | null
  application: AppView | null
}

export const healthKeys = {
  all: ['vdcm-health'] as const,
  summary: (id: string) => ['vdcm-health', id, 'summary'] as const,
  interfaces: (id: string) => ['vdcm-health', id, 'interfaces'] as const,
  processes: (id: string) => ['vdcm-health', id, 'processes'] as const,
  licences: (id: string) => ['vdcm-health', id, 'licences'] as const,
  application: (id: string) => ['vdcm-health', id, 'application'] as const,
}

const get = <T>(id: string, leaf: string) => ({ signal }: { signal: AbortSignal }) =>
  apiFetch<T>(`/vdcms/${encodeURIComponent(id)}/${leaf}`, { signal })

export const vdcmHealthQuery = (id: string) =>
  queryOptions({ queryKey: healthKeys.summary(id), queryFn: get<VdcmHealth>(id, 'health'), refetchInterval: READ_REFETCH_MS })

export const vdcmInterfacesQuery = (id: string) =>
  queryOptions({ queryKey: healthKeys.interfaces(id), queryFn: get<VdcmInterfaces>(id, 'interfaces'), refetchInterval: READ_REFETCH_MS })

export const vdcmProcessesQuery = (id: string) =>
  queryOptions({ queryKey: healthKeys.processes(id), queryFn: get<VdcmProcesses>(id, 'processes'), refetchInterval: READ_REFETCH_MS })

export const vdcmLicencesQuery = (id: string) =>
  queryOptions({ queryKey: healthKeys.licences(id), queryFn: get<VdcmLicences>(id, 'licences'), refetchInterval: 5 * 60_000 })

export const vdcmApplicationQuery = (id: string) =>
  queryOptions({ queryKey: healthKeys.application(id), queryFn: get<VdcmApplication>(id, 'application'), refetchInterval: READ_REFETCH_MS })
