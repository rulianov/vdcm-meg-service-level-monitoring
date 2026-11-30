import type { TimelineInterval } from '@/api/alarmTimeline'
import { laneHint, lookAlikes } from './AlarmPicker'
import { buildLanes } from './model'

const interval = (alarmId: string, identity: string, start: string, end: string | null): TimelineInterval => ({
  alarmId,
  identity,
  name: 'Service Loss',
  severity: 'critical',
  category: 'loss',
  vdcmId: 'v1',
  vdcmName: 'gw-1',
  entityLabel: 'ESPORT 1080 SDR S',
  start,
  end,
  state: end === null ? 'open' : 'cleared',
  flapCount: 0,
  activeSeconds: 5,
})

describe('entries of the alarm picker that read the same', () => {
  // Two identities (another board or port of the device) with the same name on the same channel, and one different alarm.
  const lanes = buildLanes([
    interval('a1', 'VMFP|28|2|65534|3|1', '2026-11-30T01:33:14Z', '2026-11-30T01:33:17Z'),
    interval('a2', 'VMFP|28|2|65534|3|1', '2026-11-30T01:33:27Z', '2026-11-30T01:33:47Z'),
    interval('a3', 'VMFP|28|2|65534|13|1', '2026-11-30T00:23:13Z', '2026-11-30T00:23:14Z'),
    { ...interval('a4', 'XGRESS|1', '2026-11-30T00:10:00Z', '2026-11-30T00:10:05Z'), name: 'TS Loss' },
  ])

  it('are found by label and detail, and only those', () => {
    expect(lanes).toHaveLength(3)
    const alike = lookAlikes(lanes)
    expect(alike.size).toBe(2)
    expect(lanes.filter((l) => alike.has(l.key)).map((l) => l.label)).toEqual(['Service Loss', 'Service Loss'])
  })

  it('say how many times the alarm occurred and when it last began', () => {
    const two = lanes.find((l) => l.bars.length === 2)
    const one = lanes.find((l) => l.label === 'Service Loss' && l.bars.length === 1)
    expect(laneHint(two as NonNullable<typeof two>, 'utc')).toBe('2 occurrences, latest 2026-11-30 01:33:27 UTC')
    expect(laneHint(one as NonNullable<typeof one>, 'utc')).toBe('1 occurrence, latest 2026-11-30 00:23:13 UTC')
  })
})
