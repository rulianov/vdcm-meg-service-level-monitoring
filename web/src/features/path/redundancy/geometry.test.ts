import { goldPlaza } from '@/test/groupFixtures'
import { buildFlow, type FlowHop } from '../flowModel'
import { buildScene, type Scene } from '../redundancyScene'
import { redGeometry } from './geometry'

/*
 * The card geometry of the signal lanes: sizes are fixed, so the blocks of a card are where the layout says and the links between devices meet
 * them: every input, block and output has a port inside the card, a link from another card ends on the tile of the leg it feeds, and the reading
 * order is the legs top to bottom, then the blocks and the outputs.
 */

function sceneOf(p: Parameters<typeof buildFlow>[0], absorb = true): Scene {
  const g = buildFlow(p, true, { shared: { services: new Map(), main: 'x', relations: [] } })
  const s = buildScene(g.hops[g.hops.length - 1] as FlowHop, g, { absorb })
  if (!s) throw new Error('no scene')
  return s
}

describe('redGeometry: the ports of the card', () => {
  it('gives every input leg, block and output a port inside the card', () => {
    const geo = redGeometry(sceneOf(goldPlaza()))
    for (const id of ['x-a', 'x-b', 'x-c', 'tc', 'o-26007']) {
      const p = geo.ports.get(id)
      expect(p, id).toBeDefined()
      expect((p?.x ?? -1) >= 0 && (p?.y ?? -1) >= geo.stripH && (p?.x ?? 0) + (p?.w ?? 0) <= geo.w + 1 && (p?.y ?? 0) + (p?.h ?? 0) <= geo.h).toBe(true)
    }
    expect(geo.h).toBeGreaterThan(geo.stripH)
  })

  it('ends a link from a card that was not absorbed on the tile of the leg it feeds, not at the edge of the card', () => {
    const geo = redGeometry(sceneOf(goldPlaza(), false))
    const main = geo.ports.get('x-a')
    expect(main?.x).toBe(geo.L.legX)
    expect(main?.w).toBe(geo.o.legW)
  })

  it('lists the blocks in reading order: the device upstream, the legs top to bottom, the blocks, the output', () => {
    const geo = redGeometry(sceneOf(goldPlaza()))
    expect(geo.order.map((o) => o.id)).toEqual(['in-gp', 'tc-src', 'o-13', 'x-a', 'x-b', 'x-c', 'tc', 'o-26007'])
    expect(geo.order.slice(0, 3).every((o) => o.hop !== geo.order[3]?.hop)).toBe(true)
  })

  it('is about 1260 px wide for The Gold Plaza, a little more with the sender column', () => {
    const geo = redGeometry(sceneOf(goldPlaza()))
    expect(geo.w).toBeGreaterThan(1150)
    expect(geo.w).toBeLessThan(1450)
  })
})
