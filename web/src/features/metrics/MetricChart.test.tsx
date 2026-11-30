import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import type { Annotation } from '@/api/metrics'
import { caller, connectionSeries, points, STEP, T0, XCODER_03, XCODER_04 } from '@/test/connectionFixtures'
import { MockUPlot, lastPlot, mockPlots, resetMockPlots, stubPath2D } from '@/test/mockUplot'
import { MetricChart, laneDotSize, TIP_ROWS } from './MetricChart'
import { publishCursor, subscribeCursor } from './sharedCursor'
import { toChartSeries } from './series'

afterEach(() => {
  resetMockPlots()
})

const WINDOW = { from: 600, to: 1200 }
const base: ComponentProps<typeof MetricChart> = {
  title: 'TS bitrate',
  unit: 'bit/s',
  series: [{ id: 'a', label: 'Input A', points: [[600, 4e6], [660, 5e6], [840, 8e6], [900, 9e6]] }],
  step: 60,
  window: WINDOW,
  status: 'ready',
  zone: 'utc',
}
const show = (props: Partial<ComponentProps<typeof MetricChart>> = {}) => render(<MetricChart {...base} {...props} />)

describe('MetricChart', () => {
  it('draws the series on a grid with gaps, never interpolating across them', () => {
    show()
    const plot = lastPlot()
    expect(plot.data[0]).toEqual([600, 660, 720, 780, 840, 900, 960, 1020, 1080, 1140, 1200])
    expect(plot.data[1]).toEqual([4e6, 5e6, null, null, 8e6, 9e6, null, null, null, null, null])
    const line = plot.opts.series[1]
    expect(line?.spanGaps).toBe(false)
    // A sample with no neighbour cannot be a line, so it is marked with a dot.
    expect(line?.points?.show).toBe(false)
    const filter = line?.points?.filter as (u: unknown, si: number) => number[]
    const sparse = { data: [[], [1, null, 3, null, null, 6]] }
    expect(filter(sparse, 1)).toEqual([0, 2, 5])
  })

  it('spans the x axis over the whole window: the unserved newest seconds are an empty tail, not an error', () => {
    show({ window: { from: 600, to: 1200 } })
    expect(lastPlot().xRange()).toEqual([600, 1200])
    expect(screen.queryByText('History unavailable')).not.toBeInTheDocument()
    expect(screen.getByRole('img', { name: /TS bitrate in Mb\/s/ })).toBeInTheDocument()
  })

  it('says "History unavailable" when the query failed, and builds no chart', () => {
    show({ status: 'error' })
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    expect(screen.getByText(/metrics store did not answer/)).toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0)
  })

  it('says "History unavailable" when the query returned nothing', () => {
    show({ series: [], status: 'ready' })
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    expect(screen.getByText(/no samples/)).toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0)
  })

  it('treats series of only nulls as nothing and shows the reason it was given', () => {
    show({ series: [{ id: 'a', label: 'A', points: [[600, null]] }], problem: 'input.ts_bitrate on Alpha: the metrics store did not answer' })
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    expect(screen.getByText(/input.ts_bitrate on Alpha/)).toBeInTheDocument()
  })

  it('shows a placeholder while loading', () => {
    show({ status: 'loading', series: [] })
    expect(screen.getByText('Loading TS bitrate…')).toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0)
  })

  it('labels the axis with the unit and scales the ticks to it', () => {
    show()
    expect(within(screen.getByRole('region', { name: 'TS bitrate' })).getAllByText('Mb/s').length).toBeGreaterThan(0)
    const yAxis = lastPlot().opts.axes?.[1]
    const values = yAxis?.values as (u: unknown, splits: number[]) => string[]
    expect(values(null, [0, 5e6, 10e6])).toEqual(['0', '5', '10'])
  })

  it('starts the axis at zero for non-negative data and follows the data when it can go below', () => {
    show()
    expect(lastPlot().yRange(4e6, 9e6)[0]).toBe(0)
    resetMockPlots()
    show({ title: 'Offset', unit: 's', series: [{ id: 'o', label: 'Offset', points: [[600, -0.002], [660, 0.001]] }] })
    expect(lastPlot().yRange(-0.002, 0.001)[0]).toBeLessThan(-0.002)
  })

  it('shows the newest value in the legend, and the value under the cursor on hover', () => {
    show()
    const toggle = screen.getByRole('button', { name: 'Input A' })
    expect(toggle).toHaveTextContent('9 Mb/s')
    const plot = lastPlot()
    plot.cursor.idx = 0
    plot.fire('setCursor')
    expect(toggle).toHaveTextContent('4 Mb/s')
    plot.cursor.idx = 2 // inside the gap
    plot.fire('setCursor')
    expect(toggle).toHaveTextContent('–')
  })

  it('toggles a series from the legend, by mouse and by keyboard', async () => {
    show({
      series: [
        { id: 'a', label: 'Input A', points: [[600, 1]] },
        { id: 'b', label: 'Input B', points: [[600, 2]] },
      ],
    })
    const a = screen.getByRole('button', { name: 'Input A' })
    expect(a).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(a)
    expect(a).toHaveAttribute('aria-pressed', 'false')
    expect(lastPlot().series[1]?.show).toBe(false)
    expect(lastPlot().series[2]?.show).toBe(true)
    expect(a).toHaveFocus() // a real button: focusable, keyboard operable
    await userEvent.keyboard('{Enter}')
    expect(a).toHaveAttribute('aria-pressed', 'true')
    expect(lastPlot().series[1]?.show).toBe(true)
  })

  it('does not rebuild the chart when only the data changes', () => {
    const { rerender } = show()
    const first = lastPlot()
    rerender(<MetricChart {...base} series={[{ id: 'a', label: 'Input A', points: [[600, 4e6], [660, 6e6]] }]} />)
    expect(mockPlots()).toHaveLength(1)
    expect(first.setDataCalls).toBe(1)
    expect(first.data[1]?.[1]).toBe(6e6)
    rerender(<MetricChart {...base} series={[{ id: 'a', label: 'Input A', points: [[600, 4e6]] }]} window={{ from: 660, to: 1260 }} />)
    expect(first.xRange()).toEqual([660, 1260])
  })

  it('does not rebuild the chart on a re-render with the same data, also for a unit with no ladder of its own (frames/s)', () => {
    // The ladder of a count unit is built fresh on every call; a new step object once rebuilt the chart on every render.
    const props = { ...base, title: 'Frames', unit: 'frames/s', series: [{ id: 'a', label: 'A', points: [[600, 25], [660, 30]] as [number, number][] }] }
    const { rerender } = render(<MetricChart {...props} />)
    rerender(<MetricChart {...props} stale />)
    rerender(<MetricChart {...props} />)
    expect(mockPlots()).toHaveLength(1)
  })

  it('rebuilds the chart when the lines change', () => {
    const { rerender } = show()
    rerender(<MetricChart {...base} series={[...base.series, { id: 'b', label: 'Input B', points: [[600, 1]] }]} />)
    expect(mockPlots().filter((p) => !p.destroyed)).toHaveLength(1)
    expect(mockPlots()[0]?.destroyed).toBe(true)
    expect(lastPlot().opts.series).toHaveLength(3)
  })

  it('shares one cursor between charts with the same key', () => {
    render(
      <>
        <MetricChart {...base} syncKey="page-1" />
        <MetricChart {...base} title="Other" syncKey="page-1" />
      </>,
    )
    const keys = mockPlots().map((p) => p.opts.cursor?.sync?.key)
    expect(keys).toEqual(['page-1', 'page-1'])
  })

  it('reports a drag-zoom as a window and clears the selection', () => {
    const onZoom = vi.fn()
    show({ onZoom })
    const plot = lastPlot()
    expect(plot.opts.cursor?.drag).toMatchObject({ x: true, y: false, setScale: false })
    plot.select = { left: 200, top: 0, width: 200, height: 100 }
    plot.fire('setSelect')
    expect(onZoom).toHaveBeenCalledWith(720, 840)
    expect(plot.select.width).toBe(0)
  })

  it('ignores a click that is not a drag, and turns zoom off without a handler', () => {
    const onZoom = vi.fn()
    show({ onZoom })
    lastPlot().select = { left: 200, top: 0, width: 3, height: 100 }
    lastPlot().fire('setSelect')
    expect(onZoom).not.toHaveBeenCalled()
    resetMockPlots()
    show({ title: 'No zoom', onZoom: undefined })
    expect(lastPlot().opts.cursor?.drag).toMatchObject({ x: false })
  })

  describe('incident marks', () => {
    const note = (from: string, to: string | null, severity: string, id: string): Annotation => ({ from, to, incidentId: id, severity, title: id, state: to ? 'cleared' : 'open' })
    /** Runs drawClear and records what each fillRect painted: [x, y, w, h, alpha, colour]. */
    const paint = () => {
      const plot = lastPlot()
      const painted: [number, number, number, number, number, string][] = []
      plot.ctx.fillRect.mockImplementation((x: number, y: number, w: number, h: number) => {
        painted.push([x, y, w, h, plot.ctx.globalAlpha, plot.ctx.fillStyle])
      })
      plot.fire('drawClear')
      return painted
    }

    it('marks incident periods with a strip on the top edge and a faint tint only for critical and major ones', () => {
      const closed = note('1970-01-01T00:12:00Z', '1970-01-01T00:14:00Z', 'major', 'i1')
      const open = note('1970-01-01T00:18:00Z', null, 'critical', 'i2')
      const minor = note('1970-01-01T00:15:00Z', '1970-01-01T00:16:00Z', 'minor', 'i3')
      const outside = note('1970-01-01T00:01:00Z', '1970-01-01T00:02:00Z', 'minor', 'i4')
      show({ annotations: [closed, open, minor, outside] })
      expect(screen.getByText('3 incident periods marked')).toBeInTheDocument()
      expect(screen.queryByText(/shaded/)).not.toBeInTheDocument()
      const painted = paint()
      // 12:00..14:00 on a 600..1200 window over 1000 px is x 200..400; 18:00.. is 800..1000.
      const tints = painted.filter((p) => p[3] === 100)
      const strips = painted.filter((p) => p[3] !== 100)
      expect(tints.map((p) => [p[0], p[2]])).toEqual([[200, 200], [800, 200]])
      for (const t of tints) expect(t[4]).toBeLessThanOrEqual(0.06)
      expect(strips.map((p) => [p[0], p[1], p[2], p[3], p[4]])).toEqual([
        [200, 0, 200, 6, 1],
        [500, 0, 100, 6, 1],
        [800, 0, 200, 6, 1],
      ])
    })

    it('draws one mark for a service that flaps, not a wash over the plot', () => {
      const flaps = Array.from({ length: 11 }, (_, i) => {
        const from = new Date((720 + i * 12) * 1000).toISOString()
        const to = new Date((720 + i * 12 + 8) * 1000).toISOString()
        return note(from, to, i % 2 ? 'critical' : 'minor', `f${String(i)}`)
      })
      show({ annotations: flaps })
      expect(screen.getByText('1 incident period marked')).toBeInTheDocument()
      const painted = paint()
      expect(painted).toHaveLength(2) // one tint, one strip
      const covered = painted.filter((p) => p[3] === 100).reduce((sum, p) => sum + p[2] * p[3], 0)
      expect(covered / (1000 * 100)).toBeLessThan(0.3)
      expect(painted.at(-1)?.[3]).toBe(6)
    })

    it('draws nothing when there are no incidents, and keeps a very short incident visible', () => {
      show()
      expect(paint()).toHaveLength(0)
      resetMockPlots()
      show({ title: 'Short', annotations: [note('1970-01-01T00:15:00Z', '1970-01-01T00:15:00Z', 'minor', 'blip')] })
      const painted = paint()
      expect(painted).toHaveLength(1)
      expect(painted[0]?.[2]).toBeGreaterThanOrEqual(2)
    })

    it('says so in the table caption for screen readers', () => {
      show({ annotations: [note('1970-01-01T00:12:00Z', '1970-01-01T00:14:00Z', 'major', 'i1')] })
      expect(screen.getByRole('table', { name: /1 incident period marked/ })).toBeInTheDocument()
    })
  })

  it('has a text summary of each series for screen readers', () => {
    show()
    const table = screen.getByRole('table', { name: /TS bitrate: summary/ })
    const row = within(table).getByRole('row', { name: /Input A/ })
    expect(row).toHaveTextContent('9 Mb/s')
    expect(row).toHaveTextContent('4 Mb/s')
    expect(row).toHaveTextContent('4')
  })

  it('starts with eight lines when there are more, marks the ninth and later as dashed and keeps them in the legend', () => {
    const many = Array.from({ length: 10 }, (_, i) => ({ id: `s${String(i)}`, label: `Line ${String(i).padStart(2, '0')}`, points: [[600, i + 1]] as [number, number][] }))
    show({ series: many })
    const plot = lastPlot()
    expect(plot.series.filter((s, i) => i > 0 && s.show)).toHaveLength(8)
    expect(plot.opts.series[9]?.dash).toEqual([6, 4])
    expect(plot.opts.series[1]?.dash).toBeUndefined()
    expect(screen.getAllByRole('button', { pressed: false })).toHaveLength(2)
  })

  it('dims the chart while a refetch keeps its frame', () => {
    show({ stale: true })
    expect(screen.getByRole('region', { name: 'TS bitrate' }).querySelector('.opacity-60')).not.toBeNull()
  })
})

