import {
  WINDOW_MAX_SECONDS,
  checkAbsolute,
  formatInstant,
  formatRangeText,
  formatRelative,
  formatWindow,
  isLive,
  parseInstant,
  parseRangeText,
  parseWindow,
  resolveSpec,
  specFromLegacyRange,
  specKey,
} from './spec'

const NOW = Date.parse('2026-11-07T10:00:00Z')

describe('parsing a window from the URL', () => {
  it.each([
    ['now-15m', 900],
    ['now-1h', 3600],
    ['now-6h', 21_600],
    ['now-24h', 86_400],
    ['now-7d', 604_800],
    ['now-2w', 1_209_600],
    ['now-90m', 5400],
    ['now-45s', 45],
  ])('reads %s as a live window of %i s', (from, seconds) => {
    const spec = parseWindow({ from })
    expect(spec).toEqual({ from: { kind: 'rel', seconds }, to: { kind: 'now' } })
    expect(isLive(spec as never)).toBe(true)
  })

  it('reads two instants as a frozen window', () => {
    const spec = parseWindow({ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
    expect(spec).toEqual({ from: { kind: 'abs', ms: Date.parse('2026-11-07T09:00:00Z') }, to: { kind: 'abs', ms: NOW } })
    expect(isLive(spec as never)).toBe(false)
  })

  it('accepts an offset and converts it to the instant', () => {
    const spec = parseWindow({ from: '2026-11-07T10:00:00+01:00', to: '2026-11-07T11:00:00+01:00' })
    expect(resolveSpec(spec as never, NOW)).toEqual({ fromMs: Date.parse('2026-11-07T09:00:00Z'), toMs: NOW })
  })

  it('treats `to=now` and a missing `to` alike', () => {
    expect(parseWindow({ from: 'now-1h', to: 'now' })).toEqual(parseWindow({ from: 'now-1h' }))
  })

  it('reads an instant with no `to` as "since", still live', () => {
    const spec = parseWindow({ from: '2026-11-07T09:00:00Z' }, NOW)
    expect(spec && isLive(spec)).toBe(true)
    expect(resolveSpec(spec as never, NOW)).toEqual({ fromMs: Date.parse('2026-11-07T09:00:00Z'), toMs: NOW })
  })

  it('reads a date as UTC midnight, and a date as `to` as the end of that day (old Reports links)', () => {
    const spec = parseWindow({ from: '2026-11-01', to: '2026-11-07' })
    expect(resolveSpec(spec as never, NOW)).toEqual({ fromMs: Date.parse('2026-11-01T00:00:00Z'), toMs: Date.parse('2026-11-08T00:00:00Z') })
  })

  it('keeps milliseconds', () => {
    expect(parseInstant('2026-11-07T09:00:00.250Z')).toBe(Date.parse('2026-11-07T09:00:00Z') + 250)
    expect(parseInstant('2026-11-07T09:00:00.5Z')).toBe(Date.parse('2026-11-07T09:00:00Z') + 500)
  })

  it.each([
    [{ from: 'garbage' }],
    [{ from: 'now-0h' }],
    [{ from: 'now-5y' }],
    [{ from: 'now-401d' }],
    [{ from: '2026-11-07T09:00:00' }], // no zone: the URL is UTC, a bare time is ambiguous
    [{ from: '2026-02-30' }],
    [{ from: '2026-02-30T10:00:00Z' }],
    [{ from: '2026-11-07T24:00:00Z' }],
    [{ from: 1_700_000_000 }],
    [{ from: ['now-1h'] }],
    [{ to: '2026-11-07T10:00:00Z' }], // `to` alone is no window
    [{ from: 'now-1h', to: 'garbage' }],
    [{ from: '2026-11-07T10:00:00Z', to: '2026-11-07T09:00:00Z' }],
    [{ from: '2026-11-07T10:00:00Z', to: '2026-11-07T10:00:00Z' }],
    [{ from: '2025-01-01T00:00:00Z', to: '2026-11-07T10:00:00Z' }], // longer than 400 d
    [{}],
  ])('ignores %j', (search) => {
    expect(parseWindow(search, NOW)).toBeUndefined()
  })

  it('reads a relative start against an absolute end', () => {
    const spec = parseWindow({ from: 'now-2h', to: '2026-11-07T10:00:00Z' })
    expect(resolveSpec(spec as never, NOW + 86_400_000)).toEqual({ fromMs: NOW - 7_200_000, toMs: NOW })
  })
})

describe('formatting', () => {
  it.each([
    [{ from: 'now-15m' }, { from: 'now-15m' }],
    [{ from: 'now-1h' }, { from: 'now-1h' }],
    [{ from: 'now-24h' }, { from: 'now-24h' }],
    [{ from: 'now-7d' }, { from: 'now-7d' }],
    [{ from: 'now-90d' }, { from: 'now-90d' }],
    [{ from: 'now-1d' }, { from: 'now-24h' }], // one day is shown as 24 h, like the preset
    [{ from: 'now-2w' }, { from: 'now-14d' }],
    [{ from: 'now-120m' }, { from: 'now-2h' }],
    [{ from: 'now-90m' }, { from: 'now-90m' }],
    [{ from: 'now-1h', to: 'now' }, { from: 'now-1h' }],
    [{ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' }, { from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' }],
    [{ from: '2026-11-07T10:00:00+01:00', to: '2026-11-07T11:00:00+01:00' }, { from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' }],
    [{ from: '2026-11-07', to: '2026-11-07' }, { from: '2026-11-07T00:00:00Z', to: '2026-11-08T00:00:00Z' }],
    [{ from: '2026-11-07T09:00:00Z' }, { from: '2026-11-07T09:00:00Z' }],
  ])('canonical form of %j is %j and is stable', (input, expected) => {
    const spec = parseWindow(input, NOW)
    expect(spec).toBeDefined()
    const out = formatWindow(spec as never)
    expect(out).toEqual(expected)
    // Parsing the canonical form gives the same window again.
    expect(specKey(parseWindow(out, NOW) as never)).toBe(specKey(spec as never))
  })

  it('round-trips every length from one second to the maximum through the URL form', () => {
    for (const seconds of [1, 59, 60, 61, 3599, 3600, 3601, 86_399, 86_400, 172_800, 172_801, 400 * 86_400]) {
      const text = formatRelative(seconds)
      const spec = parseWindow({ from: text })
      expect(spec?.from).toEqual({ kind: 'rel', seconds })
    }
  })

  it('formats instants without a fraction when they are whole seconds', () => {
    expect(formatInstant(Date.parse('2026-11-07T09:00:00Z'))).toBe('2026-11-07T09:00:00Z')
    expect(formatInstant(Date.parse('2026-11-07T09:00:00Z') + 5)).toBe('2026-11-07T09:00:00.005Z')
  })
})

describe('resolving', () => {
  it('slides a live window with the clock and truncates now to whole seconds', () => {
    const spec = parseWindow({ from: 'now-1h' })
    expect(resolveSpec(spec as never, NOW + 999)).toEqual({ fromMs: NOW - 3_600_000, toMs: NOW })
    expect(resolveSpec(spec as never, NOW + 60_000).toMs).toBe(NOW + 60_000)
  })

  it('never moves a frozen window', () => {
    const spec = parseWindow({ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
    expect(resolveSpec(spec as never, NOW)).toEqual(resolveSpec(spec as never, NOW + 5 * 86_400_000))
  })
})

describe('checking a typed window', () => {
  it('accepts a normal window and rounds to whole seconds', () => {
    const check = checkAbsolute(NOW - 3_600_000, NOW + 400, NOW)
    expect(check.ok && formatWindow(check.spec)).toEqual({ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
  })

  it('accepts "now" as the end and makes a since window', () => {
    const check = checkAbsolute(NOW - 3_600_000, 'now', NOW)
    expect(check.ok && isLive(check.spec)).toBe(true)
  })

  it.each([
    [NaN, NOW, 'Enter both'],
    [NOW, NaN, 'Enter both'],
    [NOW, NOW - 1, 'start must be before'],
    [NOW, NOW + 30_000, 'at least 1 minute'],
    [NOW - (WINDOW_MAX_SECONDS + 1) * 1000, NOW, 'at most 400 days'],
  ])('rejects %s to %s: %s', (from, to, message) => {
    const check = checkAbsolute(from, to, NOW)
    expect(check.ok).toBe(false)
    expect(!check.ok && check.message).toContain(message)
  })
})

describe('legacy `range` parameters', () => {
  it.each([
    ['15m', 900],
    ['1h', 3600],
    ['24h', 86_400],
    ['7d', 604_800],
    ['30d', 2_592_000],
  ])('range=%s becomes a live window of %i s', (range, seconds) => {
    expect(specFromLegacyRange(range)).toEqual({ from: { kind: 'rel', seconds }, to: { kind: 'now' } })
    expect(formatWindow(specFromLegacyRange(range) as never).from).toBe(formatRelative(seconds))
  })

  it('ignores anything else', () => {
    expect(specFromLegacyRange('forever')).toBeUndefined()
    expect(specFromLegacyRange(undefined)).toBeUndefined()
    expect(specFromLegacyRange('any')).toBeUndefined()
  })
})

describe('copy and paste of a range', () => {
  it('writes and reads both forms', () => {
    const live = parseWindow({ from: 'now-6h' }) as never
    expect(formatRangeText(live)).toBe('now-6h/now')
    expect(parseRangeText('now-6h/now')).toEqual(live)
    expect(parseRangeText('now-6h')).toEqual(live)
    const frozen = parseWindow({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T09:00:00Z' }) as never
    expect(formatRangeText(frozen)).toBe('2026-11-07T08:00:00Z/2026-11-07T09:00:00Z')
    expect(parseRangeText(' 2026-11-07T08:00:00Z/2026-11-07T09:00:00Z\n')).toEqual(frozen)
    expect(parseRangeText('2026-11-07T08:00:00Z .. 2026-11-07T09:00:00Z')).toEqual(frozen)
    expect(parseRangeText('2026-11-07T08:00:00Z to 2026-11-07T09:00:00Z')).toEqual(frozen)
  })

  it('rejects text that is not a range', () => {
    expect(parseRangeText('hello')).toBeUndefined()
    expect(parseRangeText('')).toBeUndefined()
    expect(parseRangeText('a/b/c')).toBeUndefined()
    expect(parseRangeText('2026-11-07T09:00:00Z/2026-11-07T08:00:00Z')).toBeUndefined()
  })
})
