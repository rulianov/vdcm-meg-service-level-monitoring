import { autoStep, resolveWindow } from '@/api/metrics'
import { RANGE_PRESETS, checkCustomRange, fromInputValue, presetRange, toInputValue, zoomRange } from './range'

describe('auto step', () => {
  it('never goes below the backend minimum of 15 s', () => {
    expect(autoStep(60)).toBe(15)
    expect(autoStep(15 * 60)).toBe(15)
    expect(autoStep(3600)).toBe(15)
  })
  it('picks the nice step that keeps about 600 points', () => {
    expect(autoStep(6 * 3600)).toBe(60)
    expect(autoStep(24 * 3600)).toBe(300)
    expect(autoStep(7 * 24 * 3600)).toBe(1800)
    expect(autoStep(31 * 24 * 3600)).toBe(7200)
  })
  it('keeps every preset under the point limit the backend accepts', () => {
    for (const p of RANGE_PRESETS) expect(p.seconds / autoStep(p.seconds)).toBeLessThanOrEqual(600)
  })
})

describe('windows', () => {
  it('a preset ends now', () => {
    expect(resolveWindow(presetRange('1h'), 1_800_000_500)).toEqual({ from: 1_800_000 - 3600, to: 1_800_000 })
  })
  it('a custom range is fixed', () => {
    expect(resolveWindow({ kind: 'custom', from: 10, to: 20 }, 99_000)).toEqual({ from: 10, to: 20 })
  })
})

describe('custom ranges', () => {
  it('accepts a window inside the limits', () => {
    expect(checkCustomRange(1000, 5000)).toEqual({ ok: true, range: { kind: 'custom', from: 1000, to: 5000 } })
  })
  it.each([
    [Number.NaN, 5000, 'Enter both'],
    [5000, 1000, 'before the end'],
    [1000, 1030, 'at least 1 minute'],
    [0, 31 * 24 * 3600 + 1, 'at most 31 days'],
  ])('rejects %s..%s', (from, to, message) => {
    const check = checkCustomRange(from, to)
    expect(check.ok).toBe(false)
    if (!check.ok) expect(check.message).toContain(message)
  })
  it('allows exactly 31 days', () => {
    expect(checkCustomRange(0, 31 * 24 * 3600).ok).toBe(true)
  })
  it('ignores a zoom that is too narrow and rounds outwards otherwise', () => {
    expect(zoomRange(1000.2, 1010)).toBeNull()
    expect(zoomRange(1000.2, 1200.4)).toEqual({ kind: 'custom', from: 1000, to: 1201 })
  })
})

describe('datetime-local values', () => {
  it('round-trips in UTC and in local time', () => {
    const t = 1_793_941_200
    expect(toInputValue(t, 'utc')).toBe('2026-11-06T05:00')
    expect(fromInputValue('2026-11-06T05:00', 'utc')).toBe(t)
    expect(fromInputValue(toInputValue(t, 'local'), 'local')).toBe(t)
  })
  it('gives NaN for an empty or odd value', () => {
    expect(fromInputValue('', 'utc')).toBeNaN()
    expect(fromInputValue('yesterday', 'local')).toBeNaN()
  })
})
