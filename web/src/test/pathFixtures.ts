import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { ServicePath, SharedPath } from '@/api/path'

/**
 * A path the Go builder produced: the golden files of internal/path/testdata (scenarios chain, pair,
 * pool_takeover, ambiguous, partial, single_device, loop_through). The UI is tested against the
 * real shape, so a change to the model shows up here first.
 */
export function goldenPath(name: string, serviceId: string, patch: Partial<ServicePath> = {}): ServicePath {
  const file = resolve(dirname(fileURLToPath(import.meta.url)), '../../../internal/path/testdata', `${name}.golden.json`)
  const graph = JSON.parse(readFileSync(file, 'utf8')) as Pick<ServicePath, 'stages' | 'edges' | 'unresolved' | 'diagnostics'>
  return { serviceId, version: 7, computedAt: '2026-11-05T21:03:00.000Z', ...graph, ...patch }
}

/** The stored path of a version from before lanes: no `lanes`, no `origin`, no `lane`. */
export function withoutOrigin(path: ServicePath): ServicePath {
  const copy = structuredClone(path)
  for (const stage of copy.stages) {
    for (const hop of stage.hops) {
      delete hop.lanes
      for (const n of hop.outputs) delete n.origin
      for (const b of hop.blocks) delete b.lane
    }
  }
  for (const e of copy.edges) {
    delete e.origin
    delete e.lane
  }
  return copy
}

/**
 * The novax path with `count` more SRT outputs in the ABR lane, all from the first profile; the
 * fourth one is in ALARM. The lane then has more outputs than a card shows without folding.
 */
export function withManyOutputs(path: ServicePath, count: number): ServicePath {
  const copy = structuredClone(path)
  const hop = copy.stages[0]?.hops[0]
  const lane = hop?.lanes?.find((l) => l.id.startsWith('lane:proc:'))
  const template = hop?.outputs.find((n) => n.entity.entityId === 'n-ts-srt')
  if (!hop || !lane || !template) throw new Error('not the novax path')
  for (let i = 0; i < count; i++) {
    const id = `n-ts-x${String(i)}`
    const health = i === 3 ? 'ALARM' : 'OK'
    hop.outputs.push({
      ...structuredClone(template),
      entity: { ...template.entity, entityId: id, label: `OUT SRT listener :${String(27000 + i)}` },
      health,
    })
    lane.outputs.push(id)
    copy.edges.push({
      id: `d:n-proc>${id}`, fromEntity: 'n-proc', toEntity: id, protocol: 'SRT', label: '', active: true, health,
      ambiguous: false, origin: 'processed', lane: lane.id,
    })
  }
  lane.summary = `${String(lane.outputs.length)} outputs · 2 rungs · 1 unrouted rung`
  return copy
}

/**
 * The whole-input path of the lab case as the Go builder produces it (internal/path/testdata/shared_halcyon.golden.json):
 * a loop-through gateway (GW PC, pass-through lane) and a decoding service (DEC PC: descrambled lane and two decoders)
 * on one source. The services are renamed to `own` (the viewed one, DEC PC) and `other` (the gateway).
 */
export function goldenShared(own: string, other: string, patch: Partial<SharedPath> = {}): SharedPath {
  const file = resolve(dirname(fileURLToPath(import.meta.url)), '../../../internal/path/testdata', 'shared_halcyon.golden.json')
  const text = readFileSync(file, 'utf8').replaceAll('"svc-dec"', JSON.stringify(own)).replaceAll('"svc-gw"', JSON.stringify(other))
  return { ...(JSON.parse(text) as SharedPath), ...patch }
}
