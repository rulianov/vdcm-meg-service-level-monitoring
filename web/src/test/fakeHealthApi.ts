import type {
  AppView,
  HostView,
  HostEvent,
  InterfaceView,
  BondView,
  LicenceView,
  ProcessRow,
  ProcessingStatus,
  VdcmApplication,
  VdcmHealth,
  VdcmInterfaces,
  VdcmLicences,
  VdcmProcesses,
} from '@/api/vdcmHealth'

/*
 * vDCM health part of the fake monitor API (tests only). It mirrors internal/health/http.go: viewer reads of
 * `/vdcms/{id}/health|interfaces|processes|licences|application`, 404 for an unknown vDCM, and an empty
 * answer (null `observedAt`, empty lists) for a vDCM that has not been scraped yet.
 *
 * Unless a fixture says otherwise its figures come from the real capture of the reference host 192.0.2.101
 * (reference/captures): bond0 with two active members, enp1s0f1 down, 26 process groups. Figures that no
 * capture has (rates, restarts, link loss, expiry close to now) are marked SYNTHETIC where they are built.
 */

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface HealthFixture {
  summary?: Partial<VdcmHealth>
  interfaces?: Partial<VdcmInterfaces>
  processes?: Partial<VdcmProcesses>
  licences?: Partial<VdcmLicences>
  application?: Partial<VdcmApplication>
}

export interface FakeHealthOptions {
  /** By vDCM id. A vDCM without an entry has not been scraped: every read answers empty. */
  vdcms?: Record<string, HealthFixture>
  /** The vDCM ids that exist; defaults to the ones with a fixture plus 'a'. */
  known?: string[]
}

const T0 = '2026-11-06T06:00:00.000Z'

/** The host of 192.0.2.101 as the real capture gives it (scrape of 2026-11-06). SYNTHETIC: busy share and the clock skew. */
export function hostFixture(patch: Partial<HostView> = {}): HostView {
  return {
    observedAt: T0,
    bootTime: '2026-10-26T04:39:48.000Z',
    uptimeSeconds: 954194,
    os: 'Rocky Linux 9.8 (Blue Onyx)',
    kernel: '5.14.0-687.49.1.el9_8.x86_64',
    hostname: 'costa-mesa-vdcm-bm-03',
    cpu: { cores: 88, busyPercent: 61.4, busyCores: 54 },
    load: { load1: 81.68, load5: 73.96, load15: 73.39, perCore: 0.93 },
    memory: { totalBytes: 66952204288, availableBytes: 38685315072, usedPercent: 42.2, swapTotalBytes: 11903430656, swapFreeBytes: 11903430656 },
    disks: [
      { mountpoint: '/', device: '/dev/mapper/rl-root', fstype: 'ext4', sizeBytes: 103755554816, availBytes: 57329131520, usedPercent: 41.8 },
      { mountpoint: '/boot', device: '/dev/sda1', fstype: 'ext4', sizeBytes: 1020702720, availBytes: 557346816, usedPercent: 41.3 },
      { mountpoint: '/data', device: '192.0.2.19:/export/data-01', fstype: 'nfs', sizeBytes: 55999995052032, availBytes: 49951148081152, usedPercent: 10.8 },
    ],
    temperatures: {
      sensors: 47,
      hottest: { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 'temp1', label: 'Package id 0', celsius: 65, critCelsius: 93, maxCelsius: 83 },
      cpu: { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 'temp1', label: 'Package id 0', celsius: 65, critCelsius: 93, maxCelsius: 83 },
    },
    timeSync: { synced: true, estimatedErrorSeconds: 0.000022, chronyOffsetSeconds: -0.000016, sources: [{ remoteIp: '192.0.2.26', offsetSeconds: -0.000016 }] },
    memoryErrors: { correctable: 0, uncorrectable: 0 },
    ...patch,
  }
}

/** The five interfaces of the reference host. SYNTHETIC: the rates. */
export function interfacesFixture(): { interfaces: InterfaceView[]; bonds: BondView[] } {
  const base = { carrierChanges: 1, rxBytes: 0, txBytes: 0, rxErrors: 0, txErrors: 0, rxDrops: 0, txDrops: 0 }
  return {
    interfaces: [
      { ...base, name: 'bond0', state: 'up', kind: 'bond', role: 'master', speedMbps: 10000, carrierChanges: 2, rxBps: 64.1e6, txBps: 31.9e6, rxErrorsPerS: 0, txErrorsPerS: 0, rxDropsPerS: 0, txDropsPerS: 0 },
      { ...base, name: 'enp10s0', state: 'up', kind: 'physical', role: 'member', bond: 'bond0', speedMbps: 10000, rxBps: 0, txBps: 0 },
      { ...base, name: 'enp1s0f0', state: 'up', kind: 'physical', role: 'standalone', speedMbps: 1000, carrierChanges: 2, rxDrops: 2, rxBps: 0.2e6, txBps: 0.1e6 },
      { ...base, name: 'enp1s0f1', state: 'down', kind: 'physical', role: 'standalone' },
      { ...base, name: 'enp9s0', state: 'up', kind: 'physical', role: 'member', bond: 'bond0', speedMbps: 10000, carrierChanges: 3, rxBps: 64.1e6, txBps: 31.9e6 },
    ],
    bonds: [{ name: 'bond0', activeMembers: 2, configuredMembers: 2, degraded: false, members: ['enp10s0', 'enp9s0'] }],
  }
}

