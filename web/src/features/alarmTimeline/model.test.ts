import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import {
  DEFAULT_SELECTION,
  HEADING_PX,
  LANE_PAD_PX,
  MAX_ROWS,
  MIN_BAR_PX,
  ROW_PX,
  buildLanes,
  CLUSTER_PX,
  chosenLanes,
  clippedSeconds,
  clusterSummary,
  countAlarms,
  describeCounts,
  formatExactDuration,
  isBrief,
  unionSeconds,
  defaultLanes,
  formatDuration,
  groupAsLanes,
  groupLanes,
  layoutLane,
  placeLanes,
  recentSeconds,
  selectedLanes,
  toBar,
  toggleLanes,
  visibleSlice,
  type Lane,
  type Selection,
} from './model'

const WIN = { from: 1000, to: 2000 }
const iv = (patch: Parameters<typeof intervalFixture>[0]) => intervalFixture(patch)

describe('buildLanes', () => {
  it('puts the occurrences of one alarm on one block in one lane, in time order', () => {
    const lanes = buildLanes([
      iv({ alarmId: 'b', start: 1500, end: 1600 }),
      iv({ alarmId: 'a', start: 1100, end: 1200 }),
      iv({ alarmId: 'c', name: 'PAT Error', identity: 'x', start: 1300, end: 1400 }),
    ])
    expect(lanes).toHaveLength(2)
    const cc = lanes.find((l) => l.label === 'CC Error')
    expect(cc?.bars.map((b) => b.alarm.alarmId)).toEqual(['a', 'b'])
    expect(cc?.detail).toBe('Alpha · Input A')
  })

  it('keeps the same alarm on two vDCMs in two lanes and says which vDCM each is on', () => {
    const lanes = buildLanes([iv({ vdcmId: 'a', start: 1100, end: 1200 }), iv({ vdcmId: 'b', start: 1100, end: 1200 })])
    expect(lanes.map((l) => l.detail).sort()).toEqual(['Alpha · Input A', 'Bravo · Input A'])
    expect(new Set(lanes.map((l) => l.key)).size).toBe(2)
  })

  it('orders open lanes first, then the worst severity, then the most recent', () => {
    const lanes = buildLanes([
      iv({ name: 'Old critical', identity: '1', severity: 'critical', start: 1100, end: 1150 }),
      iv({ name: 'Recent minor', identity: '2', severity: 'minor', start: 1800, end: 1900 }),
      iv({ name: 'Open warning', identity: '3', severity: 'warning', start: 1700 }),
      iv({ name: 'Open critical', identity: '4', severity: 'critical', start: 1700 }),
    ])
    expect(lanes.map((l) => l.label)).toEqual(['Open critical', 'Open warning', 'Old critical', 'Recent minor'])
    expect(lanes[0]?.open).toBe(true)
  })

  it('takes the worst severity of the occurrences and flags flapping', () => {
    const [lane] = buildLanes([
      iv({ alarmId: 'a', severity: 'minor', start: 1100, end: 1150 }),
      iv({ alarmId: 'b', severity: 'critical', state: 'flapping', flapCount: 4, start: 1200 }),
    ])
    expect(lane?.severity).toBe('critical')
    expect(lane?.flapping).toBe(true)
  })
})

