import { familyFixture } from '@/test/fakeCustomMetricsApi'
import {
  denominatorsFor,
  draftFor,
  draftProblems,
  humaniseFamily,
  idFromTitle,
  metricOf,
  parseScale,
  withKind,
} from './customMetricForm'

const limits = { matchers: 5, labels: 6 }

describe('custom metric form: ids and titles', () => {
  it('turns a title into a free id of lower-case letters, digits and underscores that starts with a letter', () => {
    expect(idFromTitle('DVB-S2 C/N', new Set())).toBe('dvb_s2_c_n')
    expect(idFromTitle('  Ünïcode — title ', new Set())).toBe('unicode_title')
    expect(idFromTitle('2 channels', new Set())).toBe('m_2_channels')
    expect(idFromTitle('!!!', new Set())).toBe('metric')
    expect(idFromTitle('x'.repeat(80), new Set()).length).toBeLessThanOrEqual(36)
  })

  it('keeps ids apart', () => {
    expect(idFromTitle('Disk reads', new Set(['disk_reads']))).toBe('disk_reads_2')
    expect(idFromTitle('Disk reads', new Set(['disk_reads', 'disk_reads_2']))).toBe('disk_reads_3')
  })

  it('names a family in words', () => {
    expect(humaniseFamily('vdcm_dvbs2_cn_gauge')).toBe('Dvbs2 cn')
    expect(humaniseFamily('node_disk_read_bytes_total')).toBe('Node disk read bytes')
    expect(humaniseFamily('vdcm_')).toBe('vdcm_')
  })
})

describe('custom metric form: what a family prefills', () => {
  it('shows a gauge as a line with the Grafana unit', () => {
    const d = draftFor(familyFixture('vdcm_dvbs2_cn_gauge', { unit: 'dB', labels: ['PortName'] }))
    expect(d).toMatchObject({ kind: 'gauge', unit: 'dB', chart: 'line', section: 'custom', tier: 'more', scope: 'device', source: 'svc' })
  })

  it('follows how Grafana draws a counter: events as dots, a rate as a line', () => {
    const events = draftFor(familyFixture('vdcm_dpi_counter_total', { type: 'counter', draw: 'events' }))
    expect(events).toMatchObject({ kind: 'events', chart: 'events', unit: 'events' })
    const rate = draftFor(familyFixture('node_disk_read_bytes_total', { type: 'counter', draw: 'rate', unit: 'bytes/s' }))
    expect(rate).toMatchObject({ kind: 'rate', chart: 'line', unit: 'bytes/s' })
    expect(draftFor(familyFixture('x_total', { type: 'counter', unit: 'short' })).unit).toBe('short/s')
    expect(draftFor(familyFixture('y_total', { type: 'counter' })).unit).toBe('count/s')
  })

  it('changes the unit and the chart with the kind, but keeps a unit the reader typed', () => {
    const d = draftFor(familyFixture('x_total', { type: 'counter', draw: 'rate', unit: 'bytes/s' }))
    const asEvents = withKind(d, 'events')
    expect(asEvents).toMatchObject({ kind: 'events', unit: 'events', chart: 'events', scale: '' })
    const typed = withKind({ ...d, unit: 'frames/s' }, 'events')
    expect(typed.unit).toBe('frames/s')
    expect(withKind(withKind(d, 'ratio'), 'rate').denominator).toBe('')
  })

  it('offers as denominators the counters of the same endpoint and join, including a built-in one', () => {
    const fams = [
      familyFixture('a_total', { type: 'counter', join: 'ts', sources: ['svc'] }),
      familyFixture('b_total', { type: 'counter', join: 'ts', sources: ['svc'] }),
      familyFixture('c_total', { type: 'counter', join: 'ts', sources: ['svc'], selectable: false, reason: 'already built in' }),
      familyFixture('d_total', { type: 'counter', join: 'vdcm', sources: ['svc'] }),
      familyFixture('e_total', { type: 'counter', join: 'ts', sources: ['host'] }),
      familyFixture('f_gauge', { join: 'ts', sources: ['svc'] }),
      familyFixture('g_total', { type: 'counter', join: 'ts', sources: ['svc'], selectable: false, reason: 'not in the captures yet' }),
    ]
    const d = withKind(draftFor(fams[0] as (typeof fams)[number]), 'ratio')
    expect(denominatorsFor(d, fams).map((f) => f.name)).toEqual(['b_total', 'c_total'])
  })
})

