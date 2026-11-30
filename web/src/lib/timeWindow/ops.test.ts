import { backToLiveSpec, clampWindow, makeAbsoluteSpec, shiftSpec, zoomOutSpec } from './ops'
import { formatWindow, parseWindow, WINDOW_MAX_SECONDS, type TimeSpec } from './spec'

const NOW = Date.parse('2026-11-07T10:00:00Z')
const win = (from: string, to?: string) => parseWindow({ from, to }, NOW) as TimeSpec
const text = (spec: TimeSpec | null) => (spec ? formatWindow(spec) : null)

describe('shift', () => {
  it('moves a live window back by half its length and freezes it', () => {
    expect(text(shiftSpec(win('now-1h'), -1, NOW))).toEqual({ from: '2026-11-07T08:30:00Z', to: '2026-11-07T09:30:00Z' })
  })

  it('moves a frozen window both ways', () => {
    const w = win('2026-11-07T08:00:00Z', '2026-11-07T09:00:00Z')
    expect(text(shiftSpec(w, -1, NOW))).toEqual({ from: '2026-11-07T07:30:00Z', to: '2026-11-07T08:30:00Z' })
    expect(text(shiftSpec(w, 1, NOW))).toEqual({ from: '2026-11-07T08:30:00Z', to: '2026-11-07T09:30:00Z' })
  })

  it('does nothing forward from a live window', () => {
    expect(shiftSpec(win('now-1h'), 1, NOW)).toBeNull()
  })

  it('returns to a live window of the same length when forward reaches now', () => {
    const w = win('2026-11-07T08:30:00Z', '2026-11-07T09:30:00Z')
    expect(text(shiftSpec(w, 1, NOW))).toEqual({ from: 'now-1h' })
  })
})

describe('zoom out', () => {
  it('doubles a live window and keeps it live', () => {
    expect(text(zoomOutSpec(win('now-6h'), NOW))).toEqual({ from: 'now-12h' })
  })

  it('doubles a frozen window around its middle', () => {
    expect(text(zoomOutSpec(win('2026-11-07T08:00:00Z', '2026-11-07T09:00:00Z'), NOW))).toEqual({
      from: '2026-11-07T07:30:00Z',
      to: '2026-11-07T09:30:00Z',
    })
  })

  it('does not end after now', () => {
    expect(text(zoomOutSpec(win('2026-11-07T09:00:00Z', '2026-11-07T10:00:00Z'), NOW))).toEqual({
      from: '2026-11-07T08:00:00Z',
      to: '2026-11-07T10:00:00Z',
    })
  })

  it('stops at the maximum', () => {
    const wide = win('now-300d')
    expect(text(zoomOutSpec(wide, NOW))).toEqual({ from: `now-${String(WINDOW_MAX_SECONDS / 86_400)}d` })
    expect(zoomOutSpec(win(`now-${String(WINDOW_MAX_SECONDS / 86_400)}d`), NOW)).toBeNull()
  })

  it('keeps the start of a "since" window fixed in kind', () => {
    const since = win('2026-11-07T09:00:00Z')
    expect(text(zoomOutSpec(since, NOW))).toEqual({ from: '2026-11-07T08:00:00Z' })
  })
})

describe('absolute and live', () => {
  it('freezes a live window at what it shows', () => {
    expect(text(makeAbsoluteSpec(win('now-1h'), NOW))).toEqual({ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
    expect(makeAbsoluteSpec(win('2026-11-07T09:00:00Z', '2026-11-07T10:00:00Z'), NOW)).toBeNull()
  })

  it('turns a frozen window into a live one of the same length', () => {
    expect(text(backToLiveSpec(win('2026-11-01T00:00:00Z', '2026-11-02T00:00:00Z'), NOW))).toEqual({ from: 'now-24h' })
    expect(backToLiveSpec(win('now-1h'), NOW)).toBeNull()
  })
})

describe('clamping to a page maximum', () => {
  const w = { fromMs: NOW - 90 * 86_400_000, toMs: NOW }
  it('cuts from the start side and keeps the end', () => {
    const c = clampWindow(w, 31 * 86_400)
    expect(c).toEqual({ fromMs: NOW - 31 * 86_400_000, toMs: NOW, clipped: true })
  })
  it('leaves a shorter window alone, and a page without a limit', () => {
    expect(clampWindow(w, 400 * 86_400)).toEqual({ ...w, clipped: false })
    expect(clampWindow(w, undefined)).toEqual({ ...w, clipped: false })
    expect(clampWindow(w, 90 * 86_400).clipped).toBe(false)
  })
})
