import { goldenPath, withManyOutputs, withoutOrigin } from '@/test/pathFixtures'
import { hdMpeg402 } from '@/test/pathLinkFixtures'
import { COLLAPSE_AT, HEADER_H, LANE_H, NOTE_H, PROFILE_H, ROW_H, buildModel, edgeEnds, laneKey, linkRows, pathAsText, receiveOnlySummary, rowCenter, severityRank, type HopModel } from './model'

const novax = () => goldenPath('novax', 's1')
const hopOf = (m: ReturnType<typeof buildModel>): HopModel => {
  const hop = m.hops[0]
  if (!hop) throw new Error('no hop')
  return hop
}

describe('the table of a device with one pass-through lane per input', () => {
  it('lists the two files and their outputs as two lanes, each header saying which input it is from', () => {
    const hop = hopOf(buildModel(goldenPath('source_files', 's1'), true))
    expect(hop.rows.map((r) => `${r.kind}:${r.id}`)).toEqual([
      'input:a-src',
      'input:b-src',
      'lane:hdr:1:v-src:lane:passthrough:a-src',
      'block:blk:passthrough:a-in:a-src',
      'block:blk:protocol_conversion:a-in:a-src',
      'output:a-ts',
      'lane:hdr:1:v-src:lane:passthrough:b-src',
      'block:blk:passthrough:a-in:b-src',
      'block:blk:protocol_conversion:a-in:b-src',
      'output:b-ts',
    ])
    const headers = hop.rows.filter((r) => r.kind === 'lane').map((r) => `${r.lane?.label} ${r.lane?.from ?? ''} ${r.lane?.summary}`)
    expect(headers).toEqual(['Pass-through from A 1 output · protocol conversion', 'Pass-through from B 1 output · protocol conversion'])
    const row = (id: string) => hop.rows.find((r) => r.id === id)
    expect(row('a-ts')?.origin?.chain).toBe('IN TSFILE :25013 → Passthrough → Protocol conversion TSFILE → UDP → OUT 233.32.1.8:50000')
    expect(row('b-ts')?.origin?.phrase).toBe('comes from pass-through (IN TSFILE :25016) with protocol conversion')
    expect(new Set(hop.rows.map((r) => r.id)).size).toBe(hop.rows.length)
  })
})

describe('the table of a lane that joins two files to two outputs (stored before the pairing)', () => {
  it('does not say which file feeds which output', () => {
    const hop = hopOf(buildModel(hdMpeg402(), true))
    const out = hop.rows.find((r) => r.kind === 'output' && r.label.includes('233.32.1.8'))
    expect(out?.origin?.phrase).toBe(
      'comes from pass-through (IN TSFILE :25013 + IN TSFILE :25016) with protocol conversion (which of these inputs feeds it is not stored)',
    )
  })
})

