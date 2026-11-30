import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import { MetricChart } from '@/features/metrics/MetricChart'
import { publishCursor, subscribeCursor } from '@/features/metrics/sharedCursor'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { lastPlot, resetMockPlots } from '@/test/mockUplot'
import { AlarmTimeline, barColour, describeBar, describeCluster, pidLabel } from './AlarmTimeline'
import { LANE_PAD_PX, ROW_PX, buildLanes, overlayLanes, toBar } from './model'

const WIN = { from: 1000, to: 2000 }
const NOW = 1900

afterEach(() => {
  vi.restoreAllMocks()
  resetMockPlots()
})

/** The plot area is 800 px wide and starts at x = 0. */
const mockLayout = () =>
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({ left: 0, top: 0, right: 800, bottom: 300, width: 800, height: 300, x: 0, y: 0, toJSON: () => ({}) })

const lanesOf = (...patches: Parameters<typeof intervalFixture>[0][]) => buildLanes(patches.map(intervalFixture))

const base = (patch: Partial<ComponentProps<typeof AlarmTimeline>> = {}): ComponentProps<typeof AlarmTimeline> => ({
  title: 'Alarm timeline',
  lanes: lanesOf({ alarmId: 'cc', name: 'CC Error', start: 1250, end: 1500 }),
  window: WIN,
  now: NOW,
  zone: 'utc',
  ...patch,
})
const show = (patch: Partial<ComponentProps<typeof AlarmTimeline>> = {}) => render(<AlarmTimeline {...base(patch)} />)
/** The lane labels on screen (the screen-reader table repeats them, so queries by text would find two). */
const labelEls = () => Array.from(document.querySelectorAll('[data-lane-label]'))
const labelsText = () => labelEls().map((el) => el.textContent)
const barOf = (id: string) => document.querySelector<SVGGElement>(`g[data-alarm-id="${id}"]`) as SVGGElement

