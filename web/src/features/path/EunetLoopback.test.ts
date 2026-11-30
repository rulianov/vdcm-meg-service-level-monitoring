import type { PathLoopback } from '@/api/path'
import { goldenPath } from '@/test/pathFixtures'
import { buildFlow, type FlowGraph } from './flowModel'
import { LOOPBACK_MARK, loopbackNoteText, loopbackSentence, loopbacksByEntity } from './loopback'
import { buildModel, pathAsText } from './model'

/*
 * an internal note that is not part of this repository. On 2026-11-23 the owner turned on a loopback on xCoder-03 of the lab service "Eunet": a
 * second input of xCoder-03 takes its own output 232.100.1.1:50000 back and transcodes it to 232.101.1.1:50000. The correlation makes no link of
 * it (one device), so that input starts a service of its own. The goldens are the pictures of the Go builder (internal/path/loopback_test.go):
 * `checked_eunet_loopback_chain` is the chain after the loopback, `checked_eunet_loopback_return` the service the loopback starts.
 */

const chain = () => goldenPath('checked_eunet_loopback_chain', 'eunet')
const loop = () => goldenPath('checked_eunet_loopback_return', 'loop')
const fixed = () => goldenPath('checked_eunet_chain', 'eunet')

const hopsOf = (g: FlowGraph) => g.hops.map((h) => `${String(h.stageIndex)}:${h.vdcmName}`)
const wireNames = (g: FlowGraph) => g.wires.map((w) => `${w.ends.fromDevice} > ${w.ends.toDevice}`).sort()
const chips = (g: FlowGraph) => g.hops.flatMap((h) => h.incoming.map((l) => `${h.vdcmName} <- ${l.ends.fromDevice}`)).sort()
const marked = (g: FlowGraph) =>
  g.hops.flatMap((h) => h.nodes.filter((n) => n.pills.some((p) => p.id === 'loopback')).map((n) => `${h.vdcmName} ${n.row?.label ?? n.id}`))

describe('Eunet after the loopback: the chain', () => {
  const p = chain()
  const g = buildFlow(p, true)

  it('keeps its picture: five devices at five stages, the four links of the chain as wires, no chip, no finding', () => {
    const before = buildFlow(fixed(), true)
    expect(hopsOf(g)).toEqual(['1:vDCM-Source-01', '2:CX vDCM-xCoder-03', '3:CX vDCM-xCoder-02', '4:CX vDCM-xCoder-04', '5:CX vDCM-xCoder-05'])
    expect(hopsOf(g)).toEqual(hopsOf(before))
    expect(wireNames(g)).toEqual(wireNames(before))
    expect(chips(g)).toEqual([])
    expect(p.diagnostics).toBeUndefined()
  })

  it('marks the output of xCoder-03 that the device takes back, and nothing else; the return is no wire', () => {
    expect(marked(g)).toEqual(['CX vDCM-xCoder-03 OUT 232.100.1.1:50000'])
    const node = g.hops.flatMap((h) => h.nodes).find((n) => n.pills.some((x) => x.id === 'loopback'))
    const pill = node?.pills.find((x) => x.id === 'loopback')
    expect(pill?.text).toBe(LOOPBACK_MARK)
    expect(pill?.title).toBe(
      'Looped back: CX vDCM-xCoder-03 also takes this output back in on its own input 232.100.1.1:50000, for the service Eunet. That return is not a step of this path.',
    )
    expect(node?.facts.find((f) => f.label === 'Loopback')?.value).toBe(pill?.title)
    expect(g.wires.every((w) => w.ends.fromDevice !== w.ends.toDevice)).toBe(true)
  })

  it('says it in "Path as text", on the line after the output, on the card of xCoder-03 only', () => {
    const hops = pathAsText(p)
    const x03 = hops.find((h) => h.heading.includes('CX vDCM-xCoder-03'))
    const at = x03?.lines.findIndex((l) => l.startsWith('Output: OUT 232.100.1.1:50000')) ?? -1
    expect(at).toBeGreaterThanOrEqual(0)
    expect(x03?.lines[at + 1]).toMatch(/^Looped back: CX vDCM-xCoder-03 also takes this output back in on its own input 232\.100\.1\.1:50000, for the service Eunet/)
    const others = hops.filter((h) => h !== x03).flatMap((h) => h.lines)
    expect(others.filter((l) => l.startsWith('Looped back'))).toEqual([])
  })

  it('puts the sentence on the row of the table view', () => {
    const rows = buildModel(p, true, { expandAll: true }).hops.flatMap((h) => h.rows)
    expect(rows.filter((r) => r.loopback).map((r) => `${r.vdcmName} ${r.label}`)).toEqual(['CX vDCM-xCoder-03 OUT 232.100.1.1:50000'])
  })
})

