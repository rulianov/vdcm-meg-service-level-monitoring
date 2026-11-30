import { explorerServiceCatalogue } from '@/test/explorerFixtures'
import { buildServiceSections } from './model'
import { rankItems, runSearch, sectionItems, words } from './search'
import type { RosterRow } from '../roster'

const sections = buildServiceSections(explorerServiceCatalogue())
const items = sections.flatMap((s) => sectionItems(s, undefined))

const row = (patch: Partial<RosterRow>): RosterRow => ({ key: 'k', deviceId: 'v3', device: 'xCoder-03', block: 'SRT :26001', address: ':26001', direction: 'out', protocol: 'srt', peer: '→ cam-2 (10.9.1.2)', state: 'up', bitrate: 1, lost: 0, lostEstimated: false, rtt: 1, spark: [], colour: 'red', ...patch })

describe('search', () => {
  it('splits the query into words, ignoring case and accents', () => {
    expect(words('  SRT   Lost, xCoder-03 ')).toEqual(['srt', 'lost', 'xcoder-03'])
    expect(words('Café')).toEqual(['cafe'])
  })

  it('finds charts by metric title, protocol, direction, device and block from the catalogue alone', () => {
    const hit = (q: string) => [...runSearch(items, q).sections.keys()].sort()
    expect(hit('transmission errors')).toEqual(['srt-in', 'srt-out'])
    expect(hit('packets lost srt in')).toContain('srt-in')
    expect(hit('xcoder-04 srt')).toEqual(expect.arrayContaining(['srt-in', 'srt-out']))
    expect(hit('233.31.1.11')).toEqual(expect.arrayContaining(['ts-cc', 'fec'])) // the address in a block label
    expect(hit('mux-01 fec')).toEqual(['fec', 'srt-in']) // the FEC section, and the SRT input of MUX-01 with its FEC panels
    expect(hit('nothing like this')).toEqual([])
    expect(runSearch(items, '   ').items).toEqual([])
  })

  it('needs every word in the same candidate: a chart of a block, not any chart and any block', () => {
    // "xCoder-04" is not on the UDP input, whose address is 233.31.1.11:50000.
    expect(runSearch(items, 'xcoder-04 233.31.1.11').items).toEqual([])
  })

  it('counts the distinct blocks that match in each section, for the outline', () => {
    const r = runSearch(items, 'xcoder-03 rtt')
    expect(r.targets.get('srt-in')).toBe(2) // i1 and i2
    expect(r.targets.get('srt-out')).toBe(1) // o1
  })

  it('adds the connections of the sections that have loaded: client names and addresses', () => {
    const out = sections.find((s) => s.id === 'srt-out')
    if (!out) throw new Error('no section')
    expect(runSearch(sectionItems(out, undefined), 'cam-2').items).toEqual([])
    const withRows = sectionItems(out, [row({ key: 'a' }), row({ key: 'b', peer: '→ cam-1 (10.9.1.1)' })])
    const r = runSearch(withRows, 'cam-2')
    expect(r.items.length).toBeGreaterThan(0)
    expect(new Set(r.items.map((i) => i.connectionKey))).toEqual(new Set(['a']))
    expect(r.items[0]?.entityId).toBe('o1')
    expect(runSearch(withRows, '10.9.1.2').items.length).toBeGreaterThan(0)
  })

  it('writes the palette entries like "Packets lost · SRT in · xCoder-03 :25005"', () => {
    const labels = runSearch(items, 'transmission srt in xcoder-03').items.map((i) => i.label)
    expect(labels).toContain('Transmission Errors · SRT in · xCoder-03 SRT :25005')
    const ranked = rankItems(runSearch(items, 'rtt').items, 'rtt', 5)
    expect(ranked).toHaveLength(5)
    expect(rankItems(runSearch(items, 'rtt').items, 'rtt', 3)).toHaveLength(3)
  })

  it('names the metric and the block a link would carry', () => {
    const item = runSearch(items, 'transmission srt in xcoder-04').items[0]
    expect(item).toMatchObject({ sectionId: 'srt-in', panelId: 'srt-in-errors', metric: 'srt.lost', entityId: 'i3' })
  })
})
