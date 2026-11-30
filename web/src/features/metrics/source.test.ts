import type { MetricsSeries } from '@/api/metrics'
import { sourceOf, toChartSeries } from './series'
import { VDCM_DASHES, kindText, lineDash, sourceText, summariseSources, type SeriesSource } from './source'

const alpha: SeriesSource = { vdcmId: 'a', vdcmName: 'Alpha', entityLabel: 'Input A', entityKind: 'source' }
const bravo: SeriesSource = { vdcmId: 'b', vdcmName: 'Bravo', entityLabel: 'Output B', entityKind: 'output_ts' }

const entitySeries = (vdcmId: string, vdcmName: string, label: string, kind: string, labels: Record<string, string> = {}): MetricsSeries => ({
  metric: 'input.ts_bitrate',
  unit: 'bit/s',
  kind: 'gauge',
  entity: { entityId: `e-${label}`, vdcmId, vdcmName, kind, label },
  labels,
  points: [[1, 2]],
})

describe('source of a series', () => {
  it('reads the vDCM and the block from the entity of a service series', () => {
    expect(sourceOf(entitySeries('a', 'Alpha', 'Input A', 'source'))).toEqual(alpha)
  })

  it('reads the vDCM of a host series and names the part of it with the group title', () => {
    const host: MetricsSeries = { metric: 'host.cpu', unit: 'cores', kind: 'rate', vdcm: { vdcmId: 'a', vdcmName: 'Alpha' }, labels: {}, points: [] }
    expect(sourceOf(host, 'Host')).toEqual({ vdcmId: 'a', vdcmName: 'Alpha', entityLabel: 'Host' })
    expect(sourceOf(host)).toEqual({ vdcmId: 'a', vdcmName: 'Alpha' })
    expect(sourceOf({ ...host, vdcm: undefined })).toBeUndefined()
  })

  it('writes "vDCM name · entity label" and the kind of block in words', () => {
    expect(sourceText(alpha)).toBe('Alpha · Input A')
    expect(sourceText({ vdcmId: 'a', vdcmName: 'Alpha' })).toBe('Alpha')
    expect(kindText(alpha)).toBe('Input')
    expect(kindText(bravo)).toBe('Output')
    expect(kindText({ vdcmId: 'a', vdcmName: 'A', entityKind: 'weird_kind' })).toBe('weird kind')
  })

  it('keeps each vDCM`s lines together and in a stable order, whatever order the server sent', () => {
    const lines = toChartSeries([entitySeries('b', 'Bravo', 'Output B', 'output_ts'), entitySeries('a', 'Alpha', 'Input A', 'source')], 'TS bitrate')
    expect(lines.map((l) => l.source?.vdcmName)).toEqual(['Alpha', 'Bravo'])
    expect(lines.every((l) => l.source !== undefined)).toBe(true)
  })
})

describe('summariseSources', () => {
  it('a chart of one block is not mixed', () => {
    const s = summariseSources([{ source: alpha }, { source: alpha }])
    expect(s).toMatchObject({ mixed: false, multiVdcm: false })
    expect(s.groups).toHaveLength(1)
    expect(s.groups[0]?.members).toEqual([0, 1])
  })

  it('two blocks of one vDCM are mixed but share the vDCM', () => {
    const s = summariseSources([{ source: alpha }, { source: { ...alpha, entityLabel: 'Input B' } }])
    expect(s).toMatchObject({ mixed: true, multiVdcm: false })
  })

  it('two vDCMs are mixed and get a pattern each, ordered by id', () => {
    const s = summariseSources([{ source: bravo }, { source: alpha }, { source: alpha }])
    expect(s).toMatchObject({ mixed: true, multiVdcm: true })
    expect(s.groups.map((g) => [g.vdcmName, g.index, g.members])).toEqual([['Alpha', 0, [1, 2]], ['Bravo', 1, [0]]])
    expect(s.vdcmIndex).toEqual([1, 0, 0])
  })

  it('has no groups for lines without a source', () => {
    expect(summariseSources([{}, {}])).toMatchObject({ groups: [], mixed: false, multiVdcm: false })
  })

  it('draws the first vDCM solid and the others in distinct patterns, and keeps the ninth-line dash for a single vDCM', () => {
    const multi = summariseSources([{ source: alpha }, { source: bravo }])
    expect(lineDash(multi, 0, 8, 0)).toBeUndefined()
    expect(lineDash(multi, 1, 8, 1)).toEqual(VDCM_DASHES[1])
    expect(new Set(VDCM_DASHES.map((d) => JSON.stringify(d ?? 'solid'))).size).toBe(VDCM_DASHES.length)
    const single = summariseSources([{ source: alpha }])
    expect(lineDash(single, 8, 8, 0)).toEqual([6, 4])
    expect(lineDash(single, 2, 8, 0)).toBeUndefined()
  })
})
