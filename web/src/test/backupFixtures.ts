import type { PathBlock, PathEdge, PathHop, PathNode, PathRole, PathStage, ServicePath, SharedPath } from '@/api/path'
import type { ServiceRelation, SharedBackup } from '@/api/relations'
import type { ServiceSummary } from '@/api/services'

/*
 * Paths for a service that has a backup service (docs/PROPOSAL_BACKUP_SERVICE.md): FIESTA is protected by Jackpot, a
 * different programme. Device "Source" sends FIESTA on 233.30.1.3:50000 and Jackpot on 233.30.1.4:50000; the xCoder takes
 * FIESTA as its main input (A) and Jackpot as the TS backup (B). They have the shape the Go builder gives the shared path
 * (`GET /services/{id}/shared-path`): every element of the backup's chain carries `services: ['jeo']`, the chain is
 * Active=false while the backup is on standby, and the envelope names the backups.
 */

export const FIESTA = 'fiesta'
export const JEO = 'jeo'

const SRC = { id: 'v-src', name: 'Source' }
const XC = { id: 'v-xc', name: 'xCoder 01' }

interface Spec {
  id: string
  label: string
  protocol?: string
  kind?: string
  role?: PathRole
  active?: boolean
  health?: string
  alarmCount?: number
  services?: string[]
}

const node = (dev: { id: string; name: string }, s: Spec): PathNode => ({
  entity: { entityId: s.id, vdcmId: dev.id, vdcmName: dev.name, kind: s.kind ?? 'source', label: s.label, protocol: s.protocol ?? 'UDP' },
  health: s.health ?? 'OK',
  role: s.role ?? 'main',
  active: s.active ?? true,
  rootCause: false,
  alarmCount: s.alarmCount ?? 0,
  ...(s.services && { services: s.services }),
})

const edge = (id: string, from: string, to: string, over: Partial<PathEdge> & { services?: string[] } = {}): PathEdge => ({
  id,
  fromEntity: from,
  toEntity: to,
  protocol: '',
  label: '',
  active: true,
  health: 'OK',
  ambiguous: false,
  ...over,
})

export interface BackupOptions {
  /** The backup is on air: its chain is drawn live. */
  active?: boolean
  /** Health of Jackpot's output on Source (the chain) and of the link into the backup input. */
  chainHealth?: string
  linkHealth?: string
  /** Health of the backup input on the xCoder. */
  inputHealth?: string
  /** The service that is protected is called this. */
  main?: string
  name?: string
}

/** FIESTA's shared path with Jackpot's chain (Source and the link into the backup input) drawn in it. */
export function fiestaWithBackup(o: BackupOptions = {}): SharedPath {
  const active = o.active === true
  const chain = [JEO]
  const jeoActive = active
  const source: PathHop = {
    vdcm: { ...SRC, reachable: true },
    leg: 'main',
    active: true,
    health: 'OK',
    inputs: [
      node(SRC, { id: 'in-fiesta', label: 'IN TSFILE :25001', protocol: 'TSFILE', services: [FIESTA] }),
      node(SRC, { id: 'in-jeo', label: 'IN TSFILE :25002', protocol: 'TSFILE', active: jeoActive, services: chain }),
    ],
    blocks: [],
    outputs: [
      node(SRC, { id: 'o-fiesta', label: 'OUT 233.30.1.3:50000', kind: 'output_ts', services: [FIESTA] }),
      node(SRC, { id: 'o-jeo', label: 'OUT 233.30.1.4:50000', kind: 'output_ts', active: jeoActive, health: o.chainHealth ?? 'OK', alarmCount: o.chainHealth ? 1 : 0, services: chain }),
    ],
    services: [FIESTA, JEO],
  }
  const tc: PathBlock = { id: 'tc', type: 'transcode', label: 'Transcode', health: 'OK', detail: { family: 'transcode', name: 'FIESTA' }, rootCause: false, alarmCount: 0, services: [FIESTA] }
  const xcoder: PathHop = {
    vdcm: { ...XC, reachable: true },
    leg: 'main',
    active: true,
    health: 'OK',
    inputs: [
      node(XC, { id: 'x-main', label: 'IN UDP 233.30.1.3:50000', active: !active, services: [FIESTA] }),
      node(XC, { id: 'x-bak', label: 'IN UDP 233.30.1.4:50000', role: 'backup', active, health: o.inputHealth ?? 'OK', alarmCount: o.inputHealth ? 1 : 0, services: [FIESTA] }),
    ],
    blocks: [tc],
    outputs: [node(XC, { id: 'o-x', label: 'OUT 235.1.1.1:50000', kind: 'output_ts', services: [FIESTA] })],
    services: [FIESTA],
  }
  const stages: PathStage[] = [
    { index: 1, redundancy: 'none', hops: [source] },
    { index: 2, redundancy: 'none', hops: [xcoder] },
  ]
  const edges: PathEdge[] = [
    edge('d:in-fiesta>o-fiesta', 'in-fiesta', 'o-fiesta', { services: [FIESTA] }),
    edge('d:in-jeo>o-jeo', 'in-jeo', 'o-jeo', { active: jeoActive, services: chain }),
    edge('x:o-fiesta>x-main', 'o-fiesta', 'x-main', { protocol: 'UDP', label: '233.30.1.3:50000', linkId: 'l-main', active: !active, services: [FIESTA] }),
    edge('x:o-jeo>x-bak', 'o-jeo', 'x-bak', { protocol: 'UDP', label: '233.30.1.4:50000', linkId: 'l-bak', active: jeoActive, health: o.linkHealth ?? 'OK', services: chain }),
    edge('d:x-main>tc', 'x-main', 'tc', { active: !active, services: [FIESTA] }),
    edge('d:x-bak>tc', 'x-bak', 'tc', { active, services: [FIESTA] }),
    edge('d:tc>o-x', 'tc', 'o-x', { services: [FIESTA] }),
  ]
  const backup: SharedBackup = { serviceId: JEO, name: o.name ?? 'Jackpot', health: o.chainHealth ?? 'OK', active, viaEntityId: 'x-bak' }
  return {
    serviceId: FIESTA,
    version: 9,
    computedAt: '2026-11-10T12:00:00.000Z',
    stages,
    edges,
    unresolved: [],
    label: '',
    services: [{ id: FIESTA, name: o.main ?? 'FIESTA', functions: ['transcode'], health: 'OK' }],
    branches: 1,
    omitted: 0,
    skipped: [],
    backups: [backup],
  }
}