describe('layoutLane', () => {
  const lane = (...ivs: Parameters<typeof iv>[0][]) => buildLanes(ivs.map(iv))[0] as Lane

  it('maps times to pixels over the window', () => {
    const { rects, rows } = layoutLane(lane({ start: 1250, end: 1500 }), WIN, 1000)
    expect(rects).toHaveLength(1)
    expect(rects[0]).toMatchObject({ x: 250, w: 250, row: 0, ongoing: false, clippedLeft: false, clippedRight: false })
    expect(rows).toBe(1)
  })

  it('clips a bar that began before the window and one that ends after it', () => {
    const { rects } = layoutLane(lane({ alarmId: 'a', start: 500, end: 1200 }, { alarmId: 'b', start: 1900, end: 5000 }), WIN, 1000)
    expect(rects[0]).toMatchObject({ x: 0, w: 200, clippedLeft: true, clippedRight: false })
    expect(rects[1]).toMatchObject({ x: 900, w: 100, clippedLeft: false, clippedRight: true })
  })

  it('draws an alarm that is still active up to the right edge, marked ongoing', () => {
    const { rects } = layoutLane(lane({ start: 1600 }), WIN, 1000)
    expect(rects[0]).toMatchObject({ x: 600, w: 400, ongoing: true, clippedRight: true })
  })

  it('leaves out bars that do not touch the window, including ones that end or start exactly at its edges', () => {
    const { rects } = layoutLane(
      lane({ alarmId: 'a', start: 100, end: 900 }, { alarmId: 'b', start: 100, end: 1000 }, { alarmId: 'c', start: 2000, end: 2100 }, { alarmId: 'd', start: 2500 }),
      WIN,
      1000,
    )
    expect(rects).toHaveLength(0)
  })

  it('never draws a bar narrower than a few pixels, and keeps it inside the axis', () => {
    const { rects } = layoutLane(lane({ alarmId: 'a', start: 1500, end: 1500.2 }, { alarmId: 'b', start: 1999.9, end: 2000.4 }), WIN, 1000)
    expect(rects[0]?.w).toBe(MIN_BAR_PX)
    expect(rects[1] && rects[1].x + rects[1].w).toBeLessThanOrEqual(1000)
  })

  it('moves bars that would overlap to another row, and reuses a row once it is free', () => {
    const { rects, rows } = layoutLane(
      lane({ alarmId: 'a', start: 1100, end: 1500 }, { alarmId: 'b', start: 1200, end: 1300 }, { alarmId: 'c', start: 1600, end: 1700 }),
      WIN,
      1000,
    )
    expect(rects.map((r) => [r.bar.alarm.alarmId, r.row])).toEqual([['a', 0], ['b', 1], ['c', 0]])
    expect(rows).toBe(2)
  })

  it('stops adding rows at the cap', () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ alarmId: `x${String(i)}`, start: 1100 + i, end: 1900 }))
    expect(layoutLane(lane(...many), WIN, 1000).rows).toBe(MAX_ROWS)
  })

  it('draws nothing on an empty window or zero width', () => {
    expect(layoutLane(lane({ start: 1100, end: 1200 }), { from: 5, to: 5 }, 1000).rects).toHaveLength(0)
    expect(layoutLane(lane({ start: 1100, end: 1200 }), WIN, 0).rects).toHaveLength(0)
  })
})

describe('placeLanes and visibleSlice', () => {
  const many = (n: number) =>
    buildLanes(Array.from({ length: n }, (_, i) => iv({ name: `Alarm ${String(i).padStart(3, '0')}`, identity: `id${String(i)}`, start: 1100, end: 1200 })))

  it('stacks lanes by their height, adding a heading before each new group', () => {
    const lanes = [
      ...buildLanes([iv({ name: 'A', identity: '1', category: 'etr290_p1', start: 1100, end: 1200 }), iv({ name: 'B', identity: '2', category: 'etr290_p1', start: 1100, end: 1200 })]),
      ...buildLanes([iv({ name: 'C', identity: '3', category: 'loss', start: 1100, end: 1200 })]),
    ]
    const { placed, height } = placeLanes(lanes, WIN, 1000, 'category')
    const lane = ROW_PX + LANE_PAD_PX * 2
    expect(placed.map((p) => p.heading?.label)).toEqual(['ETR 290 P1', undefined, 'Loss'])
    expect(placed.map((p) => p.top)).toEqual([0, HEADING_PX + lane, HEADING_PX + 2 * lane])
    expect(height).toBe(2 * HEADING_PX + 3 * lane)
  })

  it('without grouping there are no headings and a lane with two rows is taller', () => {
    const l = buildLanes([iv({ alarmId: 'a', start: 1100, end: 1500 }), iv({ alarmId: 'b', start: 1200, end: 1300 })])
    const { placed, height } = placeLanes(l, WIN, 1000)
    expect(placed[0]?.heading).toBeUndefined()
    expect(height).toBe(2 * ROW_PX + LANE_PAD_PX * 2)
  })

  it('picks only the lanes in view for a list of hundreds', () => {
    const { placed } = placeLanes(many(200), WIN, 1000)
    const lane = ROW_PX + LANE_PAD_PX * 2
    const [first, last] = visibleSlice(placed, 0, 360, 0)
    expect(first).toBe(0)
    expect(last).toBeLessThan(Math.ceil(360 / lane) + 2)
    const [f2, l2] = visibleSlice(placed, 100 * lane, 360, 0)
    expect(f2).toBeGreaterThanOrEqual(98)
    expect(l2 - f2).toBeLessThan(25)
    expect(visibleSlice(placed, 0, 360, 120)[1]).toBeGreaterThan(last)
  })
})