it('uses the UTC time zone for the axis when asked', () => {
  render(<MetricChart {...base} zone="utc" />)
  const tz = lastPlot().opts.tzDate
  expect(tz?.(0)).toMatchObject({ tz: 'Etc/UTC' })
  expect(MockUPlot.instances).toHaveLength(1)
})

describe('MetricChart sources', () => {
  const alpha = { vdcmId: 'a', vdcmName: 'Alpha', entityLabel: 'Input A', entityKind: 'source' }
  const bravo = { vdcmId: 'b', vdcmName: 'Bravo', entityLabel: 'Output B', entityKind: 'output_ts' }
  const pts: [number, number][] = [[600, 4e6], [660, 5e6], [720, 6e6]]

  it('says which vDCM and block a single-source chart comes from, with the kind of block', () => {
    show({ series: [{ id: 'a', label: 'TS bitrate', points: pts, source: alpha }] })
    const line = screen.getByLabelText('Source')
    expect(line).toHaveTextContent('Source')
    expect(line).toHaveTextContent('Alpha · Input A')
    expect(line).toHaveTextContent('Input')
    expect(line).toHaveAttribute('data-source-line', 'single')
    expect(screen.queryByText('Mixed sources')).not.toBeInTheDocument()
    expect(mockPlots().at(-1)?.opts.series[1]?.dash).toBeUndefined() // one vDCM: no patterns
  })

  it('has no source line for lines the server did not attribute', () => {
    show()
    expect(screen.queryByLabelText('Source')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Sources')).not.toBeInTheDocument()
  })

  it('labels a chart that mixes sources, groups the legend by vDCM and gives each vDCM its own line pattern', () => {
    show({
      series: [
        { id: 'a1', label: 'Input A', points: pts, source: alpha },
        { id: 'b1', label: 'Output B', points: pts, source: bravo },
        { id: 'b2', label: 'Output C', points: pts, source: { ...bravo, entityLabel: 'Output C' } },
      ],
    })
    const sources = screen.getByLabelText('Sources')
    expect(sources).toHaveAttribute('data-source-line', 'mixed')
    expect(sources).toHaveTextContent('Mixed sources')
    expect(sources).toHaveTextContent('Alpha')
    expect(sources).toHaveTextContent('Bravo · Output B, Output C')
    // The legend has one group per vDCM, each with its own lines and the block as part of the entry.
    const groups = screen.getAllByRole('list', { name: /series$/ }).filter((l) => l.getAttribute('aria-label') !== 'TS bitrate series')
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual(['Alpha series', 'Bravo series'])
    expect(within(groups[1] as HTMLElement).getAllByRole('button')).toHaveLength(2)
    expect(within(groups[1] as HTMLElement).getByRole('button', { name: 'Output B' })).toHaveTextContent('· Output B')
    // Alpha is solid, Bravo's lines share a pattern that differs from solid.
    const plot = lastPlot()
    expect(plot.opts.series[1]?.dash).toBeUndefined()
    expect(plot.opts.series[2]?.dash).toEqual([2, 3])
    expect(plot.opts.series[3]?.dash).toEqual([2, 3])
  })

  it('keeps a vDCM`s pattern when the order of the series changes', () => {
    const a = { id: 'a1', label: 'A', points: pts, source: alpha }
    const b = { id: 'b1', label: 'B', points: pts, source: bravo }
    show({ series: [a, b] })
    const first = lastPlot().opts.series.map((s) => s.dash)
    resetMockPlots()
    show({ series: [b, a] })
    expect(lastPlot().opts.series[1]?.dash).toEqual(first[2]) // Bravo
    expect(lastPlot().opts.series[2]?.dash).toEqual(first[1]) // Alpha
  })

  it('names the source in the tooltip of a legend entry and in the screen-reader table', () => {
    show({ series: [{ id: 'a', label: 'Input A', points: pts, source: alpha }] })
    expect(screen.getByRole('button', { name: 'Input A' })).toHaveAttribute('title', 'Alpha · Input A: Input A')
    const row = within(screen.getByRole('table', { name: /TS bitrate: summary/ })).getByRole('row', { name: /Input A/ })
    expect(row).toHaveTextContent('Alpha · Input A')
  })

  it('shows a hover tooltip with the value and the source of every visible line, and hides it when the pointer leaves', () => {
    show({
      series: [
        { id: 'a', label: 'Input A', points: pts, source: alpha },
        { id: 'b', label: 'Output B', points: pts, source: bravo },
      ],
    })
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).not.toBeVisible()
    const plot = lastPlot()
    plot.cursor.idx = 1
    plot.cursor.left = 300
    plot.fire('setCursor')
    expect(tip).toBeVisible()
    expect(tip).toHaveTextContent('Input A: 5 Mb/s')
    expect(tip).toHaveTextContent('Alpha · Input A')
    expect(tip).toHaveTextContent('Output B: 5 Mb/s')
    expect(tip).toHaveTextContent('Bravo · Output B')
    plot.cursor.left = -10
    plot.cursor.idx = null
    plot.fire('setCursor')
    expect(tip).not.toBeVisible()
  })

  it('keeps hidden lines out of the tooltip', async () => {
    show({
      series: [
        { id: 'a', label: 'Input A', points: pts, source: alpha },
        { id: 'b', label: 'Output B', points: pts, source: bravo },
      ],
    })
    await userEvent.click(screen.getByRole('button', { name: 'Output B' }))
    const plot = lastPlot()
    plot.cursor.idx = 1
    plot.cursor.left = 300
    plot.fire('setCursor')
    expect(screen.getByTestId('chart-tooltip')).not.toHaveTextContent('Output B')
  })

  it('draws its own colour and stepped lines when asked (the P1/P2/P3 counts)', () => {
    show({ series: [{ id: 'p1', label: 'P1 active alarms', points: pts, colour: '#123456' }], stepped: true, integer: true, height: 120 })
    const plot = lastPlot()
    expect(plot.opts.series[1]?.stroke).toBe('#123456')
    expect(plot.opts.series[1]?.paths).toBeDefined()
    expect(plot.opts.height).toBe(120)
    expect((plot.opts.axes?.[1] as { incrs?: number[] }).incrs?.[0]).toBe(1)
  })
})

