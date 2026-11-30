import { etrCatalogue, intervalFixture, labCcError, ptsApplicability } from '@/test/fakeAlarmTimelineApi'
import { buildEtr, groupNotes, quietIsNotHealth } from './etr'
import { describeCounts } from './model'

const NOW = 1_800_000_000
const win = { from: NOW - 3600, to: NOW }
const ago = (m: number) => NOW - m * 60

function group(key: 'p1' | 'p2' | 'p3', intervals: ReturnType<typeof intervalFixture>[], hidden: string[] = [], applicability = [ptsApplicability('none')]) {
  const views = buildEtr({ etr290: etrCatalogue(), intervals, applicability }, new Set(hidden), win, NOW)
  const view = views.find((v) => v.key === key)
  if (!view) throw new Error('no group')
  return { view }
}

describe('one alarm row is one alarm', () => {
  it('counts the lab CC Error as three alarms, one sustained and two brief, not as one per PID', () => {
    const { view } = group('p1', labCcError(NOW))
    expect(view.count).toBe(3)
    expect(view.counts).toEqual({ total: 3, sustained: 1, brief: 2 })
    expect(describeCounts(view.counts)).toBe('3 alarms (1 sustained, 2 brief)')
    const chip = view.chips.find((c) => c.alarmId === 3)
    expect(chip).toMatchObject({ count: 3, sustained: 1, brief: 2 })
    // The four PIDs are attributes: no number anywhere is 4.
    expect([view.count, view.counts.total, view.counts.sustained, view.counts.brief, ...view.chips.map((c) => c.count)]).not.toContain(4)
  })

  it('gives one row per alarm type, with every alarm of the type as one bar', () => {
    const { view } = group('p1', labCcError(NOW))
    const cc = view.typeLanes.find((l) => l.label === 'CC Error')
    expect(cc?.bars.map((b) => b.alarm.alarmId)).toEqual(['blip1', 'blip2', 'long'])
    expect(cc?.detail).toBe('3 alarms')
    expect(cc?.grouped).toBe(true)
  })

  it('takes the alarm time as the time with an alarm, overlaps counted once', () => {
    const { view } = group('p1', labCcError(NOW))
    expect(view.seconds).toBe(46) // 1 + 1 + 44
    const overlap = group('p1', [
      intervalFixture({ name: 'CC Error', typeId: 3, identity: 'x', start: ago(30), end: ago(20) }),
      intervalFixture({ name: 'PAT Error', typeId: 34, identity: 'y', start: ago(25), end: ago(10) }),
    ]).view
    expect(overlap.seconds).toBe(20 * 60)
    expect(overlap.count).toBe(2)
  })

  it('counts a PTS Discontinuity row per PID as two alarms: they are two real alarms', () => {
    const { view } = group('p2', [
      intervalFixture({ name: 'PTS Discontinuity', typeId: 800, identity: 'vmfp|800|a', pids: ['256'], start: ago(30), end: ago(29) }),
      intervalFixture({ name: 'PTS Discontinuity', typeId: 800, identity: 'vmfp|800|b', pids: ['257'], start: ago(30), end: ago(29) }),
    ])
    expect(view.count).toBe(2)
    expect(view.typeLanes.find((l) => l.label === 'PTS Discontinuity')?.bars).toHaveLength(2)
  })

  it('has a row for each required alarm in baseline order, empty ones saying none in range, and no row for an optional alarm that did not occur', () => {
    const { view } = group('p1', [intervalFixture({ name: 'CC Error', typeId: 3, start: ago(30), end: ago(20) })])
    expect(view.typeLanes.map((l) => l.label)).toEqual(['Sync Byte Error', 'CC Error', 'PID Error', 'PAT Error', 'PMT Error', 'TS Loss'])
    expect(view.typeLanes.filter((l) => l.bars.length === 0).map((l) => l.detail)).toEqual(Array(5).fill('none in range'))
    expect(view.typeLanes.find((l) => l.label === 'Sync Byte Error')?.typeId).toBe(2)
    const p2 = group('p2', []).view
    expect(p2.typeLanes.map((l) => l.label)).toEqual(['Transport Error', 'PTS Error', 'CAT Error']) // PTS Discontinuity is not required
    expect(group('p2', [intervalFixture({ name: 'PTS Discontinuity', typeId: 800, start: ago(3), end: ago(2) })]).view.typeLanes.map((l) => l.label)).toContain('PTS Discontinuity')
  })

  it('leaves the row and the count of an alarm out when its chip is off, but keeps the chip count', () => {
    const { view } = group('p1', labCcError(NOW), ['t3'])
    expect(view.typeLanes.map((l) => l.label)).not.toContain('CC Error')
    expect(view.count).toBe(0)
    expect(view.chips.find((c) => c.alarmId === 3)?.count).toBe(3)
  })

  it('shows an unknown alarm of the group under its own name and a stable colour', () => {
    const odd = intervalFixture({ name: 'Brand New Error', typeId: 4242, priority: 'p2', category: 'etr290_p2', start: ago(30), end: ago(20) })
    const a = group('p2', [odd]).view.chips.find((c) => c.name === 'Brand New Error')
    const b = group('p2', [odd]).view.chips.find((c) => c.name === 'Brand New Error')
    expect(a?.colour).toBe(b?.colour)
    expect(a?.required).toBe(false)
    expect(group('p2', [odd]).view.typeLanes.map((l) => l.label)).toContain('Brand New Error')
  })
})

