import { eventText, formatBitRate, formatBytes, formatDistance, formatOffset, formatPercent, formatRate, formatSpan, formatSpeed } from './format'

describe('formatBytes', () => {
  it('uses decimal units as the vDCM does', () => {
    expect(formatBytes(6172557312)).toBe('6.17 GB') // DCM_IO xgress of the reference host
    expect(formatBytes(57e6)).toBe('57 MB')
    expect(formatBytes(999)).toBe('999 B')
    expect(formatBytes(55999995052032)).toBe('56 TB')
    expect(formatBytes(undefined)).toBe('–')
    expect(formatBytes(Number.NaN)).toBe('–')
  })
})

describe('rates and speeds', () => {
  it('formats bit rates and link speeds', () => {
    expect(formatBitRate(64.1e6)).toBe('64.1 Mb/s')
    expect(formatBitRate(0)).toBe('0 b/s')
    expect(formatBitRate(200e3)).toBe('200 kb/s')
    expect(formatBitRate(undefined)).toBe('–')
    expect(formatSpeed(10000)).toBe('10 G')
    expect(formatSpeed(1000)).toBe('1 G')
    expect(formatSpeed(100)).toBe('100 M')
    expect(formatSpeed(undefined)).toBe('–')
    expect(formatRate(0.25)).toBe('0.25')
    expect(formatRate(2500, '/s')).toBe('2.5 k /s')
  })
})

describe('formatOffset', () => {
  it('shows the sign and the unit that fits', () => {
    expect(formatOffset(-1.6e-5)).toBe('-16 µs')
    expect(formatOffset(0.12)).toBe('+120 ms')
    expect(formatOffset(-3.2)).toBe('-3.2 s')
    expect(formatOffset(undefined)).toBe('–')
  })
})

describe('time spans', () => {
  it('formats spans and distances', () => {
    expect(formatSpan(954194)).toBe('11 d 1 h')
    expect(formatSpan(-90)).toBe('90 s'.replace('90 s', '1 min 30 s'))
    expect(formatDistance(92268263)).toBe('in 1067 d 22 h')
    expect(formatDistance(-3600)).toBe('1 h 00 min ago')
    expect(formatPercent(41.8)).toBe('42 %')
    expect(formatPercent(undefined)).toBe('–')
  })
})

describe('eventText', () => {
  it('describes the events the monitor records', () => {
    expect(eventText({ kind: 'process_restart', subject: 'DCM_MFP', detail: { reason: 'reappeared', downSeconds: 60 } })).toBe('DCM_MFP restarted after being gone for 1 min')
    expect(eventText({ kind: 'process_restart', subject: 'DCM_MFP', detail: { reason: 'cpu_time_reset' } })).toBe('DCM_MFP restarted (its CPU time started over)')
    expect(eventText({ kind: 'process_stopped', subject: 'DCM_MFP' })).toBe('DCM_MFP stopped')
    expect(eventText({ kind: 'reboot' })).toBe('The host rebooted')
    expect(eventText({ kind: 'something_new' })).toBe('something new')
  })
})
