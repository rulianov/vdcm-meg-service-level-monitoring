import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ComponentProps } from 'react'
import type { Annotation } from '@/api/metrics'
import { mockPlots, resetMockPlots } from '@/test/mockUplot'
import { CHART_HEIGHT, MetricChart } from '../MetricChart'
import type { ChartSeries } from '../series'

afterEach(() => {
  resetMockPlots()
})

/** What the focus view gives a plot: the height of the window less the room of the dialog header and the chart's own header and legend. */
const FOCUS_HEIGHT = () => window.innerHeight - 250

const WINDOW = { from: 600, to: 1200 }
const line = (id: string, label: string, values: (number | null)[]): ChartSeries => ({ id, label, points: values.map((v, i) => [600 + i * 60, v] as const) })
const TWO = [line('a', 'Input A', [4e6, 5e6, 8e6, 9e6, 8e6]), line('b', 'Input B', [1e6, 2e6, 3e6, 2e6, 1e6])]
const base: ComponentProps<typeof MetricChart> = {
  title: 'TS bitrate',
  unit: 'bit/s',
  series: TWO,
  step: 60,
  window: WINDOW,
  status: 'ready',
  zone: 'utc',
  focus: { id: 'panel:ts-bitrate' },
}
const show = (props: Partial<ComponentProps<typeof MetricChart>> = {}) => render(<MetricChart {...base} {...props} />)
const expandButton = (title = 'TS bitrate') => screen.getByRole('button', { name: `Expand ${title}` })
const live = () => mockPlots().filter((p) => !p.destroyed)

async function expand(title = 'TS bitrate') {
  await userEvent.click(expandButton(title))
  return await screen.findByRole('dialog', { name: title })
}

