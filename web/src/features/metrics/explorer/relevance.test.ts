import { relevanceCatalogue, type Origin } from '@/test/relevanceFixtures'
import { buildServiceSections } from './model'
import { orderSections, sectionRank } from './relevance'

const build = (origin: Origin) => buildServiceSections(relevanceCatalogue(origin))
const order = (origin: Origin, alarm: (id: string) => boolean = () => false) =>
  orderSections(build(origin), (s) => alarm(s.id)).map((s) => `${s.id}${s.relevant ? '' : '!'}`)

describe('which sections fit the service, and in which order they come', () => {
  it('an ABR2TS input: the ABR2TS sections come first, the RTP/FEC section does not fit, SRT is not offered at all', () => {
    expect(order('abr')).toEqual(['abr2ts-input', 'abr2ts-metrics', 'ts-cc', 'dejitter', 'ts-out', 'fec!'])
  })

  it('an SRT input: the SRT input section comes first; FEC and ABR2TS do not appear as relevant', () => {
    const ids = order('srt')
    expect(ids.slice(0, 3)).toEqual(['srt-in', 'ts-cc', 'dejitter'])
    expect(ids).toContain('fec!')
    expect(ids.some((i) => i.startsWith('abr2ts'))).toBe(false)
  })

  it('a UDP input can carry RTP/FEC: the FEC section fits, after the generic TS sections and never first', () => {
    expect(order('rtp')).toEqual(['ts-cc', 'dejitter', 'fec', 'ts-out'])
  })

  it('an open alarm does not lift an output or a generic section above the input\'s own sections', () => {
    const ids = order('abr', (id) => id === 'ts-out' || id === 'ts-cc' || id === 'dejitter')
    expect(ids.slice(0, 2)).toEqual(['abr2ts-input', 'abr2ts-metrics'])
    expect(ids.indexOf('ts-cc')).toBeLessThan(ids.indexOf('ts-out'))
  })

  it('an alarm orders sections of the same rank: the alarmed one first', () => {
    const ids = order('rtp', (id) => id === 'fec')
    expect(ids.slice(0, 3)).toEqual(['fec', 'ts-cc', 'dejitter'])
  })

  it('a monitor that does not say what the blocks are (no requires, no relevantPanelIds) leaves every section relevant, in the server\'s order', () => {
    const old = relevanceCatalogue('abr')
    for (const h of old.hops) {
      delete h.relevantPanelIds
      delete h.transport
    }
    old.sections = old.sections?.map((sec) => Object.fromEntries(Object.entries(sec).filter(([k]) => k !== 'requires')) as typeof sec)
    const sections = buildServiceSections(old)
    expect(sections.every((s) => s.relevant)).toBe(true)
    expect(orderSections(sections, () => false).map((s) => s.id)).toEqual(['ts-cc', 'dejitter', 'fec', 'abr2ts-input', 'abr2ts-metrics', 'ts-out'])
  })

  it('ranks input-specific, generic input, specific output, generic output, the rest, then what does not fit', () => {
    const r = (side: 'in' | 'out' | 'other', specific: boolean, relevant = true) => sectionRank({ side, specific, relevant })
    expect([r('in', true), r('in', false), r('out', true), r('out', false), r('other', false), r('in', true, false)]).toEqual([0, 1, 2, 3, 4, 5])
  })

  it('a section that does not fit is built from the blocks it does not fit, so "Show all sections" has something to draw', () => {
    const fec = build('abr').find((s) => s.id === 'fec')
    expect(fec?.relevant).toBe(false)
    expect(fec?.blockIds.has('in1')).toBe(true)
  })

  it('the blocks of a relevant section are the ones it fits', () => {
    const cat = relevanceCatalogue('rtp')
    const second = { ...(cat.hops[0] as (typeof cat.hops)[number]), entity: { ...(cat.hops[0] as (typeof cat.hops)[number]).entity, entityId: 'in2', label: 'HTTP origin', protocol: 'HTTP' }, transport: 'abr2ts' }
    second.relevantPanelIds = (second.relevantPanelIds ?? []).filter((id) => !id.startsWith('fec-'))
    const fec = buildServiceSections({ ...cat, hops: [...cat.hops, second] }).find((s) => s.id === 'fec')
    expect(fec?.relevant).toBe(true)
    expect([...(fec?.blockIds ?? [])]).toEqual(['in1'])
  })
})