/** A handful of the 26 process groups of the reference host (real counts, threads and memory). SYNTHETIC: rates and restarts. */
export function processesFixture(): ProcessRow[] {
  const row = (name: string, count: number, threads: number, rssBytes: number, extra: Partial<ProcessRow> = {}): ProcessRow => ({
    name,
    count,
    threads,
    running: true,
    rssBytes,
    vmsBytes: rssBytes * 10,
    cpuTime: 1e6,
    core: name.startsWith('DCM_'),
    upSince: '2026-11-05T22:00:00.000Z',
    upSinceExact: false,
    restarts24h: 0,
    restarts7d: 0,
    ...extra,
  })
  return [
    row('DCM_IO xgress', 1, 375, 6172557312, { cpuRate: 212 }),
    row('DCM_MFP', 1, 175, 4198907904, { cpuRate: 890 }),
    row('DCM_Nginx', 91, 91, 721e6),
    row('proc_DCM_PACKAGER', 1, 14, 57e6, { restarts24h: 1, restarts7d: 1, lastRestartAt: '2026-11-06T05:02:00.000Z', upSince: '2026-11-06T05:02:00.000Z', upSinceExact: true }),
  ]
}

export function licenceFixture(patch: Partial<LicenceView> = {}): LicenceView {
  return {
    observedAt: T0,
    mode: 'managed',
    state: 'authorized',
    type: 'timeLimited',
    serverId: '30E38462D9DFAF6',
    serverVersion: '18.01.00',
    hostId: '0000FCH2216V1QL',
    deployMode: 'bareMetal',
    expiresInSeconds: 92268263,
    expiresAt: '2029-10-31T10:00:00.000Z',
    expiringSoon: false,
    evalSecondsLeft: 1296000,
    functions: [
      { name: 'SRT Receiver - Feeder per stream', tag: 'VDCM_XGRESS_P1', count: 22, entitlement: 550, available: 0 },
      { name: 'VDCM-PLATFORM', tag: 'VDCM_PLATFORM', count: 1, entitlement: 1, available: 0 },
    ],
    ...patch,
  }
}

export function appFixture(patch: Partial<AppView> = {}): AppView {
  return {
    observedAt: T0,
    node: { active: true, activeState: 'Active', activeForSeconds: 525871, operationalFailure: false, operationalFailureNow: false },
    xgress: { operationalFailure: false },
    vmfp: { operationalFailure: false },
    ports: [{ interface: 'Data1', number: 0, name: '198.51.100.12', streaming: 'Active', linkLoss: false }],
    ...patch,
  }
}

export function processingFixture(patch: Partial<ProcessingStatus> & { entityId: string; name: string }): ProcessingStatus {
  return { kind: 'processing_service', family: 'abr', inputPresent: true, processingActive: true, serviceLoss: false, at: T0, ...patch }
}

/** A complete fixture of the reference host for the vDCM with this health. */
export function healthyHost(patch: HealthFixture = {}): HealthFixture {
  const { interfaces, bonds } = interfacesFixture()
  return {
    summary: {
      host: hostFixture(),
      clock: { skewMs: 120, checkedAt: T0 },
      interfaces: { total: 5, up: 4, down: 1 },
      processes: { total: 4, running: 4, stopped: 0, restarts24h: 1 },
      licence: { state: 'authorized', type: 'timeLimited', expiresAt: '2029-10-31T10:00:00.000Z', expiresInSeconds: 92268263, expiringSoon: false },
      application: { nodeState: 'Active', operationalFailure: false, portsLinkLoss: 0, proxiesDown: 0, packagersAlarmed: 0, processingProblems: 0 },
      events: [],
      observed: { host: T0, application: T0, licence: T0 },
      ...patch.summary,
    },
    interfaces: { observedAt: T0, interfaces, bonds, ...patch.interfaces },
    processes: { observedAt: T0, processes: processesFixture(), events: [], bootTime: '2026-10-26T04:39:48.000Z', ...patch.processes },
    licences: { observedAt: T0, licence: licenceFixture(), ...patch.licences },
    application: { observedAt: T0, application: appFixture(), ...patch.application },
  }
}

export function createHealthApi(options: FakeHealthOptions = {}, env: { unauthorized: () => boolean; vdcmIds: () => string[] }) {
  const reads: string[] = []
  const state = {
    /** Status of every health read; anything but 200 answers a problem, as a failing monitor does. */
    status: 200,
  }

  function handle(method: string, path: string): Response | null {
    const seg = path.split('/').filter(Boolean)
    if (method !== 'GET' || seg[0] !== 'vdcms' || seg.length !== 3) return null
    const leaf = seg[2]
    if (!['health', 'interfaces', 'processes', 'licences', 'application'].includes(leaf ?? '')) return null
    if (env.unauthorized()) return problem(401, 'sign in')
    const id = seg[1] ?? ''
    reads.push(`${id}/${leaf ?? ''}`)
    if (state.status !== 200) return problem(state.status, 'could not read the device health')
    const known = options.known ?? [...Object.keys(options.vdcms ?? {}), ...env.vdcmIds()]
    if (!known.includes(id)) return problem(404, 'no such device')
    const fx = options.vdcms?.[id]
    const empty = { vdcmId: id, observedAt: null }
    switch (leaf) {
      case 'health': {
        const base: VdcmHealth = {
          vdcmId: id, name: id, health: 'OK', reasons: [], host: null, hostStale: false, events: [],
          observed: { host: null, application: null, licence: null },
        }
        return Response.json({ ...base, ...fx?.summary })
      }
      case 'interfaces':
        return Response.json({ ...empty, stale: false, interfaces: [], bonds: [], ...fx?.interfaces })
      case 'processes':
        return Response.json({ ...empty, stale: false, processes: [], events: [], ...fx?.processes })
      case 'licences':
        return Response.json({ ...empty, licence: null, ...fx?.licences })
      default:
        return Response.json({ ...empty, application: null, ...fx?.application })
    }
  }

  return { handle, reads, state }
}

export type { HostEvent }
