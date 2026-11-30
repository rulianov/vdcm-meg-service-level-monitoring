import { describe, expect, it } from 'vitest'
import raw from '@/test/labGoldPlaza.json'
import { buildFlow } from './flowModel'
import { buildScene } from './redundancyScene'

// The stored graph of The Gold Plaza on the lab (xCoder 01): the output group's main leg is the processing service, which also owns the
// service group, so the stored groups nest the whole input tree under the output group. The designs must still draw it (a hop the
// scene cannot draw is silently shown as the classic card: that is what the owner saw when A, B and C changed nothing).
describe('the real Gold Plaza hop', () => {
  const path = { serviceId: 'lab', version: 1, ...(raw as object) } as never
  const graph = buildFlow(path, true, { opened: new Set() } as never)
  const hop = graph.hops.find((h) => h.groups.length > 0)

  it('has a scene with the input tree beside the output group', () => {
    expect(hop).toBeDefined()
    const sc = buildScene(hop as NonNullable<typeof hop>, graph, { absorb: true })
    expect(sc).toBeDefined()
    expect(sc?.input?.g.level).toBe('svc_alternate')
    expect(sc?.out?.g.level).toBe('out_alternate')
    expect(sc?.out?.lanes.find((l) => l.processed)?.nested).toBeUndefined()
    // main + 3 backups (TS backup, programme alternate, output alternate) = 4 rows
    expect(sc?.rows).toBe(4)
    expect(sc?.all.map((g) => g.g.level)).toEqual(['input_ts', 'svc_alternate', 'out_alternate'])
  })
})
