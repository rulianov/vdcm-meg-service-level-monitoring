import { caller, client, connectionSeries, MUX_01, points, XCODER_03 } from '@/test/connectionFixtures'
import { connectionColour, connectionColours, connectionLabel, connectionOf, peerOf, peerText } from './connections'

const s = (metric: string, labels: Record<string, string>, entity = XCODER_03) => connectionSeries({ metric, entity, labels, points: points(2, () => 1) })

describe('connectionOf', () => {
  it('names an input caller by device, block and the address it comes from', () => {
    const c = connectionOf(s('srt.rtt', caller('192.0.2.16')))
    expect(c).toMatchObject({ device: 'xCoder-03', block: 'Input', direction: 'in', peer: '192.0.2.16', config: 'caller 192.0.2.16:34001' })
    expect(c && connectionLabel(c)).toBe('xCoder-03 › Input · ← 192.0.2.16')
  })

  it('names an output client with its name and address, and an arrow away', () => {
    const c = connectionOf(s('srt.rtt', client('192.0.2.4', 'cam-1'), MUX_01))
    expect(c && connectionLabel(c)).toBe('MUX 01 › Output A · → cam-1 (192.0.2.4)')
  })

  it('never uses channel_id (the lab sends the literal "content_name")', () => {
    const c = connectionOf(s('srt.rtt', { direction: 'input', channel_id: 'content_name' }))
    expect(c && connectionLabel(c)).toBe('xCoder-03 › Input')
    expect(JSON.stringify(c)).not.toContain('content_name')
  })

  it('falls back to the SRT config text when the vDCM gave no address', () => {
    const c = connectionOf(s('srt.rtt', { direction: 'input', srt_config: 'caller 192.0.2.16:34001' }))
    expect(c && connectionLabel(c)).toBe('xCoder-03 › Input · caller 192.0.2.16:34001')
  })

  it('does not take a status flag for a connection: it has a direction but is no link', () => {
    expect(connectionOf(s('status.ts', { type: 'Input_TSLoss', direction: 'in' }))).toBeUndefined()
    expect(connectionOf(s('status.svc', { type: 'Output_Svc_Loss', direction: 'out', TS: ':26000', service_id: '1' }))).toBeUndefined()
  })

  it('has no connection for a series without an entity or without connection labels', () => {
    expect(connectionOf({ labels: caller('1.2.3.4') })).toBeUndefined()
    expect(connectionOf({ entity: XCODER_03, labels: { pid: '256' } })).toBeUndefined()
  })

  it('gives every metric of one connection the same key, though the loss counter has no client id', () => {
    const rtt = connectionOf(s('srt.rtt', { ...caller('192.0.2.16'), client_id: '0' }))
    const lost = connectionOf(s('srt.lost', caller('192.0.2.16')))
    expect(rtt?.key).toBe(lost?.key)
    expect(connectionOf(s('srt.rtt', caller('192.0.2.17')))?.key).not.toBe(rtt?.key)
  })
})

describe('peers', () => {
  it('joins name and address, or gives whichever there is', () => {
    expect(peerOf({ client_ip: '10.0.0.1', client_name: 'cam' })).toBe('cam (10.0.0.1)')
    expect(peerOf({ client_ip: '10.0.0.1' })).toBe('10.0.0.1')
    expect(peerOf({ client_name: 'cam' })).toBe('cam')
    expect(peerOf({ client_ip: '10.0.0.1', client_name: '10.0.0.1' })).toBe('10.0.0.1')
    expect(peerOf({})).toBeUndefined()
  })
  it('points the arrow the way the stream goes', () => {
    expect(peerText({ direction: 'in', peer: '10.0.0.1' })).toBe('← 10.0.0.1')
    expect(peerText({ direction: 'out', peer: '10.0.0.1' })).toBe('→ 10.0.0.1')
    expect(peerText({ config: 'listener :1' })).toBe('listener :1')
  })
})

describe('colours', () => {
  it('gives a connection the same colour every time from its key alone', () => {
    expect(connectionColour('a|b|c')).toBe(connectionColour('a|b|c'))
    expect(connectionColour('a|b|c')).toMatch(/^var\(--series-[1-8]\)$/)
  })
  it('deals the slots out in turn to the connections of a section, so none of the first eight share one', () => {
    const keys = Array.from({ length: 8 }, (_, i) => `k${String(i)}`)
    const colours = connectionColours([...keys].reverse())
    expect(new Set(colours.values()).size).toBe(8)
    expect(colours.get('k0')).toBe('var(--series-1)')
    // The same set in any order gives the same colours: filtering the section does not recolour a connection.
    expect(connectionColours(keys).get('k5')).toBe(colours.get('k5'))
  })
})
