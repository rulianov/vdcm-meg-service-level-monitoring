import { formatClock, formatCount, formatDateTime, formatRelative } from './format'

describe('format', () => {
  it('formatCount groups thousands with a no-break space', () => {
    expect(formatCount(1248)).toBe('1\u00a0248')
    expect(formatCount(7)).toBe('7')
    expect(formatCount(1209)).toBe('1\u00a0209')
  })

  it('formatClock follows the time zone toggle', () => {
    const date = new Date('2026-11-05T21:04:12.000Z')
    expect(formatClock(date, 'utc')).toBe('21:04:12')
  })

  it('formatRelative gives compact ages', () => {
    const now = new Date('2026-11-05T21:04:12.000Z')
    const ago = (ms: number) => formatRelative(new Date(now.getTime() - ms), now)
    expect(ago(1_000)).toBe('just now')
    expect(ago(-30_000)).toBe('just now')
    expect(ago(45_000)).toBe('45 s ago')
    expect(ago(3 * 60_000)).toBe('3 min ago')
    expect(ago(5 * 3_600_000)).toBe('5 h ago')
    expect(ago(72 * 3_600_000)).toBe('3 d ago')
  })

  it('formatDateTime shows date and clock in the chosen zone', () => {
    expect(formatDateTime(new Date('2026-11-05T21:04:12.000Z'), 'utc')).toBe('2026-11-05 21:04:12 UTC')
  })
})
