import type { ServicePath } from '@/api/path'
import { goldenPath } from '@/test/pathFixtures'
import { buildFlow, type FlowGraph } from './flowModel'

/*
 * an internal note that is not part of this repository section 10. The owner read the loopback service on xCoder-03 as "input -> transcode ->
 * 232.101.1.1". The device routes 232.101.1.1 from the input (pass-through: its bit rate equals the input's) and routes the HD_Transcode to no
 * output. The Table view said so in the lane header ("no outputs routed"); the Flow view drew the transcode as a block with nothing after it
 * and said nothing, which reads as a missing output. A processing block whose branch the device routes to no output now says so.
 */

const DEAD = 'no-output'
const deadEnds = (g: FlowGraph) => g.hops.flatMap((h) => h.nodes.filter((n) => n.pills.some((p) => p.id === DEAD)).map((n) => `${h.vdcmName} ${n.row?.label ?? n.id}`)).sort()

/** What the stored path says: the processing blocks of every lane that is not a pass-through and holds no output and no packager. */
function expectedDeadEnds(p: ServicePath): string[] {
  const out: string[] = []
  for (const st of p.stages) {
    for (const h of st.hops) {
      for (const l of h.lanes ?? []) {
        if (l.kind === 'passthrough' || l.outputs.length > 0 || l.packagers.length > 0) continue
        for (const id of l.blocks) {
          const b = h.blocks.find((x) => x.id === id)
          if (b && ['transcode', 'encode', 'abr', 'decode'].includes(b.type)) out.push(`${h.vdcm.name} ${b.label}`)
        }
      }
    }
  }
  return out.sort()
}

describe('a processing block that feeds no output', () => {
  const p = goldenPath('checked_eunet_loopback_return', 's1')
  const g = buildFlow(p, true, { expandAll: true })

  it('the loopback service: the transcode says it feeds no output, in its pill and in the side panel', () => {
    expect(deadEnds(g)).toEqual(['CX vDCM-xCoder-03 Transcode'])
    const node = g.hops[0]?.nodes.find((n) => n.pills.some((x) => x.id === DEAD))
    const pill = node?.pills.find((x) => x.id === DEAD)
    expect(pill?.text).toBe('FEEDS NO OUTPUT')
    expect(pill?.title).toBe(
      'The device runs this processing on the input but routes none of its result to an output, so nothing it makes leaves the device. The outputs on this card come from other branches.',
    )
    expect(node?.facts.find((f) => f.label === 'Output')?.value).toBe('none: the device routes no output from this block')
  })

  it('the loopback service: 232.101.1.1 is drawn as the pass-through it is, fed from the input, and nothing follows the transcode', () => {
    const nodes = g.hops[0]?.nodes ?? []
    const out = nodes.find((n) => n.row?.label === 'OUT 232.101.1.1:50000')
    const input = nodes.find((n) => n.row?.label === 'IN 232.100.1.1:50000')
    const transcode = nodes.find((n) => n.row?.label === 'Transcode')
    expect(out?.pills.some((x) => x.text === 'PASS-THROUGH')).toBe(true)
    expect(out?.fedBy).toEqual([input?.id])
    expect(transcode?.feeds).toEqual([])
  })

  it('appears exactly where the stored path has a processing branch without outputs, and nowhere else', () => {
    for (const name of ['checked_eunet_loopback_return', 'checked_eunet_loopback_chain', 'checked_loopback_abr_packager', 'chain', 'novax', 'multiplex', 'mpts_mixed', 'v3_gold_plaza', 'pool_takeover']) {
      const path = goldenPath(name, 's1')
      expect(deadEnds(buildFlow(path, true, { expandAll: true })), name).toEqual(expectedDeadEnds(path))
    }
  })
})
