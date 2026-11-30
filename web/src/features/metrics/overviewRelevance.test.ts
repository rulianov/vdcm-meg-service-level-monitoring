import type { MetricsSeries } from '@/api/metrics'
import { relevanceCatalogue } from '@/test/relevanceFixtures'
import { OVERVIEW_FAMILIES, buildLines, describeChain, offeredKeys, plannedFamilies } from './overview'

const family = (id: string) => {
  const f = OVERVIEW_FAMILIES.find((x) => x.id === id)
  if (!f) throw new Error(id)
  return f
}
const ids = (origin: 'abr' | 'srt' | 'rtp', minPairs?: number) => plannedFamilies(relevanceCatalogue(origin).hops, minPairs).map((f) => f.id)

describe('the Summary overview follows what the service originates on', () => {
  it('an ABR2TS input has its own overview charts, and no RTP/FEC chart', () => {
    expect(ids('abr')).toEqual(['ts-bitrate', 'abr2ts-download', 'abr2ts-rtt'])
    expect(ids('abr')).not.toContain('fec-missing')
  })

  it('the ABR2TS charts are worth drawing for a single block; the others still compare blocks', () => {
    expect(family('abr2ts-download').minLines).toBe(1)
    expect(family('abr2ts-rtt').minLines).toBe(1)
    expect(family('ts-bitrate').minLines).toBeUndefined()
  })

  it('the packets missing before and after FEC are only on the overview of a service with a UDP (RTP/FEC) input', () => {
    expect(ids('rtp')).toContain('fec-missing')
    expect(ids('srt')).not.toContain('fec-missing')
    expect(ids('abr', 1)).not.toContain('fec-missing')
    expect(ids('srt', 1)).not.toContain('fec-missing')
  })

  it('does not ask the store for the RTP/FEC or ABR2TS counters of a block they do not fit', () => {
    const abr = offeredKeys(relevanceCatalogue('abr').hops)
    expect(abr).toEqual(expect.arrayContaining(['input.ts_bitrate', 'abr2ts.download_errors', 'abr2ts.rtt_avg']))
    expect(abr.some((k) => k.startsWith('fec.'))).toBe(false)
    const rtp = offeredKeys(relevanceCatalogue('rtp').hops)
    expect(rtp).toEqual(expect.arrayContaining(['fec.missing_pre', 'fec.missing_post']))
    expect(rtp.some((k) => k.startsWith('abr2ts.'))).toBe(false)
  })

  it('leaves a family on for a monitor that does not tell the transports', () => {
    const hops = relevanceCatalogue('abr').hops.map((h) => ({ entity: h.entity, metrics: h.metrics, ...(h.panelIds && { panelIds: h.panelIds }) }))
    expect(plannedFamilies(hops).map((f) => f.id)).toContain('fec-missing')
    expect(offeredKeys(hops).some((k) => k.startsWith('fec.'))).toBe(true)
  })

  it('draws no FEC line for an ABR2TS block even when the answer carries its (zero) counters', () => {
    const cat = relevanceCatalogue('abr')
    const chain = describeChain(cat.hops, undefined)
    const entity = cat.hops[0]?.entity
    if (!entity) throw new Error('no hop')
    const series: MetricsSeries[] = ['fec.missing_pre', 'fec.missing_post'].map((metric) => ({ metric, unit: 'packets', kind: 'events', entity, labels: {}, points: [[10, 0], [20, 0]] }))
    expect(buildLines(family('fec-missing'), series, chain)).toEqual([])
    const abr: MetricsSeries = { metric: 'abr2ts.download_errors', unit: 'download errors', kind: 'events', entity, labels: {}, points: [[10, 0], [20, 3]] }
    expect(buildLines(family('abr2ts-download'), [abr], chain)).toHaveLength(1)
  })
})