describe('AlarmTimeline', () => {
  it('draws each interval as a bar at its place on the time axis', () => {
    show()
    const rect = barOf('cc').querySelector('rect')
    expect(Number(rect?.getAttribute('x'))).toBe(200) // (1250 - 1000) / 1000 of 800 px
    expect(Number(rect?.getAttribute('width'))).toBe(200)
    expect(labelsText()).toEqual(['CC ErrorAlpha · Input A'])
  })

  it('puts the source of every lane in its label: the vDCM and the block', () => {
    show({ lanes: lanesOf({ alarmId: 'a', vdcmId: 'a', start: 1100, end: 1200 }, { alarmId: 'b', vdcmId: 'b', entityLabel: 'Output B', start: 1100, end: 1200 }) })
    expect(labelsText().sort()).toEqual(['CC ErrorAlpha · Input A', 'CC ErrorBravo · Output B'])
  })

  it('draws an alarm that is still active up to now, ending in an arrow', () => {
    show({ lanes: lanesOf({ alarmId: 'open', start: 1600 }) }) // now is 1900 of a window to 2000
    const bar = barOf('open')
    expect(bar).toHaveAttribute('data-ongoing', 'true')
    expect(bar).not.toHaveAttribute('data-clipped-right')
    expect(bar.querySelector('polygon')).not.toBeNull()
    const rect = bar.querySelector('rect')
    const arrowTip = Number(rect?.getAttribute('x')) + Number(rect?.getAttribute('width')) + 6
    expect(arrowTip).toBe(720) // (1900 - 1000) / 1000 of 800 px
    expect(barOf('open').getAttribute('aria-label')).toContain('still active')
  })

  it('runs an open alarm to the right edge when now is beyond the window (a range in the past)', () => {
    show({ lanes: lanesOf({ alarmId: 'open', start: 1600 }), now: 5000 })
    expect(barOf('open')).toHaveAttribute('data-clipped-right', 'true')
    const rect = barOf('open').querySelector('rect')
    expect(Number(rect?.getAttribute('x')) + Number(rect?.getAttribute('width')) + 6).toBe(800)
  })

  it('has no arrow on a cleared alarm', () => {
    show()
    expect(barOf('cc').querySelector('polygon')).toBeNull()
    expect(barOf('cc')).not.toHaveAttribute('data-ongoing')
  })

  it('hatches a flapping alarm, makes a soaking one pale and dashed, and keeps the plain ones solid', () => {
    show({
      lanes: lanesOf(
        { alarmId: 'flap', identity: '1', state: 'flapping', flapCount: 5, start: 1100, end: 1300 },
        { alarmId: 'soak', identity: '2', state: 'soaking', start: 1100, end: 1300 },
        { alarmId: 'plain', identity: '3', start: 1100, end: 1300 },
      ),
    })
    const fill = (id: string) => (barOf(id).querySelector('rect') as SVGRectElement).style.fill
    expect(fill('flap')).toMatch(/^url\("?#.+"?\)$/)
    expect(fill('plain')).toBe('var(--sev-major)')
    expect(barOf('soak').querySelector('rect')).toHaveAttribute('opacity', '0.4')
    expect(barOf('plain').querySelector('rect')).toHaveAttribute('opacity', '1')
    expect(document.querySelectorAll('pattern').length).toBeGreaterThan(0)
  })

  it('colours bars by severity, or by ETR 290 group in the P1/P2/P3 graph', () => {
    const make = (severity: string, typeId?: number) => intervalFixture({ severity, ...(typeId !== undefined && { typeId }), start: 1, end: 2 })
    const crit = make('critical', 3)
    expect(barColour(crit, 'severity')).toBe('var(--sev-critical)')
    expect(barColour(crit, 'priority')).toBe('var(--etr-p1)')
    expect(barColour(make('minor', 929), 'priority')).toBe('var(--etr-p2)')
    expect(barColour(make('warning', 32), 'priority')).toBe('var(--etr-p3)')
    expect(barColour(make('info'), 'priority')).toBe('var(--text-secondary)')
    expect(barColour({ ...crit, severity: 'strange' }, 'severity')).toBe('var(--sev-info)')
  })

  it('clips a bar that began before the window and marks it', () => {
    show({ lanes: lanesOf({ alarmId: 'early', start: 500, end: 1100 }) })
    const rect = barOf('early').querySelector('rect')
    expect(Number(rect?.getAttribute('x'))).toBe(0)
    expect(Number(rect?.getAttribute('width'))).toBe(80)
    expect(barOf('early')).toHaveAttribute('data-clipped-left', 'true')
  })

  it('opens the alarm on click, Enter and Space, and bars are reachable by keyboard', async () => {
    const onOpenAlarm = vi.fn()
    show({ onOpenAlarm })
    const bar = screen.getByRole('button', { name: /CC Error, Alpha · Input A, Major, cleared/ })
    await userEvent.click(bar)
    expect(onOpenAlarm).toHaveBeenLastCalledWith('cc')
    bar.focus()
    await userEvent.keyboard('{Enter}')
    await userEvent.keyboard(' ')
    expect(onOpenAlarm).toHaveBeenCalledTimes(3)
  })

  it('describes a bar in words: what, where, how bad, when and for how long', () => {
    const text = describeBar(toBar(intervalFixture({ name: 'TS Loss', severity: 'critical', start: 1_000_000, end: 1_000_090 })), 'utc', NOW)
    expect(text).toBe('TS Loss, Alpha · Input A, Critical, cleared, from 1970-01-12 13:46:40 UTC until 1970-01-12 13:48:10 UTC (2 min)')
  })

  it('shows a tooltip on hover or focus with the source, the times and the flaps, and removes it again', () => {
    mockLayout()
    show({ lanes: lanesOf({ alarmId: 'f', name: 'PAT Error', state: 'flapping', flapCount: 7, vdcmId: 'b', entityLabel: 'Input B', start: 1100, end: 1400 }) })
    const bar = barOf('f')
    fireEvent.mouseEnter(bar, { clientX: 150, clientY: 40 })
    const tip = screen.getByTestId('timeline-tooltip')
    expect(tip).toHaveTextContent('PAT Error')
    expect(tip).toHaveTextContent('Bravo · Input B')
    expect(tip).toHaveTextContent('Major, flapping')
    expect(tip).toHaveTextContent('Flapped 7x')
    expect(tip).toHaveTextContent('Duration 5 min from first raise to last clear')
    fireEvent.mouseLeave(bar)
    expect(screen.queryByTestId('timeline-tooltip')).not.toBeInTheDocument()
    act(() => { bar.dispatchEvent(new FocusEvent('focusin', { bubbles: true })); bar.focus() })
    expect(screen.getByTestId('timeline-tooltip')).toBeInTheDocument()
  })

  it('says so when there is nothing to draw', () => {
    show({ lanes: [], empty: 'Nothing here.' })
    expect(screen.getByRole('status')).toHaveTextContent('Nothing here.')
  })

  it('has a text table of the lanes for screen readers', () => {
    show({ lanes: lanesOf({ alarmId: 'a', start: 1100, end: 1200 }, { alarmId: 'b', start: 1300 }) })
    const row = within(screen.getByRole('table')).getByRole('row', { name: /CC Error/ })
    expect(row).toHaveTextContent('Alpha · Input A')
    expect(row).toHaveTextContent('Major')
    expect(row).toHaveTextContent('2') // occurrences
    expect(row).toHaveTextContent('active')
  })

  it('draws only the lanes in view when there are hundreds, and more as the list scrolls', () => {
    const many = lanesOf(...Array.from({ length: 200 }, (_, i) => ({ alarmId: `x${String(i)}`, identity: `i${String(i)}`, name: `Alarm ${String(i).padStart(3, '0')}`, start: 1100, end: 1200 })))
    show({ lanes: many, maxHeight: 360 })
    const drawn = () => document.querySelectorAll('g[data-lane]').length
    expect(drawn()).toBeGreaterThan(5)
    expect(drawn()).toBeLessThan(40)
    expect(labelsText()[0]).toContain('Alarm 000')
    expect(labelsText().some((t) => t.includes('Alarm 150'))).toBe(false)
    fireEvent.scroll(screen.getByTestId('timeline-scroll'), { target: { scrollTop: 150 * (ROW_PX + 2 * LANE_PAD_PX) } })
    expect(labelsText().some((t) => t.includes('Alarm 150'))).toBe(true)
    expect(labelsText().some((t) => t.includes('Alarm 000'))).toBe(false)
    expect(screen.getByRole('img')).toHaveAccessibleName(/200 alarms \(200 sustained\) in 200 rows/)
  })

  it('puts a heading over each group of lanes', () => {
    show({
      lanes: lanesOf({ alarmId: 'a', name: 'CC Error', identity: '1', category: 'etr290_p1', start: 1100, end: 1200 }, { alarmId: 'b', name: 'Licence', identity: '2', category: 'licence', start: 1100, end: 1200 }),
      headings: 'category',
    })
    expect(screen.getByText('ETR 290 P1')).toBeInTheDocument()
    expect(screen.getByText('Licence', { selector: '.section-label' })).toBeInTheDocument()
  })

  it('dims the frame while a refetch is under way', () => {
    show({ stale: true })
    expect(document.querySelector('[aria-busy="true"]')).not.toBeNull()
  })
})