describe('describeCounts', () => {
  it('words the counts, leaving out a part that is zero', () => {
    expect(describeCounts({ total: 3, sustained: 1, brief: 2 })).toBe('3 alarms (1 sustained, 2 brief)')
    expect(describeCounts({ total: 1, sustained: 1, brief: 0 })).toBe('1 alarm (1 sustained)')
    expect(describeCounts({ total: 2, sustained: 0, brief: 2 })).toBe('2 alarms (2 brief)')
    expect(describeCounts({ total: 0, sustained: 0, brief: 0 })).toBe('0 alarms')
  })
})

describe('the chips and the applicability notes', () => {
  it('offers PTS Discontinuity as a chip that is not required, with its applicability', () => {
    const { view } = group('p2', [])
    const chip = view.chips.find((c) => c.alarmId === 800)
    expect(chip?.required).toBe(false)
    expect(chip?.applicability?.applies).toBe('none')
    expect(view.chips.filter((c) => c.required)).toHaveLength(3)
    expect(view.chips.at(-1)?.alarmId).toBe(800) // required ones first
  })

  it('treats an alarm without the `required` field as required (older servers)', () => {
    const catalogue = etrCatalogue().map((g) => ({ ...g, alarms: g.alarms.map((a) => ({ alarmId: a.alarmId, name: a.name, priority: a.priority })) }))
    const views = buildEtr({ etr290: catalogue, intervals: [] }, new Set(), win, NOW)
    expect(views[1]?.chips.every((c) => c.required)).toBe(true)
  })

  it('gives the notes of a group only for its own alarms', () => {
    const notes = [ptsApplicability('partial', [{ entityId: 'p', label: 'novax', kind: 'processing_service', origin: 'processed', vdcmId: 'a', vdcmName: 'Alpha' }, { entityId: 'o', label: 'direct', kind: 'output_service', origin: 'pass_through', vdcmId: 'a', vdcmName: 'Alpha' }])]
    expect(groupNotes(group('p2', []).view, notes)).toHaveLength(1)
    expect(groupNotes(group('p1', []).view, notes)).toHaveLength(0)
    expect(groupNotes(group('p2', []).view, undefined)).toEqual([])
  })

  it('says a quiet series is not health unless the alarm applies everywhere', () => {
    expect(quietIsNotHealth(ptsApplicability('none'))).toBe(true)
    expect(quietIsNotHealth(ptsApplicability('partial'))).toBe(true)
    expect(quietIsNotHealth(ptsApplicability('unknown'))).toBe(true)
    expect(quietIsNotHealth(ptsApplicability('applies', [{ entityId: 'p', label: 'novax', kind: 'processing_service', origin: 'processed', vdcmId: 'a', vdcmName: 'Alpha' }]))).toBe(false)
    expect(quietIsNotHealth(undefined)).toBe(false)
  })
})