describe('the default view and the choice', () => {
  const lanes = () =>
    buildLanes([
      iv({ name: 'Open now', identity: '1', start: 1100 }),
      iv({ name: 'Just ended', identity: '2', start: 1100, end: 1990 }),
      iv({ name: 'Long ago', identity: '3', start: 1010, end: 1020 }),
    ])

  it('shows alarms that are open or ended recently, and hides old ones', () => {
    expect(recentSeconds(1000)).toBe(3600) // never less than an hour
    expect(recentSeconds(86400)).toBe(21600)
    // The window is under an hour, so "recent" is the whole window: all three are shown.
    expect(defaultLanes(lanes(), WIN).map((l) => l.label)).toHaveLength(3)
    const long = { from: 0, to: 40_000 }
    const l = buildLanes([iv({ name: 'Open', identity: '1', start: 100 }), iv({ name: 'Recent', identity: '2', start: 100, end: 39_000 }), iv({ name: 'Old', identity: '3', start: 100, end: 2000 })])
    expect(defaultLanes(l, long).map((x) => x.label).sort()).toEqual(['Open', 'Recent'])
  })

  it('uses the default view until the user chooses', () => {
    expect(chosenLanes(lanes(), DEFAULT_SELECTION, WIN)).toHaveLength(3)
    const none: Selection = { custom: true, alarms: [], groups: [] }
    expect(chosenLanes(lanes(), none, WIN)).toHaveLength(0)
  })

  it('shows picked alarms, every alarm of a picked group, and an empty lane for a picked alarm that was quiet', () => {
    const all = buildLanes([
      iv({ name: 'CC Error', identity: '1', typeId: 3, start: 1100, end: 1200 }),
      iv({ name: 'PAT Error', identity: '2', typeId: 34, start: 1100, end: 1200 }),
      iv({ name: 'Licence', identity: '3', category: 'licence', start: 1100, end: 1200 }),
    ])
    const cc = all.find((l) => l.label === 'CC Error') as Lane
    const picked = selectedLanes(all, { custom: true, alarms: [{ key: cc.key, label: 'CC Error' }], groups: [] })
    expect(picked.map((l) => l.label)).toEqual(['CC Error'])
    const byGroup = selectedLanes(all, { custom: true, alarms: [], groups: [{ by: 'category', key: 'etr290_p1', label: 'ETR 290 P1' }] })
    expect(byGroup.map((l) => l.label).sort()).toEqual(['CC Error', 'PAT Error'])
    const quiet = selectedLanes(all, { custom: true, alarms: [{ key: 'a|gone', label: 'Sync Byte Error' }], groups: [] })
    expect(quiet).toHaveLength(1)
    expect(quiet[0]).toMatchObject({ label: 'Sync Byte Error', detail: 'no activity in this range', bars: [] })
  })

  describe('toggleLanes', () => {
    const all = () =>
      buildLanes([
        iv({ name: 'A', identity: '1', category: 'etr290_p1', start: 1100, end: 1200 }),
        iv({ name: 'B', identity: '2', category: 'etr290_p1', start: 1100, end: 1200 }),
        iv({ name: 'C', identity: '3', category: 'loss', start: 1100, end: 1200 }),
      ])
    const labels = (s: Selection) => s.alarms.map((a) => a.label).sort()

    it('starts from what is on screen when the default view is left', () => {
      const lanes = all()
      const next = toggleLanes(DEFAULT_SELECTION, lanes, lanes, [lanes.find((l) => l.label === 'C') as Lane], false)
      expect(next.custom).toBe(true)
      expect(labels(next)).toEqual(['A', 'B'])
    })

    it('adds a group as a whole and remembers the group', () => {
      const lanes = all()
      const p1 = lanes.filter((l) => l.category === 'etr290_p1')
      const group = { by: 'category' as const, key: 'etr290_p1', label: 'ETR 290 P1' }
      const next = toggleLanes({ custom: true, alarms: [], groups: [] }, [], lanes, p1, true, group)
      expect(labels(next)).toEqual(['A', 'B'])
      expect(next.groups).toEqual([group])
    })

    it('unticking one alarm of a picked group keeps the others one by one and drops the group', () => {
      const lanes = all()
      const group = { by: 'category' as const, key: 'etr290_p1', label: 'ETR 290 P1' }
      const sel: Selection = { custom: true, alarms: [{ key: lanes[0]?.key ?? '', label: 'x' }], groups: [group] }
      const a = lanes.find((l) => l.label === 'A') as Lane
      const next = toggleLanes(sel, selectedLanes(lanes, sel), lanes, [a], false)
      expect(next.groups).toEqual([])
      expect(labels(next).filter((l) => l === 'B')).toEqual(['B'])
      expect(next.alarms.some((x) => x.key === a.key)).toBe(false)
      expect(selectedLanes(lanes, next).map((l) => l.label)).toEqual(['B'])
    })
  })
})