describe('MetricChart shared cursor with a non-uPlot graph', () => {
  it('publishes the time under its cursor to the group, and none when the pointer leaves', () => {
    const seen: (number | null)[] = []
    const off = subscribeCursor('grp', (t, origin) => { if (origin === 'chart') seen.push(t) })
    show({ syncKey: 'grp' })
    const plot = lastPlot()
    plot.cursor.idx = 2
    plot.cursor.left = 200
    plot.fire('setCursor')
    plot.cursor.idx = null
    plot.cursor.left = -10
    plot.fire('setCursor')
    off()
    expect(seen).toEqual([720, null])
  })

  it('moves its crosshair to the time another member of the group publishes, without echoing it to its uPlot group', () => {
    show({ syncKey: 'grp2' })
    const plot = lastPlot()
    act(() => { publishCursor('grp2', 900, 'timeline') })
    expect(plot.setCursorCalls.at(-1)).toMatchObject({ left: 500, fire: true, pub: false })
    act(() => { publishCursor('grp2', null, 'timeline') })
    expect(plot.setCursorCalls.at(-1)).toMatchObject({ left: -10, pub: false })
    act(() => { publishCursor('grp2', 5000, 'timeline') }) // outside the window
    expect(plot.setCursorCalls.at(-1)).toMatchObject({ left: -10 })
  })

  it('ignores the cursor of other charts (uPlot syncs those itself) and of other groups', () => {
    show({ syncKey: 'grp3' })
    const plot = lastPlot()
    act(() => { publishCursor('grp3', 900, 'chart') })
    act(() => { publishCursor('other', 900, 'timeline') })
    expect(plot.setCursorCalls).toHaveLength(0)
  })

  it('stops listening when it is removed', () => {
    const { unmount } = show({ syncKey: 'grp4' })
    const plot = lastPlot()
    unmount()
    publishCursor('grp4', 900, 'timeline')
    expect(plot.setCursorCalls).toHaveLength(0)
  })
})

describe('MetricChart in events mode', () => {
  const events: ComponentProps<typeof MetricChart> = {
    title: 'Continuity counter errors',
    unit: 'CC errors',
    mode: 'events',
    series: [
      { id: 'p256', label: 'PID 256', points: [[600, 0], [660, 3], [720, 0], [780, 1]] },
      { id: 'p32', label: 'PID 32', points: [[600, 0], [660, 0], [720, 2], [780, 0]] },
    ],
    step: 60,
    window: WINDOW,
    status: 'ready',
    zone: 'utc',
  }
  const showEvents = (props: Partial<ComponentProps<typeof MetricChart>> = {}) => render(<MetricChart {...events} {...props} />)

  it('draws points only, a dot for each step with events and none where the count is zero', () => {
    showEvents()
    const plot = lastPlot()
    const line = plot.opts.series[1]
    expect(line?.points?.show).toBe(true)
    expect(line?.points?.size).toBeGreaterThanOrEqual(8)
    expect((line?.paths as unknown as () => unknown)()).toBeNull() // no connecting line
    const filter = line?.points?.filter as (u: unknown, si: number) => number[]
    expect(filter({ data: [[], [0, 3, 0, 1, null]] }, 1)).toEqual([1, 3])
    expect(plot.opts.cursor?.points).toEqual({ show: false })
  })

  it('keeps the y axis on whole counts from zero', () => {
    showEvents()
    const plot = lastPlot()
    expect(plot.yRange(0, 3)[0]).toBe(0)
    expect(plot.yRange(1, 1)).toEqual([0, 2])
    expect(plot.yRange(0, 40)).toEqual([0, 45])
    expect(plot.yRange(Infinity, -Infinity)).toEqual([0, 2])
    const incrs = plot.opts.axes?.[1]?.incrs as number[]
    expect(incrs[0]).toBe(1)
  })

  it('says the step in the subtitle: errors per step, not per second', () => {
    showEvents({ step: 15 })
    expect(screen.getByText('CC errors per 15 s')).toBeInTheDocument()
    expect(screen.queryByText(/\/s/)).not.toBeInTheDocument()
  })

  it('lists the PIDs in the legend with a dot each and their total in the range', () => {
    showEvents()
    const list = screen.getByRole('list', { name: 'Continuity counter errors series' })
    const items = within(list).getAllByRole('button')
    expect(items.map((b) => b.getAttribute('aria-label'))).toEqual(['PID 256', 'PID 32'])
    expect(items[0]).toHaveTextContent('4 in range')
    expect(items[1]).toHaveTextContent('2 in range')
  })

  it('reads out "N CC errors, PID 256" at the cursor, and only for series that have events there', () => {
    showEvents()
    const plot = lastPlot()
    plot.setCursor({ left: 100, top: 10 }) // 660: PID 256 has 3, PID 32 none
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).not.toHaveAttribute('hidden')
    expect(tip).toHaveTextContent('3 CC errors, PID 256')
    expect(tip).not.toHaveTextContent('PID 32')
    plot.setCursor({ left: 200, top: 10 }) // 720: PID 32 has 2
    expect(tip).toHaveTextContent('2 CC errors, PID 32')
    plot.setCursor({ left: 300, top: 10 }) // 780: one error
    expect(tip).toHaveTextContent('1 CC error, PID 256')
    expect(tip).not.toHaveTextContent('1 CC errors')
    plot.setCursor({ left: 0, top: 10 }) // 600: nothing happened
    expect(tip).toHaveAttribute('hidden')
  })

  it('names no PID for a series that has none', () => {
    showEvents({ series: [{ id: 'all', label: 'Continuity counter errors', points: [[660, 2]] }] })
    lastPlot().setCursor({ left: 100, top: 10 })
    expect(screen.getByTestId('chart-tooltip')).toHaveTextContent(/^.*2 CC errors$/)
  })

  it('has a table for screen readers with the totals, the busiest step and the latest event', () => {
    showEvents()
    const table = screen.getByRole('table', { name: /Continuity counter errors: summary/ })
    expect(within(table).getByRole('columnheader', { name: 'CC errors in range' })).toBeInTheDocument()
    const row = within(table).getByRole('row', { name: /PID 256/ })
    expect(row).toHaveTextContent('4')
    expect(row).toHaveTextContent('1970-01-01')
    expect(screen.getByRole('img', { name: /dot chart/ })).toBeInTheDocument()
  })

  it('says there were no errors, honestly, when the store has samples but the counter never moved', () => {
    showEvents({ series: [{ id: 'q', label: 'Continuity counter errors', points: [[600, 0], [660, 0]] }] })
    expect(screen.getByText('No CC errors in this range')).toBeInTheDocument()
    expect(screen.queryByText('History unavailable')).not.toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0)
  })

  it('still says "History unavailable" when the store has no samples at all', () => {
    showEvents({ series: [] })
    expect(screen.getByText('History unavailable')).toBeInTheDocument()
    expect(screen.queryByText(/No CC errors/)).not.toBeInTheDocument()
  })

  it('builds the chart again when the mode changes', () => {
    const { rerender } = showEvents()
    expect(mockPlots()).toHaveLength(1)
    rerender(<MetricChart {...events} mode="line" unit="bit/s" />)
    expect(lastPlot().opts.series[1]?.points?.show).toBe(false)
  })
})

