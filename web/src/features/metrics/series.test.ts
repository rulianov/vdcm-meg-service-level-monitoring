import type { MetricsSeries } from '@/api/metrics'
import { alignSeries, defaultVisible, eventIndices, eventsSummary, hasNoData, isolatedIndices, labelFor, seriesStats, stackAligned, toChartSeries, totalEvents } from './series'

const line = (id: string, points: [number, number | null][]) => ({ id, label: id, points })

describe('alignSeries', () => {
  it('puts points on one grid and leaves gaps as null, never interpolating', () => {
    const [xs, y] = alignSeries([line('a', [[600, 1], [660, 2], [840, 5], [900, 6]])], 60, 600, 960)
    expect(xs).toEqual([600, 660, 720, 780, 840, 900, 960])
    expect(y).toEqual([1, 2, null, null, 5, 6, null])
  })
  it('turns null and non-finite values into gaps and aligns the start down to the step', () => {
    const [xs, y] = alignSeries([line('a', [[625, 1], [690, null], [750, Number.NaN], [810, 4]])], 60, 650, 800)
    expect(xs).toEqual([600, 660, 720, 780])
    expect(y).toEqual([1, null, null, null])
  })
  it('keeps the newest unserved seconds as an empty tail', () => {
    const [xs, y] = alignSeries([line('a', [[600, 1], [660, 2]])], 60, 600, 800)
    expect(xs.at(-1)).toBe(780)
    expect(y?.slice(-2)).toEqual([null, null])
  })
  it('aligns several series on the same x values', () => {
    const data = alignSeries([line('a', [[0, 1]]), line('b', [[60, 2]])], 60, 0, 60)
    expect(data).toEqual([[0, 60], [1, null], [null, 2]])
  })
})

describe('helpers', () => {
  it('finds values with no neighbour, which a line cannot show', () => {
    expect(isolatedIndices([1, 2, null, 4, null, null, 7])).toEqual([3, 6])
    expect(isolatedIndices([null, null])).toEqual([])
  })
  it('summarises a series', () => {
    expect(seriesStats([[1, 4], [2, null], [3, 8], [4, 6]])).toEqual({ count: 3, min: 4, max: 8, mean: 6, latest: { t: 4, v: 6 } })
    expect(hasNoData([line('a', [[1, null]]), line('b', [])])).toBe(true)
    expect(hasNoData([line('a', [[1, 0]])])).toBe(false)
  })
  it('names a series from its labels', () => {
    expect(labelFor({}, 'Frames')).toBe('Frames')
    expect(labelFor({ profile_id: '720p' }, 'Frames')).toBe('Profile 720p')
    expect(labelFor({ mode: 'idle' }, 'CPU')).toBe('idle')
    expect(labelFor({ direction: 'in', srt_config: '1' }, 'RTT')).toBe('In, SRT config 1')
    expect(labelFor({ type: 'Input_TSLoss', direction: 'in', TS: ':25000' }, 'TS status')).toBe('Input TS loss (TS :25000)')
  })
  it('keeps series in label order with unique ids', () => {
    const mk = (labels: Record<string, string>): MetricsSeries => ({ metric: 'm', unit: '', kind: 'gauge', labels, points: [] })
    const lines = toChartSeries([mk({ mode: 'user' }), mk({ mode: 'idle' }), mk({ mode: 'idle' })], 'CPU')
    expect(lines.map((l) => l.label)).toEqual(['idle', 'idle', 'user'])
    expect(new Set(lines.map((l) => l.id)).size).toBe(3)
  })
  it('shows at most eight lines at first, the ones with the highest peak', () => {
    const many = Array.from({ length: 12 }, (_, i) => line(`s${String(i)}`, [[0, i]]))
    const shown = defaultVisible(many)
    expect(shown.size).toBe(8)
    expect(shown.has('s11')).toBe(true)
    expect(shown.has('s0')).toBe(false)
    expect(defaultVisible(many.slice(0, 3)).size).toBe(3)
  })
})