describe('path model with lanes', () => {
  it('lays the card out as inputs, then one lane after the other, with headers and rung sub-headers', () => {
    const hop = hopOf(buildModel(novax(), true))
    expect(hop.rows.map((r) => `${r.kind}:${r.laneId ?? '-'}:${r.id}`)).toEqual([
      'input:-:n-src',
      'lane:lane:passthrough:hdr:1:v-n:lane:passthrough',
      'block:lane:passthrough:blk:passthrough:n-hls',
      'block:lane:passthrough:blk:protocol_conversion:n-hls',
      'output:lane:passthrough:n-ts-pass',
      'lane:lane:proc:n-proc:hdr:1:v-n:lane:proc:n-proc',
      'block:lane:proc:n-proc:n-proc',
      'profile:lane:proc:n-proc:phdr:1:v-n:lane:proc:n-proc:n-p1',
      'output:lane:proc:n-proc:n-ts-srt',
      'output:lane:proc:n-proc:n-ts-udp',
      'packager:lane:proc:n-proc:n-pkg',
    ])
    // Every row has a height and the heights add up to the card, so the handles of the edges sit on the rows.
    let y = 0
    for (const r of hop.rows) {
      expect(r.y).toBe(y)
      expect(r.h).toBe(r.kind === 'lane' ? LANE_H : r.kind === 'profile' ? PROFILE_H : ROW_H)
      y += r.h
    }
    expect(hop.height).toBe(HEADER_H + y + 8)
    const iUdp = hop.rows.findIndex((r) => r.id === 'n-ts-udp')
    expect(rowCenter(hop, iUdp)).toBe(HEADER_H + (hop.rows[iUdp]?.y ?? 0) + ROW_H / 2)
  })

  it('gives every output its origin text and the ids of its chain', () => {
    const hop = hopOf(buildModel(novax(), true))
    const row = (id: string) => hop.rows.find((r) => r.id === id)
    expect(row('n-ts-pass')?.origin).toMatchObject({ kind: 'passthrough', chip: 'PASS-THROUGH', gear: false, converted: true })
    expect(row('n-ts-pass')?.origin?.chain).toBe('IN TSFILE :25000 → Passthrough → Protocol conversion TSFILE → SRT → OUT SRT listener :26005')
    expect(row('n-ts-udp')?.origin).toMatchObject({ kind: 'processed', chip: '1080p29.97 @ 6 Mb/s', gear: true })
    expect(row('n-ts-udp')?.origin?.chain).toBe('IN TSFILE :25000 → ABR transcode ×2 → VideoProfile#1 (1920x1080p29.97 @ 6000 kbps) → OUT 235.1.1.1:49410, packaged by Packager HLS')
    // The pass-through chain holds its blocks and nothing of the ABR lane.
    expect(new Set(row('n-ts-pass')?.chain)).toEqual(
      new Set(['n-ts-pass', 'n-src', 'blk:passthrough:n-hls', 'blk:protocol_conversion:n-hls', 'hdr:1:v-n:lane:passthrough']),
    )
    // The packaged output lights the packager and its rung; the unpackaged one does not.
    expect(row('n-ts-udp')?.chain).toEqual(expect.arrayContaining(['n-pkg', 'n-proc', 'n-src', 'phdr:1:v-n:lane:proc:n-proc:n-p1']))
    expect(row('n-ts-srt')?.chain).not.toContain('n-pkg')
    expect(row('n-src')?.chain).toBeUndefined()
  })

  it('folds a lane of more than six outputs and sends its edges to the summary row', () => {
    const path = withManyOutputs(novax(), 25)
    // An output of the folded lane feeds an input elsewhere: the edge must still have a row to leave from.
    path.edges.push({ id: 'x:n-ts-x3>far', fromEntity: 'n-ts-x3', toEntity: 'n-ts-far', protocol: 'SRT', label: ':27003', active: true, health: 'OK', ambiguous: false, linkId: 'l1' })
    const lane = path.stages[0]?.hops[0]?.lanes?.find((l) => l.id === 'lane:proc:n-proc')
    expect(lane?.outputs.length).toBeGreaterThan(COLLAPSE_AT)

    const folded = hopOf(buildModel(path, true))
    expect(folded.rows.some((r) => r.kind === 'output' && r.id.startsWith('n-ts-x'))).toBe(false)
    const summary = folded.rows.find((r) => r.kind === 'collapsed')
    expect(summary).toMatchObject({ health: 'ALARM', lane: { outputCount: 27, collapsible: true, expanded: false, worst: 'ALARM' } })
    const hdr = folded.rows.find((r) => r.kind === 'lane' && r.lane?.id === 'lane:proc:n-proc')
    expect(hdr?.lane).toMatchObject({ collapsible: true, expanded: false })

    const open = hopOf(buildModel(path, true, { expanded: new Set([laneKey('1:v-n', 'lane:proc:n-proc')]) }))
    expect(open.rows.filter((r) => r.kind === 'output')).toHaveLength(28)
    expect(open.rows.some((r) => r.kind === 'collapsed')).toBe(false)
    expect(open.height).toBeGreaterThan(folded.height)

    expect(hopOf(buildModel(path, true, { expandAll: true })).rows.filter((r) => r.kind === 'output')).toHaveLength(28)
    // The lane that holds a selected output is open.
    expect(hopOf(buildModel(path, true, { open: 'n-ts-x7' })).rows.some((r) => r.id === 'n-ts-x7')).toBe(true)
    expect(hopOf(buildModel(path, true, { open: 'n-ts-pass' })).rows.some((r) => r.id === 'n-ts-x7')).toBe(false)

    // A lane is not folded for a smaller count.
    expect(hopOf(buildModel(novax(), true)).rows.some((r) => r.kind === 'collapsed')).toBe(false)
  })

  it('tells the inputs apart in a lane header when the hop has several', () => {
    const path = goldenPath('pair', 's1')
    const xcoder = buildModel(path, true).hops.find((h) => h.vdcmName === 'CX vDCM-xCoder-03')
    const header = xcoder?.rows.find((r) => r.kind === 'lane')
    expect(header?.lane?.from).toBe('from A, B')
    expect(header?.lane?.label).toBe('ABR transcode ×2 · UCX')
  })

  it('draws a path without lanes as before: flat rows, no headers, no origin', () => {
    const hop = hopOf(buildModel(withoutOrigin(novax()), true))
    expect(hop.rows.map((r) => r.kind)).toEqual(['input', 'block', 'block', 'block', 'output', 'output', 'output', 'packager'])
    expect(hop.rows.every((r) => r.origin === undefined && r.laneId === undefined && r.chain === undefined)).toBe(true)
    expect(hop.width).toBeLessThan(hopOf(buildModel(novax(), true)).width)
    expect(hop.height).toBe(HEADER_H + hop.rows.length * ROW_H + 8)
    const text = pathAsText(withoutOrigin(novax())).flatMap((h) => h.lines).join('\n')
    expect(text).not.toMatch(/comes from|Lane:/)
  })

  it('keeps an output the lanes do not name, and survives a lane that names a missing row', () => {
    const path = novax()
    const hop = path.stages[0]?.hops[0]
    if (!hop?.lanes) throw new Error('no lanes')
    hop.lanes[1]?.outputs.push('n-gone') // an id that is not an output
    hop.lanes[0]?.outputs.splice(0) // the pass-through output is named by no lane
    const rows = hopOf(buildModel(path, true)).rows
    expect(rows.find((r) => r.id === 'n-ts-pass')?.laneId).toBeUndefined()
    expect(rows.some((r) => r.id === 'n-gone')).toBe(false)
  })
})

