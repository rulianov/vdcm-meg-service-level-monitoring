import { connectionSeries, caller, client, MUX_01, points, XCODER_03, XCODER_04 } from '@/test/connectionFixtures'
import { contextText, deriveContext, fitContext, isEmptyContext, middleTruncate, protocolCode, protocolFromMetric, protocolName, readDirection } from './context'
import { toChartSeries } from './series'

describe('contextText', () => {
  it('reads a single connection with protocol, direction, device, block, port and far end', () => {
    expect(contextText({ protocol: 'srt', direction: 'in', device: 'xCoder-03', block: 'Input', port: ':25005', peer: 'caller 192.0.2.16:34001' })).toBe(
      '[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001',
    )
  })

  it('reads many connections as counts, without a far end', () => {
    expect(contextText({ protocol: 'SRT', direction: 'in', connections: 5, devices: 3, peer: 'ignored' })).toBe('[SRT] [IN] · 5 connections · 3 devices')
    expect(contextText({ protocol: 'srt', direction: 'out', connections: 2, devices: 1 })).toBe('[SRT] [OUT] · 2 connections · 1 device')
  })

  it('names the device once when the connections are all on it', () => {
    expect(contextText({ protocol: 'srt', direction: 'in', device: 'xCoder-03', block: 'Input', connections: 3, devices: 1 })).toBe('[SRT] [IN] xCoder-03 › Input · 3 connections')
  })

  it('treats a count of one as a single connection, and degrades to what is known', () => {
    expect(contextText({ protocol: 'rist', connections: 1, device: 'MUX 01' })).toBe('[RIST] MUX 01')
    expect(contextText({ device: 'Alpha', block: 'Host' })).toBe('Alpha › Host')
    expect(contextText({})).toBe('')
    expect(isEmptyContext({})).toBe(true)
    expect(isEmptyContext({ protocol: 'srt' })).toBe(false)
  })
})

describe('protocols and directions', () => {
  it('gives each protocol a letter code and a name', () => {
    expect(protocolCode('srt')).toBe('SRT')
    expect(protocolCode('packager')).toBe('PKG')
    expect(protocolCode('zixi')).toBe('ZIXI')
    expect(protocolCode('something-new')).toBe('SOMET')
    expect(protocolName('ts')).toBe('Transport stream')
    expect(protocolName('weird')).toBe('weird')
  })
  it('reads the protocol of a metric from its key', () => {
    expect(protocolFromMetric('srt.rtt')).toBe('srt')
    expect(protocolFromMetric('input.ts_bitrate')).toBe('ts')
    expect(protocolFromMetric('output.dropped_packets')).toBe('ts')
    expect(protocolFromMetric('host.cpu')).toBe('host')
    expect(protocolFromMetric('nothing.x')).toBeUndefined()
  })
  it('reads the direction label in the forms the vDCM uses', () => {
    expect(readDirection('input')).toBe('in')
    expect(readDirection('IN')).toBe('in')
    expect(readDirection('output')).toBe('out')
    expect(readDirection('tx')).toBe('out')
    expect(readDirection('both')).toBeUndefined()
    expect(readDirection(undefined)).toBeUndefined()
  })
})

describe('middleTruncate', () => {
  it('keeps both ends: the port of an address stays', () => {
    const t = middleTruncate('caller 192.0.2.16:34001', 14)
    expect(t).toHaveLength(14)
    expect(t.startsWith('caller ')).toBe(true)
    expect(t.endsWith(':34001')).toBe(true)
    expect(t).toContain('…')
  })
  it('leaves short text alone and survives a tiny budget', () => {
    expect(middleTruncate('abc', 5)).toBe('abc')
    expect(middleTruncate('abcdef', 1)).toBe('…')
  })
})

describe('fitContext', () => {
  const info = { protocol: 'srt', direction: 'in' as const, device: 'xCoder-03', block: 'Input', port: ':25005', peer: 'caller 192.0.2.16:34001' }

  it('changes nothing when the line fits', () => {
    const f = fitContext(info, 200)
    expect(f.truncated).toBe(false)
    expect(f.peer).toBe('caller 192.0.2.16:34001')
    expect(f.device).toBe('xCoder-03')
  })

  it('cuts the far end first, in the middle, and keeps the device name whole', () => {
    // Cut harder, and the block goes too; the device name stays whole.
    expect(fitContext(info, 44)).toMatchObject({ device: 'xCoder-03', truncated: true })
    const f = fitContext(info, 50)
    expect(f.truncated).toBe(true)
    expect(f.device).toBe('xCoder-03')
    expect(f.block).toBe('Input :25005')
    expect(f.peer.length).toBeLessThan('caller 192.0.2.16:34001'.length)
    expect(f.peer).toContain('…')
    expect(f.peer.endsWith('34001')).toBe(true)
  })

  it('cuts the block only after the far end is down to its floor, and the device last', () => {
    const f = fitContext({ ...info, device: 'A-very-long-device-name-03', block: 'Input service with a long name' }, 30)
    expect(f.peer.length).toBeLessThanOrEqual(8)
    expect(f.block.length).toBeLessThanOrEqual(12)
    expect(f.device?.length).toBeGreaterThanOrEqual(10)
  })
})

describe('deriveContext', () => {
  const mk = (entity: typeof XCODER_03, labels: Record<string, string>, metric = 'srt.rtt') => connectionSeries({ metric, entity, labels, points: points(3, () => 1) })

  it('describes one connection by its device, block and far end', () => {
    const lines = toChartSeries([mk(XCODER_03, caller('192.0.2.16'))], 'RTT')
    expect(deriveContext(lines)).toMatchObject({ protocol: 'srt', direction: 'in', device: 'xCoder-03', block: 'Input', peer: 'caller 192.0.2.16:34001' })
    expect(contextText(deriveContext(lines))).toBe('[SRT] [IN] xCoder-03 › Input · caller 192.0.2.16:34001')
  })

  it('counts connections and devices when there are several', () => {
    const lines = toChartSeries([mk(XCODER_03, caller('192.0.2.16')), mk(XCODER_03, caller('192.0.2.17')), mk(XCODER_04, caller('192.0.2.18'))], 'RTT')
    expect(contextText(deriveContext(lines))).toBe('[SRT] [IN] · 3 connections · 2 devices')
  })

  it('drops what the lines disagree on', () => {
    const lines = toChartSeries([mk(XCODER_03, caller('192.0.2.16')), mk(MUX_01, client('192.0.2.4', 'cam-1'), 'srt.bitrate')], 'RTT')
    const info = deriveContext(lines)
    expect(info.direction).toBeUndefined()
    expect(info.device).toBeUndefined()
    expect(info.protocol).toBe('srt')
  })

  it('says nothing for lines that carry no metric, entity or connection', () => {
    expect(deriveContext([{ id: 'a', label: 'A', points: [] }])).toEqual({})
  })
})
