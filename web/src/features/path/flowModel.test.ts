import { readdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { ServicePath } from '@/api/path'
import { megContext, megDecoderFailure, megGridcast, megWithPlayout, mainBackupInput, sourceMuxGatewayDecoder, sourceTwoFilesPaired, sourceTwoFilesStored, threeAlternateInputs, threeInputsToMux } from '@/test/flowFixtures'
import { goldenPath, withManyOutputs } from '@/test/pathFixtures'
import { FLOW_MAX_NODES, buildFlow, edgeSentence, flowNodeOf, foldKeyOf, nodeSentence, traceAcross, traceOf, wireLabel, wireText, type FlowGraph, type FlowHop, type FlowWire } from './flowModel'
import { buildModel, laneKey } from './model'

const ctx = megContext()
const hopOf = (g: FlowGraph, i = 0): FlowHop => {
  const h = g.hops[i]
  if (!h) throw new Error('no hop')
  return h
}
const node = (hop: FlowHop, id: string) => {
  const n = hop.nodes.find((x) => x.id === id)
  if (!n) throw new Error(`no node ${id}`)
  return n
}
const edge = (hop: FlowHop, id: string) => {
  const e = hop.edges.find((x) => x.id === id)
  if (!e) throw new Error(`no edge ${id}`)
  return e
}
const pill = (hop: FlowHop, id: string, pillId: string) => node(hop, id).pills.find((p) => p.id === pillId)

describe('buildFlow: MEG Gridcast, the lab case', () => {
  const flow = buildFlow(megGridcast(), true, { shared: ctx })
  const hop = hopOf(flow)

  it('draws the stored graph as functional blocks: one input, four branches, five outputs', () => {
    expect(flow.hops).toHaveLength(1)
    expect(hop.vdcmName).toBe('MEG Gridcast')
    // The pass-through block is a wire, not a step: it is not a node.
    expect(hop.nodes.map((n) => n.id)).toEqual([
      'src',
      'blk:protocol_conversion:lt',
      'lt',
      'blk:descrambling:d-dec0',
      'd-ts-asi',
      'd-ts-udp',
      'd-proc0',
      'd-dec0',
      'd-proc1',
      'd-dec1',
    ])
    // In the order of the model: the input's wires first, then each branch.
    expect(hop.edges.map((e) => `${e.from}>${e.to}`)).toEqual([
      'src>blk:protocol_conversion:lt',
      'src>blk:descrambling:d-dec0',
      'src>d-proc0',
      'src>d-proc1',
      'blk:protocol_conversion:lt>lt',
      'blk:descrambling:d-dec0>d-ts-asi',
      'blk:descrambling:d-dec0>d-ts-udp',
      'd-proc0>d-dec0',
      'd-proc1>d-dec1',
    ])
    expect(flow.nodeCount).toBe(10)
  })

  it('remembers the pass-through that a wire stands for, and says what a block is in its own words', () => {
    expect(edge(hop, 'c:src>blk:protocol_conversion:lt').via).toEqual(['Passthrough'])
    expect(edge(hop, 'd:src>d-proc0').via).toEqual([])
    const conv = node(hop, 'blk:protocol_conversion:lt')
    expect(conv.title).toBe('Protocol conversion')
    expect(conv.param).toBe('HTTP → UDP')
    expect(node(hop, 'd-proc1').param).toBe('Halcyon Channel#1')
    expect(node(hop, 'd-ts-asi').title).toBe('OUT ASI ASI_P4')
    expect(node(hop, 'd-dec0').title).toBe('OUT SDI SDI3')
    expect(node(hop, 'd-dec1').title).toBe('OUT HDMI HDMI-1')
  })

  it('marks where an output comes from, and who owns each lane', () => {
    expect(pill(hop, 'lt', 'origin')?.text).toBe('PASS-THROUGH')
    expect(pill(hop, 'd-ts-udp', 'origin')?.text).toBe('DESCRAMBLED')
    expect(pill(hop, 'd-dec0', 'origin')?.text).toBe('DECODED')
    expect(pill(hop, 'lt', 'origin')?.inferred).toBe(false)
    expect(node(hop, 'src').owners.map((o) => o.functions)).toEqual(['DEC PC', 'GW PC'])
    expect(node(hop, 'lt').owners.map((o) => o.functions)).toEqual(['GW PC'])
    expect(node(hop, 'd-dec1').owners.map((o) => o.functions)).toEqual(['DEC PC'])
  })

  it('labels the input ABR2TS, as inferred from its HTTP transport, never as a stored fact', () => {
    const abr = pill(hop, 'src', 'abr2ts')
    expect(abr).toMatchObject({ text: 'ABR2TS', inferred: true })
    expect(abr?.title).toMatch(/Inferred.*HTTP/)
    expect(node(hop, 'src').facts).toContainEqual(expect.objectContaining({ label: 'Input type', basis: 'inferred' }))
    expect(nodeSentence(hop, node(hop, 'src'))).toContain('ABR2TS (inferred)')
  })

  it('draws the lock only where it can be inferred: into and out of the descrambler', () => {
    expect(edge(hop, 'd:src>blk:descrambling:d-dec0').lock).toBe('scrambled')
    expect(edge(hop, 'd:blk:descrambling:d-dec0>d-ts-asi').lock).toBe('clear')
    expect(edge(hop, 'd:blk:descrambling:d-dec0>d-ts-udp').lock).toBe('clear')
    // A pass-through lane and a decoder lane are unknown: no lock, not "clear".
    for (const id of ['c:src>blk:protocol_conversion:lt', 'd:blk:protocol_conversion:lt>lt', 'd:src>d-proc0', 'd:d-proc0>d-dec0']) {
      expect(edge(hop, id).lock).toBeUndefined()
    }
    expect(edgeSentence(hop, edge(hop, 'd:src>blk:descrambling:d-dec0'))).toContain('scrambled stream (inferred)')
  })

  it('has no alarm of its own to show on a descrambler or a protocol conversion, and says so', () => {
    expect(node(hop, 'blk:descrambling:d-dec0').facts).toContainEqual(expect.objectContaining({ label: 'Own alarms', basis: 'stored' }))
    expect(node(hop, 'blk:protocol_conversion:lt').facts.some((f) => f.label === 'Own alarms')).toBe(true)
    expect(hop.nodes.every((n) => n.health === 'OK' && n.affected === undefined && !n.standby)).toBe(true)
    expect(hop.edges.every((e) => e.state === 'ok')).toBe(true)
  })

  it('reads the same way for a screen reader: what it is, state, owner, what feeds it and what it feeds', () => {
    const s = nodeSentence(hop, node(hop, 'blk:descrambling:d-dec0'))
    expect(s).toContain('Descrambling, processing block, status OK')
    expect(s).toContain('owner Halcyon Channel (DEC PC)')
    expect(s).toContain('fed by IN HTTP :25000')
    expect(s).toContain('feeds OUT ASI ASI_P4; OUT 224.223.222.1:2000')
  })
})

describe('buildFlow: a failing decoder', () => {
  const flow = buildFlow(megDecoderFailure(), true, { shared: ctx })
  const hop = hopOf(flow)

  it('breaks the wire out of the failed block and marks what follows it AFFECTED, as inferred', () => {
    expect(node(hop, 'd-proc0')).toMatchObject({ health: 'ALARM', rootCause: true })
    expect(edge(hop, 'd:d-proc0>d-dec0').state).toBe('broken')
    const affected = node(hop, 'd-dec0')
    expect(affected.affected).toEqual({ by: 'd-proc0', byLabel: 'Decode', basis: 'inferred' })
    expect(pill(hop, 'd-dec0', 'affected')).toMatchObject({ text: 'AFFECTED', inferred: true })
    expect(nodeSentence(hop, affected)).toContain('affected by Decode (inferred)')
  })

  it('never changes a stored health: AFFECTED is a presentation', () => {
    expect(node(hop, 'd-dec0').health).toBe('OK')
    const stored = megDecoderFailure().stages[0]?.hops[0]?.outputs.find((o) => o.entity.entityId === 'd-dec0')
    expect(stored?.health).toBe('OK')
  })

  it('does not bleed into the other branches or the other service', () => {
    for (const id of ['lt', 'd-ts-asi', 'd-ts-udp', 'd-dec1', 'd-proc1', 'blk:descrambling:d-dec0', 'blk:protocol_conversion:lt', 'src']) {
      expect(node(hop, id).affected, id).toBeUndefined()
    }
    expect(edge(hop, 'd:src>d-proc0').state).toBe('ok')
    expect(edge(hop, 'd:src>d-proc1').state).toBe('ok')
    expect(edge(hop, 'd:d-proc1>d-dec1').state).toBe('ok')
  })

  it('draws a decoder fed from the descrambler only if the stored graph says so (it does not)', () => {
    expect(node(hop, 'd-proc0').fedBy).toEqual(['src'])
    expect(node(hop, 'blk:descrambling:d-dec0').feeds).toEqual(['d-ts-asi', 'd-ts-udp'])
  })

  it('keeps a failure inside the service that owns it, also when the wires are shared', () => {
    // The shared input fails: it is the origin for both services, so both branches are affected.
    const path = megGridcast()
    const src = path.stages[0]?.hops[0]?.inputs[0]
    if (!src) throw new Error('fixture')
    src.health = 'ALARM'
    src.alarmCount = 1
    src.rootCause = true // a loss alarm with nothing upstream: the stored root cause
    const h = hopOf(buildFlow(path, true, { shared: ctx }))
    expect(edge(h, 'd:src>d-proc0').state).toBe('broken')
    expect(node(h, 'd-dec0').affected?.by).toBe('src')
    expect(node(h, 'lt').affected?.by).toBe('src')
    // A failure owned by the decoder service only never reaches the gateway's wires, whatever the ids.
    const own = hopOf(buildFlow(megDecoderFailure(), true, { shared: ctx }))
    expect(node(own, 'lt').affected).toBeUndefined()
  })
})

describe('buildFlow: a failure upstream that the path already knows', () => {
  it('uses the stored affectedBy as a stored fact, with the stored root cause on its input', () => {
    const hop = hopOf(buildFlow(goldenPath('chain', 's1'), true), 1)
    const input = hop.nodes.find((n) => n.kind === 'input')
    expect(input?.affected?.basis).toBe('stored')
    expect(input?.pills.find((p) => p.id === 'affected')?.inferred).toBe(false)
    const first = hopOf(buildFlow(goldenPath('chain', 's1'), true), 0)
    expect(first.nodes.find((n) => n.rootCause)?.pills.some((p) => p.id === 'root')).toBe(true)
  })
})

describe('buildFlow: main and backup input of one device', () => {
  const hop = hopOf(buildFlow(mainBackupInput(), true))

  it('draws both inputs into the one chain, the backup as standby', () => {
    expect(hop.nodes.map((n) => n.id)).toEqual(['in-m', 'in-k', 'tc', 'o-1'])
    expect(node(hop, 'in-m').standby).toBe(false)
    expect(node(hop, 'in-k').standby).toBe(true)
    expect(pill(hop, 'in-k', 'standby')?.text).toBe('STANDBY')
    expect(edge(hop, 'd:in-m>tc').state).toBe('ok')
    expect(edge(hop, 'd:in-k>tc')).toMatchObject({ state: 'standby', active: false })
    // The carrying wire onward stays solid.
    expect(edge(hop, 'd:tc>o-1').state).toBe('ok')
  })

  it('letters the inputs and names their role, with the active one marked', () => {
    expect(node(hop, 'in-m').letter).toBe('A')
    expect(node(hop, 'in-k').letter).toBe('B')
    expect(pill(hop, 'in-m', 'role')?.text).toBe('A · MAIN')
    expect(pill(hop, 'in-k', 'role')?.text).toBe('B · BACKUP')
    expect(node(hop, 'in-m').param).toBe('SRT · main · active')
    expect(node(hop, 'in-k').param).toBe('SRT · backup · standby')
  })

  it('is not a multiplexer: the backup is a different role, and the pass-through draws no mux label', () => {
    expect(hop.nodes.some((n) => n.pills.some((p) => p.id === 'mux'))).toBe(false)
  })

  it('keeps a standby device (a whole hop) standby', () => {
    const hops = buildFlow(goldenPath('pair', 's1'), true).hops
    const main = hops.find((h) => h.key === '1:v-m')
    expect(main?.active).toBe(false)
    expect(main?.nodes.every((n) => n.standby)).toBe(true)
    expect(main?.edges.every((e) => e.state === 'standby')).toBe(true)
  })
})

describe('buildFlow: three inputs into one multiplexer', () => {
  const hop = hopOf(buildFlow(threeInputsToMux(), true))

  it('draws a multiplexer where the path stores one: the output TS carries services of three inputs (origin.feeders)', () => {
    const mux = node(hop, 'blk:passthrough:mx')
    expect(mux).toMatchObject({ title: 'Multiplexer', param: '3 inputs → 1 output', icon: 'mux', pairing: undefined })
    // Stored, not inferred: the output says which inputs its services come from.
    expect(pill(hop, 'blk:passthrough:mx', 'mux')).toMatchObject({ text: 'MUX', inferred: false })
    expect(mux.facts).toContainEqual(expect.objectContaining({ label: 'Multiplexer', basis: 'stored' }))
    expect(mux.facts[0]?.value).toContain('stores this step as Passthrough')
    expect(hop.edges.map((e) => `${e.from}>${e.to}`)).toEqual(['in-a>blk:passthrough:mx', 'in-b>blk:passthrough:mx', 'in-c>blk:passthrough:mx', 'blk:passthrough:mx>o-mx'])
    expect(hop.edges.every((e) => e.pairing === 'stored')).toBe(true)
    expect(hop.pairingNotes).toEqual([])
  })

  it('keeps each input its own health: the warning stays on its input', () => {
    expect(node(hop, 'in-b').health).toBe('WARNING')
    expect(node(hop, 'in-a').health).toBe('OK')
    expect(node(hop, 'o-mx').affected).toBeUndefined()
    expect(pill(hop, 'o-mx', 'origin')?.text).toBe('PASS-THROUGH')
  })

  it('draws no multiplexer for the same inputs without feeders: they are alternate legs of one output', () => {
    const alt = hopOf(buildFlow(threeAlternateInputs(), true))
    expect(alt.nodes.some((n) => n.pills.some((p) => p.id === 'mux') || n.title === 'Multiplexer')).toBe(false)
    // The pass-through is a wire; every input is joined to the one output, which is what the path stores.
    expect(alt.nodes.map((n) => n.id)).toEqual(['in-a', 'in-b', 'in-c', 'o-mx'])
    expect(alt.pairingNotes).toEqual([])
  })

  it('contracts a pass-through with one feeder, which is no mux', () => {
    const single = hopOf(buildFlow(goldenPath('live_live', 's1'), true))
    expect(single.nodes.map((n) => n.id)).toEqual(['a-src', 'a-ts'])
    expect(single.edges[0]).toMatchObject({ from: 'a-src', to: 'a-ts', via: ['Passthrough'] })
  })

  it('draws the multiplexer of the engine golden, from what the engine stored', () => {
    const h = hopOf(buildFlow(goldenPath('multiplex', 's1'), true))
    expect(h.nodes.filter((n) => n.title === 'Multiplexer')).toHaveLength(1)
    expect(h.nodes.find((n) => n.title === 'Multiplexer')?.param).toBe('2 inputs → 1 output')
  })
})

describe('buildFlow: the Source device, two files and two outputs', () => {
  describe('as the engine stores it now: one lane per file', () => {
    const hop = hopOf(buildFlow(sourceTwoFilesPaired(), true))

    it('draws two parallel chains and no multiplexer: each file to its own output', () => {
      expect(hop.nodes.some((n) => n.title === 'Multiplexer' || n.pills.some((p) => p.id === 'mux'))).toBe(false)
      expect(hop.edges.map((e) => `${e.from}>${e.to}`).sort()).toEqual([
        'blk:protocol_conversion:src:f-25013>o-233-32',
        'blk:protocol_conversion:src:f-25016>o-233-33',
        'f-25013>blk:protocol_conversion:src:f-25013',
        'f-25016>blk:protocol_conversion:src:f-25016',
      ])
      expect(hop.edges.every((e) => e.pairing === 'stored')).toBe(true)
      expect(hop.pairingNotes).toEqual([])
      expect(hop.nodes.every((n) => n.pairing === undefined && !n.pills.some((p) => p.id === 'pairing'))).toBe(true)
    })

    it('says nothing is joined across the chains: the trace of one file stays in its chain', () => {
      expect([...(traceOf(hop, 'f-25013')?.nodes ?? [])].sort()).toEqual(['blk:protocol_conversion:src:f-25013', 'f-25013', 'o-233-32'])
      expect(nodeSentence(hop, node(hop, 'o-233-33'))).toContain('fed by Protocol conversion')
      expect(node(hop, 'o-233-33').fedBy).toEqual(['blk:protocol_conversion:src:f-25016'])
    })

    it('keeps the health of a chain to its own input: the warning is on the second chain only', () => {
      expect(node(hop, 'blk:protocol_conversion:src:f-25013').health).toBe('OK')
      expect(node(hop, 'blk:protocol_conversion:src:f-25016').health).toBe('WARNING')
    })
  })

  describe('as it was stored before: one lane, two inputs, two outputs (version 1348 of the lab)', () => {
    const hop = hopOf(buildFlow(sourceTwoFilesStored(), true))

    it('draws a group that does not claim a pairing: shared steps, no multiplexer, never "1 TS"', () => {
      expect(hop.nodes.map((n) => n.id)).toEqual([
        'f-25013',
        'f-25016',
        'blk:passthrough:src',
        'blk:protocol_conversion:src',
        'o-233-33',
        'o-233-32',
      ])
      for (const n of hop.nodes) {
        expect(n.title).not.toBe('Multiplexer')
        expect(`${n.title} ${n.param}`).not.toMatch(/1 TS/)
        expect(n.pills.some((p) => p.id === 'mux')).toBe(false)
      }
      const shared = node(hop, 'blk:passthrough:src')
      expect(shared).toMatchObject({ title: 'Passthrough', param: '2 inputs · 2 outputs', pairing: 'unknown' })
      // The input-to-output pairing is the one thing the group does not know, and it says so.
      expect(pill(hop, 'blk:passthrough:src', 'pairing')).toMatchObject({ text: 'PAIRING NOT STORED', unknown: true, inferred: false })
      expect(shared.facts).toContainEqual(expect.objectContaining({ label: 'Pairing', basis: 'unknown' }))
      expect(hop.pairingNotes).toHaveLength(1)
      expect(hop.pairingNotes[0]?.text).toMatch(/which input feeds which output is not stored \(2 inputs, 2 outputs share one chain\)/)
      expect(hop.pairingNotes[0]?.detail).toContain('TSFILE :25013')
    })

    it('keeps the stored wires, once each, and marks every one as not saying who feeds whom', () => {
      expect(hop.edges.map((e) => `${e.from}>${e.to}`)).toEqual([
        'f-25013>blk:passthrough:src',
        'f-25016>blk:passthrough:src',
        'blk:passthrough:src>blk:protocol_conversion:src',
        'blk:protocol_conversion:src>o-233-33',
        'blk:protocol_conversion:src>o-233-32',
      ])
      expect(hop.edges.every((e) => e.pairing === 'unknown')).toBe(true)
      expect(edgeSentence(hop, edge(hop, 'd:f-25013>blk:passthrough:src'))).toContain('which input feeds which output is not stored')
      for (const id of ['f-25013', 'o-233-32']) {
        expect(node(hop, id).pairing).toBe('unknown')
        expect(nodeSentence(hop, node(hop, id))).toContain('which input feeds which output is not stored')
        expect(node(hop, id).facts).toContainEqual(expect.objectContaining({ label: 'Pairing', basis: 'unknown' }))
      }
    })

    it('carries no failure across a wire that does not say who feeds whom', () => {
      const path = sourceTwoFilesStored()
      const input = path.stages[0]?.hops[0]?.inputs[1]
      if (!input) throw new Error('fixture')
      input.health = 'ALARM'
      input.alarmCount = 1
      input.rootCause = true
      const h = hopOf(buildFlow(path, true))
      expect(h.nodes.filter((n) => n.affected !== undefined)).toEqual([])
      expect(h.edges.every((e) => e.state === 'ok')).toBe(true)
    })
  })
})

describe('buildFlow: what is inferred, audited', () => {
  it('derives AFFECTED only from a stored loss root cause, not from any ALARM', () => {
    const path = megDecoderFailure()
    const decode = path.stages[0]?.hops[0]?.blocks.find((b) => b.id === 'd-proc0')
    if (!decode) throw new Error('fixture')
    decode.rootCause = false // an ALARM of another family: nothing is known about the signal after it
    const h = hopOf(buildFlow(path, true, { shared: ctx }))
    expect(node(h, 'd-dec0').affected).toBeUndefined()
    expect(h.nodes.filter((n) => n.affected?.basis === 'inferred')).toEqual([])
  })

  it('does not call a block affected while another active, healthy input also feeds it', () => {
    const path = threeAlternateInputs()
    const hopRef = path.stages[0]?.hops[0]
    const a = hopRef?.inputs[0]
    if (!hopRef || !a) throw new Error('fixture')
    a.health = 'ALARM'
    a.alarmCount = 1
    a.rootCause = true
    const h = hopOf(buildFlow(path, true))
    // in-b and in-c carry it: the output is fed by them as well.
    expect(node(h, 'o-mx').affected).toBeUndefined()
    // All three failing: nothing healthy is left.
    for (const n of hopRef.inputs) {
      n.health = 'ALARM'
      n.alarmCount = 1
      n.rootCause = true
    }
    const all = hopOf(buildFlow(path, true))
    expect(node(all, 'o-mx').affected?.basis).toBe('inferred')
  })

  it('does mark a multiplexer affected when one of its inputs is lost: its programs are missing', () => {
    const path = threeInputsToMux()
    const a = path.stages[0]?.hops[0]?.inputs[0]
    if (!a) throw new Error('fixture')
    a.health = 'ALARM'
    a.alarmCount = 1
    a.rootCause = true
    const h = hopOf(buildFlow(path, true))
    expect(node(h, 'blk:passthrough:mx').affected?.by).toBe('in-a')
  })

  it('says of a descrambler wire that the scrambling is expected, not known', () => {
    const h = hopOf(buildFlow(megGridcast(), true, { shared: ctx }))
    const inE = edge(h, 'd:src>blk:descrambling:d-dec0')
    expect(inE.lock).toBe('scrambled')
    expect(edgeSentence(h, inE)).toContain('expected scrambled stream (inferred)')
    expect(node(h, 'blk:descrambling:d-dec0').facts).toContainEqual(expect.objectContaining({ label: 'Stream in', basis: 'inferred' }))
    expect(node(h, 'blk:descrambling:d-dec0').facts.find((f) => f.label === 'Stream in')?.value).toMatch(/expected scrambled.*stores no scrambling state/)
  })

  it('keeps ABR2TS as an inference from the HTTP, HLS or DASH transport and says where it comes from', () => {
    const h = hopOf(buildFlow(megGridcast(), true, { shared: ctx }))
    expect(pill(h, 'src', 'abr2ts')?.title).toMatch(/reports only for ABR2TS sources/)
  })
})

describe('buildFlow: standby legs and the standby filter', () => {
  it('drops a standby device when Show standby is off, but keeps a standby input of a carrying one', () => {
    const all = buildFlow(goldenPath('pair', 's1'), true)
    const carrying = buildFlow(goldenPath('pair', 's1'), false)
    expect(all.hops.map((h) => h.key)).toEqual(['1:v-m', '1:v-k', '2:v-x'])
    expect(carrying.hops.map((h) => h.key)).toEqual(['1:v-k', '2:v-x'])
    const x = hopOf(carrying, 1)
    expect(node(x, 'x-srcA').standby).toBe(true)
    expect(edge(x, 'd:x-srcA>x-proc').state).toBe('standby')
    expect(x.incoming).toEqual([])
    expect(carrying.wires.map((w) => w.toId)).toEqual(['x-srcB'])
  })

  it('does not take the failure of a standby input for a failure of the service', () => {
    const x = hopOf(buildFlow(goldenPath('pair', 's1'), true), 2)
    expect(node(x, 'x-srcA').health).toBe('ALARM')
    expect(x.nodes.filter((n) => n.affected?.basis === 'inferred')).toHaveLength(0)
    expect(edge(x, 'd:x-srcA>x-proc').state).toBe('standby')
  })

  it('draws the connections between devices as wires into the inputs they end in', () => {
    const flow = buildFlow(goldenPath('pair', 's1'), true)
    expect(hopOf(flow, 2).incoming).toEqual([])
    expect(flow.wires.map((w) => w.toId).sort()).toEqual(['x-srcA', 'x-srcB'])
    expect(flow.wires.find((w) => w.toId === 'x-srcB')?.edge.active).toBe(true)
  })

  it('draws a receive-only device as its inputs only', () => {
    const hops = buildFlow(goldenPath('receive_only', 's1'), true).hops
    const recv = hops.find((h) => h.receiveOnly)
    expect(recv?.nodes.map((n) => n.kind)).toEqual(['input'])
    expect(recv?.edges).toEqual([])
    expect(recv?.note).toBe('Received, not forwarded')
  })

  it('carries an unresolved stub to the device it hangs on', () => {
    const hops = buildFlow(goldenPath('partial', 's1'), true).hops
    expect(hops.flatMap((h) => h.stubs)).toHaveLength(1)
  })
})

describe('buildFlow: many outputs', () => {
  const path = withManyOutputs(goldenPath('novax', 's1'), 25)
  const lane = 'lane:proc:n-proc'

  it('folds a lane of more than 6 outputs into one node, worst health and all', () => {
    const hop = hopOf(buildFlow(path, true))
    const fold = hop.nodes.find((n) => n.kind === 'fold')
    expect(fold).toMatchObject({ id: `collapsed:1:v-n:${lane}`, title: '27 outputs', health: 'ALARM', param: 'worst ALARM' })
    expect(fold?.fold?.count).toBe(27)
    expect(hop.nodes.filter((n) => n.kind === 'output').map((n) => n.id)).toEqual(['n-ts-pass'])
    // One wire from the processing block to the fold, not 27.
    expect(hop.edges.filter((e) => e.to === fold?.id).map((e) => e.from)).toEqual(['n-proc'])
  })

  it('opens the lane on request, or to keep one of its outputs visible', () => {
    const open = hopOf(buildFlow(path, true, { opened: new Set([laneKey('1:v-n', lane)]) }))
    expect(open.nodes.filter((n) => n.kind === 'output')).toHaveLength(28)
    expect(open.nodes.some((n) => n.kind === 'fold')).toBe(false)
    const reveal = hopOf(buildFlow(path, true, { reveal: 'n-ts-x3' }))
    expect(reveal.nodes.some((n) => n.kind === 'fold')).toBe(false)
  })

  it('knows which lane an output is in', () => {
    expect(foldKeyOf(path, 'n-ts-x3')).toBe(laneKey('1:v-n', lane))
    expect(foldKeyOf(path, 'nope')).toBeUndefined()
    expect(foldKeyOf(path, undefined)).toBeUndefined()
  })

  it('counts the nodes against the size at which the table takes over', () => {
    expect(buildFlow(path, true, { opened: new Set([laneKey('1:v-n', lane)]) }).nodeCount).toBeLessThan(FLOW_MAX_NODES)
    expect(FLOW_MAX_NODES).toBe(60)
  })
})

describe('traceOf', () => {
  const hop = hopOf(buildFlow(megGridcast(), true, { shared: ctx }))

  it('lights an output back to its input and nothing of the other branches', () => {
    const t = traceOf(hop, 'd-ts-udp')
    expect([...(t?.nodes ?? [])].sort()).toEqual(['blk:descrambling:d-dec0', 'd-ts-udp', 'src'])
    expect([...(t?.edges ?? [])].sort()).toEqual(['d:blk:descrambling:d-dec0>d-ts-udp', 'd:src>blk:descrambling:d-dec0'])
  })

  it('lights an input all the way downstream, a block both ways', () => {
    expect(traceOf(hop, 'src')?.nodes.size).toBe(10)
    expect([...(traceOf(hop, 'blk:descrambling:d-dec0')?.nodes ?? [])].sort()).toEqual(['blk:descrambling:d-dec0', 'd-ts-asi', 'd-ts-udp', 'src'])
    expect(traceOf(hop, 'missing')).toBeUndefined()
  })
})

describe('the two renderers read one graph', () => {
  const dir = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../internal/path/testdata')
  const goldens = readdirSync(dir)
    .filter((f) => f.endsWith('.golden.json') && !f.startsWith('shared_'))
    .map((f) => f.replace('.golden.json', ''))
  const paths: [string, ServicePath][] = [...goldens.map((n): [string, ServicePath] => [n, goldenPath(n, 's1')]), ['meg', megGridcast()], ['mux', threeInputsToMux()], ['backup', mainBackupInput()]]

  it.each(paths)('%s: every row of the table is a node of the flow or a pass-through wire, and no edge dangles', (_name, path) => {
    const rows = buildModel(path, true, { expandAll: true }).hops.flatMap((h) => h.rows).filter((r) => r.kind === 'input' || r.kind === 'block' || r.kind === 'output' || r.kind === 'packager')
    const flow = buildFlow(path, true, { opened: new Set(path.stages.flatMap((s) => s.hops.flatMap((h) => (h.lanes ?? []).map((l) => laneKey(`${String(s.index)}:${h.vdcm.id}`, l.id))))) })
    const nodes = new Set(flow.hops.flatMap((h) => h.nodes.map((n) => n.id)))
    for (const r of rows) {
      if (!nodes.has(r.id)) expect(r.blockType, `${r.id} is neither drawn nor a pass-through`).toBe('passthrough')
    }
    for (const h of flow.hops) {
      const ids = new Set(h.nodes.map((n) => n.id))
      expect(ids.size).toBe(h.nodes.length)
      for (const e of h.edges) {
        expect(ids.has(e.from) && ids.has(e.to), `${e.id} dangles`).toBe(true)
      }
      // Health is the table's, node for node.
      for (const n of h.nodes) {
        const row = rows.find((r) => r.id === n.id)
        if (row) expect(n.health).toBe(row.health)
      }
    }
  })
})

describe('flowNodeOf', () => {
  it('finds a node by the ID of its row', () => {
    const g = buildFlow(megGridcast(), true, { shared: ctx })
    expect(flowNodeOf(g, 'd-proc1')?.title).toBe('Decode')
    expect(flowNodeOf(g, 'blk:passthrough:lt')).toBeUndefined()
  })
})


describe('buildFlow: the links between devices are wires from an output to an input', () => {
  const flow = buildFlow(sourceMuxGatewayDecoder(), true)
  const wireOf = (id: string): FlowWire => {
    const w = flow.wires.find((x) => x.id === id)
    if (!w) throw new Error(`no wire ${id}`)
    return w
  }

  it('has one wire for each stored link, joining exactly the two blocks the edge names', () => {
    expect(flow.wires.map((w) => `${w.fromId}>${w.toId}`)).toEqual(['src-o1>m1-in', 'src-o2>m2-in', 'm1-out>gw-a', 'm2-out>gw-b', 'gw-out>dec-in'])
    expect(flow.wires.map((w) => [w.fromHop, w.toHop])).toEqual([
      ['1:v-src', '2:v-m1'],
      ['1:v-src', '2:v-m2'],
      ['2:v-m1', '3:v-gw'],
      ['2:v-m2', '3:v-gw'],
      ['3:v-gw', '4:v-dec'],
    ])
    // Nothing is left as a chip, and the stage order is the order of the devices.
    for (const h of flow.hops) expect(h.incoming).toEqual([])
    expect(flow.hops.map((h) => h.stageIndex)).toEqual([1, 2, 2, 3, 4])
  })

  it('gives a standby leg a standby wire, and a main leg a wire that carries', () => {
    expect(wireOf('x:src-o1>m1-in').state).toBe('ok')
    expect(wireOf('x:src-o2>m2-in').state).toBe('standby')
    expect(wireOf('x:m1-out>gw-a').state).toBe('ok')
    expect(wireOf('x:m2-out>gw-b').state).toBe('standby')
  })

  it('names a wire from its output to its input, with the health last', () => {
    expect(wireOf('x:src-o1>m1-in').label).toBe('SRT link from Source output SRT listener :9001 to MUX 01 input SRT :9001, 10.1.1.5:9001, OK')
    expect(wireOf('x:m2-out>gw-b').label).toBe('UDP link from MUX 02 output 239.2.2.1:6000 to Gateway input B 239.2.2.1:6000, 10.00 Mb/s, standby, OK')
    expect(wireOf('x:gw-out>dec-in').label).toBe('SRT link from Gateway output SRT listener :7000 to Decoder input SRT :7000, 10.1.4.2:7000, 8.00 Mb/s, WARNING')
  })

  it('writes the pill: protocol, port, bit rate, and the health word when it is not OK', () => {
    expect(wireOf('x:src-o1>m1-in').text).toBe('SRT :9001')
    expect(wireOf('x:m1-out>gw-a').text).toBe('UDP :6000 · 10.00 Mb/s')
    expect(wireOf('x:gw-out>dec-in').text).toBe('SRT :7000 · 8.00 Mb/s WARNING')
    expect(wireText({ protocol: '', address: '', health: 'OK', ambiguous: true })).toBe('LINK ambiguous')
    expect(wireText({ protocol: 'ASI', address: 'ASI_P1', health: 'OK', ambiguous: false })).toBe('ASI ASI_P1')
  })

  it('says what a block receives and sends over a link, for a screen reader', () => {
    const gw = hopOf(flow, 3)
    expect(node(gw, 'gw-a').inWires).toEqual(['x:m1-out>gw-a'])
    expect(nodeSentence(gw, node(gw, 'gw-a'))).toContain('receives UDP link from MUX 01 output 239.2.1.1:6000')
    expect(nodeSentence(gw, node(gw, 'gw-out'))).toContain('sends SRT link to Decoder input SRT :7000')
  })

  it('takes the state of the link: a broken one, one that leaves a failed block, one downstream of a failure', () => {
    const path = sourceMuxGatewayDecoder()
    const e = path.edges.find((x) => x.id === 'x:gw-out>dec-in')
    if (!e) throw new Error('no link')
    e.health = 'ALARM'
    expect(buildFlow(path, true).wires.find((w) => w.id === e.id)?.state).toBe('broken')
    // A standby link stays standby whatever its health: it carries nothing.
    const sb = path.edges.find((x) => x.id === 'x:src-o2>m2-in')
    if (sb) sb.health = 'ALARM'
    expect(buildFlow(path, true).wires.find((w) => w.id === 'x:src-o2>m2-in')?.state).toBe('standby')
  })

  it('leaves a link that cannot be placed as a chip on the card it ends in, never as an invented wire', () => {
    const path = sourceMuxGatewayDecoder()
    // From MUX 01 to MUX 02: the same stage, so it cannot run left to right.
    path.edges.push({ id: 'x:m1-out>m2-in', fromEntity: 'm1-out', toEntity: 'm2-in', protocol: 'UDP', label: '239.2.1.1:6000', active: true, health: 'OK', ambiguous: false, linkId: 'odd' })
    const g = buildFlow(path, true)
    expect(g.wires).toHaveLength(5)
    expect(g.wires.some((w) => w.id === 'x:m1-out>m2-in')).toBe(false)
    expect(hopOf(g, 2).incoming.map((l) => l.edge.id)).toEqual(['x:m1-out>m2-in'])
  })

  it('has no wire for an unresolved upstream, whose stub stays on the card', () => {
    const partial = buildFlow(goldenPath('partial', 's1'), true)
    expect(partial.wires).toEqual([])
    expect(partial.hops.flatMap((h) => h.stubs)).toHaveLength(1)
    const ambiguous = buildFlow(goldenPath('ambiguous', 's1'), true)
    // The stored link is drawn, marked ambiguous; the other candidate is only named in the stub, with no wire.
    expect(ambiguous.wires.map((w) => w.edge.ambiguous)).toEqual([true])
    expect(ambiguous.wires[0]?.fromId).toBe('p-ts')
    expect(ambiguous.wires[0]?.text).toContain('ambiguous')
    expect(ambiguous.hops.flatMap((h) => h.stubs).map((u) => u.candidates.map((c) => c.entityId))).toEqual([['q-ts']])
  })

  it('wires a main and a spare of a pool to the same input, the spare that carries drawn solid', () => {
    const pool = buildFlow(goldenPath('pool_takeover', 's1'), true)
    expect(pool.wires.map((w) => [w.fromId, w.toId, w.state]).sort()).toEqual([
      ['b-ts', 'd-src', 'ok'],
      ['m-ts', 'd-src', 'standby'],
    ])
  })

  it('ends a link at a folded lane\'s block when the output is folded', () => {
    const path = withManyOutputs(goldenPath('novax', 's1'), 25)
    path.stages.push({ index: 2, redundancy: 'none', hops: [{ vdcm: { id: 'v-z', name: 'Next', reachable: true }, leg: 'main', active: true, health: 'OK', inputs: [{ entity: { entityId: 'z-in', vdcmId: 'v-z', vdcmName: 'Next', kind: 'source', label: 'IN SRT :27003', protocol: 'SRT' }, health: 'OK', role: 'main', active: true, rootCause: false, alarmCount: 0 }], blocks: [], outputs: [] }] })
    path.edges.push({ id: 'x:n-ts-x3>z-in', fromEntity: 'n-ts-x3', toEntity: 'z-in', protocol: 'SRT', label: ':27003', active: true, health: 'OK', ambiguous: false, linkId: 'l-fold' })
    const g = buildFlow(path, true)
    const fold = hopOf(g).nodes.find((n) => n.kind === 'fold')
    expect(g.wires).toHaveLength(1)
    expect(g.wires[0]?.fromId).toBe(fold?.id)
    // The name still says which output the stored link leaves.
    expect(g.wires[0]?.label).toContain('output SRT listener :27003')
  })

  it('draws a wire from a gateway only: the services of a merged path that the graph does not join get none', () => {
    const merged = buildFlow(megWithPlayout(), true, { shared: ctx })
    expect(merged.wires.map((w) => `${w.fromId}>${w.toId}`)).toEqual(['lt>play-in'])
    expect(merged.hops.flatMap((h) => h.nodes).filter((n) => n.outWires.length > 0).map((n) => n.id)).toEqual(['lt'])
    expect(node(hopOf(merged, 0), 'lt').owners.map((o) => o.id)).toEqual(['gw'])
    // No other output of the decoder service has a wire, and the owner chips are still there.
    expect(node(hopOf(merged, 0), 'd-ts-udp').outWires).toEqual([])
    expect(node(hopOf(merged, 0), 'src').owners.length).toBe(2)
  })

  it('has no wires in a one-device path such as the lab case', () => {
    expect(buildFlow(megGridcast(), true, { shared: ctx }).wires).toEqual([])
  })

  it('formats the name without a protocol', () => {
    const w = wireOf('x:src-o1>m1-in')
    expect(wireLabel({ ...w.edge, protocol: '' }, w.ends).startsWith('Link from Source output SRT listener :9001 to MUX 01 input SRT :9001')).toBe(true)
  })
})

describe('traceAcross: the whole path through a block or a link, across the cards', () => {
  const flow = buildFlow(sourceMuxGatewayDecoder(), true)

  it('lights everything upstream and downstream of a block, not its siblings', () => {
    const t = traceAcross(flow, 'm1-out')
    expect([...(t?.nodes ?? [])].sort()).toEqual(['dec', 'dec-in', 'dec-out', 'gw-a', 'gw-out', 'm1-in', 'm1-out', 'src-in', 'src-o1'].sort())
    expect([...(t?.edges ?? [])].filter((e) => e.startsWith('x:')).sort()).toEqual(['x:gw-out>dec-in', 'x:m1-out>gw-a', 'x:src-o1>m1-in'])
    // Neither the standby leg nor the other output of the source.
    expect(t?.nodes.has('m2-out')).toBe(false)
    expect(t?.nodes.has('src-o2')).toBe(false)
    expect(t?.nodes.has('gw-b')).toBe(false)
  })

  it('lights, from the input of the last device, every device before it, standby legs included (a fan-in)', () => {
    const t = traceAcross(flow, 'dec-in')
    for (const id of ['gw-out', 'gw-a', 'gw-b', 'm1-out', 'm2-out', 'm1-in', 'm2-in', 'src-o1', 'src-o2', 'src-in', 'dec', 'dec-out']) expect(t?.nodes.has(id), id).toBe(true)
  })

  it('lights a link, the path behind its source and the path ahead of its target', () => {
    const t = traceAcross(flow, 'x:m1-out>gw-a')
    expect(t?.edges.has('x:m1-out>gw-a')).toBe(true)
    expect(t?.nodes.has('src-in')).toBe(true)
    expect(t?.nodes.has('dec-out')).toBe(true)
    expect(t?.nodes.has('m2-out')).toBe(false)
  })

  it('agrees with the trace inside one card when there is one card', () => {
    const one = buildFlow(megGridcast(), true, { shared: ctx })
    const hop = hopOf(one)
    for (const id of ['src', 'd-ts-udp', 'blk:descrambling:d-dec0']) {
      expect([...(traceAcross(one, id)?.nodes ?? [])].sort()).toEqual([...(traceOf(hop, id)?.nodes ?? [])].sort())
    }
  })

  it('knows nothing of an id that is not in the graph', () => {
    expect(traceAcross(flow, 'nope')).toBeUndefined()
  })
})

describe('buildFlow: a backup source (two encoders feed the main and the backup input of a gateway)', () => {
  const flow = buildFlow(goldenPath('backup_source', 's1'), true)

  it('stacks the main and the backup encoder at stage 1 with no unresolved stub', () => {
    const path = goldenPath('backup_source', 's1')
    expect(path.unresolved).toEqual([])
    expect(path.stages[0]?.hops.map((h) => `${h.vdcm.name}:${h.leg}`)).toEqual(['xCoder 01:main', 'xCoder 02:backup'])
    expect(flow.hops.map((h) => h.key)).toEqual(['1:v-e1', '1:v-e2', '2:v-g'])
  })

  it('wires each encoder to its own input of the gateway; the link of the backup encoder is standby', () => {
    expect(flow.wires.map((w) => `${w.id}:${w.state}`)).toEqual(['x:e1-ts>g-src:ok', 'x:e2-ts>g-srcB:standby'])
    expect(flow.hops.flatMap((h) => h.incoming)).toEqual([])
  })
})
