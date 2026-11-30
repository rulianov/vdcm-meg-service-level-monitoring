import { parseWindow } from './spec'
import { AROUND_MIN_PAD_MS, validAt, windowAround } from './windowAround'

const t = (s: string) => Date.parse(s)
const NOW = t('2026-11-08T12:00:00Z')

describe('windowAround', () => {
  it('pads a short alarm by 5 minutes on each side', () => {
    const w = windowAround({ openedAt: '2026-11-07T09:00:00Z', clearedAt: '2026-11-07T09:00:01Z' }, NOW)
    expect(w?.params).toEqual({ from: '2026-11-07T08:55:00Z', to: '2026-11-07T09:05:01Z', at: '2026-11-07T09:00:00Z' })
  })

  it('pads a long alarm by a quarter of its duration', () => {
    // 4 h long: 1 h on each side.
    const w = windowAround({ openedAt: '2026-11-07T09:00:00Z', clearedAt: '2026-11-07T13:00:00Z' }, NOW)
    expect(w?.params).toEqual({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T14:00:00Z', at: '2026-11-07T09:00:00Z' })
  })

  it('uses 5 minutes while a quarter of the duration is less than that (19 min -> 5 min)', () => {
    const w = windowAround({ openedAt: '2026-11-07T09:00:00Z', clearedAt: '2026-11-07T09:19:00Z' }, NOW)
    expect(w?.fromMs).toBe(t('2026-11-07T08:55:00Z'))
    expect(w?.toMs).toBe(t('2026-11-07T09:24:00Z'))
  })

  it('takes now as the end of an open alarm and never reaches past now', () => {
    const w = windowAround({ openedAt: '2026-11-08T11:00:00Z' }, NOW)
    expect(w?.fromMs).toBe(t('2026-11-08T10:45:00Z')) // 1 h long: 15 min of padding
    expect(w?.toMs).toBe(NOW)
    // Cleared a minute ago: the 5 minutes after it would be in the future.
    const recent = windowAround({ openedAt: '2026-11-08T11:50:00Z', clearedAt: '2026-11-08T11:59:00Z' }, NOW)
    expect(recent?.toMs).toBe(NOW)
  })

  it('handles a clear before the raise (clock skew) and rounds outward to whole seconds', () => {
    const w = windowAround({ openedAt: '2026-11-07T09:00:00.600Z', clearedAt: '2026-11-07T08:59:59Z' }, NOW)
    expect(w?.atMs).toBe(t('2026-11-07T09:00:00.600Z'))
    expect(w?.params.at).toBe('2026-11-07T09:00:00.600Z')
    expect(w?.fromMs).toBe(t('2026-11-07T08:55:00Z'))
    expect(w?.toMs).toBe(t('2026-11-07T09:05:01Z'))
  })

  it('returns nothing for a raise time that is not a time', () => {
    expect(windowAround({ openedAt: 'garbage' }, NOW)).toBeUndefined()
  })

  it('always gives a window the shared parser accepts, frozen, at least the padding wide', () => {
    for (const alarm of [
      { openedAt: '2026-11-07T09:00:00Z', clearedAt: '2026-11-07T09:00:00Z' },
      { openedAt: '2026-11-08T11:59:59Z' },
      { openedAt: '2026-10-01T00:00:00Z', clearedAt: '2026-10-03T00:00:00Z' },
      { openedAt: '2026-11-08T12:30:00Z' }, // raised "in the future": the device clock is ahead
    ]) {
      const w = windowAround(alarm, NOW)
      expect(w).toBeDefined()
      const spec = parseWindow(w?.params ?? {}, NOW)
      expect(spec?.to.kind).toBe('abs')
      expect((w?.toMs ?? 0) - (w?.fromMs ?? 0)).toBeGreaterThanOrEqual(AROUND_MIN_PAD_MS)
    }
  })
})

describe('validAt', () => {
  it('keeps an instant and drops anything else', () => {
    expect(validAt('2026-11-07T09:00:00Z')).toBe('2026-11-07T09:00:00Z')
    expect(validAt(' 2026-11-07T09:00:00.500+01:00 ')).toBe('2026-11-07T09:00:00.500+01:00')
    expect(validAt('now-6h')).toBeUndefined()
    expect(validAt('')).toBeUndefined()
    expect(validAt(5)).toBeUndefined()
  })
})