describe('lines styled by the caller (the overview)', () => {
  const hop0 = { key: 'stage:0', label: 'Source-01', order: 0 }
  const hop1 = { key: 'stage:1', label: 'xCoder-03 / xCoder-04', order: 1 }
  const pts: [number, number][] = [[600, 4e6], [660, 5e6], [720, 6e6]]
  const styled = [
    { id: 'a', label: 'In: Source', points: pts, colour: '#328afb', hop: hop0, shape: 'circle' as const, style: { width: 3.5, mix: 0 } },
    { id: 'b', label: 'Out: Source', points: pts, colour: '#328afb', hop: hop0, shape: 'square' as const, style: { width: 3.5, mix: 0.3 } },
    { id: 'c', label: 'Out: Backup', points: pts, colour: '#d46a85', hop: hop1, shape: 'diamond' as const, standby: true, style: { width: 1.5, dash: [6, 4], opacity: 0.85 } },
  ]

  it('takes dash, width, opacity and a lightness step from the line, and leaves a line without a style on the old scheme', () => {
    show({ series: styled })
    const [a, b, c] = lastPlot().opts.series.slice(1)
    expect(a?.stroke).toBe('#328afb')
    expect(a?.width).toBe(3.5)
    expect(a?.dash).toBeUndefined()
    expect(b?.stroke).toBe('#70adfc') // 30 % towards white
    expect(c?.dash).toEqual([6, 4])
    expect(c?.width).toBe(1.5)
    expect(c?.alpha).toBe(0.85)
    resetMockPlots()
    // Two vDCMs without styles keep the per-vDCM patterns of a single-block chart.
    show({
      series: [
        { id: 'x', label: 'X', points: pts, source: { vdcmId: 'a', vdcmName: 'Alpha' } },
        { id: 'y', label: 'Y', points: pts, source: { vdcmId: 'b', vdcmName: 'Bravo' } },
      ],
    })
    expect(lastPlot().opts.series[1]?.dash).toBeUndefined()
    expect(lastPlot().opts.series[2]?.dash).toEqual([2, 3])
    expect(lastPlot().opts.series[2]?.width).toBe(2)
  })

  it('groups the legend by hop, with a button for each hop that shows or hides all of its lines', async () => {
    show({ series: styled })
    const hops = screen.getAllByRole('button', { name: /^Hop / })
    expect(hops.map((h) => h.getAttribute('aria-label'))).toEqual(['Hop Source-01', 'Hop xCoder-03 / xCoder-04'])
    expect(hops.every((h) => h.getAttribute('aria-pressed') === 'true')).toBe(true)
    expect(within(screen.getByRole('list', { name: 'Source-01 series' })).getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['In: Source', 'Out: Source'])
    await userEvent.click(hops[0] as HTMLElement)
    expect(lastPlot().series.map((x) => x.show)).toEqual([true, false, false, true])
    expect(hops[0]).toHaveAttribute('aria-pressed', 'false')
    // One line back on is enough for the hop to count as shown; the next press hides what is left.
    await userEvent.click(screen.getByRole('button', { name: 'In: Source' }))
    expect(hops[0]).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(hops[0] as HTMLElement)
    expect(lastPlot().series.map((x) => x.show)).toEqual([true, false, false, true])
  })

  it('puts a swatch with dash and shape on every legend entry, and says "standby" in words', () => {
    show({ series: styled })
    const swatches = Array.from(document.querySelectorAll('svg[data-dash]'))
    expect(swatches.map((el) => el.getAttribute('data-dash'))).toEqual(['solid', 'solid', '6 4'])
    expect(swatches.map((el) => el.getAttribute('data-swatch'))).toEqual(['circle', 'square', 'diamond'])
    expect(screen.getByRole('button', { name: 'Out: Backup' })).toHaveTextContent('standby')
  })

  it('adds a Hop column to the table for screen readers, in path order', () => {
    show({ series: styled })
    const table = screen.getByRole('table', { name: /TS bitrate: summary/ })
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Hop', 'Series', 'Source', 'Latest', 'Minimum', 'Maximum', 'Samples'])
    expect(within(table).getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('cell')[0]?.textContent)).toEqual(['Source-01', 'Source-01', 'xCoder-03 / xCoder-04'])
  })

  it('does not say "Mixed sources" for hop-grouped lines: the legend groups say it', () => {
    show({ series: styled.map((s, i) => ({ ...s, source: { vdcmId: `v${String(i)}`, vdcmName: `V${String(i)}` } })) })
    expect(screen.queryByText('Mixed sources')).not.toBeInTheDocument()
  })

  it('groups the tooltip by hop in path order and counts what does not fit as "+N more"', async () => {
    const many = Array.from({ length: TIP_ROWS + 4 }, (_, i) => ({
      id: `l${String(i)}`,
      label: `Line ${String(i)}`,
      points: pts,
      colour: '#328afb',
      hop: i < 10 ? hop0 : hop1,
      style: { width: 2, mix: 0 },
    }))
    show({ series: many })
    // Only eight lines start visible, all in the first hop: a hop with none shown shows all on one press, and a hop
    // with some shown hides all, so two presses bring all of its lines.
    const [first, second] = screen.getAllByRole('button', { name: /^Hop / }) as [HTMLElement, HTMLElement]
    await userEvent.click(first)
    await userEvent.click(first)
    await userEvent.click(second)
    expect(lastPlot().series.slice(1).every((x) => x.show)).toBe(true)
    const p = lastPlot()
    p.cursor.idx = 1
    p.cursor.left = 200
    p.fire('setCursor')
    const tip = screen.getByTestId('chart-tooltip')
    const text = tip.textContent
    expect(text).toContain('Source-01')
    expect(text.indexOf('xCoder-03 / xCoder-04')).toBeGreaterThan(text.indexOf('Source-01'))
    expect(text.indexOf('Line 0')).toBeLessThan(text.indexOf('Line 10')) // path order
    expect(tip).toHaveTextContent('+4 more')
    expect(tip).not.toHaveTextContent('Line 19')
    expect(tip).toHaveTextContent(`Line ${String(TIP_ROWS - 1)}`)
  })

  it('draws a marker in the line\'s shape on a few of its samples', () => {
    const paths = stubPath2D()
    show({ series: styled.slice(0, 1) })
    lastPlot().fire('draw')
    expect(paths.length).toBeGreaterThan(0)
    expect(paths.length).toBeLessThanOrEqual(5)
    vi.unstubAllGlobals()
  })
})

describe('event lanes: several sources, a lane and a dot shape each', () => {
  const win = { from: 600, to: 1200 }
  const lanes: ComponentProps<typeof MetricChart> = {
    title: 'Continuity counter errors',
    unit: 'CC errors',
    mode: 'lanes',
    series: [
      { id: 'a', label: 'In: SRT', points: [[660, 3], [720, 0], [780, 10]], shape: 'circle', colour: '#328afb', style: { mix: 0 }, hop: { key: 'h0', label: 'Source-01', order: 0 }, notes: new Map([[660, 'PID 481']]) },
      { id: 'b', label: 'In: UDP', points: [[660, 1]], shape: 'square', colour: '#d46a85', style: { mix: 0 }, hop: { key: 'h1', label: 'xCoder', order: 1 } },
    ],
    step: 60,
    window: win,
    status: 'ready',
    zone: 'utc',
  }

  it('sizes a dot by its count, within its lane', () => {
    expect(laneDotSize(1, 80)).toBeLessThan(laneDotSize(4, 80))
    expect(laneDotSize(4, 80)).toBeLessThan(laneDotSize(25, 80))
    expect(laneDotSize(10_000, 80)).toBeLessThanOrEqual(26)
    expect(laneDotSize(25, 12)).toBeLessThanOrEqual(12) // a thin lane keeps its dots inside
    expect(laneDotSize(0, 80)).toBe(laneDotSize(1, 80))
  })

  it('keeps the y scale fixed (a dot sits in its lane, not at its count) and hides the y axis labels', () => {
    render(<MetricChart {...lanes} />)
    const plot = lastPlot()
    expect(plot.yRange(0, 99)).toEqual([0, 1])
    const axis = plot.opts.axes?.[1] as { values: () => string[]; splits: () => number[] }
    expect(axis.values()).toEqual([])
    expect(axis.splits()).toEqual([])
    expect(plot.opts.series[1]?.paths?.(plot as never, 1, 0, 0)).toBeNull()
    expect(screen.getByText(/One lane for each source/)).toBeInTheDocument()
    expect(screen.getByRole('img', { name: /one lane for each source/ })).toBeInTheDocument()
  })

  it('draws one lane per visible source with a dot in its shape, the bigger the count the bigger the dot', () => {
    const shapes = stubPath2D()
    render(<MetricChart {...lanes} />)
    const plot = lastPlot()
    plot.fire('draw')
    // Lane separators: one line between two lanes. Dots: 2 steps with events in the first lane, 1 in the second.
    expect(plot.ctx.moveTo).toHaveBeenCalledTimes(1)
    expect(plot.ctx.fill).toHaveBeenCalledTimes(3)
    expect(new Set(shapes).size).toBe(3) // circle 3, circle 10 and square 1: three different paths
    expect(plot.ctx.translate.mock.calls.map((c) => c[1] as number)).toEqual([25, 25, 75]) // lane centres on a 100 px plot
    vi.unstubAllGlobals()
  })

  it('shows the PID that had most errors in the tooltip and legend totals as counts', () => {
    render(<MetricChart {...lanes} />)
    expect(screen.getByRole('button', { name: 'In: SRT' })).toHaveTextContent('13 in range')
    const plot = lastPlot()
    plot.cursor.idx = 1
    plot.cursor.left = 100
    plot.fire('setCursor')
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).toHaveTextContent('3 CC errors, In: SRT')
    expect(tip).toHaveTextContent('Most on PID 481')
    expect(tip).toHaveTextContent('1 CC error, In: UDP')
    expect(screen.getByRole('button', { name: 'In: SRT' })).toHaveTextContent('3') // the count of the step under the cursor
  })

  it('moves the remaining lanes up when a source is hidden from the legend', async () => {
    stubPath2D()
    render(<MetricChart {...lanes} />)
    await userEvent.click(screen.getByRole('button', { name: 'In: SRT' }))
    const plot = lastPlot()
    plot.ctx.translate.mockClear()
    plot.fire('draw')
    expect(plot.ctx.translate.mock.calls.map((c) => c[1] as number)).toEqual([50])
    vi.unstubAllGlobals()
  })
})

