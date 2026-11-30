import { render, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AlarmApplicability, AlarmTimelineResult, TimelineInterval } from '@/api/alarmTimeline'
import { etrCatalogue, intervalFixture, labCcError, ptsApplicability } from '@/test/fakeAlarmTimelineApi'
import { EtrGraph } from './EtrGraph'

const NOW = 1_800_000_000
const ago = (m: number) => NOW - m * 60

function data(intervals: TimelineInterval[], applicability: AlarmApplicability[] = [], scope: 'service' | 'vdcm' = 'service'): AlarmTimelineResult {
  return {
    scope: { kind: scope, id: 's1', name: 'Skiff' },
    from: new Date((NOW - 3600) * 1000).toISOString(),
    to: new Date(NOW * 1000).toISOString(),
    generatedAt: new Date(NOW * 1000).toISOString(),
    intervals,
    total: intervals.length,
    truncated: false,
    etr290: etrCatalogue(),
    audit: { available: true, profileName: 'ETR 290 baseline', vdcms: [] },
    applicability,
    window: { from: NOW - 3600, to: NOW },
  }
}

const mount = (d: AlarmTimelineResult, syncKey = 'etr-test') => {
  localStorage.clear()
  return render(<EtrGraph data={d} zone="utc" syncKey={syncKey} storageUser="tester" />)
}
const group = (key: string) => document.querySelector<HTMLElement>(`[data-group="${key}"]`) as HTMLElement

const pidAlarms = () => [
  intervalFixture({ alarmId: 'p1', name: 'PID Error', typeId: 9, pids: ['481'], vdcmId: 'a', entityLabel: 'Input A', identity: 'i1', start: ago(40), end: ago(30) }),
  intervalFixture({ alarmId: 'p2', name: 'PID Error', typeId: 9, pids: ['482'], vdcmId: 'b', entityLabel: 'Input B', identity: 'i2', start: ago(35), end: ago(20) }),
  intervalFixture({ alarmId: 'c1', name: 'CC Error', typeId: 3, vdcmId: 'a', entityLabel: 'Input A', identity: 'i3', start: ago(34), end: ago(32) }),
]

const rowOf = (key: string, label: string) =>
  Array.from(group(key).querySelectorAll<HTMLElement>('[data-lane-label]')).find((el) => el.querySelector('[data-lane-name]')?.textContent.startsWith(label) === true) as HTMLElement
const rowBars = (key: string, label: string) => {
  const laneKey = rowOf(key, label).getAttribute('data-lane-label') as string
  return Array.from(group(key).querySelectorAll<SVGGElement>('g[data-lane] g[data-alarm-id], g[data-lane] g[data-cluster]')).filter((g) => g.closest('g[data-lane]')?.getAttribute('data-lane') === laneKey)
}