describe('AlarmTimeline zoom', () => {
  it('reports a drag as a window, and ignores a click that is not a drag', () => {
    mockLayout()
    const onZoom = vi.fn()
    show({ onZoom })
    const area = screen.getByRole('img').parentElement as HTMLElement
    fireEvent.mouseDown(area, { clientX: 200, button: 0 })
    fireEvent.mouseMove(area, { clientX: 400 })
    fireEvent.mouseUp(area, { clientX: 400 })
    expect(onZoom).toHaveBeenCalledWith(1250, 1500) // 200 px and 400 px of 800 over 1000 s
    onZoom.mockClear()
    fireEvent.mouseDown(area, { clientX: 200, button: 0 })
    fireEvent.mouseMove(area, { clientX: 203 })
    fireEvent.mouseUp(area, { clientX: 203 })
    expect(onZoom).not.toHaveBeenCalled()
  })

  it('also zooms when dragged right to left', () => {
    mockLayout()
    const onZoom = vi.fn()
    show({ onZoom })
    const area = screen.getByRole('img').parentElement as HTMLElement
    fireEvent.mouseDown(area, { clientX: 400, button: 0 })
    fireEvent.mouseMove(area, { clientX: 200 })
    fireEvent.mouseUp(area, { clientX: 200 })
    expect(onZoom).toHaveBeenCalledWith(1250, 1500)
  })

  it('does not zoom without a handler', () => {
    mockLayout()
    show()
    const area = screen.getByRole('img').parentElement as HTMLElement
    fireEvent.mouseDown(area, { clientX: 100, button: 0 })
    fireEvent.mouseUp(area, { clientX: 500 })
    expect(screen.queryByTestId('timeline-tooltip')).not.toBeInTheDocument()
  })
})

