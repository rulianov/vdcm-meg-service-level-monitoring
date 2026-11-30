import { goldenPath } from '@/test/pathFixtures'
import { buildFlow, type FlowGraph } from './flowModel'

/*
 * an internal note that is not part of this repository. The lab service "Eunet": vDCM-Source-01 -> xCoder-03 -> xCoder-02 -> xCoder-04 ->
 * xCoder-05 by multicast (one group per hop, port 50000 on every hop, pass-through), a second gateway (Source) playing the same group to
 * nobody. The goldens are the pictures of the Go builder (internal/path/eunet_test.go): `eunet_unchecked_scrambled` is what the links
 * of the old engine drew (two bogus label links into the TS file inputs close a loop), `checked_eunet_stored_links` the same links under the
 * path check, `checked_eunet_chain` the links of the fixed engine, which keeps the second gateway (it plays the group to nobody) out of the
 * service. The three have the alarms of the lab.
 */

const unchecked = () => goldenPath('eunet_unchecked_scrambled', 'eunet')
const stored = () => goldenPath('checked_eunet_stored_links', 'eunet')
const fixed = () => goldenPath('checked_eunet_chain', 'eunet')

const hopsOf = (g: FlowGraph) => g.hops.map((h) => `${String(h.stageIndex)}:${h.vdcmName}`)
const wireNames = (g: FlowGraph) => g.wires.map((w) => `${w.ends.fromDevice} > ${w.ends.toDevice}`).sort()
const chips = (g: FlowGraph) => g.hops.flatMap((h) => h.incoming.map((l) => `${h.vdcmName} <- ${l.ends.fromDevice} ${l.edge.health}`)).sort()

describe('Eunet: the links of the old engine, drawn without the check (the owner\'s screenshot)', () => {
  const g = buildFlow(unchecked(), true)

  it('draws two links of the six: the loop puts the others on the wrong side of the stage order, where they are only chips', () => {
    expect(wireNames(g)).toEqual(['CX vDCM-xCoder-02 > CX vDCM-xCoder-04', 'vDCM-Source-01 > CX vDCM-xCoder-03'])
  })

  it('hangs the alarm of xCoder-04 on both gateways, which are upstream of it, as chips, and shows xCoder-03 as the sender of an alarmed link', () => {
    expect(chips(g)).toEqual([
      'CX vDCM-xCoder-02 <- CX vDCM-xCoder-03 ALARM',
      'CX vDCM-xCoder-05 <- CX vDCM-xCoder-04 ALARM',
      'Source <- CX vDCM-xCoder-04 ALARM',
      'vDCM-Source-01 <- CX vDCM-xCoder-04 ALARM',
    ])
  })
})

describe('Eunet: the same stored links under the path check', () => {
  const p = stored()
  const g = buildFlow(p, true)

  it('draws every hop of the chain, in order, with the five devices at five stages (the gateways share the first)', () => {
    expect(hopsOf(g)).toEqual(['1:Source', '1:vDCM-Source-01', '2:CX vDCM-xCoder-03', '3:CX vDCM-xCoder-02', '4:CX vDCM-xCoder-04', '5:CX vDCM-xCoder-05'])
    expect(wireNames(g)).toEqual([
      'CX vDCM-xCoder-02 > CX vDCM-xCoder-04',
      'CX vDCM-xCoder-03 > CX vDCM-xCoder-02',
      'CX vDCM-xCoder-04 > CX vDCM-xCoder-05',
      'vDCM-Source-01 > CX vDCM-xCoder-03',
    ])
    expect(chips(g)).toEqual([])
  })

  it('says what it left out, in the path check note', () => {
    const codes = (p.diagnostics ?? []).map((d) => d.code)
    expect(codes).toEqual(['link_into_origin', 'link_into_origin'])
  })
})

describe('Eunet: the links of the fixed engine', () => {
  const p = fixed()
  const g = buildFlow(p, true)

  it('has no finding and draws the chain: five devices, five stages, four links', () => {
    expect(p.diagnostics).toBeUndefined()
    expect(hopsOf(g)).toEqual(['1:vDCM-Source-01', '2:CX vDCM-xCoder-03', '3:CX vDCM-xCoder-02', '4:CX vDCM-xCoder-04', '5:CX vDCM-xCoder-05'])
    expect(wireNames(g)).toEqual([
      'CX vDCM-xCoder-02 > CX vDCM-xCoder-04',
      'CX vDCM-xCoder-03 > CX vDCM-xCoder-02',
      'CX vDCM-xCoder-04 > CX vDCM-xCoder-05',
      'vDCM-Source-01 > CX vDCM-xCoder-03',
    ])
    expect(chips(g)).toEqual([])
  })

  it('draws each link from the output of the stage before to the input of the next one', () => {
    const stage = new Map(g.hops.map((h) => [h.key, h.stageIndex]))
    for (const w of g.wires) expect((stage.get(w.toHop) ?? 0) - (stage.get(w.fromHop) ?? 0)).toBe(1)
  })

  it('shows no alarm on the gateway or on xCoder-03, and an alarmed link only where its far end is in ALARM', () => {
    for (const name of ['vDCM-Source-01', 'CX vDCM-xCoder-03']) {
      const h = g.hops.find((x) => x.vdcmName === name)
      expect(h?.health).toBe('OK')
    }
    const byPair = new Map(g.wires.map((w) => [`${w.ends.fromDevice} > ${w.ends.toDevice}`, w.edge.health]))
    expect(byPair.get('vDCM-Source-01 > CX vDCM-xCoder-03')).toBe('OK')
    // xCoder-03 is fine; the link to xCoder-02 is alarmed because xCoder-02's input has no signal (its own root cause).
    expect(byPair.get('CX vDCM-xCoder-03 > CX vDCM-xCoder-02')).toBe('ALARM')
  })
})
