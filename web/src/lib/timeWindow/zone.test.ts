import { calendarWindow, formatInstantShort, formatSpanText, fromInputValue, inputNote, startOfDay, toInputValue, utcEcho } from './zone'
import { describeWindow, formatLength } from './display'
import { parseWindow } from './spec'

const original = process.env.TZ
function useZone(tz: string) {
  beforeEach(() => {
    process.env.TZ = tz
  })
  afterEach(() => {
    if (original === undefined) delete process.env.TZ
    else process.env.TZ = original
  })
}
const utc = (iso: string) => Date.parse(iso)

describe('UTC input', () => {
  useZone('Asia/Kolkata')
  it('round-trips minutes and ignores the machine zone', () => {
    expect(toInputValue(utc('2026-11-07T09:05:30Z'), 'utc')).toBe('2026-11-07T09:05')
    expect(fromInputValue('2026-11-07T09:05', 'utc')).toBe(utc('2026-11-07T09:05:00Z'))
  })

  it.each(['', '2026-11-07', '2026-11-07T09', '2026-02-30T10:00', '2026-11-07T25:00', 'x'])('rejects %j', (value) => {
    expect(fromInputValue(value, 'utc')).toBeNaN()
    expect(fromInputValue(value, 'local')).toBeNaN()
  })
})

describe('local input in Europe/Berlin (UTC+1 in winter, +2 in summer)', () => {
  useZone('Europe/Berlin')

  it('reads and writes local times', () => {
    expect(fromInputValue('2026-11-07T10:00', 'local')).toBe(utc('2026-11-07T09:00:00Z'))
    expect(toInputValue(utc('2026-11-07T09:00:00Z'), 'local')).toBe('2026-11-07T10:00')
    expect(fromInputValue('2026-07-01T10:00', 'local')).toBe(utc('2026-07-01T08:00:00Z'))
  })

  it('the UTC echo shows what the local time means', () => {
    expect(utcEcho(fromInputValue('2026-11-07T09:00', 'local'))).toBe('= 07 Nov 08:00 UTC')
    expect(utcEcho(fromInputValue('2026-11-07T00:30', 'local'))).toBe('= 06 Nov 23:30 UTC')
  })

  it('takes the first occurrence of the hour that repeats when clocks go back (25 Oct 2026, 02:30 twice)', () => {
    const ms = fromInputValue('2026-10-25T02:30', 'local')
    expect(ms).toBe(utc('2026-10-25T00:30:00Z')) // 02:30 CEST, not 02:30 CET (01:30 UTC)
    expect(inputNote('2026-10-25T02:30', 'local')).toBe('ambiguous')
    expect(inputNote('2026-10-25T03:30', 'local')).toBeNull()
    expect(inputNote('2026-10-25T01:30', 'local')).toBeNull()
  })

  it('moves a time that does not exist when clocks go forward (29 Mar 2026, 02:30 is skipped) and says so', () => {
    expect(inputNote('2026-03-29T02:30', 'local')).toBe('skipped')
    const ms = fromInputValue('2026-03-29T02:30', 'local')
    expect(toInputValue(ms, 'local')).toBe('2026-03-29T03:30')
    expect(inputNote('2026-03-29T03:30', 'local')).toBeNull()
  })

  it('has no such cases in UTC', () => {
    expect(inputNote('2026-10-25T02:30', 'utc')).toBeNull()
    expect(inputNote('2026-03-29T02:30', 'utc')).toBeNull()
  })

  it('a day with a daylight-saving change is 23 or 25 hours, and Yesterday follows the calendar', () => {
    const afterFallBack = utc('2026-10-26T10:00:00Z')
    const y = calendarWindow('yesterday', afterFallBack, 'local')
    expect(y.fromMs).toBe(utc('2026-10-24T22:00:00Z')) // 25 Oct 00:00 CEST
    expect(y.toMs).toBe(utc('2026-10-25T23:00:00Z')) // 26 Oct 00:00 CET
    expect((y.toMs - y.fromMs) / 3_600_000).toBe(25)
    const afterSpring = utc('2026-03-30T10:00:00Z')
    const s = calendarWindow('yesterday', afterSpring, 'local')
    expect((s.toMs - s.fromMs) / 3_600_000).toBe(23)
  })

  it('cuts Today and This month at local midnight, and ends them now', () => {
    const now = utc('2026-11-07T23:30:00Z') // 08 Nov 00:30 in Berlin
    expect(calendarWindow('today', now, 'local')).toEqual({ fromMs: utc('2026-11-07T23:00:00Z'), toMs: now })
    expect(calendarWindow('thisMonth', now, 'local')).toEqual({ fromMs: utc('2026-10-31T23:00:00Z'), toMs: now })
    expect(calendarWindow('today', now, 'utc')).toEqual({ fromMs: utc('2026-11-07T00:00:00Z'), toMs: now })
  })

  it('Last month spans the previous calendar month in the chosen zone', () => {
    const now = utc('2026-11-07T10:00:00Z')
    expect(calendarWindow('lastMonth', now, 'local')).toEqual({ fromMs: utc('2026-09-30T22:00:00Z'), toMs: utc('2026-10-31T23:00:00Z') })
    expect(calendarWindow('lastMonth', now, 'utc')).toEqual({ fromMs: utc('2026-10-01T00:00:00Z'), toMs: utc('2026-11-01T00:00:00Z') })
    // January looks back into December of the year before.
    expect(calendarWindow('lastMonth', utc('2027-01-15T10:00:00Z'), 'utc')).toEqual({
      fromMs: utc('2026-12-01T00:00:00Z'),
      toMs: utc('2027-01-01T00:00:00Z'),
    })
  })

  it('startOfDay accepts offsets across month ends', () => {
    expect(startOfDay(utc('2026-03-01T12:00:00Z'), 'utc', -1)).toBe(utc('2026-02-28T00:00:00Z'))
  })
})