describe('AlarmTimeline shares the cursor with the metric charts', () => {
  it('publishes the time under the pointer to its group, and none when the pointer leaves', () => {
    mockLayout()
    const seen: (number | null)[] = []
    const off = subscribeCursor('page', (t, origin) => { if (origin === 'timeline') seen.push(t) })
    show({ syncKey: 'page' })
    const area = screen.getByRole('img').parentElement as HTMLElement
    fireEvent.mouseMove(area, { clientX: 400 })
    fireEvent.mouseLeave(area)
    off()
    expect(seen).toEqual([1500, null])
  })

  it('draws a cursor line where a chart of the group has its cursor, and removes it when the chart lets go', () => {
    show({ syncKey: 'page2' })
    expect(screen.queryByTestId('timeline-cursor')).not.toBeInTheDocument()
    act(() => { publishCursor('page2', 1500, 'chart') })
    const line = screen.getByTestId('timeline-cursor')
    expect(line.style.left).toBe('50%')
    expect(line).toHaveTextContent('1970-01-01 00:25:00 UTC')
    act(() => { publishCursor('page2', null, 'chart') })
    expect(screen.queryByTestId('timeline-cursor')).not.toBeInTheDocument()
    act(() => { publishCursor('page2', 99999, 'chart') }) // outside the window
    expect(screen.queryByTestId('timeline-cursor')).not.toBeInTheDocument()
    act(() => { publishCursor('elsewhere', 1500, 'chart') })
    expect(screen.queryByTestId('timeline-cursor')).not.toBeInTheDocument()
  })

  it('moves the crosshair of a metric chart on the same page and follows it back', () => {
    mockLayout()
    render(
      <>
        <MetricChart
          title="TS bitrate"
          unit="bit/s"
          series={[{ id: 'a', label: 'Input A', points: [[1000, 1], [1500, 2], [2000, 3]] }]}
          step={500}
          window={WIN}
          status="ready"
          zone="utc"
          syncKey="shared"
        />
        <AlarmTimeline {...base({ syncKey: 'shared' })} />
      </>,
    )
    const plot = lastPlot()
    const area = screen.getByRole('img', { name: /Alarm timeline/ }).parentElement as HTMLElement
    // Pointer over the timeline: the chart's crosshair goes to the same time, and uPlot is told not to echo it.
    fireEvent.mouseMove(area, { clientX: 400 })
    expect(plot.setCursorCalls.at(-1)).toMatchObject({ left: 500, pub: false })
    // Cursor over the chart (a different time): the timeline draws its line there.
    act(() => {
      plot.cursor.idx = 2
      plot.cursor.left = 1000
      plot.fire('setCursor')
    })
    expect(screen.getByTestId('timeline-cursor').style.left).toBe('100%')
    // Pointer leaves the timeline: the chart's crosshair goes away.
    fireEvent.mouseLeave(area)
    expect(plot.setCursorCalls.at(-1)).toMatchObject({ left: -10 })
  })
})