describe('Eunet after the loopback: the service the loopback starts', () => {
  const p = loop()
  const g = buildFlow(p, true)

  it('is one card on xCoder-03 with no wire, and its input says where its stream comes from', () => {
    expect(hopsOf(g)).toEqual(['1:CX vDCM-xCoder-03'])
    expect(g.wires).toEqual([])
    expect(p.unresolved).toEqual([])
    expect(marked(g)).toEqual(['CX vDCM-xCoder-03 IN 232.100.1.1:50000'])
    const pill = g.hops[0]?.nodes.find((n) => n.row?.label === 'IN 232.100.1.1:50000')?.pills.find((x) => x.id === 'loopback')
    expect(pill?.title).toBe(
      "Looped back: this input takes back CX vDCM-xCoder-03's own output 232.100.1.1:50000 (in the service Eunet). Nothing else feeds it.",
    )
  })

  it('says it in "Path as text" after the input', () => {
    const lines = pathAsText(p)[0]?.lines ?? []
    const at = lines.findIndex((l) => l.startsWith('Input: IN 232.100.1.1:50000'))
    expect(lines[at + 1]).toMatch(/^Looped back: this input takes back CX vDCM-xCoder-03's own output/)
  })
})

describe('loopback words', () => {
  const ref = (id: string, label: string, kind: string) => ({ entityId: id, vdcmId: 'v', vdcmName: 'Gateway', kind, label, protocol: 'UDP' })
  const lb = (side: PathLoopback['side'], services?: PathLoopback['services']): PathLoopback => ({
    id: 'lb:o>i',
    side,
    output: ref('o', 'OUT 233.31.1.1:50000', 'output_ts'),
    input: ref('i', 'IN 233.31.1.1:50000', 'source'),
    address: '233.31.1.1:50000',
    ...(services && { services }),
  })

  it('marks both ends when the path holds both, and only its own end otherwise', () => {
    expect([...loopbacksByEntity({ loopbacks: [lb('both')] }).keys()].sort()).toEqual(['i', 'o'])
    expect([...loopbacksByEntity({ loopbacks: [lb('output')] }).keys()]).toEqual(['o'])
    expect([...loopbacksByEntity({ loopbacks: [lb('input')] }).keys()]).toEqual(['i'])
    expect(loopbacksByEntity({}).size).toBe(0)
  })

  it('says when the input that takes the output back is part of no service, and names several services in a list', () => {
    expect(loopbackSentence(lb('output'), 'output')).toContain('on its own input 233.31.1.1:50000, which is part of no service.')
    expect(loopbackSentence(lb('output', [{ id: 'a', name: 'AP Bot' }, { id: 'b', name: 'Bio' }, { id: 'c', name: 'Cat' }]), 'output')).toContain(
      'for the service AP Bot, Bio and Cat.',
    )
    expect(loopbackSentence(lb('both'), 'input')).toBe("Looped back: this input takes back Gateway's own output 233.31.1.1:50000. Nothing else feeds it.")
    expect(loopbackNoteText(lb('both'))).toBe('Gateway takes its own output 233.31.1.1:50000 back in on its input 233.31.1.1:50000')
  })
})