describe('groups', () => {
  const lanes = buildLanes([
    iv({ name: 'CC Error', identity: '1', severity: 'major', category: 'etr290_p1', start: 1100, end: 1200 }),
    iv({ name: 'PAT Error', identity: '2', severity: 'major', category: 'etr290_p1', start: 1300, end: 1400 }),
    iv({ name: 'Licence', identity: '3', severity: 'warning', category: 'licence', vdcmId: 'b', start: 1100, end: 1500 }),
    iv({ name: 'Licence', identity: '3b', severity: 'warning', category: 'licence', vdcmId: 'a', start: 1450, end: 1500 }),
  ])

  it('groups by category, severity, vDCM and name, in a stable order', () => {
    expect(groupLanes(lanes, 'category').map((g) => g.group.label)).toEqual(['ETR 290 P1', 'Licence'])
    expect(groupLanes(lanes, 'severity').map((g) => g.group.label)).toEqual(['Major', 'Warning'])
    expect(groupLanes(lanes, 'vdcm').map((g) => [g.group.label, g.lanes.length])).toEqual([['Alpha', 3], ['Bravo', 1]])
    expect(groupLanes(lanes, 'name').map((g) => g.group.label)).toEqual(['CC Error', 'Licence', 'PAT Error'])
  })

  it('draws a lane per group with the bars of all its alarms', () => {
    const g = groupAsLanes(lanes, 'category')
    expect(g.map((l) => [l.label, l.detail, l.bars.length])).toEqual([['ETR 290 P1', '2 alarms', 2], ['Licence', '2 alarms', 2]])
    expect(g.every((l) => l.grouped)).toBe(true)
    // The two licence bars overlap in time, so the group lane needs two rows.
    expect(layoutLane(g[1] as Lane, WIN, 1000).rows).toBe(2)
  })
})