describe('AlarmTimeline: one alarm, one bar', () => {
  const fill = (id: string) => (barOf(id).querySelector('rect') as SVGRectElement).style.fill
  const pidText = (id: string) => barOf(id).querySelector('[data-pid-text]')?.textContent

  it('draws a brief (suppressed) alarm as a hollow tick at least three pixels wide, and a sustained one solid', () => {
    show({
      lanes: lanesOf(
        { alarmId: 'blip', identity: '1', suppressed: true, start: 1500, end: 1501 },
        { alarmId: 'solid', identity: '2', start: 1100, end: 1300 },
      ),
    })
    const rect = barOf('blip').querySelector('rect') as SVGRectElement
    expect(Number(rect.getAttribute('width'))).toBe(3)
    expect(rect.style.fill).toBe('var(--bg-surface)')
    expect(rect.style.stroke).toBe('var(--sev-major)')
    expect(barOf('blip')).toHaveAttribute('data-brief', 'true')
    expect(fill('solid')).toBe('var(--sev-major)')
    expect(barOf('solid')).not.toHaveAttribute('data-brief')
  })

  it('hatches an alarm that flapped, also after it cleared, and says so in words', () => {
    show({ lanes: lanesOf({ alarmId: 'flap', state: 'cleared', flapCount: 12, start: 1100, end: 1300 }) })
    expect(fill('flap')).toMatch(/^url\("?#.+"?\)$/)
    expect(barOf('flap')).toHaveAttribute('data-flapped', 'true')
    expect(barOf('flap').getAttribute('aria-label')).toContain('flapped 12x')
  })

  it('writes the PID inside a bar that is wide enough, and "PID 1000 +3" for several', () => {
    expect(pidLabel(undefined)).toBe('')
    expect(pidLabel([])).toBe('')
    expect(pidLabel(['481'])).toBe('PID 481')
    expect(pidLabel(['1000', '1001', '1002', '1003'])).toBe('PID 1000 +3')
    show({
      lanes: lanesOf(
        { alarmId: 'wide', identity: '1', pids: ['481'], start: 1100, end: 1500 },
        { alarmId: 'many', identity: '2', pids: ['1000', '1001', '1002', '1003'], start: 1100, end: 1500 },
        { alarmId: 'narrow', identity: '3', pids: ['481'], start: 1100, end: 1130 },
        { alarmId: 'none', identity: '4', start: 1100, end: 1500 },
      ),
    })
    expect(pidText('wide')).toBe('PID 481')
    expect(pidText('many')).toBe('PID 1000 +3')
    expect(pidText('narrow')).toBeUndefined() // 24 px is too narrow for the text; the tooltip has it
    expect(pidText('none')).toBeUndefined()
  })

  it('tells everything in the tooltip: type, PIDs, block and vDCM, raised, cleared, duration, brief and flapping', () => {
    mockLayout()
    show({
      lanes: lanesOf({ alarmId: 'x', name: 'CC Error', pids: ['1000', '1001', '1002', '1003'], state: 'flapping', flapCount: 12, suppressed: false, vdcmId: 'b', entityLabel: 'Input B', start: 1000, end: 1044 }),
    })
    fireEvent.mouseEnter(barOf('x'), { clientX: 10, clientY: 20 })
    const tip = screen.getByTestId('timeline-tooltip')
    expect(tip).toHaveTextContent('CC Error')
    expect(tip).toHaveTextContent('PIDs 1000, 1001, 1002, 1003')
    expect(tip).toHaveTextContent('Bravo · Input B')
    expect(tip).toHaveTextContent('Raised 1970-01-01 00:16:40 UTC')
    expect(tip).toHaveTextContent('Cleared 1970-01-01 00:17:24 UTC')
    expect(tip).toHaveTextContent('Duration 44 s from first raise to last clear')
    expect(tip).toHaveTextContent('Flapped 12x')
    fireEvent.mouseLeave(barOf('x'))
    show({ lanes: lanesOf({ alarmId: 'b', suppressed: true, pids: ['481'], start: 1500, end: 1501 }) })
    fireEvent.mouseEnter(barOf('b'), { clientX: 10, clientY: 20 })
    const brief = screen.getByTestId('timeline-tooltip')
    expect(brief).toHaveTextContent('PID 481')
    expect(brief).toHaveTextContent('Brief: cleared before it was confirmed')
    expect(brief).toHaveTextContent('Duration 1 s')
  })

  it('labels a row "type · N" with no "N alarms" text and no "x3"', () => {
    const l = overlayLanes('type:t3', 'CC Error', lanesOf({ alarmId: 'a', identity: '1', start: 1100, end: 1101 }, { alarmId: 'b', identity: '2', start: 1200, end: 1201 }, { alarmId: 'c', identity: '3', start: 1300, end: 1344 }))
    show({ lanes: [l] })
    const label = document.querySelector('[data-lane-label]') as HTMLElement
    expect(label.querySelector('[data-lane-name]')).toHaveTextContent('CC Error · 3')
    expect(label.querySelector('[data-lane-detail]')).toBeNull()
    expect(label.textContent).not.toMatch(/alarms|×|x3/)
  })

  it('shows an empty row as "none in range" with the alarm type marker', () => {
    const empty = { ...overlayLanes('type:t2', 'Sync Byte Error', []), detail: 'none in range', typeId: 2 }
    show({ lanes: [empty], colourBy: 'alarm' })
    const label = document.querySelector('[data-lane-label]') as HTMLElement
    expect(label.querySelector('[data-lane-detail]')).toHaveTextContent('none in range')
    expect(label.querySelector('[data-lane-count]')).toBeNull()
    expect(label.querySelector('[data-swatch]')).not.toBeNull()
  })

  it('says the same counts in its summary for screen readers as the graph shows', () => {
    const rows = lanesOf(
      { alarmId: 'a', suppressed: true, start: 1100, end: 1101 },
      { alarmId: 'b', suppressed: true, start: 1200, end: 1201 },
      { alarmId: 'c', flapCount: 12, start: 1300, end: 1344 },
    )
    show({ lanes: rows })
    expect(screen.getByRole('img')).toHaveAccessibleName(/3 alarms \(1 sustained, 2 brief\) in 1 row/)
    expect(within(screen.getByRole('table')).getByRole('row', { name: /CC Error/ })).toHaveTextContent('3 alarms (1 sustained, 2 brief)')
  })

  it('labels the only aggregation under the graph', () => {
    show({ onZoom: vi.fn() })
    expect(screen.getByTestId('timeline-caption')).toHaveTextContent('Marks within 3 px are grouped; drag to zoom')
    document.body.innerHTML = ''
    show()
    expect(screen.getByTestId('timeline-caption')).toHaveTextContent('Marks within 3 px are grouped')
    expect(screen.getByTestId('timeline-caption')).not.toHaveTextContent('drag')
  })
})