describe('linkRows', () => {
  it('lists every connection between devices with its ends, role and health, in the order of the text list', () => {
    const rows = linkRows(hdMpeg402())
    expect(rows).toHaveLength(4)
    expect(rows.map((r) => `${r.fromDevice} ${r.fromLabel} > ${r.toDevice} ${r.toLetter ?? ''} ${r.toLabel}`)).toEqual([
      'Source OUT 233.33.1.2:50000 > MUX 01 B IN 233.33.1.2:50000',
      'Source OUT 233.33.1.2:50000 > MUX 02 B IN 233.33.1.2:50000',
      'Source OUT 233.32.1.8:50000 > MUX 01 A IN 233.32.1.8:50000',
      'Source OUT 233.32.1.8:50000 > MUX 02 A IN 233.32.1.8:50000',
    ])
    expect(rows[0]).toMatchObject({ protocol: 'UDP', address: '233.33.1.2:50000', role: 'backup', active: false, ambiguous: false, health: 'WARNING' })
    expect(rows[2]).toMatchObject({ role: 'main', active: true, health: 'OK' })
    expect(rows[0]?.bitrate).toBeUndefined()
  })

  it('reads the same connections as the text list', () => {
    const path = hdMpeg402()
    const text = pathAsText(path).flatMap((h) => h.lines).filter((l) => l.includes(' goes to '))
    expect(text).toHaveLength(linkRows(path).length)
    for (const r of linkRows(path)) {
      expect(text.some((l) => l.includes(`goes to ${r.toDevice} over ${r.protocol} ${r.address}`) && l.startsWith(r.fromLabel))).toBe(true)
    }
  })

  it('leaves out the flow inside a device, and has no letter for a device with one input', () => {
    const rows = linkRows(goldenPath('chain', 's1'))
    expect(rows).toHaveLength(2)
    expect(rows.every((r) => r.toLetter === undefined && r.health === 'ALARM')).toBe(true)
    expect(linkRows(goldenPath('single_device', 's1'))).toEqual([])
  })

  it('ranks health from the worst', () => {
    expect(['OK', 'ALARM', 'MAINTENANCE', 'WARNING', 'UNKNOWN'].map((h) => severityRank(h as 'OK')).sort()).toEqual([0, 1, 2, 3, 4])
    expect(severityRank('ALARM')).toBeLessThan(severityRank('WARNING'))
  })
})