describe('counts and alarm-seconds', () => {
  it('clips alarm-seconds to the window and runs open alarms to now', () => {
    const bar = (start: number, end: number | null) => toBar(iv({ start, end }))
    expect(clippedSeconds(bar(1100, 1400), WIN, 5000)).toBe(300)
    expect(clippedSeconds(bar(500, 1100), WIN, 5000)).toBe(100)
    expect(clippedSeconds(bar(1900, 3000), WIN, 5000)).toBe(100)
    expect(clippedSeconds(bar(1500, null), WIN, 1800)).toBe(300)
    expect(clippedSeconds(bar(1500, null), WIN, 9000)).toBe(500) // to the end of the window
    expect(clippedSeconds(bar(100, 200), WIN, 5000)).toBe(0)
  })

  it('formats durations', () => {
    expect([5, 90, 7200, 5400, 3 * 86400].map(formatDuration)).toEqual(['5 s', '2 min', '2 h', '1.5 h', '3 d'])
  })
})

describe('200 lanes', () => {
  it('places them quickly: layout is cheap, only the drawing is limited to what is in view', () => {
    const ivs = Array.from({ length: 200 }, (_, lane) =>
      Array.from({ length: 6 }, (_, k) => iv({ alarmId: `l${String(lane)}-${String(k)}`, identity: `id${String(lane)}`, name: `Alarm ${String(lane)}`, start: 1000 + k * 150, end: 1000 + k * 150 + 100 })),
    ).flat()
    const t0 = performance.now()
    const lanes = buildLanes(ivs)
    const { placed, height } = placeLanes(lanes, WIN, 1000, 'category')
    const ms = performance.now() - t0
    expect(placed).toHaveLength(200)
    expect(height).toBeGreaterThan(200 * ROW_PX)
    expect(ms).toBeLessThan(500) // generous: it takes a few milliseconds
  })
})

describe('layoutLane clusters sub-pixel marks', () => {
  const lane = (...ivs: Parameters<typeof iv>[0][]) => buildLanes(ivs.map(iv))[0] as Lane
  const WEEK = { from: 0, to: 7 * 86400 }
  const QUARTER = { from: 0, to: 900 }
  const T = 300_000
  const blip = (id: string, start: number, extra: Parameters<typeof iv>[0] extends infer P ? Partial<P> : never = {}) => ({ alarmId: id, suppressed: true, start, end: start + 1, ...extra })

  it('merges two 1 s alarms 4 s apart at a 7-day width and keeps them apart at 15 minutes', () => {
    const l = lane(blip('a', T), blip('b', T + 4))
    const week = layoutLane(l, WEEK, 800)
    expect(week.rects).toHaveLength(1)
    expect(week.rects[0]?.cluster?.map((b) => b.alarm.alarmId)).toEqual(['a', 'b'])
    const q = layoutLane(lane(blip('a', 300), blip('b', 304)), QUARTER, 800)
    expect(q.rects).toHaveLength(2)
    expect(q.rects.every((r) => r.cluster === undefined)).toBe(true)
  })

  it('groups marks within CLUSTER_PX of the first mark of a cluster and starts the next cluster beyond it', () => {
    // 1 px = 756 s at 800 px per 7 days.
    const px = (7 * 86400) / 800
    const l = lane(...[0, 1, 2, 3, 4, 5, 6, 7].map((k) => blip(`m${String(k)}`, 100_000 + k * px)))
    const { rects } = layoutLane(l, WEEK, 800)
    expect(CLUSTER_PX).toBe(3)
    expect(rects.map((r) => r.cluster?.length ?? 1)).toEqual([4, 4]) // x offsets 0..3 px, then 4..7 px
    expect(rects.every((r) => r.w <= 2 * MIN_BAR_PX + CLUSTER_PX)).toBe(true) // a cluster mark never grows into a long bar
  })

  it('keeps a bar wider than a pixel on its own so that a sustained outage is never hidden', () => {
    const l = lane(blip('a', T), { alarmId: 'outage', start: T + 10, end: T + 10 + 3600 }, blip('b', T + 20))
    const { rects } = layoutLane(l, WEEK, 800) // 3600 s is 4.7 px
    const outage = rects.find((r) => r.bar.alarm.alarmId === 'outage')
    expect(outage?.cluster).toBeUndefined()
    expect(outage?.w).toBeGreaterThan(4)
    const grouped = rects.filter((r) => r.cluster)
    expect(grouped).toHaveLength(1)
    expect(grouped[0]?.cluster).toHaveLength(2)
  })

  it('never clusters an alarm that is still active', () => {
    const l = lane(blip('a', T), { alarmId: 'open', start: T + 5 }, blip('b', T + 8))
    const { rects } = layoutLane(l, WEEK, 800, T + 3600)
    expect(rects.find((r) => r.bar.alarm.alarmId === 'open')).toMatchObject({ ongoing: true })
    expect(rects.find((r) => r.bar.alarm.alarmId === 'open')?.cluster).toBeUndefined()
  })

  it('prints the count beside a cluster only when the next mark of the row is far enough away', () => {
    const roomy = layoutLane(lane(blip('a', T), blip('b', T + 4), blip('c', T + 200_000)), WEEK, 800).rects
    expect(roomy[0]?.badge).toBe('2')
    const px = (7 * 86400) / 800
    const tight = layoutLane(lane(blip('a', T), blip('b', T + 4), blip('c', T + 10 * px)), WEEK, 800).rects
    expect(tight[0]?.cluster).toHaveLength(2)
    expect(tight[0]?.badge).toBeUndefined()
    const twoDigits = layoutLane(lane(...Array.from({ length: 14 }, (_, k) => blip(`m${String(k)}`, T + k))), WEEK, 800).rects
    expect(twoDigits).toHaveLength(1)
    expect(twoDigits[0]?.badge).toBe('14')
  })

  it('runs an alarm that is not cleared to now when given, and to the window edge otherwise', () => {
    const l = lane({ alarmId: 'o', start: 1200 })
    expect(layoutLane(l, WIN, 1000).rects[0]).toMatchObject({ x: 200, w: 800, clippedRight: true })
    expect(layoutLane(l, WIN, 1000, 1500).rects[0]).toMatchObject({ x: 200, w: 300, clippedRight: false, ongoing: true })
  })

  it('draws a negative duration (cleared before opened, a data defect) as a minimum width mark', () => {
    const { rects } = layoutLane(lane({ start: 1500, end: 1499.5 }), WIN, 1000)
    expect(rects[0]?.w).toBe(MIN_BAR_PX)
  })

  it('summarises a cluster', () => {
    const bars = [toBar(iv({ start: 100, end: 101 })), toBar(iv({ start: 106, end: 108 }))]
    expect(clusterSummary(bars, 999)).toEqual({ count: 2, from: 100, to: 108, longest: 2 })
  })
})

