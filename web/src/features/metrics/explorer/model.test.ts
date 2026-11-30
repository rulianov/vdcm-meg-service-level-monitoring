import type { ServiceMetricsCatalogue } from '@/api/metrics'
import { EXPLORER_PANELS } from '@/test/explorerCatalogue'
import { explorerServiceCatalogue, explorerVdcmCatalogue } from '@/test/explorerFixtures'
import { entryFixture, hopFixture } from '@/test/fakeMetricsApi'
import { addressOfLabel, buildServiceSections, buildVdcmSections, devicesOf, vdcmSlotsOf } from './model'
import { resolveLink } from './Explorer'

describe('buildServiceSections', () => {
  const sections = buildServiceSections(explorerServiceCatalogue())

  it('lists the sections that have a drawable panel in the server order, named like the Grafana rows', () => {
    expect(sections.map((s) => s.id)).toEqual(['ts-cc', 'dejitter', 'fec', 'srt-in', 'srt-out', 'ts-out'])
    expect(sections.map((s) => s.title)).toEqual(['TS & CC', 'Input Dejittering', 'FEC', 'SRT · Input', 'SRT · Output', 'TS & CC · Output'])
    expect(sections.find((s) => s.id === 'srt-in')?.catalogueTitle).toBe('SRT Input Stats')
  })

  it('puts a block in the sections of its kind that have data for it, and not in the others', () => {
    const blocks = (id: string) => sections.find((s) => s.id === id)?.blocks.map((b) => b.entityId)
    expect(blocks('srt-in')).toEqual(['i1', 'i2', 'i3', 'i5']) // the UDP input has no SRT metric
    expect(blocks('srt-out')).toEqual(['o1', 'o2'])
    expect(blocks('ts-cc')).toEqual(['i1', 'i2', 'i3', 'i4', 'i5'])
    expect(blocks('ts-out')).toEqual(['o1', 'o2', 'o3'])
  })

  it('asks for the parts of the drawable panels, once each, and marks the protocols that have connections', () => {
    const srtIn = sections.find((s) => s.id === 'srt-in')
    expect(srtIn?.connectionType).toBe(true)
    expect(sections.find((s) => s.id === 'fec')?.connectionType).toBe(false)
    const keys = srtIn?.keys ?? []
    expect(new Set(keys).size).toBe(keys.length)
    expect(keys).toEqual(expect.arrayContaining(['srt.lost', 'srt.belated', 'srt.rtt', 'srt.connected', 'srt.uptime']))
    expect(keys).not.toContain('srt.retransmitted') // an output counter
  })

  it('leaves out a panel none of whose parts has data', () => {
    const cat = explorerServiceCatalogue()
    cat.hops = cat.hops.map((h) => ({ ...h, metrics: h.metrics.map((m) => (m.key === 'srt.belated' ? { ...m, available: false } : m)) }))
    const srtIn = buildServiceSections(cat).find((s) => s.id === 'srt-in')
    expect(srtIn?.panels.find((p) => p.id === 'srt-in-errors')).toBeDefined() // lost is still there
    expect(srtIn?.panels.map((p) => p.id)).not.toContain('srt-in-belated-ts')
    expect(EXPLORER_PANELS.some((p) => p.id === 'srt-in-belated-ts')).toBe(true)
  })

  it('falls back to one section per catalogue group, one chart per metric, for a monitor without descriptors', () => {
    const cat: ServiceMetricsCatalogue = {
      serviceId: 's',
      name: 'S',
      partial: false,
      hops: [
        hopFixture('e1', 'Source', 'source', [entryFixture('input.ts_bitrate', { title: 'TS bitrate' }), entryFixture('input.cc_errors', { kind: 'events', unit: 'CC errors' }), entryFixture('srt.rtt', { unit: 'ms', available: false })]),
        hopFixture('e2', 'Packager', 'packager', [entryFixture('packager.frames')], { id: 'b', name: 'Bravo' }),
      ],
    }
    const out = buildServiceSections(cat, { input: 'Input', packager: 'Packager' })
    expect(out.map((s) => s.title)).toEqual(['Input', 'Packager'])
    expect(out[0]?.panels.map((p) => [p.id, p.view])).toEqual([['input.ts_bitrate', 'line'], ['input.cc_errors', 'events']])
    expect(out[0]?.blocks.map((b) => b.entityId)).toEqual(['e1'])
  })
})

describe('buildVdcmSections', () => {
  it('lists the host and application sections of the descriptors', () => {
    const out = buildVdcmSections(explorerVdcmCatalogue())
    expect(out.map((s) => s.title)).toEqual(['Network', 'CPU and load', 'Memory', 'Disk', 'Time sync', 'Processes', 'Application'])
    expect(out.every((s) => s.scope === 'vdcm' && s.blocks.length === 0)).toBe(true)
  })
})

describe('helpers', () => {
  it('reads the port or address of a block from its label', () => {
    expect(addressOfLabel('SRT :25005')).toBe(':25005')
    expect(addressOfLabel('UDP 233.31.1.11:50000')).toBe('233.31.1.11:50000')
    expect(addressOfLabel('Transcode HEVC to AVC')).toBeUndefined()
  })

  it('gives each device one colour slot by sorted id, and lists devices by name', () => {
    const sections = buildServiceSections(explorerServiceCatalogue())
    expect([...vdcmSlotsOf(sections)]).toEqual([['v3', 0], ['v4', 1], ['v5', 2]])
    expect(devicesOf(sections).map((d) => d.name)).toEqual(['MUX-01', 'xCoder-03', 'xCoder-04'])
  })

  it('resolves a link by metric key or panel id, narrowed by the block and the section', () => {
    const sections = buildServiceSections(explorerServiceCatalogue())
    expect(resolveLink(sections, { m: 'srt.lost', dev: 'i1' })).toEqual({ sectionId: 'srt-in', panelId: 'srt-in-errors' })
    expect(resolveLink(sections, { m: 'srt.lost', dev: 'o1' })).toEqual({ sectionId: 'srt-out', panelId: 'srt-out-errors' })
    expect(resolveLink(sections, { m: 'srt-out-rtt' })).toEqual({ sectionId: 'srt-out', panelId: 'srt-out-rtt' })
    expect(resolveLink(sections, { sec: 'fec' })).toEqual({ sectionId: 'fec' })
    expect(resolveLink(sections, { m: 'srt.lost', sec: 'srt-out' })?.sectionId).toBe('srt-out')
    expect(resolveLink(sections, { m: 'nope.nothing' })).toBeUndefined()
    expect(resolveLink(sections, { m: 'srt.lost', dev: 'i4' })).toBeUndefined() // the UDP input has no SRT
  })
})