describe('the zone toggle changes the text, never the window', () => {
  useZone('America/New_York')

  it('shows the same window in two zones', () => {
    const spec = parseWindow({ from: '2026-11-07T14:00:00Z', to: '2026-11-07T15:00:00Z' }) as never
    const now = utc('2026-11-07T16:00:00Z')
    expect(describeWindow(spec, 'utc', now).text).toBe('07 Nov 14:00–15:00 UTC')
    expect(describeWindow(spec, 'local', now).text).toBe('07 Nov 09:00–10:00 Local')
  })

  it('names both days when a window crosses midnight, and the year when it is not this year', () => {
    const now = utc('2026-11-07T16:00:00Z')
    expect(formatSpanText(utc('2026-11-07T22:00:00Z'), utc('2026-11-08T03:00:00Z'), 'utc', now)).toBe('07 Nov 22:00 – 08 Nov 03:00')
    expect(formatInstantShort(utc('2025-12-31T23:00:00Z'), 'utc', now)).toBe('31 Dec 2025 23:00')
    expect(formatInstantShort(utc('2026-11-07T09:00:30Z'), 'utc', now)).toBe('07 Nov 09:00:30')
  })
})

describe('describing a window', () => {
  const now = utc('2026-11-07T10:00:00Z')
  it('says Last 1 h for a live preset and Since for a fixed start', () => {
    expect(describeWindow(parseWindow({ from: 'now-1h' }) as never, 'utc', now)).toMatchObject({ state: 'live', text: 'Last 1 h' })
    expect(describeWindow(parseWindow({ from: 'now-7d' }) as never, 'utc', now).text).toBe('Last 7 d')
    expect(describeWindow(parseWindow({ from: '2026-11-07T08:00:00Z' }, now) as never, 'utc', now).text).toBe('Since 07 Nov 08:00 UTC')
  })
  it('formats lengths with a single unit', () => {
    expect([900, 3600, 5400, 86_400, 172_800, 90, 45].map(formatLength)).toEqual(['15 min', '1 h', '90 min', '24 h', '2 d', '90 s', '45 s'])
  })
})
