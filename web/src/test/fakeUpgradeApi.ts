import type { Backup, Plan, Storage, UpgradeJob, UpgradePackage, UpgradeTarget } from '@/api/upgrade'
import type { Vdcm } from '@/api/vdcms'
import { hasRole, type Role } from '@/domain/roles'

/*
 * Upgrade part of the fake monitor API (tests only): `/upgrade/*` and `/vdcms/{id}/backups`. It mirrors
 * internal/upgrade/http.go: engineers read, everything else needs an administrator; a job is created planned, the dry run
 * fills its pre-flight, start needs confirm and a passing pre-flight; the plan puts the standby device of a pair first.
 */

const json = (data: unknown, status = 200) => new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })
const problem = (status: number, detail: string, field?: string, message = detail) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(field && { errors: [{ field, code: 'invalid', message }] }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakeUpgradeOptions {
  packages?: UpgradePackage[]
  jobs?: UpgradeJob[]
  backups?: Backup[]
  /** Answer the preview with `warnings: null` when there is nothing to warn about, as monitors before 1.0.12 did. */
  nullWarnings?: boolean
  /** Device ids whose pre-flight blocks. */
  blocked?: string[]
  /** The monitor's answer for `/upgrade/storage` (fields override the defaults); `error` switches uploads off. */
  storage?: Partial<Storage>
  /** The whole-file SHA-256 the fake reports for a finished upload (default: the one the user entered, else 'e' x64). */
  uploadSha?: string
}

export const packageFixture = (over: Partial<UpgradePackage> = {}): UpgradePackage => ({
  id: 'p0000000-0000-0000-0000-000000000001',
  fileName: 'vdcm-installer-online-26.1.3-100.el9.zip',
  sizeBytes: 2_800_000_000,
  receivedBytes: 2_800_000_000,
  state: 'ready',
  expectedSha256: 'a'.repeat(64),
  sha256: 'a'.repeat(64),
  version: '26.1.3',
  createdBy: 'admin',
  createdAt: '2026-11-20T10:00:00Z',
  ...over,
})

export function createUpgradeApi(options: FakeUpgradeOptions = {}, ctx: { role: Role; vdcms: Vdcm[] }) {
  const packages = structuredClone(options.packages ?? [packageFixture()])
  const jobs = structuredClone(options.jobs ?? [])
  const backups = structuredClone(options.backups ?? [])
  let n = 1
  // Held chunk uploads (tests of Pause/Cancel): a PUT at or after `holdFrom` waits until `release()`.
  let holdFrom: number | undefined
  let held: Promise<void> | undefined
  let open: (() => void) | undefined

  const plan = (ids: string[], strategy: string): Plan => {
    const devs = ids.map((id) => ctx.vdcms.find((v) => v.id === id)).filter((v): v is Vdcm => v !== undefined)
    const standbyFirst = [...devs].sort((a, b) => Number(a.nodeActiveState === 'Active') - Number(b.nodeActiveState === 'Active'))
    const targets: UpgradeTarget[] = standbyFirst.map((v, i) => ({
      vdcmId: v.id,
      name: v.name,
      mgmtHost: v.mgmtHost,
      wave: strategy === 'bulk' ? 0 : i,
      haRole: v.ha.groupId === null ? 'standalone' : v.ha.role,
      ...(v.ha.groupName !== undefined && { haGroupName: v.ha.groupName }),
      wasActive: v.nodeActiveState === undefined ? null : v.nodeActiveState === 'Active',
      needsSwitchover: strategy === 'ha_rolling' && v.ha.groupId !== null && v.nodeActiveState === 'Active',
      phase: 'pending',
      state: 'waiting',
      progress: 0,
      ...(v.swVersion !== undefined && { versionBefore: v.swVersion }),
    }))
    const warnings = strategy === 'bulk' ? [`Bulk: all ${targets.length} devices restart at the same time.`] : []
    return { strategy: strategy as Plan['strategy'], targets, waves: strategy === 'bulk' ? 1 : targets.length, warnings: warnings.length === 0 && options.nullWarnings === true ? null : warnings }
  }

  function handle(method: string, path: string, query: URLSearchParams, body: unknown): Response | undefined {
    const isUpgrade = path.startsWith('/upgrade/') || /^\/vdcms\/[^/]+\/backups$/.test(path)
    if (!isUpgrade) return undefined
    if (!hasRole(ctx.role, 'engineer')) return problem(403, 'forbidden')
    const admin = hasRole(ctx.role, 'admin')
    const write = method !== 'GET' && path !== '/upgrade/plan'
    if ((write || path.endsWith('/download')) && !admin) return problem(403, 'needs an administrator')

    if (path === '/upgrade/storage')
      return json({
        dir: '/var/lib/vdcm-monitor/upgrades',
        totalBytes: 100e9,
        freeBytes: 17e9,
        maxPackageBytes: 4 * 1024 ** 3,
        minFreeBytes: 2 * 1024 ** 3,
        maxChunkBytes: 32 * 1024 ** 2,
        usedBytes: 2.8e9,
        ...options.storage,
      })
    if (path === '/upgrade/packages' && method === 'GET') return json({ items: packages })
    if (path === '/upgrade/packages' && method === 'POST') {
      const b = body as { fileName: string; sizeBytes: number; sha256?: string; version?: string }
      if (!/\.zip$/i.test(b.fileName)) return problem(422, 'the device takes a .zip installer', 'fileName')
      const p: UpgradePackage = {
        id: `up-${n++}`,
        fileName: b.fileName,
        sizeBytes: b.sizeBytes,
        receivedBytes: 0,
        state: 'uploading',
        ...(b.sha256 ? { expectedSha256: b.sha256 } : {}),
        ...(b.version ? { version: b.version } : {}),
        createdBy: 'admin',
        createdAt: '2026-11-25T10:00:00Z',
      }
      packages.unshift(p)
      return json(p, 201)
    }
    const contentMatch = /^\/upgrade\/packages\/([^/]+)\/content$/.exec(path)
    if (contentMatch && method === 'PUT') {
      const p = packages.find((x) => x.id === contentMatch[1])
      if (p === undefined) return problem(404, 'not found')
      const offset = Number(query.get('offset'))
      if (offset !== p.receivedBytes) return problem(409, 'wrong offset', 'offset', String(p.receivedBytes))
      p.receivedBytes += (body as ArrayBuffer | undefined)?.byteLength ?? 0
      if (p.receivedBytes >= p.sizeBytes) {
        const sha = options.uploadSha ?? (p.expectedSha256 ?? 'e'.repeat(64))
        if (p.expectedSha256 !== undefined && p.expectedSha256 !== sha) {
          p.state = 'failed'
          p.error = 'The SHA-256 of the file differs from the one given.'
          return problem(422, p.error, 'sha256')
        }
        p.state = 'ready'
        p.sha256 = sha
      }
      return json(p)
    }
    const oneMatch = /^\/upgrade\/packages\/([^/]+)$/.exec(path)
    if (oneMatch && method === 'GET') {
      const p = packages.find((x) => x.id === oneMatch[1])
      return p === undefined ? problem(404, 'not found') : json(p)
    }
    if (path === '/upgrade/jobs' && method === 'GET') {
      const vdcmId = query.get('vdcmId')
      return json({ items: jobs.filter((j) => vdcmId === null || j.targets.some((t) => t.vdcmId === vdcmId)) })
    }
    const backupsMatch = /^\/vdcms\/([^/]+)\/backups$/.exec(path)
    if (backupsMatch) {
      const id = backupsMatch[1] ?? ''
      if (method === 'GET') return json({ items: backups.filter((b) => b.vdcmId === id) })
      const b: Backup = { id: `b-${n++}`, vdcmId: id, fileName: `dev_${n}.tgz`, sizeBytes: 1234, sha256: 'b'.repeat(64), createdBy: 'alice', createdAt: '2026-11-23T10:00:00Z' }
      backups.unshift(b)
      return json(b, 201)
    }
    const req = body as { vdcmIds?: string[]; options?: { strategy: string; acknowledgeOnAir?: boolean }; reason?: string; packageId?: string; confirm?: boolean }
    if (path === '/upgrade/plan' || (path === '/upgrade/jobs' && method === 'POST')) {
      const strategy = req.options?.strategy ?? 'single'
      if (strategy === 'bulk' && req.options?.acknowledgeOnAir !== true) return problem(422, 'confirm the on-air impact', 'acknowledgeOnAir')
      const p = plan(req.vdcmIds ?? [], strategy)
      if (path === '/upgrade/plan') return json(p)
      if ((req.reason ?? '').trim() === '') return problem(422, 'say why', 'reason')
      const pkg = packages.find((x) => x.id === req.packageId)
      const job: UpgradeJob = {
        id: `00000000-0000-0000-0000-${String(n++).padStart(12, '0')}`,
        name: pkg?.fileName ?? 'job',
        packageId: req.packageId ?? '',
        ...(pkg !== undefined && { package: pkg }),
        options: req.options as UpgradeJob['options'],
        state: 'planned',
        reason: req.reason ?? '',
        createdBy: 'alice',
        createdAt: '2026-11-23T10:00:00Z',
        targets: p.targets,
        currentWave: 0,
      }
      jobs.unshift(job)
      return json(job, 201)
    }
    const jobMatch = /^\/upgrade\/jobs\/([^/]+)(?:\/(\w+))?$/.exec(path)
    if (jobMatch) {
      const job = jobs.find((j) => j.id === jobMatch[1])
      if (job === undefined) return problem(404, 'not found')
      switch (jobMatch[2]) {
        case undefined:
          return json(job)
        case 'events':
          return json({ items: [{ at: '2026-11-23T10:00:00Z', level: 'info', message: 'Planned by alice.' }] })
        case 'preflight':
          job.preflight = {
            at: new Date().toISOString(),
            ok: !job.targets.some((t) => options.blocked?.includes(t.vdcmId)),
            devices: job.targets.map((t) => ({
              vdcmId: t.vdcmId,
              name: t.name,
              ok: !(options.blocked ?? []).includes(t.vdcmId),
              softwareVersion: t.versionBefore ?? 'V26.01.01',
              osVersion: 'Rocky Linux 9.8',
              checks: (options.blocked ?? []).includes(t.vdcmId)
                ? [{ id: 'partner', label: 'Partner', status: 'fail', message: 'the partner is not reachable' }]
                : [
                    { id: 'reachable', label: 'Reachable', status: 'pass', message: 'Ready; the privileged account signs in.' },
                    { id: 'device_disk', label: 'Free disk on the device', status: 'unknown', message: 'The REST API does not report free disk.' },
                  ],
            })),
          }
          return json(job)
        case 'start':
          if (req.confirm !== true) return problem(422, 'send confirm: true', 'confirm')
          if (job.preflight?.ok !== true) return problem(422, 'run the pre-flight first', 'preflight')
          job.state = 'running'
          return json(job, 202)
        case 'cancel':
          job.state = 'cancelled'
          return json(job)
        case 'continue':
          job.state = 'running'
          return json(job, 202)
      }
    }
    const pkgMatch = /^\/upgrade\/packages\/([^/]+)$/.exec(path)
    if (pkgMatch && method === 'DELETE') {
      const i = packages.findIndex((p) => p.id === pkgMatch[1])
      if (i >= 0) packages.splice(i, 1)
      return new Response(null, { status: 204 })
    }
    return problem(404, 'no such upgrade route')
  }

  return {
    handle,
    packages,
    jobs,
    backups,
    /** Makes the next chunk PUTs at or after `offset` wait (answered by `release()`, or dropped by an abort). */
    holdFrom: (offset: number) => {
      holdFrom = offset
      held = new Promise<void>((resolve) => {
        open = resolve
      })
    },
    release: () => {
      holdFrom = undefined
      open?.()
    },
    /** A promise a request must wait for before the fake answers it, or undefined. */
    gate: (method: string, path: string, query: URLSearchParams): Promise<void> | undefined =>
      holdFrom !== undefined && method === 'PUT' && /\/content$/.test(path) && Number(query.get('offset')) >= holdFrom ? held : undefined,
  }
}