describe('pointing out lines (a click on the signal-chain strip)', () => {
  const hop0 = { key: 'stage:0', label: 'Source-01', order: 0 }
  const pts: [number, number][] = [[600, 4e6], [660, 5e6], [720, 6e6]]
  const lines = [
    { id: 'ov|x|a', label: 'In: Source', points: pts, colour: '#328afb', hop: hop0, shape: 'circle' as const, style: { width: 3 } },
    { id: 'ov|x|b', label: 'Out: Source', points: pts, colour: '#328afb', hop: hop0, shape: 'square' as const, style: { width: 2 } },
  ]
  const widths = () => (lastPlot().series as unknown as { width?: number }[]).slice(1).map((s) => s.width)

  it('draws the named lines wider, outlines their legend entries and the chart, and puts everything back when asked to', () => {
    const { rerender } = show({ series: lines })
    expect(screen.getByRole('region', { name: 'TS bitrate' })).not.toHaveAttribute('data-emphasis')
    rerender(<MetricChart {...base} series={lines} emphasis={{ token: 1, ids: ['ov|x|b'] }} />)
    expect(widths()).toEqual([3, 4.5]) // the other line keeps its own width; ids contain "|" and still match
    expect(screen.getByRole('button', { name: 'Out: Source' })).toHaveAttribute('data-emphasis', 'on')
    expect(screen.getByRole('button', { name: 'In: Source' })).not.toHaveAttribute('data-emphasis')
    expect(screen.getByRole('region', { name: 'TS bitrate' })).toHaveAttribute('data-emphasis', 'on')
    rerender(<MetricChart {...base} series={lines} />)
    expect(widths()).toEqual([3, 2])
    expect(screen.getByRole('region', { name: 'TS bitrate' })).not.toHaveAttribute('data-emphasis')
  })

  it('does not outline a chart none of whose lines are named', () => {
    show({ series: lines, emphasis: { token: 2, ids: ['elsewhere'] } })
    expect(screen.getByRole('region', { name: 'TS bitrate' })).not.toHaveAttribute('data-emphasis')
  })
})

describe('MetricChart, the Grafana "Transmission Errors" view', () => {
  const lost = (id: string, label: string, values: (number | null)[], extra: Record<string, unknown> = {}) => ({
    id,
    label,
    points: values.map((v, i) => [600 + i * 60, v] as [number, number | null]),
    ...extra,
  })
  const errors: ComponentProps<typeof MetricChart> = {
    title: 'Transmission Errors',
    unit: 'packets',
    view: 'events',
    series: [lost('lost', 'Lost', [0, 0, 3, 0, 0, 1, 0]), lost('belated', 'Belated', [0, 0, 0, 0, 2, 0, 0], { shape: 'square' })],
    step: 60,
    window: { from: 600, to: 960 },
    status: 'ready',
    zone: 'utc',
  }
  const showErrors = (props: Partial<ComponentProps<typeof MetricChart>> = {}) => render(<MetricChart {...errors} {...props} />)

  it('draws counters as dots at the steps that had events, from zero, in whole packets', () => {
    showErrors()
    const plot = lastPlot()
    const lostSeries = plot.opts.series[1]
    expect((lostSeries?.paths as unknown as () => unknown)()).toBeNull() // no smeared line between the dots
    const filter = lostSeries?.points?.filter as (u: unknown, si: number) => number[]
    expect(filter({ data: [[], [0, 0, 3, 0, 0, 1, 0]] }, 1)).toEqual([2, 5]) // not the empty steps: no 0.01 floor
    expect(plot.yRange(0, 3)[0]).toBe(0)
    expect((plot.opts.axes?.[1]?.incrs as number[])[0]).toBe(1)
  })

  it('counts packets per step in the subtitle and the tooltip, never packets per second', () => {
    showErrors()
    expect(screen.getByText('packets per 1 min')).toBeInTheDocument()
    lastPlot().setCursor({ left: 333, top: 10 }) // 600 + 0.333 * 360 = 720: 3 lost
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).toHaveTextContent('3 packets, Lost')
    expect(tip).not.toHaveTextContent('/s')
  })

  it('treats a catalogue unit that still says packets/s as packets in a step once the view is events', () => {
    showErrors({ unit: 'packets/s' })
    expect(screen.getByText('packets per 1 min')).toBeInTheDocument()
    expect(screen.queryByText(/packets\/s/)).not.toBeInTheDocument()
    expect(screen.getByRole('table', { name: /Transmission Errors: summary/ })).toHaveTextContent('packets in range')
  })

  it('draws a line with its own marker shape through the draw hook, at the height of its count, and leaves circles to uPlot', () => {
    const shapes = stubPath2D()
    showErrors()
    const plot = lastPlot()
    expect(plot.opts.series[1]?.points?.show).toBe(true) // Lost: a circle, drawn by uPlot
    expect(plot.opts.series[2]?.points?.show).toBe(false) // Belated: a square, drawn by the hook
    plot.fire('draw')
    expect(shapes).toHaveLength(1) // the one Belated step
    vi.unstubAllGlobals()
  })

  it('draws the gauge loss rate as a line that starts at zero', () => {
    showErrors({
      title: 'Packets Lost / s',
      unit: 'packets/s',
      view: 'line',
      yMin: 0,
      series: [lost('rate', 'Lost rate', [0.5, 1.5, 0.25, 2, 0.5])],
    })
    const plot = lastPlot()
    const rate = plot.opts.series[1]
    expect(rate?.stroke).toBeDefined()
    expect(rate?.points?.show).toBe(false)
    expect(plot.yRange(0.25, 2)[0]).toBe(0)
    expect(screen.getByText('packets/s')).toBeInTheDocument()
  })

  it('keeps a fixed lower end of the axis, but follows data that goes below it', () => {
    show({ title: 'Drift', unit: 'ppm', yMin: -50, series: [{ id: 'd', label: 'Drift', points: [[600, -10], [660, 20]] }] })
    expect(lastPlot().yRange(-10, 20)[0]).toBe(-50)
    expect(lastPlot().yRange(-80, 20)[0]).toBe(-80)
    expect(lastPlot().yRange(-10, 20)[1]).toBeCloseTo(20 + 70 * 0.08)
  })

  it('keeps the shared cursor and the incident marks in the events view', () => {
    const note: Annotation = { from: '1970-01-01T00:12:00Z', to: '1970-01-01T00:14:00Z', incidentId: 'i1', severity: 'major', title: 'i1', state: 'cleared' }
    showErrors({ syncKey: 'errors-1', annotations: [note] })
    expect(lastPlot().opts.cursor?.sync?.key).toBe('errors-1')
    expect(screen.getByText('1 incident period marked')).toBeInTheDocument()
    publishCursor('errors-1', 720, 'timeline')
    expect(lastPlot().setCursorCalls.at(-1)).toMatchObject({ fire: true, pub: false })
  })
})