describe('AlarmTimeline clusters', () => {
  const WEEK = { from: 0, to: 7 * 86400 }
  const T = 300_000
  const blips = (n: number, gap = 4) =>
    lanesOf(...Array.from({ length: n }, (_, k) => ({ alarmId: `m${String(k)}`, identity: 'one', suppressed: true, start: T + k * gap, end: T + k * gap + 1 })))
  const cluster = () => document.querySelector<SVGGElement>('g[data-cluster]') as SVGGElement

  it('draws marks within 3 px as one cluster mark with the count, where 15 minutes would draw them apart', () => {
    show({ lanes: blips(14), window: WEEK, now: WEEK.to })
    expect(document.querySelectorAll('g[data-cluster]')).toHaveLength(1)
    expect(cluster().getAttribute('data-cluster')).toBe('14')
    expect(cluster().querySelector('[data-cluster-badge]')).toHaveTextContent('14')
    expect(document.querySelectorAll('g[data-alarm-id]')).toHaveLength(0)
    document.body.innerHTML = ''
    show({ lanes: blips(2, 4), window: { from: T, to: T + 900 }, now: T + 900 })
    expect(document.querySelectorAll('g[data-cluster]')).toHaveLength(0)
    expect(document.querySelectorAll('g[data-alarm-id]')).toHaveLength(2)
  })

  it('words a cluster in its tooltip and accessible name', () => {
    mockLayout()
    const text = describeCluster(blips(14, 2).flatMap((l) => l.bars), 'utc', T + 100)
    expect(text).toBe('14 alarms 11:20:00 to 11:20:27 UTC, longest 1 s')
    show({ lanes: blips(14), window: WEEK, now: WEEK.to, onZoom: vi.fn() })
    expect(cluster().getAttribute('aria-label')).toContain('14 alarms')
    expect(cluster().getAttribute('aria-label')).toContain('click to zoom')
    fireEvent.mouseEnter(cluster(), { clientX: 10, clientY: 20 })
    expect(screen.getByTestId('timeline-tooltip')).toHaveTextContent(/14 alarms .* to .*, longest 1 s/)
    expect(screen.getByTestId('timeline-tooltip')).toHaveTextContent('Click to zoom')
  })

  it('zooms to the span of a cluster on click and on Enter', async () => {
    const onZoom = vi.fn()
    show({ lanes: blips(14), window: WEEK, now: WEEK.to, onZoom })
    await userEvent.click(cluster())
    expect(onZoom).toHaveBeenCalledTimes(1)
    const [from, to] = onZoom.mock.calls[0] as [number, number]
    expect(from).toBeLessThan(T)
    expect(to).toBeGreaterThan(T + 13 * 4 + 1)
    expect(to - from).toBeGreaterThanOrEqual(60)
    expect(to - from).toBeLessThan(120)
    cluster().focus()
    await userEvent.keyboard('{Enter}')
    expect(onZoom).toHaveBeenCalledTimes(2)
  })

  it('is not a button when zooming is off', () => {
    show({ lanes: blips(3), window: WEEK, now: WEEK.to })
    expect(cluster()).toHaveAttribute('role', 'img')
    expect(cluster()).not.toHaveAttribute('tabindex')
  })
})