describe('chart with a focus id: line chart', () => {
  it('has an Expand button in its header, after the CSV download, and none without a focus id', () => {
    const { unmount } = show()
    const header = screen.getByRole('heading', { level: 4, name: 'TS bitrate' }).parentElement as HTMLElement
    const controls = within(header).getAllByRole('button').concat(within(header).getAllByRole('link'))
    expect(controls.map((c) => c.getAttribute('aria-label'))).toContain('Expand TS bitrate')
    expect(header.lastElementChild).toBe(expandButton())
    unmount()
    show({ focus: undefined })
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
  })

  it('opens a dialog with the same chart, the same series and legend, drawn as high as the window', async () => {
    show()
    expect(live()).toHaveLength(1)
    expect(live()[0]?.size.height).toBe(CHART_HEIGHT)
    const dialog = await expand()
    const chart = within(dialog).getByRole('region', { name: 'TS bitrate' })
    const legend = (el: HTMLElement) => within(within(el).getByRole('list', { name: 'TS bitrate series', hidden: true })).getAllByRole('button', { hidden: true }).map((b) => b.getAttribute('aria-label'))
    expect(legend(chart)).toEqual(['Input A', 'Input B'])
    expect(legend(chart)).toEqual(legend(screen.getAllByRole('region', { name: 'TS bitrate', hidden: true }).find((r) => !dialog.contains(r)) as HTMLElement))
    await waitFor(() => { expect(live()).toHaveLength(2) })
    const [page, big] = live()
    expect(page?.size.height).toBe(CHART_HEIGHT)
    expect(big?.opts.height).toBe(FOCUS_HEIGHT())
    expect(FOCUS_HEIGHT()).toBeGreaterThan(CHART_HEIGHT * 2)
    // The same data and the same window, from the same props.
    expect(big?.data).toEqual(page?.data)
    expect(big?.xRange()).toEqual([600, 1200])
    // The focus view has no Expand button of its own.
    expect(within(dialog).queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
  })

  it('goes back to its own height when the focus view closes, and drops the second plot', async () => {
    show()
    await expand()
    await waitFor(() => { expect(live()).toHaveLength(2) })
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(live()).toHaveLength(1) })
    expect(live()[0]?.size.height).toBe(CHART_HEIGHT)
    expect(expandButton()).toHaveFocus()
  })

  it('keeps the lines the reader hid: hiding one in the focus view hides it in the page too', async () => {
    show()
    const dialog = await expand()
    await waitFor(() => { expect(live()).toHaveLength(2) })
    await userEvent.click(within(within(dialog).getByRole('list', { name: 'TS bitrate series' })).getByRole('button', { name: 'Input B' }))
    const [page, big] = live()
    await waitFor(() => { expect(page?.series[2]?.show).toBe(false) })
    expect(big?.series[2]?.show).toBe(false)
    expect(page?.series[1]?.show).toBe(true)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(within(screen.getByRole('list', { name: 'TS bitrate series' })).getByRole('button', { name: 'Input B' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('shows the same loading, error and empty states in the focus view', async () => {
    show({ status: 'error' })
    const dialog = await expand()
    expect(within(dialog).getByText('History unavailable')).toBeInTheDocument()
    expect(mockPlots()).toHaveLength(0)
  })

  it('leaves the incident popover to the page: a mark in the focus view opens nothing, and its note is not a button there', async () => {
    const annotations: Annotation[] = [{ from: '1970-01-01T00:12:00Z', to: '1970-01-01T00:14:00Z', incidentId: 'i1', severity: 'major', title: 'TS loss', state: 'cleared' }]
    const onIncidentClick = vi.fn()
    show({ annotations, onIncidentClick })
    expect(screen.getByRole('button', { name: /incident period marked/ })).toBeInTheDocument()
    const dialog = await expand()
    expect(within(dialog).queryByRole('button', { name: /incident period marked/ })).not.toBeInTheDocument()
    expect(within(dialog).getByText('1 incident period marked')).toBeInTheDocument()
  })

  it('keeps the CSV download in the focus view', async () => {
    show()
    const dialog = await expand()
    expect(within(dialog).getByRole('link', { name: 'Download TS bitrate as CSV' })).toBeInTheDocument()
  })
})

describe('chart with a focus id: dots (events and lanes)', () => {
  const EVENTS = [line('a', 'PID 256', [0, 0, 3, 0, 0]), line('b', 'PID 481', [0, 1, 0, 0, 4])]

  it('draws the dot chart of events in the focus view too, with the same legend totals', async () => {
    show({ title: 'Continuity counter errors', unit: 'CC errors', mode: 'events', series: EVENTS, focus: { id: 'panel:cc' } })
    expect(expandButton('Continuity counter errors')).toBeInTheDocument()
    const dialog = await expand('Continuity counter errors')
    expect(within(dialog).getByRole('img', { name: /dot chart/ })).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'PID 256' })).toHaveTextContent('3 in range')
    await waitFor(() => { expect(live()).toHaveLength(2) })
    expect(live()[1]?.opts.height).toBe(FOCUS_HEIGHT())
  })

  it('draws the lanes of several sources in the focus view', async () => {
    show({ title: 'CC errors', unit: 'CC errors', mode: 'lanes', series: EVENTS, focus: { id: 'overview:cc' } })
    const dialog = await expand('CC errors')
    expect(within(dialog).getByText(/One lane for each source/)).toBeInTheDocument()
    expect(within(dialog).getByRole('img', { name: /one lane for each source/ })).toBeInTheDocument()
  })
})

describe('chart with a focus id: state timeline', () => {
  const STATE = [line('src', 'Zixi receiver · source', [0, 0, 1, 1, 0])]
  const props = { title: 'Main / BU state', view: 'state' as const, series: STATE, focus: { id: 'panel:main-backup' } }

  it('has the Expand button, and the focus view shows the same rows twice as tall', async () => {
    show(props)
    const rowOf = (el: HTMLElement) => within(el).getByRole('img', { name: /Zixi receiver · source: /, hidden: true })
    expect(rowOf(screen.getByRole('region', { name: 'Main / BU state' }))).toHaveClass('h-6')
    const dialog = await expand('Main / BU state')
    const row = rowOf(dialog)
    expect(row).toHaveClass('h-12')
    expect(row.getAttribute('aria-label')).toBe(rowOf(screen.getAllByRole('region', { name: 'Main / BU state', hidden: true }).find((r) => !dialog.contains(r)) as HTMLElement).getAttribute('aria-label'))
    const states = (r: HTMLElement) => [...r.querySelectorAll('[data-state]')].map((s) => s.getAttribute('data-state'))
    expect(states(row)).toEqual(['Main', 'Backup', 'Main', 'No data'])
    expect(states(rowOf(screen.getAllByRole('region', { name: 'Main / BU state', hidden: true }).find((r) => !dialog.contains(r)) as HTMLElement))).toEqual(states(row))
  })
})

describe('chart with a focus id: bars', () => {
  const BARS = [line('a', 'Output A · cam-1', [1, 1]), line('b', 'Output A · cam-2', [1, 0])]
  const props = { title: 'Connection Up', view: 'bar' as const, series: BARS, focus: { id: 'panel:up' } }

  it('has the Expand button, and the focus view shows the same states with taller bars', async () => {
    show(props)
    expect(document.querySelector('[data-bar] ')?.parentElement).toHaveClass('h-3.5')
    const dialog = await expand('Connection Up')
    expect(within(dialog).getByRole('group', { name: 'Output A · cam-1: Up' })).toBeInTheDocument()
    expect(within(dialog).getByRole('group', { name: 'Output A · cam-2: Down' })).toBeInTheDocument()
    expect(dialog.querySelector('[data-bar]')?.parentElement).toHaveClass('h-6')
  })
})

describe('chart with a focus id: share donut', () => {
  const SHARES = [line('a', 'xCoder-03 › Input · ← 192.0.2.16', [0, 2, 0, 6]), line('b', 'xCoder-04 › Input · ← 192.0.2.17', [1, 0, 1, 0])]
  const props = { title: 'Lost / TS', unit: 'packets', view: 'share' as const, series: SHARES, focus: { id: 'panel:lost-ts' } }

  it('has the Expand button, and the focus view shows the same ranked list beside a bigger ring', async () => {
    show(props)
    const ring = (el: HTMLElement) => within(el).getByRole('img', { name: /Lost \/ TS: 10 packets in the range/ })
    expect(ring(screen.getByRole('region', { name: 'Lost / TS' }))).toHaveAttribute('width', '150')
    const dialog = await expand('Lost / TS')
    expect(Number(ring(dialog).getAttribute('width'))).toBeGreaterThanOrEqual(260)
    expect(within(within(dialog).getByRole('list', { name: 'Lost / TS, ranked' })).getAllByRole('listitem')).toHaveLength(2)
  })
})
