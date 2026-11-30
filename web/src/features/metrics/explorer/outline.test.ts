import { explorerServiceCatalogue } from '@/test/explorerFixtures'
import { buildServiceSections } from './model'
import { buildOutline, sectionHealth, worst } from './outline'
import type { SectionDerived } from './panelData'

const sections = buildServiceSections(explorerServiceCatalogue())
const derived = (patch: Partial<SectionDerived>): SectionDerived => ({ rows: [], colours: new Map(), units: [], eventsTotal: null, blocks: 0, devices: 0, ...patch })

describe('health', () => {
  it('says alarm, events, ok, none or unknown', () => {
    expect(sectionHealth(true, undefined)).toBe('alarm')
    expect(sectionHealth(false, undefined)).toBe('unknown')
    expect(sectionHealth(false, derived({ eventsTotal: 3 }))).toBe('events')
    expect(sectionHealth(false, derived({ eventsTotal: 0 }))).toBe('ok')
    expect(sectionHealth(false, derived({ eventsTotal: null }))).toBe('none')
    expect(sectionHealth(true, derived({ eventsTotal: 0 }))).toBe('alarm')
  })

  it('ranks the worst first', () => {
    expect(worst('ok', 'events')).toBe('events')
    expect(worst('events', 'alarm')).toBe('alarm')
    expect(worst('ok', 'unknown')).toBe('unknown')
  })
})

describe('outline', () => {
  it('starts with Summary, then protocol, section and connection, with counts and health', () => {
    const tree = buildOutline({
      sections,
      derived: new Map([['srt-in', derived({ eventsTotal: 2, rows: [{ key: 'k1', deviceId: 'v3', device: 'xCoder-03', block: 'SRT :25005', address: ':25005', peer: 'caller 192.0.2.16', state: 'up', bitrate: 1, lost: 4, lostEstimated: false, rtt: 1, spark: [], colour: 'blue' }], colours: new Map([['k1', 'blue']]) })]]),
      alarmed: new Set(['i4']),
      hasSummary: true,
    })
    expect(tree.map((n) => `${n.kind}:${n.label}`)).toEqual(['summary:Summary', 'protocol:TS', 'protocol:FEC', 'protocol:SRT'])
    const ts = tree[1]
    expect(ts?.children.map((c) => c.label)).toEqual(['TS & CC', 'Input Dejittering', 'TS & CC · Output'])
    expect(ts?.health).toBe('alarm') // the UDP input has an open alarm
    expect(ts?.count).toBe(8) // distinct blocks: five inputs and three outputs, not a sum of sections
    const srt = tree[3]
    expect(srt?.children.map((c) => `${c.label}:${String(c.count)}`)).toEqual(['Input:1', 'Output:2'])
    expect(srt?.children[0]?.children[0]).toMatchObject({ kind: 'connection', label: 'xCoder-03 :25005 caller 192.0.2.16', colour: 'blue', health: 'events' })
    expect(srt?.children[0]?.health).toBe('events')
    expect(srt?.children[1]?.health).toBe('unknown')
  })

  it('shows the matches while a search is on', () => {
    const tree = buildOutline({ sections, derived: new Map(), alarmed: new Set(), matches: new Map([['srt-in', 2]]), hasSummary: false })
    const input = tree.flatMap((n) => n.children).find((n) => n.sectionId === 'srt-in')
    expect(input?.count).toBe(2)
    expect(tree[0]?.kind).toBe('protocol')
  })
})