describe('events', () => {
  it('gives a dot to each step with events and none to zero, null or junk', () => {
    expect(eventIndices([0, 3, null, 1, undefined, 0, Number.NaN, 12, -1])).toEqual([1, 3, 7])
    expect(eventIndices([])).toEqual([])
  })

  it('summarises a series: total, steps with events, the worst step and the last', () => {
    expect(eventsSummary([[600, 0], [660, 3], [720, null], [780, 1], [840, 0]])).toEqual({ total: 4, steps: 2, peak: 3, lastAt: 780 })
    expect(eventsSummary([[600, 0], [660, 0]])).toEqual({ total: 0, steps: 0, peak: 0, lastAt: null })
    expect(eventsSummary([])).toEqual({ total: 0, steps: 0, peak: 0, lastAt: null })
  })

  it('totals all series, so that "no events" can be told from "no data"', () => {
    const quiet = [line('a', [[600, 0]]), line('b', [[600, 0]])]
    expect(totalEvents(quiet)).toBe(0)
    expect(hasNoData(quiet)).toBe(false)
    expect(totalEvents([...quiet, line('c', [[660, 2]])])).toBe(2)
  })

  it('labels the PID series, and the server\'s two non-PID buckets', () => {
    expect(labelFor({ pid: '256' }, 'Continuity counter errors')).toBe('PID 256')
    expect(labelFor({ pid: 'other' }, 'x')).toBe('Other PIDs')
    expect(labelFor({ pid: 'unattributed' }, 'x')).toBe('No PID given')
    expect(labelFor({}, 'Continuity counter errors')).toBe('Continuity counter errors')
  })
})

describe('connection names (docs/UI_DESIGN.md §4.3)', () => {
  const entity = { entityId: 'e1', vdcmId: 'v1', vdcmName: 'xCoder-03', kind: 'source', label: 'Input' }
  const mk = (labels: Record<string, string>, metric = 'srt.rtt', e = entity): MetricsSeries => ({ metric, unit: 'ms', kind: 'gauge', entity: e, labels, points: [[0, 1]] })

  it('knows direction, client_ip and client_name when it has only labels', () => {
    expect(labelFor({ direction: 'input', client_ip: '192.0.2.16' }, 'RTT')).toBe('In, ← 192.0.2.16')
    expect(labelFor({ direction: 'output', client_ip: '192.0.2.4', client_name: 'cam-1' }, 'RTT')).toBe('Out, → cam-1 (192.0.2.4)')
    expect(labelFor({ client_name: 'cam-1' }, 'RTT')).toBe('cam-1')
    expect(labelFor({ direction: 'in' }, 'RTT')).toBe('In')
  })

  it('never names a line from channel_id, which is the literal "content_name" in the lab', () => {
    expect(labelFor({ channel_id: 'content_name' }, 'Round-trip time')).toBe('Round-trip time')
    expect(labelFor({ channel_id: 'content_name', direction: 'in' }, 'x')).toBe('In')
    expect(labelFor({ channel_id: 'content_name', srt_config: 'caller 1.2.3.4:5' }, 'x')).toBe('SRT config caller 1.2.3.4:5')
  })

  it('names a connection line device › block · peer instead of "SRT config caller…, Client 0"', () => {
    const [line] = toChartSeries([mk({ channel_id: 'content_name', direction: 'input', srt_config: 'caller 192.0.2.16:34001', client_id: '0', client_ip: '192.0.2.16' })], 'Round-trip time')
    expect(line?.label).toBe('xCoder-03 › Input · ← 192.0.2.16')
    expect(line?.label).not.toMatch(/Client 0|content_name|SRT config/)
    expect(line?.connection).toMatchObject({ device: 'xCoder-03', block: 'Input', direction: 'in' })
    expect(line?.metric).toBe('srt.rtt')
  })

  it('uses the output client name and address', () => {
    const out = { ...entity, entityId: 'e2', kind: 'output_ts', label: 'Output A', vdcmName: 'MUX 01' }
    const [line] = toChartSeries([mk({ direction: 'output', client_ip: '192.0.2.4', client_name: 'cam-1' }, 'srt.rtt', out)], 'RTT')
    expect(line?.label).toBe('MUX 01 › Output A · → cam-1 (192.0.2.4)')
  })

  it('falls back to the config text without an address, and to device › block with nothing else', () => {
    expect(toChartSeries([mk({ direction: 'input', srt_config: 'caller 192.0.2.16:34001' })], 'x')[0]?.label).toBe('xCoder-03 › Input · caller 192.0.2.16:34001')
    expect(toChartSeries([mk({ direction: 'input' })], 'x')[0]?.label).toBe('xCoder-03 › Input')
  })

  it('names the status flags of one block apart (they all have the block and a direction, not a link)', () => {
    const lines = toChartSeries(
      [
        mk({ type: 'Input_Svc_Loss', direction: 'in', TS: ':25000', service_id: '1' }, 'status.svc'),
        mk({ type: 'Input_Svc_Present', direction: 'in', TS: ':25000', service_id: '1' }, 'status.svc'),
      ],
      'Service status flags',
    )
    expect(lines.map((l) => l.label).sort()).toEqual(['Input service loss (TS :25000, service 1)', 'Input service present (TS :25000, service 1)'])
    expect(lines.every((l) => l.connection === undefined)).toBe(true)
    expect(lines[0]?.labels?.type).toBeDefined()
  })

  it('leaves series without connection labels named as before', () => {
    const [pid] = toChartSeries([mk({ pid: '256' }, 'input.cc_errors')], 'CC errors')
    expect(pid?.label).toBe('PID 256')
    expect(pid?.connection).toBeUndefined()
  })

  it('tells two clients of one listener apart by the vDCM\'s counter when nothing else does', () => {
    const lines = toChartSeries([mk({ direction: 'output', client_id: '0' }), mk({ direction: 'output', client_id: '1' })], 'x')
    expect(lines.map((l) => l.label)).toEqual(['xCoder-03 › Input (client 0)', 'xCoder-03 › Input (client 1)'])
    expect(new Set(lines.map((l) => l.id)).size).toBe(2)
  })

  it('draws a connection in the colour its section gave it, the same in every metric', () => {
    const labels = { direction: 'input', client_ip: '192.0.2.16' }
    const key = toChartSeries([mk(labels)], 'x')[0]?.connection?.key ?? ''
    const colours = new Map([[key, 'var(--series-6)']])
    const rtt = toChartSeries([mk(labels, 'srt.rtt')], 'x', undefined, { colours })
    const bitrate = toChartSeries([mk(labels, 'srt.bitrate')], 'x', undefined, { colours })
    expect(rtt[0]?.colour).toBe('var(--series-6)')
    expect(bitrate[0]?.colour).toBe('var(--series-6)')
    expect(toChartSeries([mk(labels)], 'x')[0]?.colour).toBeUndefined() // no colours given: the chart's own slots
  })

  it('leads the name with the metric part for charts that carry several metrics', () => {
    const lines = toChartSeries([mk({ direction: 'input', client_ip: '192.0.2.16' }, 'srt.lost'), mk({ direction: 'input', client_ip: '192.0.2.16' }, 'srt.belated')], 'x', undefined, {
      partLabels: { 'srt.lost': 'Lost', 'srt.belated': 'Belated' },
    })
    expect(lines.map((l) => l.label)).toEqual(['Belated · xCoder-03 › Input · ← 192.0.2.16', 'Lost · xCoder-03 › Input · ← 192.0.2.16'])
  })

  it('can name lines from labels alone', () => {
    expect(toChartSeries([mk({ direction: 'input', client_ip: '192.0.2.16' })], 'x', undefined, { connectionNames: false })[0]?.label).toBe('In, ← 192.0.2.16')
  })
})