describe('custom metric form: the row that is sent', () => {
  it('sends only what the reader set', () => {
    const d = { ...draftFor(familyFixture('vdcm_dvbs2_cn_gauge', { unit: 'dB', labels: ['PortName'] })), title: ' DVB C/N ', labels: ['PortName'], tier: 'key' as const }
    expect(metricOf(d, 'dvb_c_n')).toEqual({ id: 'dvb_c_n', title: 'DVB C/N', family: 'vdcm_dvbs2_cn_gauge', kind: 'gauge', unit: 'dB', scope: 'device', labels: ['PortName'], chart: 'line', section: 'custom', tier: 'key' })
  })

  it('names the endpoint only for a family both endpoints export, and the mode only for a counter', () => {
    const both = draftFor(familyFixture('process_resident_memory_bytes', { sources: ['host', 'svc'] }))
    expect(metricOf({ ...both, source: 'svc' }, 'rss').source).toBe('svc')
    const counter = metricOf(draftFor(familyFixture('x_total', { type: 'counter', draw: 'events' })), 'x')
    expect(counter).toMatchObject({ kind: 'counter', mode: 'events', chart: 'events' })
    expect(counter).not.toHaveProperty('source')
    expect(metricOf(withKind({ ...draftFor(familyFixture('x_total', { type: 'counter' })), denominator: 'y_total' }, 'ratio'), 'r')).toMatchObject({ kind: 'ratio', denominator: 'y_total', unit: 'ratio' })
  })

  it('sends fixed matches, a scale and a reduction for a gauge', () => {
    const d = { ...draftFor(familyFixture('vdcm_dejitter_stats', { labels: ['type'] })), scale: '0.001', agg: 'max' as const, match: [{ label: 'type', value: 'avgerr' }, { label: '', value: 'ignored' }] }
    expect(metricOf(d, 'dj')).toMatchObject({ scale: 0.001, agg: 'max', match: { type: 'avgerr' } })
    expect(metricOf({ ...d, scale: '1' }, 'dj')).not.toHaveProperty('scale')
  })

  it('reads a scale as a number or says it is not one', () => {
    expect(parseScale('')).toBeUndefined()
    expect(parseScale(' 0.001 ')).toBe(0.001)
    expect(parseScale('8')).toBe(8)
    expect(parseScale('1e-3')).toBe(0.001)
    expect(parseScale('-1')).toBeNaN()
    expect(parseScale('eight')).toBeNaN()
  })

  it('finds what is wrong before it is sent', () => {
    const d = draftFor(familyFixture('x_total', { type: 'counter', draw: 'rate' }))
    expect(draftProblems({ ...d, title: ' ' }, limits)).toEqual({ title: 'Give the metric a title.' })
    expect(draftProblems({ ...d, unit: '' }, limits)).toEqual({ unit: 'Name the unit.' })
    expect(draftProblems(withKind(d, 'ratio'), limits)).toEqual({ denominator: 'Pick the counter to divide by.' })
    expect(draftProblems({ ...d, scale: 'x' }, limits).scale).toBeDefined()
    expect(draftProblems({ ...d, labels: ['a', 'b', 'c', 'd', 'e', 'f', 'g'] }, limits).labels).toBeDefined()
    expect(draftProblems({ ...d, match: [{ label: 'type', value: ' ' }] }, limits).match).toBeDefined()
    expect(draftProblems(draftFor(familyFixture('g', { unit: '' })), limits)).toEqual({})
  })
})
