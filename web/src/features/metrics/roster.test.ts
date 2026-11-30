import { caller, client, connectionSeries, MUX_01, points, STEP, XCODER_03, XCODER_04 } from '@/test/connectionFixtures'
import { connectionColours } from './connections'
import { buildRoster, rosterContext } from './roster'

const series = [
  connectionSeries({ metric: 'srt.connected', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, () => 1) }),
  connectionSeries({ metric: 'srt.bitrate', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, (i) => (i + 1) * 1e6), unit: 'bit/s' }),
  connectionSeries({ metric: 'srt.rtt', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, () => 24), unit: 'ms' }),
  connectionSeries({ metric: 'srt.lost', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, (i) => (i === 2 ? 7 : i === 3 ? 5 : 0)), kind: 'events', unit: 'packets' }),
  connectionSeries({ metric: 'srt.connected', entity: XCODER_04, labels: caller('192.0.2.17'), points: points(5, () => 0) }),
  connectionSeries({ metric: 'srt.bitrate', entity: XCODER_04, labels: caller('192.0.2.17'), points: points(5, () => 0) }),
  connectionSeries({ metric: 'srt.bitrate', entity: MUX_01, labels: client('192.0.2.4', 'cam-1'), points: points(3, () => 2e6) }),
]

describe('buildRoster with status flags', () => {
  it('makes no "Unknown" row of the status flags of a block', () => {
    const flags = [
      connectionSeries({ metric: 'status.ts', entity: XCODER_03, labels: { type: 'Input_TSLoss', direction: 'in', TS: ':25005' }, points: points(5, () => 0) }),
      connectionSeries({ metric: 'status.svc', entity: XCODER_03, labels: { type: 'Input_Svc_Present', direction: 'in', TS: ':25005', service_id: '1' }, points: points(5, () => 1) }),
    ]
    expect(buildRoster(flags)).toEqual([])
    expect(buildRoster([...flags, ...series.slice(0, 3)]).map((r) => r.state)).toEqual(['up'])
  })
})

describe('buildRoster', () => {
  const rows = buildRoster(series, { addressOf: (id) => (id === 'e-in-3' ? ':25005' : undefined), step: STEP })

  it('makes one row per connection from the series of all its metrics', () => {
    expect(rows.map((r) => [r.device, r.block, r.peer])).toEqual([
      ['MUX 01', 'Output A', '→ cam-1 (192.0.2.4)'],
      ['xCoder-03', 'Input', '← 192.0.2.16'],
      ['xCoder-04', 'Input', '← 192.0.2.17'],
    ])
  })

  it('carries state, newest bit rate, loss in the range, RTT, address and the bit rate history', () => {
    const row = rows.find((r) => r.device === 'xCoder-03')
    expect(row).toMatchObject({ state: 'up', bitrate: 5e6, lost: 12, lostEstimated: false, rtt: 24, address: ':25005', protocol: 'srt', direction: 'in' })
    expect(row?.spark).toEqual([1e6, 2e6, 3e6, 4e6, 5e6])
  })

  it('reads a down link from its connected flag, and the state of a link with no flag from its bit rate', () => {
    expect(rows.find((r) => r.device === 'xCoder-04')?.state).toBe('down')
    expect(rows.find((r) => r.device === 'MUX 01')?.state).toBe('up')
  })

  it('leaves a value null when the metric was not loaded, and estimates loss while it is still served as a rate', () => {
    const mux = rows.find((r) => r.device === 'MUX 01')
    expect(mux).toMatchObject({ lost: null, rtt: null })
    const rate = buildRoster([connectionSeries({ metric: 'srt.lost', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(3, () => 0.5), kind: 'rate' })], { step: 60 })
    expect(rate[0]).toMatchObject({ lost: 90, lostEstimated: true })
    expect(buildRoster([connectionSeries({ metric: 'srt.lost', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(3, () => 0.5), kind: 'rate' })])[0]?.lost).toBeNull()
  })

  it('uses the colour of the section for each connection', () => {
    const colours = connectionColours(buildRoster(series).map((r) => r.key))
    const coloured = buildRoster(series, { colours })
    expect(coloured.map((r) => r.colour)).toEqual(coloured.map((r) => colours.get(r.key)))
    expect(new Set(coloured.map((r) => r.colour)).size).toBe(3)
  })

  it('ignores series that belong to no connection', () => {
    expect(buildRoster([{ metric: 'srt.rtt', unit: 'ms', kind: 'gauge', labels: {}, points: [] }])).toEqual([])
  })
})

describe('rosterContext', () => {
  it('names what the rows agree on and counts the rest', () => {
    const rows = buildRoster(series)
    expect(rosterContext(rows)).toMatchObject({ protocol: 'srt', connections: 3, devices: 3 })
    expect(rosterContext(rows.filter((r) => r.device === 'xCoder-03'))).toMatchObject({ protocol: 'srt', direction: 'in', device: 'xCoder-03', connections: 1, devices: 1 })
  })
})