describe('stackAligned', () => {
  const data: [number[], ...(number | null)[][]] = [[0, 60, 120], [1, 1, null], [2, 0, 3], [4, 5, 6], [9, 9, 9]]

  it('replaces the stacked columns by running sums with the first stacked series on top, and leaves the others alone', () => {
    // Series 1, 2 and 3 are stacked; series 4 is a line drawn over them as it is.
    const out = stackAligned(data, [true, true, true, false], [true, true, true, true])
    expect(out[0]).toEqual([0, 60, 120])
    expect(out[1]).toEqual([7, 6, null]) // 1 + 2 + 4, 1 + 0 + 5, a gap stays a gap
    expect(out[2]).toEqual([6, 5, 9]) // 2 + 4, 0 + 5, 3 + 6
    expect(out[3]).toEqual([4, 5, 6])
    expect(out[4]).toBe(data[4]) // not stacked: the very same column
  })

  it('closes up over a hidden series: it adds nothing to the others', () => {
    const out = stackAligned(data, [true, true, true, false], [true, false, true, true])
    expect(out[1]).toEqual([5, 6, null]) // series 2 left out of the sums
    expect(out[3]).toEqual([4, 5, 6])
  })

  it('does not change a chart with nothing stacked, and never mutates its input', () => {
    expect(stackAligned(data, [false, false, false, false], [true, true, true, true])).toBe(data)
    const copy = JSON.stringify(data)
    stackAligned(data, [true, true, false, false], [true, true, true, true])
    expect(JSON.stringify(data)).toBe(copy)
  })

  it('treats a missing value as zero for the sum of the others but leaves its own cell empty', () => {
    const out = stackAligned([[0, 60], [null, 2], [3, 4]], [true, true], [true, true])
    expect(out[1]).toEqual([null, 6])
    expect(out[2]).toEqual([3, 4])
  })
})
