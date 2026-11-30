import { absoluteSpec, liveSpec, resolveSpec, sinceSpec, type TimeSpec } from '@/lib/timeWindow/spec'
import { jumpTargets } from './AlarmTimeJump'
import { alarmWindowOf, describeAlarmWindow, effectiveState, stateFromSelect, stateSelectValue } from './windowFilter'

const NOW = Date.parse('2026-11-08T12:00:00Z')
const day = (iso: string) => Date.parse(iso)

function fields(spec: TimeSpec | undefined, extra: { clipped?: boolean; limitSeconds?: number } = {}) {
  const r = spec ? resolveSpec(spec, NOW) : undefined
  return { spec, from: r?.fromMs, to: r?.toMs, requested: r, clipped: extra.clipped ?? false, limitSeconds: extra.limitSeconds, nowMs: NOW }
}

describe('alarmWindowOf', () => {
  it('has no window when the URL has none', () => {
    expect(alarmWindowOf(fields(undefined))).toEqual({})
  })

  it('keeps a live relative window relative, so that it slides with every poll and its query key stays put', () => {
    expect(alarmWindowOf(fields(liveSpec(6 * 3600)))).toEqual({ lastSeconds: 21_600 })
  })

  it('a live window that starts at an instant sends that instant', () => {
    expect(alarmWindowOf(fields(sinceSpec(day('2026-11-07T09:00:00Z'))))).toEqual({ from: '2026-11-07T09:00:00Z' })
  })

  it('a frozen window sends both ends', () => {
    expect(alarmWindowOf(fields(absoluteSpec(day('2026-11-07T09:00:00Z'), day('2026-11-07T10:00:00Z'))))).toEqual({
      from: '2026-11-07T09:00:00Z',
      to: '2026-11-07T10:00:00Z',
    })
  })

  it('a window longer than the page can show is cut from the start side', () => {
    const limit = 366 * 86_400
    expect(alarmWindowOf(fields(liveSpec(400 * 86_400), { clipped: true, limitSeconds: limit }))).toEqual({ lastSeconds: limit })
    const spec = absoluteSpec(day('2025-01-01T00:00:00Z'), day('2026-11-07T00:00:00Z'))
    const to = day('2026-11-07T00:00:00Z')
    const w = alarmWindowOf({ ...fields(spec), from: to - limit * 1000, to, clipped: true, limitSeconds: limit })
    expect(w).toEqual({ from: '2025-11-06T00:00:00Z', to: '2026-11-07T00:00:00Z' })
  })
})

describe('the state filter', () => {
  it('is Open without a window and All with one, unless the user chose', () => {
    expect(effectiveState(undefined, false)).toBeUndefined()
    expect(effectiveState(undefined, true)).toBe('all')
    expect(effectiveState('cleared', true)).toBe('cleared')
    expect(effectiveState('cleared', false)).toBe('cleared')
  })

  it('an explicit open is the server default, with or without a window', () => {
    expect(effectiveState('open', true)).toBeUndefined()
    expect(effectiveState('open', false)).toBeUndefined()
  })

  it('maps the State select both ways', () => {
    expect(stateSelectValue(undefined, true)).toBe('all')
    expect(stateSelectValue('open', true)).toBe('')
    expect(stateSelectValue(undefined, false)).toBe('')
    expect(stateFromSelect('', true)).toBe('open') // "Open" has to stay in the URL while a window would make it All
    expect(stateFromSelect('', false)).toBeUndefined()
    expect(stateFromSelect('cleared', true)).toBe('cleared')
  })
})

describe('describeAlarmWindow', () => {
  it('says nothing without a window', () => {
    expect(describeAlarmWindow(fields(undefined), 'utc', 'Alarms')).toBeUndefined()
  })

  it('describes a live window by its length and an open-ended one by its start', () => {
    expect(describeAlarmWindow(fields(liveSpec(3 * 86_400)), 'utc', 'Alarms')).toBe('Alarms active in the last 3 d (live)')
    expect(describeAlarmWindow(fields(sinceSpec(day('2026-11-07T09:00:00Z'))), 'utc', 'Incidents')).toBe('Incidents active since 07 Nov 09:00 UTC (live)')
  })

  it('describes a frozen window with its age, in the zone asked for', () => {
    const spec = absoluteSpec(day('2026-11-05T09:00:00Z'), day('2026-11-05T10:00:00Z'))
    expect(describeAlarmWindow(fields(spec), 'utc', 'Alarms')).toBe('Alarms active between 05 Nov 09:00 and 10:00 UTC, 3 d ago, frozen')
    const across = absoluteSpec(day('2026-11-05T23:00:00Z'), day('2026-11-06T01:00:00Z'))
    expect(describeAlarmWindow(fields(across), 'utc', 'Alarms')).toBe('Alarms active between 05 Nov 23:00 and 06 Nov 01:00 UTC, 2 d ago, frozen')
  })
})

describe('jumpTargets', () => {
  const subject = { vdcmId: 'a', vdcmName: 'Alpha', label: 'Alpha' }
  it('is every affected service, in order', () => {
    expect(jumpTargets({ subject, services: [{ id: 's1', name: 'One', health: 'OK' }, { id: 's2', name: 'Two', health: 'OK' }] })).toEqual([
      { kind: 'service', id: 's1', name: 'One' },
      { kind: 'service', id: 's2', name: 'Two' },
    ])
  })

  it('is the vDCM for an alarm that affects no service', () => {
    expect(jumpTargets({ subject })).toEqual([{ kind: 'vdcm', id: 'a', name: 'Alpha' }])
    expect(jumpTargets({ subject, services: [] })).toEqual([{ kind: 'vdcm', id: 'a', name: 'Alpha' }])
  })
})
