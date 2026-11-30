import { tickLabel } from './timeAxis'

describe('tickLabel', () => {
  const t = Date.UTC(2026, 10, 29, 17, 5) / 1000 // 17:05 UTC

  it('is a 24-hour clock, never am/pm', () => {
    expect(tickLabel(t, 'utc', false)).toBe('17:05')
    expect(tickLabel(Date.UTC(2026, 10, 29, 0, 0) / 1000, 'utc', false)).toBe('00:00')
  })

  it('puts the day in front when the axis spans days', () => {
    expect(tickLabel(t, 'utc', true)).toBe('11-29 17:05')
  })

  it('local time follows the browser zone', () => {
    const d = new Date(t * 1000)
    expect(tickLabel(t, 'local', false)).toBe(`${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`)
  })
})