describe('edgeEnds', () => {
  it('names both ends of each drawn edge and gives the receiving row', () => {
    const model = buildModel(hdMpeg402(), true)
    const ends = edgeEnds(model)
    expect(ends.size).toBe(model.edges.length)
    const standby = ends.get('x:61e4d35e-f808-42c9-be1a-dde31573210a>23f29166-9e0b-4463-b313-0353b682dc30')
    expect(standby).toMatchObject({ fromDevice: 'Source', fromWord: 'OUT', fromLabel: 'OUT 233.33.1.2:50000', toDevice: 'MUX 01', toLetter: 'B', role: 'backup' })
    expect(standby?.toRow?.kind).toBe('input')
  })
})

describe('path model with a receive-only end stage', () => {
  const lab = () => goldenPath('receive_only_alarm', 's1')

  it('draws the receiving devices as cards of inputs only, with the note', () => {
    const model = buildModel(lab(), true)
    const ends = model.hops.filter((h) => h.receiveOnly)
    expect(ends.map((h) => h.vdcmName)).toEqual(['MUX 01', 'MUX 02'])
    for (const h of ends) {
      expect(h.stageIndex).toBe(2)
      expect(h.note).toBe('Received, not forwarded')
      expect(h.rows.map((r) => r.kind)).toEqual(['input'])
      expect(h.height).toBe(HEADER_H + NOTE_H + ROW_H + 8)
    }
    const sender = model.hops.find((h) => h.vdcmName === 'vDCM-Source-01')
    expect(sender?.receiveOnly).toBe(false)
    expect(sender?.note).toBeUndefined()
    // The edges end at the receiving inputs; the model keeps both (a standby leg is a normal leg).
    expect(model.edges.map((e) => `${e.source}>${e.target}`).sort()).toEqual(['1:v-g>2:v-1', '1:v-g>2:v-2'])
    expect(ends[0]?.health).toBe('WARNING')
  })

  it('summarises the end stage in one sentence, and is silent without one', () => {
    expect(receiveOnlySummary(lab())).toBe('Received at MUX 01 and MUX 02, not forwarded')
    const one = lab()
    one.stages[1]?.hops.pop()
    expect(receiveOnlySummary(one)).toBe('Received at MUX 01, not forwarded')
    const three = lab()
    const extra = structuredClone(three.stages[1]?.hops[0])
    if (!extra) throw new Error('no hop')
    extra.vdcm = { id: 'v-3', name: 'MUX 03', reachable: true }
    three.stages[1]?.hops.push(extra)
    expect(receiveOnlySummary(three)).toBe('Received at MUX 01, MUX 02 and MUX 03, not forwarded')
    expect(receiveOnlySummary(goldenPath('chain', 's1'))).toBeUndefined()
  })

  it('lists the end stage in the text form with its heading and note', () => {
    const text = pathAsText(lab())
    expect(text.map((t) => t.heading)).toEqual([
      'Stage 1 · vDCM-Source-01 · active · OK',
      'Stage 2 · MUX 01 · receive only · MAIN · active · WARNING',
      'Stage 2 · MUX 02 · receive only · BACKUP · standby · OK',
    ])
    expect(text[1]?.lines[0]).toBe('Received, not forwarded')
    expect(text[1]?.lines.some((l) => l.startsWith('Output:'))).toBe(false)
    expect(text[1]?.lines).toContain('Input: IN 233.31.1.1:50000, WARNING, ROOT CAUSE')
  })

  it('leaves the model of a path without receivers as it was', () => {
    for (const name of ['chain', 'pair', 'mux_pair', 'novax']) {
      const model = buildModel(goldenPath(name, 's1'), true)
      expect(model.hops.every((h) => !h.receiveOnly)).toBe(true)
    }
  })
})
