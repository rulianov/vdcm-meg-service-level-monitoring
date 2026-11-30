import { formatWindow } from '@/lib/timeWindow/spec'
import { isLegacyPeriod, legacyPeriodSpec } from './legacyPeriod'

const NOW = Date.parse('2026-11-05T21:47:13Z')
const params = (id: Parameters<typeof legacyPeriodSpec>[0]) => {
  const spec = legacyPeriodSpec(id, NOW)
  return spec ? formatWindow(spec) : undefined
}

describe('old Reports periods', () => {
  it('turn the sliding presets into live windows of the same length', () => {
    expect(params('24h')).toEqual({ from: 'now-24h' })
    expect(params('7d')).toEqual({ from: 'now-7d' })
    expect(params('30d')).toEqual({ from: 'now-30d' })
    expect(params('90d')).toEqual({ from: 'now-90d' })
  })

  it('cut the months at UTC midnight as the page always did', () => {
    expect(params('thisMonth')).toEqual({ from: '2026-11-01T00:00:00Z' }) // live: ends now
    expect(params('lastMonth')).toEqual({ from: '2026-10-01T00:00:00Z', to: '2026-11-01T00:00:00Z' })
    expect(formatWindow(legacyPeriodSpec('lastMonth', Date.parse('2026-01-15T00:00:00Z')) as never)).toEqual({
      from: '2025-12-01T00:00:00Z',
      to: '2026-01-01T00:00:00Z',
    })
  })

  it('leave a custom period to its own date-only from and to', () => {
    expect(legacyPeriodSpec('custom', NOW)).toBeUndefined()
    expect(isLegacyPeriod('custom')).toBe(true)
    expect(isLegacyPeriod('forever')).toBe(false)
  })
})
