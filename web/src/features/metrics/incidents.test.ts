import type { Annotation } from '@/api/metrics'
import { incidentMarks, MERGE_FRACTION, mergeSpans, TINT_ALPHA, toSpans, type IncidentSpan } from './incidents'

const span = (from: number, to: number, severity = 'major'): IncidentSpan => ({ from, to, severity })
const note = (from: number, to: number | null, severity: string, id = 'i'): Annotation => ({
  from: new Date(from * 1000).toISOString(),
  to: to === null ? null : new Date(to * 1000).toISOString(),
  incidentId: id,
  severity,
  title: id,
  state: to === null ? 'open' : 'cleared',
})

describe('mergeSpans', () => {
  it('joins overlapping and touching spans into one and keeps the worst severity', () => {
    const merged = mergeSpans([span(50, 80, 'minor'), span(0, 10, 'major'), span(10, 30, 'critical'), span(20, 25, 'info'), span(60, 90, 'minor')])
    expect(merged).toEqual([span(0, 30, 'critical'), span(50, 90, 'minor')])
  })

  it('joins spans within the gap but not beyond it', () => {
    expect(mergeSpans([span(0, 10), span(12, 20)], 2)).toEqual([span(0, 20)])
    expect(mergeSpans([span(0, 10), span(12.5, 20)], 2)).toHaveLength(2)
  })

  it('does not change its input and handles nothing', () => {
    const input = [span(10, 20), span(0, 15)]
    mergeSpans(input)
    expect(input).toEqual([span(10, 20), span(0, 15)])
    expect(mergeSpans([])).toEqual([])
  })
})

describe('toSpans', () => {
  const win = { from: 1000, to: 2000 }
  it('clips to the window, runs an open incident to its end and drops what is outside or unreadable', () => {
    const spans = toSpans(
      [note(900, 1100, 'major', 'a'), note(1500, null, 'critical', 'b'), note(100, 200, 'minor', 'c'), note(2100, 2200, 'minor', 'd'), { ...note(1, 2, 'minor'), from: 'garbage' }],
      win,
    )
    expect(spans).toEqual([span(1000, 1100, 'major'), span(1500, 2000, 'critical')])
  })
})

describe('incidentMarks', () => {
  const win = { from: 0, to: 10_000 } // the merge gap is 100 s

  it('turns eleven flapping incidents into one mark in the colour of the worst', () => {
    const flaps = Array.from({ length: 11 }, (_, i) => note(1000 + i * 150, 1000 + i * 150 + 100, i % 2 ? 'major' : 'minor', `f${String(i)}`))
    const marks = incidentMarks(flaps, win)
    expect(marks.periods).toBe(1)
    expect(marks.strips).toEqual([span(1000, 1000 + 10 * 150 + 100, 'major')])
    expect(marks.tint).toHaveLength(1)
    expect(marks.tint[0]).toBe(marks.strips[0])
  })

  it('keeps separate periods apart, in time order', () => {
    const marks = incidentMarks([note(5000, 5500, 'warning'), note(100, 200, 'critical'), note(3000, 3500, 'info')], win)
    expect(marks.strips.map((s) => [s.from, s.severity])).toEqual([[100, 'critical'], [3000, 'info'], [5000, 'warning']])
    expect(marks.periods).toBe(3)
  })

  it('tints only the marks of critical and major incidents, and keeps the tint faint', () => {
    const marks = incidentMarks([note(100, 200, 'minor'), note(2000, 2200, 'warning'), note(4000, 4400, 'major'), note(4300, 4600, 'critical')], win)
    expect(marks.tint).toEqual([span(4000, 4600, 'critical')])
    expect(TINT_ALPHA).toBeLessThanOrEqual(0.06)
    expect(MERGE_FRACTION).toBeGreaterThan(0)
  })

  it('draws nothing for an incident open for the whole range and says so instead', () => {
    // An open warning incident since before the window: a strip across the whole plot on every chart is noise.
    const marks = incidentMarks([note(-5000, null, 'warning')], win)
    expect(marks).toEqual({ strips: [], tint: [], periods: 1, whole: true })
    // Closing shortly before the end of the window makes it a period with an end, which is drawn.
    const closed = incidentMarks([note(-5000, 8000, 'warning')], win)
    expect(closed.whole).toBe(false)
    expect(closed.strips).toEqual([span(0, 8000, 'warning')])
  })

  it('has no marks for no incidents', () => {
    expect(incidentMarks([], win)).toEqual({ strips: [], tint: [], periods: 0, whole: false })
  })
})