describe('the P1/P2/P3 graph, one timeline', () => {
  it('has no second graph: only the occurrence timeline, no step chart, legend or plot', () => {
    mount(data(pidAlarms()))
    expect(document.querySelector('[data-testid="alarm-series-chart"]')).toBeNull()
    expect(document.querySelector('[data-series]')).toBeNull()
    expect(group('p1').querySelectorAll('[data-testid="alarm-timeline"]')).toHaveLength(1)
    expect(document.body).not.toHaveTextContent(/active alarms|per step|stacked/i)
  })

  it('shows the lab CC Error as one row, "3 alarms (1 sustained, 2 brief)", with the 44 s bar hatched and no 4 anywhere', () => {
    mount(data(labCcError(NOW)))
    const p1 = group('p1')
    // One row for CC Error, labelled "CC Error · 3".
    const cc = Array.from(p1.querySelectorAll('[data-lane-name]')).filter((n) => n.textContent.startsWith('CC Error'))
    expect(cc).toHaveLength(1)
    expect(cc[0]).toHaveTextContent('CC Error · 3')
    expect(within(p1).getByTestId('p1-total')).toHaveTextContent('3 alarms (1 sustained, 2 brief), 46 s of alarm time')
    const bars = rowBars('p1', 'CC Error')
    expect(bars.map((b) => b.getAttribute('data-alarm-id'))).toEqual(['blip1', 'blip2', 'long'])
    const long = bars[2] as SVGGElement
    expect((long.querySelector('rect') as SVGRectElement).style.fill).toMatch(/^url\("?#.+"?\)$/) // hatched: it flapped 12 times
    expect(long).toHaveAttribute('data-flapped', 'true')
    expect(long.getAttribute('aria-label')).toContain('flapped 12x')
    expect(long.getAttribute('aria-label')).toContain('(44 s)')
    expect(bars.slice(0, 2).every((b) => b.getAttribute('data-brief') === 'true')).toBe(true)
    // The chip, the summary table, the row labels and the screen-reader table: 3, never the 4 PIDs.
    expect(within(p1).getByRole('button', { name: /^CC Error 3/ })).toBeInTheDocument()
    const summary = within(document.body).getByRole('table', { name: 'Alarm time per ETR 290 group' })
    expect(within(summary).getByRole('row', { name: /P1/ })).toHaveTextContent('3 alarms (1 sustained, 2 brief)')
    const texts = [...p1.querySelectorAll('[data-lane-label], [data-chip], [data-testid="p1-total"], [data-testid="timeline-caption"]')].map((e) => e.textContent)
    expect(texts.join(' ')).not.toMatch(/(^|[^\d])4($|[^\d])/)
    expect(within(p1).getByRole('img', { name: /3 alarms \(1 sustained, 2 brief\)/ })).toBeInTheDocument()
  })

  it('writes the PID inside the bar when it fits and names every PID in the tooltip', () => {
    mount(data([intervalFixture({ name: 'PTS Error', typeId: 933, pids: ['481'], vdcmId: 'a', entityLabel: 'xCoder 01', identity: 'pts', start: ago(40), end: ago(20) })]))
    const bar = rowBars('p2', 'PTS Error')[0] as SVGGElement
    expect(bar.querySelector('[data-pid-text]')).toHaveTextContent('PID 481')
    expect(bar.getAttribute('aria-label')).toMatch(/^PTS Error · PID 481, Alpha · xCoder 01/)
  })

  it('counts two PTS Discontinuity rows with one PID each as two alarms', () => {
    mount(
      data([
        intervalFixture({ name: 'PTS Discontinuity', typeId: 800, pids: ['256'], identity: 'a|256', start: ago(30), end: ago(29) }),
        intervalFixture({ name: 'PTS Discontinuity', typeId: 800, pids: ['257'], identity: 'a|257', start: ago(30), end: ago(29) }),
      ], [ptsApplicability('applies', [{ entityId: 'p', label: 'novax ABR', kind: 'processing_service', origin: 'processed', vdcmId: 'a', vdcmName: 'Alpha' }])]),
    )
    expect(rowOf('p2', 'PTS Discontinuity').querySelector('[data-lane-name]')).toHaveTextContent('PTS Discontinuity · 2')
    expect(within(group('p2')).getByTestId('p2-total')).toHaveTextContent('2 alarms (2 sustained)')
    expect(within(group('p2')).getByRole('button', { name: /^PTS Discontinuity 2/ })).toBeInTheDocument()
  })

  it('has a row per required alarm in baseline order, and says "none in range" for those that did not occur', () => {
    mount(data(pidAlarms()))
    const names = Array.from(group('p1').querySelectorAll('[data-lane-name]')).map((n) => n.textContent)
    expect(names).toEqual(['Sync Byte Error', 'CC Error · 1', 'PID Error · 2', 'PAT Error', 'PMT Error', 'TS Loss'])
    expect(rowOf('p1', 'Sync Byte Error').querySelector('[data-lane-detail]')).toHaveTextContent('none in range')
    expect(rowOf('p1', 'CC Error').querySelector('[data-lane-detail]')).toBeNull()
  })

  it('uses the colour of the alarm type for its chip, its marker and its bars, and the group colour for the header only', () => {
    mount(data(pidAlarms()))
    const p1 = group('p1')
    const chip = within(p1).getByRole('button', { name: /^PID Error 2/ })
    const colour = chip.style.borderColor
    expect(colour).toBe('var(--alarm-4)')
    const row = rowOf('p1', 'PID Error')
    expect(row.querySelector<SVGPathElement>('[data-swatch] path')?.style.fill).toBe(colour)
    const fills = rowBars('p1', 'PID Error').map((g) => (g.querySelector('rect') as SVGRectElement).style.fill)
    expect(new Set(fills)).toEqual(new Set([colour]))
    expect(p1.querySelector<HTMLElement>('h3 span[aria-hidden]')?.style.background).toBe('var(--etr-p1)')
  })

  it('keeps a marker on the row of a required alarm that did not occur', () => {
    mount(data([]))
    expect(rowOf('p1', 'Sync Byte Error').querySelector('[data-swatch]')).not.toBeNull()
  })

  it('leaves the row of an alarm out when its chip is switched off', async () => {
    mount(data(pidAlarms()))
    await userEvent.click(within(group('p1')).getByRole('button', { name: /^PID Error 2/ }))
    expect(Array.from(group('p1').querySelectorAll('[data-lane-name]')).map((n) => n.textContent)).not.toContain('PID Error · 2')
    expect(within(group('p1')).getByTestId('p1-total')).toHaveTextContent('1 alarm (1 sustained)')
  })

  it('merges sub-pixel alarms of a long range into a counted cluster and says so under the graph', () => {
    const week = { ...data(Array.from({ length: 10 }, (_, k) => intervalFixture({ name: 'CC Error', typeId: 3, alarmId: `m${String(k)}`, identity: 'one', suppressed: true, start: NOW - 3 * 86400 + k * 4, end: NOW - 3 * 86400 + k * 4 + 1 }))), window: { from: NOW - 7 * 86400, to: NOW } }
    mount(week)
    expect(rowBars('p1', 'CC Error')).toHaveLength(1)
    expect(rowBars('p1', 'CC Error')[0]).toHaveAttribute('data-cluster', '10')
    expect(within(group('p1')).getByTestId('p1-total')).toHaveTextContent('10 alarms (10 brief)')
    expect(within(group('p1')).getByTestId('timeline-caption')).toHaveTextContent('Marks within 3 px are grouped')
  })

  it('says nothing is shown when every chip is off, and has a table that gives the same facts as text', async () => {
    mount(data(labCcError(NOW)))
    const table = within(group('p1')).getByRole('table', { name: /P1 alarms: alarms of the chosen range/ })
    const row = within(table).getByRole('row', { name: /CC Error/ })
    expect(row).toHaveTextContent('3 alarms (1 sustained, 2 brief)')
    await userEvent.click(within(group('p1')).getByRole('button', { name: 'None' }))
    expect(within(group('p1')).getByText(/No P1 alarms in this range with this filter/)).toBeInTheDocument()
  })

  it('keeps the bars focusable, named for PIDs in their accessible names', () => {
    mount(data(pidAlarms()))
    expect(within(group('p1')).getByRole('button', { name: /^PID Error · PID 481, Alpha · Input A/ })).toBeInTheDocument()
  })
})