describe('MetricChart, context line', () => {
  const ctx = { protocol: 'srt', direction: 'in' as const, device: 'xCoder-03', block: 'Input', port: ':25005', peer: 'caller 192.0.2.16:34001' }

  it('shows the context under the title and replaces the plain source line', () => {
    show({ context: ctx, series: [{ id: 'a', label: 'RTT', points: [[600, 24]], source: { vdcmId: 'v', vdcmName: 'xCoder-03', entityLabel: 'Input' } }] })
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001')
    expect(screen.queryByLabelText('Source')).not.toBeInTheDocument()
  })

  it('puts it in the tooltip, above the values', () => {
    show({ context: ctx })
    lastPlot().setCursor({ left: 100, top: 10 })
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip.querySelector('[data-tip-context]')).toHaveTextContent('[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001')
  })

  it('derives it for connection lines when the caller gives none', () => {
    show({
      series: toChartSeries(
        [
          connectionSeries({ metric: 'srt.rtt', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, () => 20) }),
          connectionSeries({ metric: 'srt.rtt', entity: XCODER_04, labels: caller('192.0.2.17'), points: points(5, () => 30) }),
        ],
        'Round-trip time',
      ),
    })
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [IN] · 2 connections · 2 devices')
    expect(screen.queryByLabelText('Sources')).not.toBeInTheDocument()
  })

  it('keeps the plain source line for lines that are not connections, and adds no context to the tooltip', () => {
    show({ series: [{ id: 'a', label: 'TS bitrate', points: [[600, 4e6], [660, 5e6]], source: { vdcmId: 'v', vdcmName: 'Alpha', entityLabel: 'Input A' }, metric: 'input.ts_bitrate' }] })
    expect(screen.queryByRole('group', { name: 'Chart context' })).not.toBeInTheDocument()
    expect(screen.getByLabelText('Source')).toHaveTextContent('Alpha · Input A')
    lastPlot().setCursor({ left: 100, top: 10 })
    expect(screen.getByTestId('chart-tooltip').querySelector('[data-tip-context]')).toBeEmptyDOMElement()
  })

  it('cuts a long context in the tooltip in the middle', () => {
    show({ context: { ...ctx, device: 'a-very-long-device-name', peer: 'caller 192.0.2.16:34001 latency=120 passphrase=on mode=listener' } })
    lastPlot().setCursor({ left: 100, top: 10 })
    const text = screen.getByTestId('chart-tooltip').querySelector('[data-tip-context]')?.textContent ?? ''
    expect(text.length).toBeLessThanOrEqual(64)
    expect(text).toContain('…')
  })
})

describe('MetricChart, CSV export', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('offers a download link that names the chart, and writes the context in the first rows of the file', async () => {
    const blobs: Blob[] = []
    URL.createObjectURL = vi.fn((b: Blob) => {
      blobs.push(b)
      return 'blob:csv'
    })
    URL.revokeObjectURL = vi.fn()
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    show({ title: 'SRT packets lost', context: { protocol: 'srt', direction: 'in', device: 'xCoder-03', block: 'Input', peer: 'caller 192.0.2.16:34001' } })
    const link = screen.getByRole('link', { name: 'Download SRT packets lost as CSV' })
    expect(link).toHaveAttribute('download', 'srt-packets-lost.csv')
    await userEvent.click(link)
    expect(blobs).toHaveLength(1)
    const text = await blobs[0]?.text()
    expect(text).toContain('Chart,SRT packets lost')
    expect(text).toContain('Context,[SRT] [IN] xCoder-03 › Input · caller 192.0.2.16:34001')
    expect(text).toContain('Unit,Mb/s')
    expect(text).toContain('Time (UTC),Input A')
    click.mockRestore()
  })

  it('is not a button, so the row of buttons stays the legend', () => {
    show()
    expect(screen.getAllByRole('button')).toHaveLength(1)
  })
})

describe('MetricChart, legend and focus', () => {
  const two = [
    { id: 'a', label: 'xCoder-03 › Input · ← 192.0.2.16', points: [[600, 1], [660, 2]] as [number, number][] },
    { id: 'b', label: 'xCoder-03 › Input · ← 192.0.2.17', points: [[600, 3], [660, 4]] as [number, number][] },
  ]

  it('calls onFocusSeries from a legend entry instead of hiding the line, and Shift-click still hides it', async () => {
    const onFocusSeries = vi.fn()
    show({ series: two, onFocusSeries, focusedId: 'b' })
    const a = screen.getByRole('button', { name: two[0]?.label })
    expect(a).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByRole('button', { name: two[1]?.label })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(a)
    expect(onFocusSeries).toHaveBeenCalledWith('a')
    expect(lastPlot().series[1]?.show).toBe(true)
    fireEvent.click(a, { shiftKey: true })
    expect(lastPlot().series[1]?.show).toBe(false)
    expect(onFocusSeries).toHaveBeenCalledTimes(1)
  })

  it('dims the other lines while a legend entry is hovered or focused, and lets go again', async () => {
    show({ series: two })
    const plot = lastPlot()
    const a = screen.getByRole('button', { name: two[0]?.label })
    await userEvent.hover(a)
    expect(plot.setSeriesCalls.at(-1)).toEqual({ i: 1, o: { focus: true } })
    expect(screen.getByRole('button', { name: two[1]?.label }).className).toContain('opacity-60')
    await userEvent.unhover(a)
    expect(plot.setSeriesCalls.at(-1)).toEqual({ i: null, o: { focus: true } })
    expect(screen.getByRole('button', { name: two[1]?.label }).className).not.toContain('opacity-60')
    expect(plot.opts.focus).toEqual({ alpha: 0.35 }) // the plot fades the others near the cursor too
    expect(plot.opts.cursor?.focus).toEqual({ prox: 24 })
  })

  it('does not fade lines in an events chart (dots have no lines to fade)', () => {
    show({ view: 'events', unit: 'packets', series: two })
    expect(lastPlot().opts.focus).toBeUndefined()
  })
})

describe('MetricChart, names at the end of the lines', () => {
  const wide = () => Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 800 })
  const narrow = () => Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 375 })
  beforeEach(() => {
    stubPath2D() // the draw hook paints nothing without Path2D
  })
  afterEach(() => {
    wide()
    vi.unstubAllGlobals()
  })
  const lines = toChartSeries(
    [
      connectionSeries({ metric: 'srt.rtt', entity: XCODER_03, labels: caller('192.0.2.16'), points: points(5, (i) => 20 + i) }),
      connectionSeries({ metric: 'srt.rtt', entity: XCODER_04, labels: caller('192.0.2.17'), points: points(5, (i) => 21 + i) }),
    ],
    'Round-trip time',
  )
  const win = { from: T0, to: T0 + 4 * STEP }

  it('writes the far end of each connection at the end of its line on a wide chart, pushed apart where they meet', () => {
    wide()
    show({ series: lines, window: win, step: STEP })
    const plot = lastPlot()
    plot.fire('draw')
    const written = plot.ctx.fillText.mock.calls as [string, number, number][]
    expect(written.map((c) => c[0]).sort()).toEqual(['← 192.0.2.16', '← 192.0.2.17'])
    const gap = Math.abs((written[1]?.[2] ?? 0) - (written[0]?.[2] ?? 0))
    expect(gap).toBeGreaterThanOrEqual(13)
    expect(plot.opts.padding?.[1]).toBeGreaterThan(16) // room was kept for them
  })

  it('writes nothing on a narrow chart, which keeps its normal padding', () => {
    narrow()
    show({ series: lines, window: win, step: STEP })
    const plot = lastPlot()
    plot.fire('draw')
    expect(plot.ctx.fillText).not.toHaveBeenCalled()
    expect(plot.opts.padding?.[1]).toBe(16)
  })

  it('writes nothing when there are more than six lines, or when asked not to', () => {
    wide()
    const many = Array.from({ length: 7 }, (_, i) => ({ id: `s${String(i)}`, label: `Line ${String(i)}`, points: [[T0, i + 1]] as [number, number][] }))
    show({ series: many, window: win, step: STEP })
    lastPlot().fire('draw')
    expect(lastPlot().ctx.fillText).not.toHaveBeenCalled()
    resetMockPlots()
    show({ series: lines, window: win, step: STEP, endLabels: false })
    lastPlot().fire('draw')
    expect(lastPlot().ctx.fillText).not.toHaveBeenCalled()
  })
})

describe('MetricChart, other views', () => {
  const pts = (...v: number[]) => v.map((x, i) => [600 + i * 60, x] as [number, number])
  const lines = [
    { id: 'a', label: 'cam-1', points: pts(0, 4, 0, 2) },
    { id: 'b', label: 'cam-2', points: pts(1, 0, 0, 0) },
  ]

  it('draws a share chart for view share, with the events unit', () => {
    render(<MetricChart title="Lost / TS" unit="packets/s" view="share" series={lines} step={60} window={WINDOW} status="ready" zone="utc" />)
    expect(screen.getByRole('img', { name: /Lost \/ TS: 7 packets in the range/ })).toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0) // a donut, not a uPlot canvas
  })

  it('draws bars for view bar, from the newest value', () => {
    render(<MetricChart title="Connection Up" unit="" view="bar" barKind="state" series={[{ id: 'a', label: 'cam-1', points: pts(1, 0) }]} step={60} window={WINDOW} status="ready" zone="utc" />)
    expect(screen.getByRole('group', { name: 'cam-1: Down' })).toBeInTheDocument()
  })

  it('draws a state timeline for view state', () => {
    render(<MetricChart title="Main / BU state" unit="" view="state" series={[{ id: 'a', label: 'src', points: pts(0, 0, 1, 1) }]} step={60} window={{ from: 600, to: 840 }} status="ready" zone="utc" />)
    expect(screen.getByRole('img', { name: /src: Main 50 %, Backup 50 %/ })).toBeInTheDocument()
  })

  it('writes the description of a state timeline under its title', () => {
    render(<MetricChart title="Service flags" unit="" view="state" description="One row per flag." series={[{ id: 'a', label: 'src', points: pts(0, 0, 1, 1) }]} step={60} window={{ from: 600, to: 840 }} status="ready" zone="utc" />)
    expect(screen.getByText('One row per flag.')).toBeInTheDocument()
  })

  it('passes the context and the focus handler on to them', async () => {
    const onFocusSeries = vi.fn()
    render(<MetricChart title="Lost / TS" unit="packets" view="share" series={lines} step={60} window={WINDOW} status="ready" zone="utc" onFocusSeries={onFocusSeries} context={{ protocol: 'srt', connections: 2, devices: 1 }} />)
    expect(screen.getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] · 2 connections · 1 device')
    await userEvent.click(screen.getByRole('button', { name: /^1\. cam-1/ }))
    expect(onFocusSeries).toHaveBeenCalledWith('a')
  })
})