describe('counting alarms', () => {
  it('counts one alarm row once whatever its PIDs, and splits sustained from brief', () => {
    const rows = [
      iv({ alarmId: 'a', pids: ['1000'], suppressed: true, start: 1100, end: 1101 }),
      iv({ alarmId: 'b', pids: ['1000', '1001', '1002', '1003'], suppressed: true, start: 1200, end: 1201 }),
      iv({ alarmId: 'c', pids: ['1000', '1001', '1002', '1003'], flapCount: 12, state: 'flapping', start: 1300, end: 1344 }),
    ]
    expect(countAlarms(rows)).toEqual({ total: 3, sustained: 1, brief: 2 })
    expect(isBrief(rows[2] as never)).toBe(false)
    expect(describeCounts(countAlarms(rows))).toBe('3 alarms (1 sustained, 2 brief)')
  })

  it('takes alarm time as the union, so two alarms 4 s apart that overlap count once', () => {
    const bars = [toBar(iv({ start: 1100, end: 1200 })), toBar(iv({ start: 1150, end: 1250 })), toBar(iv({ start: 1900, end: null }))]
    expect(unionSeconds(bars, WIN, 1950)).toBe(150 + 50)
    expect(unionSeconds([toBar(iv({ start: 500, end: 1100 }))], WIN, 1950)).toBe(100)
    expect(unionSeconds([], WIN, 1950)).toBe(0)
  })

  it('formats a blip exactly and a long alarm roughly', () => {
    expect([0.4, 1, 1.04, 9.5, 44, 120].map(formatExactDuration)).toEqual(['0.4 s', '1 s', '1 s', '9.5 s', '44 s', '2 min'])
  })
})