describe('the note on PTS Discontinuity', () => {
  const processed = { entityId: 'p', label: 'novax ABR', kind: 'processing_service', origin: 'processed', vdcmId: 'a', vdcmName: 'Alpha' } as const
  const passed = { entityId: 'o', label: 'novax direct', kind: 'output_service', origin: 'pass_through', vdcmId: 'a', vdcmName: 'Alpha' } as const
  const chip = () => within(group('p2')).getByRole('button', { name: /^PTS Discontinuity/ })

  it('marks the chip and prints the sentence under the graph for a pass-through service', () => {
    mount(data([], [ptsApplicability('none', [passed])]))
    const sentence = 'PTS Discontinuity applies to transcoded services only: this service is pass-through, so none is expected.'
    expect(chip()).toHaveAttribute('title', sentence)
    expect(chip()).toHaveTextContent('not expected on this service')
    const notes = within(group('p2')).getByRole('list', { name: 'P2 alarms that apply to part of the service only' })
    expect(notes).toHaveTextContent(sentence)
    expect(notes.querySelector('[data-applies="none"]')).not.toBeNull()
    // The other groups have no such note.
    expect(within(group('p1')).queryByRole('list', { name: /apply to part of the service/ })).not.toBeInTheDocument()
  })

  it('says it applies, and where, for a transcoded service, without warning on the chip', () => {
    mount(data([], [ptsApplicability('applies', [processed])]))
    expect(within(group('p2')).getByTestId('p2-notes')).toHaveTextContent('PTS Discontinuity applies to this service: it is transcoded in block novax ABR.')
    expect(chip()).not.toHaveAttribute('title')
    expect(chip().querySelector('[data-applicability]')).toBeNull()
  })

  it('names the transcoded and the pass-through blocks of a mixed service like novax', () => {
    mount(data([], [ptsApplicability('partial', [processed, passed])]))
    const note = within(group('p2')).getByTestId('p2-notes')
    expect(note).toHaveTextContent('block novax ABR')
    expect(note).toHaveTextContent('Pass-through output novax direct')
    expect(chip()).toHaveTextContent('only possible on the transcoded part')
    expect(chip().querySelector('[data-applicability="partial"]')).not.toBeNull()
  })

  it('shows a neutral note on a vDCM', () => {
    mount(data([], [ptsApplicability('unknown')], 'vdcm'))
    expect(within(group('p2')).getByTestId('p2-notes')).toHaveTextContent('every service of the device')
  })

  it('shows nothing when the server sends no applicability (an older server)', () => {
    mount(data([]))
    expect(within(group('p2')).queryByTestId('p2-notes')).not.toBeInTheDocument()
    expect(chip()).not.toHaveAttribute('title')
  })

  it('keeps the note when the chip is switched off, because the graph is still not proof', async () => {
    mount(data([], [ptsApplicability('none', [passed])]))
    await userEvent.click(chip())
    expect(within(group('p2')).getByTestId('p2-notes')).toBeInTheDocument()
  })
})