describe('MetricChart, hidden table', () => {
  it('sits in a clipping wrapper, so it cannot widen the page', () => {
    show()
    const table = screen.getByRole('table', { name: /TS bitrate: summary/ })
    expect(table.parentElement?.className).toContain('sr-only')
    expect(table.className).not.toContain('sr-only') // the absolute positioning is on the wrapper, which clips
  })
})

describe('MetricChart, Grafana presentation (points, fixed scale, thresholds, overlay on a right axis)', () => {
  // The Encoding Load Limiter panels: throttle as points on 0..100 %, a red mark at 80, the long-term delay as a line in
  // seconds on a right-hand axis "Delay".
  const throttle = { id: 't1', label: 'ULTRA Champions League#1', metric: 'codec.throttle', points: [[600, 10], [660, 24], [720, 90]] as [number, number][] }
  const delay = { id: 'd1', label: 'ltdelay ULTRA Champions League#1', metric: 'codec.lt_delay', points: [[600, -0.004], [660, 0.002], [720, 0.004]] as [number, number][] }
  const limiter: Partial<ComponentProps<typeof MetricChart>> = {
    title: 'Encoding Load Limiter Non-normalized',
    unit: '%',
    view: 'line',
    draw: 'points',
    yMin: 0,
    yMax: 100,
    axisLabel: 'Encoding Load Limiter',
    thresholds: [{ value: 80, colour: 'red' }],
    description: 'Non-normalized throttle is codec-dependent and the same value can result a different throttling behavior depending on the codec.',
    overlays: [{ metric: 'codec.lt_delay', draw: 'line', unit: 's', axisLabel: 'Delay' }],
    series: [throttle, delay],
  }

  it('draws the throttle as dots without a line and the delay as a line on the second scale', () => {
    show(limiter)
    const [, dots, line] = lastPlot().opts.series
    expect(dots?.points?.show).toBe(true)
    expect(dots?.paths).toBeDefined() // a function that draws nothing
    expect((dots?.paths as () => unknown)()).toBeNull()
    expect(dots?.scale).toBeUndefined()
    expect(line?.scale).toBe('y2')
    expect(line?.points?.show).toBe(false)
    expect(line?.paths).toBeUndefined()
  })

  it('fixes the scale at 0..100 and follows data that leaves it', () => {
    show(limiter)
    const plot = lastPlot()
    expect(plot.yRange(10, 90)).toEqual([0, 100])
    expect(plot.yRange(10, 130)).toEqual([0, 130])
    expect(plot.yRange(-5, 50)).toEqual([-5, 100])
  })

  it('gives the delay a right-hand axis of its own, titled and in its own unit, centred on zero', () => {
    show(limiter)
    const plot = lastPlot()
    const axes = plot.opts.axes ?? []
    expect(axes[1]?.label).toBe('Encoding Load Limiter')
    const right = axes.find((a) => a.scale === 'y2')
    expect(right?.label).toBe('Delay (ms)') // 0.004 s is read in ms
    expect(right?.side).toBe(1)
    expect(right?.grid?.show).toBe(false)
    const y2 = plot.opts.scales?.y2?.range as (u: unknown, min: number, max: number) => [number, number]
    const [lo, hi] = y2(plot, -0.004, 0.002)
    expect(lo).toBeCloseTo(-hi)
    expect(hi).toBeGreaterThan(0.004)
    expect(y2(plot, NaN, NaN)).toEqual([-1, 1])
    // The tick labels of the second axis are in its unit, not the main axis' percent.
    const values = right?.values as (u: unknown, splits: number[]) => string[]
    expect(values(plot, [-0.004, 0, 0.004])).toEqual(['-4', '0', '4'])
  })

  it('reads each line in its own unit: legend, tooltip and table', () => {
    show(limiter)
    const table = screen.getByRole('table', { name: /Encoding Load Limiter Non-normalized: summary/ })
    expect(within(table).getByRole('row', { name: /^ULTRA Champions League#1 .*90 %/ })).toBeInTheDocument()
    expect(within(table).getByRole('row', { name: /^ltdelay ULTRA Champions League#1 .*4 ms/ })).toBeInTheDocument()
    lastPlot().setCursor({ left: 100, top: 10 }) // 660
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).toHaveTextContent('ULTRA Champions League#1: 24 %')
    expect(tip).toHaveTextContent('ltdelay ULTRA Champions League#1: 2 ms')
  })

  it('marks the threshold behind the data: a faint band from 80 up and a dashed line', () => {
    show(limiter)
    const plot = lastPlot()
    plot.fire('drawClear')
    expect(plot.ctx.fillRect).toHaveBeenCalled()
    expect(plot.ctx.setLineDash).toHaveBeenCalled()
    expect(plot.ctx.stroke).toHaveBeenCalled()
  })

  it('does not draw a threshold outside the plot', () => {
    show({ ...limiter, thresholds: [{ value: 400, colour: 'red' }] })
    const plot = lastPlot()
    plot.ctx.fillRect.mockClear()
    plot.fire('drawClear')
    expect(plot.ctx.fillRect).not.toHaveBeenCalled()
  })

  it('shows the description behind an info button, as help text', async () => {
    show(limiter)
    const button = screen.getByRole('button', { name: 'About Encoding Load Limiter Non-normalized' })
    expect(button).toHaveAttribute('aria-expanded', 'false')
    expect(button).toHaveAttribute('title', expect.stringContaining('codec-dependent'))
    expect(document.querySelector('[data-chart-help]')).toBeNull()
    await userEvent.click(button)
    expect(button).toHaveAttribute('aria-expanded', 'true')
    expect(document.querySelector('[data-chart-help]')).toHaveTextContent('depending on the codec')
  })

  it('draws a chart without these options exactly as before', () => {
    show()
    const plot = lastPlot()
    expect(plot.opts.scales?.y2).toBeUndefined()
    expect(plot.opts.axes).toHaveLength(2)
    expect(screen.queryByRole('button', { name: /^About / })).not.toBeInTheDocument()
    plot.fire('drawClear') // no thresholds, no incidents: nothing to draw
    expect(plot.ctx.fillRect).not.toHaveBeenCalled()
  })

  it('puts the overlay on the second scale only for the metric the overlay names', () => {
    show({ ...limiter, overlays: [{ metric: 'codec.something_else', draw: 'line', unit: 's', axisLabel: 'Delay' }] })
    expect(lastPlot().opts.series[2]?.scale).toBeUndefined()
    expect(lastPlot().opts.axes).toHaveLength(2)
  })
})

describe('MetricChart: alarm marker ("Jump to this alarm\'s time")', () => {
  const MARKER = { at: 900, alarmId: 'a1' }
  /** Runs the draw hooks and returns what the marker painted: the vertical line and the texts. */
  const drawn = () => {
    const plot = lastPlot()
    plot.ctx.moveTo.mockClear()
    plot.ctx.lineTo.mockClear()
    plot.ctx.fillText.mockClear()
    plot.fire('draw')
    return { moves: plot.ctx.moveTo.mock.calls, lines: plot.ctx.lineTo.mock.calls, texts: plot.ctx.fillText.mock.calls.map((c) => c[0] as string) }
  }

  it('draws a dashed vertical line at the instant and the word "alarm" beside it', () => {
    show({ marker: MARKER })
    const { moves, lines, texts } = drawn()
    // 900 on a 600..1200 window over a 1000 px plot is x = 500, from the top of the plot (0) to its bottom (100).
    expect(moves).toContainEqual([500, 0])
    expect(lines).toContainEqual([500, 100])
    expect(lastPlot().ctx.setLineDash).toHaveBeenCalledWith([5, 3])
    expect(texts).toEqual(['alarm'])
    // It says so for a screen reader too, in the table caption.
    expect(screen.getByRole('table', { name: /TS bitrate: summary.*dashed line marked "alarm" at 1970-01-01 00:15:00 UTC/ })).toBeInTheDocument()
  })

  it('writes the word on the left of the line where the plot ends first', () => {
    show({ marker: { at: 1195 } })
    const plot = lastPlot()
    plot.fire('draw')
    const call = plot.ctx.fillText.mock.calls.find((c) => c[0] === 'alarm')
    expect(call).toBeDefined()
    expect(call?.[1]).toBeLessThan(992)
  })

  it('draws nothing for a marker outside the window or none, and wipes it when it is cleared', () => {
    const { rerender } = show({ marker: { at: 5000 } })
    expect(drawn().texts).toEqual([])
    rerender(<MetricChart {...base} marker={MARKER} />)
    expect(drawn().texts).toEqual(['alarm'])
    rerender(<MetricChart {...base} />)
    expect(drawn().texts).toEqual([])
    expect(screen.getByRole('table', { name: /TS bitrate: summary/ }).querySelector('caption')).not.toHaveTextContent('alarm')
  })

  it('leaves the shared cursor, the incident strips and the legend as they are', () => {
    const note: Annotation = { from: '1970-01-01T00:12:00Z', to: '1970-01-01T00:14:00Z', incidentId: 'i1', severity: 'major', title: 'i1', state: 'cleared' }
    show({ marker: MARKER, annotations: [note], syncKey: 'k' })
    const seen: (number | null)[] = []
    const stop = subscribeCursor('k', (t) => { seen.push(t) })
    const plot = lastPlot()
    plot.setCursor({ left: 100, top: 10 })
    expect(seen.at(-1)).toBe(660)
    const painted: number[][] = []
    plot.ctx.fillRect.mockImplementation((x: number, y: number, w: number, h: number) => { painted.push([x, y, w, h]) })
    plot.fire('drawClear')
    expect(painted).toContainEqual([200, 0, 200, 6])
    expect(screen.getByRole('button', { name: 'Input A' })).toBeInTheDocument()
    stop()
  })
})

describe('MetricChart: a click on an incident mark', () => {
  const note = (from: string, to: string | null, severity: string, id: string): Annotation => ({ from, to, incidentId: id, severity, title: `Title ${id}`, state: to ? 'cleared' : 'open' })
  const major = note('1970-01-01T00:12:00Z', '1970-01-01T00:14:00Z', 'major', 'i1') // x 200..400
  const critical = note('1970-01-01T00:13:00Z', '1970-01-01T00:13:30Z', 'critical', 'i2') // inside the first
  const plotArea = () => screen.getByRole('img', { name: /TS bitrate/ })

  it('passes the incident, its span and where the click was to the owner', () => {
    const onIncidentClick = vi.fn()
    show({ annotations: [major], onIncidentClick })
    fireEvent.click(plotArea(), { clientX: 300, clientY: 3 })
    expect(onIncidentClick).toHaveBeenCalledWith('i1', 720, 840, { title: 'Title i1', severity: 'major', x: 300, y: 3 })
  })

  it('opens the worst of the incidents that share a mark', () => {
    const onIncidentClick = vi.fn()
    show({ annotations: [major, critical], onIncidentClick })
    fireEvent.click(plotArea(), { clientX: 300, clientY: 3 })
    expect(onIncidentClick).toHaveBeenCalledTimes(1)
    expect(onIncidentClick.mock.calls[0]?.[0]).toBe('i2')
  })

  it('ignores a click off the strip, off the marks, or at the end of a drag-zoom', () => {
    const onIncidentClick = vi.fn()
    show({ annotations: [major], onIncidentClick })
    fireEvent.click(plotArea(), { clientX: 300, clientY: 60 }) // inside the plot, below the strip
    fireEvent.click(plotArea(), { clientX: 700, clientY: 3 }) // the strip, but no incident there
    fireEvent.mouseDown(plotArea(), { clientX: 100, clientY: 3 })
    fireEvent.click(plotArea(), { clientX: 300, clientY: 3 }) // pressed at 100, released at 300: a drag
    expect(onIncidentClick).not.toHaveBeenCalled()
  })

  it('does nothing without an owner, and the note stays plain text', () => {
    show({ annotations: [major] })
    fireEvent.click(plotArea(), { clientX: 300, clientY: 3 })
    expect(screen.queryByRole('button', { name: /Open the worst incident/ })).not.toBeInTheDocument()
    expect(screen.getByText('1 incident period marked')).toBeInTheDocument()
  })

  it('has a button in the header for the keyboard, which opens the worst incident of the range', async () => {
    const onIncidentClick = vi.fn()
    show({ annotations: [major, critical], onIncidentClick })
    const button = screen.getByRole('button', { name: '1 incident period marked. Open the worst incident of the range' })
    await userEvent.click(button)
    expect(onIncidentClick).toHaveBeenCalledWith('i2', 780, 810, expect.objectContaining({ severity: 'critical' }))
  })
})

describe('MetricChart, CPU cores in use: stacked areas, a total and a dashed core count', () => {
  const at = (v: number): [number, number][] => [[600, v], [660, v + 1], [720, v + 2]]
  // The order the explorer gives (arrangeLines): the total, the reference, then the bands from the top of the stack down.
  const total = { id: 'total', label: 'Total in use', metric: 'host.cpu_busy', points: at(3), colour: 'var(--text-primary)', style: { width: 2.5 } }
  const cores = { id: 'cores', label: 'Cores of the device', metric: 'host.cpu_cores', points: [[600, 8], [660, 8], [720, 8]] as [number, number][], colour: 'var(--text-secondary)', style: { dash: [6, 4], width: 1.5 } }
  const system = { id: 'system', label: 'system', metric: 'host.cpu_active', points: at(1), labels: { mode: 'system' }, colour: 'var(--series-2)', style: { width: 1 } }
  const user = { id: 'user', label: 'user', metric: 'host.cpu_active', points: at(2), labels: { mode: 'user' }, colour: 'var(--series-1)', style: { width: 1 } }
  const props: Partial<ComponentProps<typeof MetricChart>> = {
    title: 'CPU cores in use',
    unit: 'cores',
    view: 'line',
    yMin: 0,
    axisLabel: 'Cores',
    stack: ['host.cpu_active'],
    window: { from: 600, to: 720 },
    series: [total, cores, system, user],
  }

  it('draws running sums for the bands with the first band on top, and the other lines as they are', () => {
    show(props)
    const plot = lastPlot()
    expect(plot.data[1]).toEqual([3, 4, 5]) // total: not stacked
    expect(plot.data[2]).toEqual([8, 8, 8]) // the core count: not stacked
    expect(plot.data[3]).toEqual([3, 5, 7]) // system on top: system + user
    expect(plot.data[4]).toEqual([2, 3, 4]) // user at the bottom: its own value
  })

  it('fills the bands and leaves the lines unfilled; the core count is dashed and thin', () => {
    show(props)
    const [, t, c, s, u] = lastPlot().opts.series
    expect(s?.fill).toBeDefined()
    expect(u?.fill).toBeDefined()
    expect(t?.fill).toBeUndefined()
    expect(c?.fill).toBeUndefined()
    expect(c?.dash).toEqual([6, 4])
    expect(c?.width).toBe(1.5)
    expect(t?.width).toBe(2.5)
    expect(u?.dash).toBeUndefined()
  })

  it('reads each line at its own value in the legend table and the tooltip, not at the height of the stack', () => {
    show(props)
    const table = screen.getByRole('table', { name: /CPU cores in use: summary/ })
    expect(within(table).getByRole('row', { name: /^system .*3 cores/ })).toBeInTheDocument() // its newest value is 1 + 2 = 3
    expect(within(table).getByRole('row', { name: /^user .*4 cores/ })).toBeInTheDocument()
    expect(within(table).getByRole('row', { name: /^Cores of the device .*8 cores/ })).toBeInTheDocument()
    lastPlot().setCursor({ left: 500, top: 10 }) // 660
    const tip = screen.getByTestId('chart-tooltip')
    expect(tip).toHaveTextContent('system: 2 cores')
    expect(tip).toHaveTextContent('user: 3 cores')
    expect(tip).toHaveTextContent('Total in use: 4 cores')
  })

  it('closes the stack up when a band is hidden in the legend', async () => {
    show(props)
    const plot = lastPlot()
    await userEvent.click(screen.getByRole('button', { name: 'user' }))
    expect(plot.data[3]).toEqual([1, 2, 3]) // system alone now
    expect(plot.setDataCalls).toBeGreaterThan(0)
    await userEvent.click(screen.getByRole('button', { name: 'user' }))
    expect(plot.data[3]).toEqual([3, 5, 7])
  })

  it('chooses the axis from the top of the stack and the unit of the part, and reads the numbers in cores', () => {
    show({ ...props, series: [system, user] })
    const plot = lastPlot()
    expect(plot.yRange(0, 5)).toEqual([0, 5 * 1.08])
    const values = plot.opts.axes?.[1]?.values as (u: unknown, splits: number[]) => string[]
    expect(values(null, [0, 2.5, 5])).toEqual(['0', '2.5', '5'])
    expect(plot.opts.axes?.[1]?.label).toBe('Cores')
  })

  it('shows no end-of-line names on a stack (they would sit at the height of the stack)', () => {
    show({ ...props, endLabels: true, series: [system, user] })
    expect(lastPlot().opts.padding?.[1]).toBe(16)
  })

  it('leaves a chart with no stack exactly as it was', () => {
    show({ ...props, stack: undefined })
    const plot = lastPlot()
    expect(plot.data[3]).toEqual([1, 2, 3])
    expect(plot.opts.series[3]?.fill).toBeUndefined()
  })
})