/**
 * FIESTA's path when Jackpot's chain is not drawn: the xCoder backup input is Unresolved (the stored candidate is Source's
 * Jackpot output), the response has no `backups`, and, with `skipped`, says why the backup was left out.
 */
export function fiestaBackupNotDrawn(o: { skipped?: boolean } = {}): SharedPath {
  const path = fiestaWithBackup()
  const source = path.stages[0]?.hops[0]
  if (!source) throw new Error('fixture')
  // Only FIESTA's own elements are left; the backup input is unresolved.
  source.inputs = source.inputs.filter((n) => n.entity.entityId !== 'in-jeo')
  source.outputs = source.outputs.filter((n) => n.entity.entityId !== 'o-jeo')
  source.services = [FIESTA]
  path.edges = path.edges.filter((e) => e.id !== 'd:in-jeo>o-jeo' && e.id !== 'x:o-jeo>x-bak')
  path.unresolved = [
    {
      id: 'u-bak',
      side: 'upstream',
      stage: 2,
      entity: 'x-bak',
      reason: 'unmatched_service',
      candidates: [{ linkId: 'l-bak', entityId: 'o-jeo', vdcmId: SRC.id, vdcmName: SRC.name, label: 'OUT 233.30.1.4:50000', confidence: 0.99 }],
    },
  ]
  delete path.backups
  if (o.skipped) path.skipped = [{ id: JEO, name: 'Jackpot', reason: 'its path has no lane for this input' }]
  return path
}

/** The same path in the case the correlation did not match the stream at all (no relation: a service of another programme). */
export function fiestaUnresolvedNoRelation(): ServicePath {
  const { stages, edges, unresolved, serviceId, version, computedAt } = fiestaBackupNotDrawn()
  return { serviceId, version, computedAt, stages, edges, unresolved }
}

/** Jackpot's own path: Source, then the xCoder that only receives it on its backup input (the end stage). */
export function jackpotOwnPath(): ServicePath {
  const source: PathHop = {
    vdcm: { ...SRC, reachable: true },
    leg: 'main',
    active: true,
    health: 'OK',
    inputs: [node(SRC, { id: 'in-jeo', label: 'IN TSFILE :25002', protocol: 'TSFILE' })],
    blocks: [],
    outputs: [node(SRC, { id: 'o-jeo', label: 'OUT 233.30.1.4:50000', kind: 'output_ts' })],
  }
  const receiver: PathHop = {
    vdcm: { ...XC, reachable: true },
    leg: 'main',
    active: true,
    health: 'OK',
    receiveOnly: true,
    inputs: [node(XC, { id: 'x-bak', label: 'IN UDP 233.30.1.4:50000', role: 'backup', active: false })],
    blocks: [],
    outputs: [],
  }
  return {
    serviceId: JEO,
    version: 4,
    computedAt: '2026-11-10T12:00:00.000Z',
    stages: [
      { index: 1, redundancy: 'none', hops: [source] },
      { index: 2, redundancy: 'none', receiveOnly: true, hops: [receiver] },
    ],
    edges: [
      edge('d:in-jeo>o-jeo', 'in-jeo', 'o-jeo'),
      edge('x:o-jeo>x-bak', 'o-jeo', 'x-bak', { protocol: 'UDP', label: '233.30.1.4:50000', linkId: 'l-bak', active: false }),
    ],
    unresolved: [],
  }
}

const VIA = { entityId: 'x-bak', vdcmId: XC.id, vdcmName: XC.name, label: 'IN UDP 233.30.1.4:50000' }

/** FIESTA is backed up by Jackpot. */
export function backedUpBy(o: { active?: boolean; health?: string } = {}): ServiceRelation {
  return { kind: 'backed_up_by', serviceId: JEO, name: 'Jackpot', health: o.health ?? 'OK', alarmCount: 0, active: o.active === true, index: 1, via: VIA }
}

/** Jackpot is the backup of FIESTA. */
export function backupOf(o: { active?: boolean } = {}): ServiceRelation {
  return { kind: 'backup_of', serviceId: FIESTA, name: 'FIESTA', health: 'OK', alarmCount: 0, active: o.active === true, index: 1, via: VIA }
}

/** A service summary that carries its relations (the detail response and the list items do). */
export function withRelations(service: ServiceSummary, relations: ServiceRelation[]): ServiceSummary {
  return Object.assign(service, { relations })
}
