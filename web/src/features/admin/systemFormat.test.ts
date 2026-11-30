import { formatBytes, formatMs, formatPercent, formatSpan } from './systemFormat'

describe('system health formatting', () => {
  it('formats spans with at most two units', () => {
    expect(formatSpan(0)).toBe('0 s')
    expect(formatSpan(45)).toBe('45 s')
    expect(formatSpan(300)).toBe('5 min')
    expect(formatSpan(7500)).toBe('2 h 5 min')
    expect(formatSpan(7200)).toBe('2 h')
    expect(formatSpan(3 * 86_400 + 4 * 3600 + 50)).toBe('3 d 4 h')
    expect(formatSpan(-5)).toBe('0 s')
  })

  it('formats durations, sizes and ratios', () => {
    expect(formatMs(0.4)).toBe('0.4 ms')
    expect(formatMs(38.2)).toBe('38 ms')
    expect(formatMs(1200)).toBe('1.2 s')
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(2048)).toBe('2.0 KiB')
    expect(formatBytes(1.5 * 1024 * 1024)).toBe('1.5 MiB')
    expect(formatPercent(0)).toBe('0 %')
    expect(formatPercent(0.125)).toBe('12.5 %')
    expect(formatPercent(1)).toBe('100 %')
  })
})
