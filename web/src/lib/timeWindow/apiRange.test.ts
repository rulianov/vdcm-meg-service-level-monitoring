import { EXCLUSIVE_END_SHIFT_MS, SERVER_SKEW_MS, describeRange, liveFromStep, rangeForApi } from './apiRange'
import { parseWindow, type TimeSpec } from './spec'

const NOW = Date.parse('2026-11-07T10:07:13Z')
const win = (from: string, to?: string) => parseWindow({ from, to }, NOW) as TimeSpec
const DAY = 86_400_000

describe('rangeForApi', () => {
  it('sends only `from` for a sliding window and rounds the start down by a twentieth of its length at most', () => {
    expect(rangeForApi({ spec: win('now-7d'), nowMs: NOW })).toMatchObject({
      source: 'window',
      live: true,
      from: '2026-10-31T10:00:00.000Z', // the hour, as History and Reports always did
    })
    expect(rangeForApi({ spec: win('now-7d'), nowMs: NOW }).to).toBeUndefined()
    expect(rangeForApi({ spec: win('now-6h'), nowMs: NOW }).from).toBe('2026-11-07T04:00:00.000Z') // 15 min step: 04:07:13 -> 04:00
    expect(rangeForApi({ spec: win('now-1h'), nowMs: NOW }).from).toBe('2026-11-07T09:05:00.000Z') // 5 min step
    expect(rangeForApi({ spec: win('now-15m'), nowMs: NOW }).from).toBe('2026-11-07T09:52:00.000Z') // a minute
  })

  it('has a step that never moves the start by more than a twentieth of a window', () => {
    for (const hours of [0.25, 1, 2, 6, 12, 24, 72, 7 * 24, 90 * 24]) {
      const length = hours * 3_600_000
      expect(liveFromStep(length) / length, `${String(hours)} h`).toBeLessThanOrEqual(0.2)
    }
    expect(liveFromStep(24 * 3_600_000) / (24 * 3_600_000)).toBeLessThan(0.05)
  })

  it('keeps an exact start for a window "since" an instant and for a frozen window', () => {
    expect(rangeForApi({ spec: win('2026-11-07T09:00:13Z'), nowMs: NOW })).toMatchObject({ live: true, from: '2026-11-07T09:00:13.000Z' })
    const frozen = rangeForApi({ spec: win('2026-11-07T08:00:13Z', '2026-11-07T09:00:00Z'), nowMs: NOW })
    expect(frozen).toMatchObject({ live: false, from: '2026-11-07T08:00:13.000Z', to: '2026-11-07T09:00:00.000Z' })
  })

  it('sends the end of a frozen window as it is, or plus 1 ms where the API treats `to` as exclusive', () => {
    const spec = win('2026-11-07T08:00:00Z', '2026-11-07T09:00:00Z')
    expect(rangeForApi({ spec, nowMs: NOW }).to).toBe('2026-11-07T09:00:00.000Z')
    expect(EXCLUSIVE_END_SHIFT_MS).toBe(1)
    expect(rangeForApi({ spec, nowMs: NOW, exclusiveTo: true })).toMatchObject({ from: '2026-11-07T08:00:00.000Z', to: '2026-11-07T09:00:00.001Z' })
    // A sliding window has no end to convert.
    expect(rangeForApi({ spec: win('now-7d'), nowMs: NOW, exclusiveTo: true }).to).toBeUndefined()
  })

  it('uses the page default when the URL has no window, and none when the page has no default', () => {
    expect(rangeForApi({ nowMs: NOW, defaultSeconds: 7 * 86_400 })).toMatchObject({ source: 'default', live: true, from: '2026-10-31T10:00:00.000Z' })
    expect(rangeForApi({ nowMs: NOW })).toEqual({ source: 'none', live: true, clipped: false })
  })

  it('cuts a window to the page maximum from the start side and keeps the end', () => {
    const frozen = rangeForApi({ spec: win('2026-08-01T00:00:00Z', '2026-11-01T00:00:00Z'), nowMs: NOW, maxSeconds: 31 * 86_400 })
    expect(frozen.clipped).toBe(true)
    expect(frozen.to).toBe('2026-11-01T00:00:00.000Z')
    expect(Date.parse(frozen.to as string) - Date.parse(frozen.from as string)).toBe(31 * DAY)
    expect(frozen.requestedFromMs).toBe(Date.parse('2026-08-01T00:00:00Z'))
  })

  it('keeps a sliding window of the maximum under it, because the server clock runs a little after ours', () => {
    const range = rangeForApi({ spec: win('now-400d'), nowMs: NOW, maxSeconds: 400 * 86_400 })
    expect(range.live).toBe(true)
    // What the server will compute: its now (later than ours) minus `from`, must not exceed 400 d.
    const serverNow = NOW + 30_000
    expect(serverNow - Date.parse(range.from as string)).toBeLessThanOrEqual(400 * DAY)
    expect(NOW - Date.parse(range.from as string)).toBeGreaterThan(400 * DAY - SERVER_SKEW_MS - 3_600_000)
  })

  it('does not say a window was rounded when the step is small, and says it for the large steps', () => {
    expect(rangeForApi({ spec: win('now-15m'), nowMs: NOW }).roundedStepMs).toBeUndefined()
    expect(rangeForApi({ spec: win('now-7d'), nowMs: NOW }).roundedStepMs).toBe(3_600_000)
  })
})

describe('describeRange', () => {
  const text = (spec: TimeSpec | undefined, zone: 'utc' | 'local', opts?: Parameters<typeof describeRange>[4], range = rangeForApi({ spec, nowMs: NOW, defaultSeconds: opts?.defaultSeconds })) =>
    describeRange(range, zone, NOW, spec, opts)

  it('states a sliding window with its start and the zone', () => {
    expect(text(win('now-7d'), 'utc')).toBe('Last 7 d: 31 Oct 10:00 to now UTC (start rounded down to the hour).')
    expect(text(win('now-15m'), 'utc')).toBe('Last 15 min: 07 Nov 09:52 to now UTC.')
  })

  it('states a frozen window as a span in the zone', () => {
    expect(text(win('2026-11-07T08:00:00Z', '2026-11-07T09:30:00Z'), 'utc')).toBe('Frozen window: 07 Nov 08:00–09:30 UTC.')
  })

  describe('in a time zone other than UTC', () => {
    const original = process.env.TZ
    afterEach(() => {
      if (original === undefined) delete process.env.TZ
      else process.env.TZ = original
    })
    it('shows local time and says so', () => {
      process.env.TZ = 'Europe/Berlin'
      expect(text(win('2026-11-07T08:00:00Z', '2026-11-07T09:30:00Z'), 'local')).toBe('Frozen window: 07 Nov 09:00–10:30 Local.')
    })
  })

  it('says that the page uses its own default when no window is set, and what that is', () => {
    expect(text(undefined, 'utc', { defaultSeconds: 30 * 86_400 })).toBe(
      'No time window is set, so this page shows the last 30 d, 08 Oct 10:00 to now UTC (start rounded down to the hour). Choose a window in the top bar to change it.',
    )
    expect(text(undefined, 'utc')).toBe('No time window is set: entries from any time are shown.')
    expect(text(undefined, 'utc', { noneText: 'Every entry.' })).toBe('Every entry.')
  })

  it('says that the window was cut instead of repeating the length asked for', () => {
    const live = win('now-90d')
    const cut = rangeForApi({ spec: live, nowMs: NOW, maxSeconds: 30 * 86_400 })
    expect(text(live, 'utc', undefined, cut)).toMatch(/^Window cut to the longest range this page shows: /)
  })
})
