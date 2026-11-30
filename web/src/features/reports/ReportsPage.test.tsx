import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { historyFleet } from '@/test/historyFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const open = async (path = '/reports', options = historyFleet()) => {
  const backend = createFakeBackend(options)
  const app = renderApp(path, backend)
  await screen.findByRole('heading', { level: 1, name: 'Reports' })
  return { backend, ...app }
}

const names = (table: HTMLElement) =>
  [...table.querySelectorAll('tbody tr')].map((r) => within(r as HTMLElement).getAllByRole('rowheader')[0]?.textContent ?? '')

describe('Reports: service tag filter', () => {
  it('offers the tags services carry, most used first, and still takes any text', async () => {
    const { backend } = await open('/reports', {
      ...historyFleet(),
      services: [serviceFixture({ id: 'a', tags: ['news'] }), serviceFixture({ id: 'b', tags: ['Sports', 'News'] }), serviceFixture({ id: 'c', tags: ['sports', 'news'] })],
    })
    const input = await screen.findByLabelText('Filter by service tag')
    await waitFor(() => { expect(document.getElementById(input.getAttribute('list') ?? 'none')).not.toBeNull() })
    const list = document.getElementById(input.getAttribute('list') ?? '') as HTMLDataListElement
    expect([...list.options].map((o) => o.value)).toEqual(['news', 'Sports'])
    expect(backend.find('GET', /^\/service-tags$/)).toHaveLength(1)
  })
})

describe('Reports: availability', () => {
  it('lists services worst first with the figure, outages, outage time and MTTR', async () => {
    await open()
    const table = await screen.findByRole('table', { name: /Availability per Service/ })
    expect(names(table)).toEqual(['ULTRA Champions League', 'Skiff Action HD', 'Halcyon Channel', 'RTX2'])
    const skiff = within(table).getByRole('row', { name: /Skiff Action HD/ })
    expect(within(skiff).getByText('99.7900 %')).toBeInTheDocument()
    expect(within(skiff).getByText('3 min')).toBeInTheDocument() // outage time
    expect(within(skiff).getByText('1 min 30 s')).toBeInTheDocument() // MTTR
    expect(within(skiff).getByText(/TS Loss on Source/)).toBeInTheDocument()
    expect(within(skiff).getByRole('link', { name: 'Skiff Action HD' })).toHaveAttribute('href', '/services/s1?tab=history')
  })

  it('never shows 100 % for a service without history, and says when it started collecting', async () => {
    await open()
    const table = await screen.findByRole('table', { name: /Availability per Service/ })
    const rtl = within(table).getByRole('row', { name: /RTX2/ })
    expect(within(rtl).getByText('No history yet')).toBeInTheDocument()
    expect(within(rtl).getByText('nothing recorded')).toBeInTheDocument()
    expect(within(rtl).queryByText(/100/)).not.toBeInTheDocument()
    const ultra = within(table).getByRole('row', { name: /ULTRA/ })
    expect(within(ultra).getByText('covers 25 % of the period')).toBeInTheDocument()
    // A clean service really is 100 %.
    expect(within(within(table).getByRole('row', { name: /Halcyon/ })).getByText('100 %')).toBeInTheDocument()
  })

  it('has a totals row', async () => {
    await open()
    const table = await screen.findByRole('table', { name: /Availability per Service/ })
    const foot = within(table).getAllByRole('row').at(-1) as HTMLElement
    expect(within(foot).getByRole('rowheader')).toHaveTextContent('All (4)')
  })

  it('sorts by a column and reverses on the second click', async () => {
    await open()
    const table = await screen.findByRole('table', { name: /Availability per Service/ })
    await userEvent.click(within(table).getByRole('button', { name: /Outages/ }))
    expect(names(table).slice(0, 2)).toEqual(['Skiff Action HD', 'ULTRA Champions League'])
    expect(within(table).getByRole('columnheader', { name: /Outages/ })).toHaveAttribute('aria-sort', 'descending')
    await userEvent.click(within(table).getByRole('button', { name: /Outages/ }))
    expect(within(table).getByRole('columnheader', { name: /Outages/ })).toHaveAttribute('aria-sort', 'ascending')
    expect(names(table).slice(-2)).toEqual(['ULTRA Champions League', 'Skiff Action HD'])
    await userEvent.click(within(table).getByRole('button', { name: /^Service/ }))
    expect(names(table)).toEqual(['Halcyon Channel', 'RTX2', 'Skiff Action HD', 'ULTRA Champions League'])
  })

  it('groups by tag and keeps the choice in the URL', async () => {
    const { backend, router } = await open()
    await userEvent.selectOptions(await screen.findByLabelText('Group by'), 'Service tag')
    const table = await screen.findByRole('table', { name: /Availability per Service tag/ })
    expect(names(table)).toEqual(['premium'])
    expect(within(table).getByRole('columnheader', { name: 'Services' })).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ groupBy: 'tag' })
    expect(backend.requests.some((r) => r.path === '/reports/availability' && r.query.get('groupBy') === 'tag')).toBe(true)
  })

  it('groups by device tag: an Untagged group, the "counts in every tag" note, and the tag filter applies on top', async () => {
    const { backend, router } = await open('/reports?tags=Dallas,Lab')
    await userEvent.selectOptions(await screen.findByLabelText('Group by'), 'Device tag')
    const table = await screen.findByRole('table', { name: /Availability per Device tag/ })
    expect(names(table)).toEqual(['Dallas', 'Lab', 'Untagged'])
    expect(within(table).getByRole('columnheader', { name: 'Services' })).toBeInTheDocument()
    expect(screen.getByText(/A device counts in every one of its tags, so the groups can add up to more than the total/)).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ groupBy: 'deviceTag', tags: 'Dallas,Lab' })
    const req = backend.find('GET', /^\/reports\/availability$/).at(-1)
    expect(req?.query.get('groupBy')).toBe('deviceTag')
    expect(req?.query.getAll('deviceTag')).toEqual(['Dallas', 'Lab'])
  })

  it('the group-by choices name both kinds of tag', async () => {
    await open()
    const select = await screen.findByLabelText('Group by')
    expect([...select.querySelectorAll('option')].map((o) => o.textContent)).toEqual(['Service', 'Service tag', 'Device tag', 'HA group', 'Device'])
    expect(screen.queryByText(/A device counts in every one of its tags/)).not.toBeInTheDocument() // only for Device tag
  })

  it('reads an old custom link as the window it always meant: the whole days, the last one inclusive', async () => {
    const { backend, router } = await open('/reports?period=custom&from=2026-10-01&to=2026-10-31&groupBy=tag&maint=on&unk=on')
    await screen.findByRole('table', { name: /Availability per Service tag/ })
    const req = backend.find('GET', /^\/reports\/availability$/).at(-1)
    expect(req?.query.get('from')).toBe('2026-10-01T00:00:00.000Z')
    expect(req?.query.get('to')).toBe('2026-11-01T00:00:00.000Z') // the end date is inclusive: the whole of 31 October
    expect(req?.query.get('includeMaintenance')).toBe('true')
    expect(req?.query.get('unknownAsDown')).toBe('true')
    expect(screen.getByLabelText('Count maintenance as available')).toBeChecked()
    await waitFor(() => {
      expect(router.state.location.search).toEqual({ groupBy: 'tag', maint: 'on', unk: 'on', from: '2026-10-01', to: '2026-10-31' })
    })
  })

  it('has no period picker of its own: the period is the window of the top bar', async () => {
    await open()
    expect(screen.queryByRole('group', { name: 'Period' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Custom' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Time window:/ })).toBeInTheDocument()
  })

  it('links the CSV download with the same filters', async () => {
    await open('/reports?groupBy=tag&q=skiff')
    const link = await screen.findByRole('link', { name: /Download CSV/ })
    const href = link.getAttribute('href') ?? ''
    expect(href.startsWith('/api/v1/reports/availability?')).toBe(true)
    expect(href).toContain('groupBy=tag')
    expect(href).toContain('q=skiff')
    expect(href).toContain('format=csv')
    expect(link).toHaveAttribute('download')
  })

  it('shows the notes of the server, among them that errored seconds are not computed', async () => {
    await open()
    expect(await screen.findByText(/Errored seconds are not computed/)).toBeInTheDocument()
  })

  it('has empty and error states', async () => {
    const empty = historyFleet()
    if (empty.history) empty.history.availability = { service: [] }
    const first = await open('/reports', empty)
    expect(await screen.findByRole('heading', { name: 'Nothing to report' })).toBeInTheDocument()
    expect(first.backend.requests.length).toBeGreaterThan(0)
  })

  it('shows an error with a retry when the report fails', async () => {
    await open('/reports', historyFleet({ failReportsWith: 500 }))
    expect(await screen.findByRole('heading', { name: 'Could not load the availability report' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })
})

describe('Reports: top offenders and failovers', () => {
  it('lists the worst by downtime and can rank by incident count', async () => {
    const { backend, router } = await open('/reports?report=top-offenders')
    const table = await screen.findByRole('table', { name: /most downtime/ })
    expect(names(table).length).toBe(2)
    expect(within(table).getAllByRole('rowheader')[0]).toHaveTextContent('Bravo')
    expect(within(within(table).getByRole('row', { name: /Bravo/ })).getByRole('link', { name: 'Bravo' })).toHaveAttribute(
      'href',
      '/devices/b',
    )
    await userEvent.selectOptions(screen.getByLabelText('Rank by'), 'Incident count')
    expect(await screen.findByRole('table', { name: /most incidents/ })).toBeInTheDocument()
    expect(router.state.location.search).toMatchObject({ report: 'top-offenders', by: 'incidents' })
    expect(backend.requests.some((r) => r.path === '/reports/top-offenders' && r.query.get('by') === 'incidents')).toBe(true)
  })

  it('says when there are no offenders', async () => {
    const fleet = historyFleet()
    if (fleet.history) fleet.history.offenders = []
    await open('/reports?report=top-offenders', fleet)
    expect(await screen.findByRole('heading', { name: 'No offenders' })).toBeInTheDocument()
  })

  it('lists failovers per service with their events, newest first', async () => {
    await open('/reports?report=failovers')
    const table = await screen.findByRole('table', { name: /Failovers and switch-backs per service/ })
    const row = within(table).getByRole('row', { name: /ULTRA/ })
    expect(within(row).getByRole('link', { name: 'ULTRA Champions League' })).toBeInTheDocument()
    const events = within(screen.getByRole('heading', { name: 'Events, newest first' }).closest('section') as HTMLElement).getAllByRole(
      'listitem',
    )
    expect(events).toHaveLength(2)
    expect(events[0]).toHaveTextContent('Switch back')
    expect(events[1]).toHaveTextContent('Alpha (main) → Bravo (backup)')
    expect(screen.getByRole('link', { name: 'CSV of events' }).getAttribute('href')).toContain('view=events')
  })

  it('says when nothing failed over', async () => {
    const fleet = historyFleet()
    if (fleet.history) fleet.history.failovers = { items: [], events: [] }
    await open('/reports?report=failovers', fleet)
    expect(await screen.findByRole('heading', { name: 'No failovers' })).toBeInTheDocument()
  })
})

describe('Reports: print', () => {
  it('prints from the button and switches the report to the light theme while the browser prints', async () => {
    const print = vi.spyOn(window, 'print').mockImplementation(() => undefined)
    await open()
    await screen.findByRole('table', { name: /Availability per Service/ })
    await userEvent.click(screen.getByRole('button', { name: /Print/ }))
    expect(print).toHaveBeenCalledOnce()

    const root = document.querySelector('[data-print-root]') as HTMLElement
    expect(root).not.toHaveAttribute('data-theme')
    fireEvent(window, new Event('beforeprint'))
    expect(root).toHaveAttribute('data-theme', 'light')
    fireEvent(window, new Event('afterprint'))
    await waitFor(() => {
      expect(root).not.toHaveAttribute('data-theme')
    })
  })

  it('carries a header for the printed page with the period and the grouping', async () => {
    await open('/reports?groupBy=haGroup')
    const root = document.querySelector('[data-print-root]') as HTMLElement
    const header = root.querySelector('header') as HTMLElement
    expect(header).toHaveTextContent('Availability report')
    expect(header).toHaveTextContent('Grouped by HA group')
    expect(header.className).toContain('print:block')
    expect(header.className).toContain('hidden')
  })
})

const NOW = new Date('2026-11-07T10:07:13Z')
const original = process.env.TZ

function prefs(timeZone: 'utc' | 'local') {
  localStorage.setItem('vdcm.preferences.v1.alice', JSON.stringify({ theme: 'dark', density: 'compact', timeZone, railCollapsed: false }))
}

const lastReport = (backend: Awaited<ReturnType<typeof open>>['backend'], name = 'availability') =>
  backend.find('GET', new RegExp(`^/reports/${name}$`)).at(-1)?.query

describe('Reports: the shared time window', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    prefs('utc')
  })
  afterEach(() => {
    vi.useRealTimers()
    if (original === undefined) delete process.env.TZ
    else process.env.TZ = original
  })

  it('computes the report for a sliding window: `from` only, rounded down to the hour, and says so under the title', async () => {
    const { backend } = await open('/reports?from=now-7d')
    await screen.findByRole('table', { name: /Availability per Service/ })
    const q = lastReport(backend)
    expect(q?.get('from')).toBe('2026-10-31T10:00:00.000Z')
    expect(q?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 7 d: 31 Oct 10:00 to now UTC (start rounded down to the hour).')
    expect(screen.getByRole('button', { name: /^Time window:/ })).toHaveTextContent('Live · Last 7 d')
  })

  it('computes it for any frozen instant window, not only whole days, and keeps the CSV in step', async () => {
    const { backend } = await open('/reports?from=2026-11-07T08:00:00Z&to=2026-11-07T09:30:00Z&groupBy=tag')
    await screen.findByRole('table', { name: /Availability per Service tag/ })
    const q = lastReport(backend)
    expect(q?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(q?.get('to')).toBe('2026-11-07T09:30:00.000Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 07 Nov 08:00–09:30 UTC.')
    const href = screen.getByRole('link', { name: /Download CSV/ }).getAttribute('href') ?? ''
    expect(href).toContain('from=2026-11-07T08%3A00%3A00.000Z')
    expect(href).toContain('to=2026-11-07T09%3A30%3A00.000Z')
    const header = (document.querySelector('[data-print-root]') as HTMLElement).querySelector('header') as HTMLElement
    expect(header).toHaveTextContent('2026-11-07 08:00:00 UTC to 2026-11-07 09:30:00 UTC')
  })

  it('applies the same window to the other two reports', async () => {
    const { backend } = await open('/reports?report=failovers&from=2026-11-01T00:00:00Z&to=2026-11-02T00:00:00Z')
    await screen.findByRole('table', { name: /Failovers and switch-backs per service/ })
    expect(lastReport(backend, 'failovers')?.get('from')).toBe('2026-11-01T00:00:00.000Z')
    expect(lastReport(backend, 'failovers')?.get('to')).toBe('2026-11-02T00:00:00.000Z')
  })

  it('uses its own 30 days when there is no window, and says so', async () => {
    const { backend } = await open('/reports')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(backend)?.get('from')).toBe('2026-10-08T10:00:00.000Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('No time window is set, so this page shows the last 30 d, 08 Oct 10:00 to now UTC')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Choose a window in the top bar')
  })

  it('treats an unusable window as no window', async () => {
    const { backend } = await open('/reports?from=nonsense')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(backend)?.get('from')).toBe('2026-10-08T10:00:00.000Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('No time window is set')
  })

  it('shows the window in the zone of the top bar, and the toggle does not change what is asked of the server', async () => {
    process.env.TZ = 'Europe/Berlin'
    const { backend } = await open('/reports?from=2026-11-07T08:00:00Z&to=2026-11-07T09:30:00Z')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 07 Nov 08:00–09:30 UTC.')
    await userEvent.click(screen.getByRole('button', { name: /Time zone: UTC/ }))
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 07 Nov 09:00–10:30 Local.')
    expect(lastReport(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(lastReport(backend)?.get('to')).toBe('2026-11-07T09:30:00.000Z')
  })

  it('does not show the "not applied yet" notice, and a window of 90 days fits', async () => {
    await open('/reports?from=now-90d')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 90 d:')
  })

  it('keeps the window of another page: a click on Reports in the rail carries it', async () => {
    const backend = createFakeBackend(historyFleet())
    renderApp('/services/s1?tab=history&from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z', backend)
    await userEvent.click(await screen.findByRole('link', { name: 'Reports' }))
    await screen.findByRole('heading', { level: 1, name: 'Reports' })
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(lastReport(backend)?.get('to')).toBe('2026-11-07T09:00:00.000Z')
  })

  it('changes the report when the window is changed in the top bar', async () => {
    const { backend } = await open('/reports?from=now-7d')
    await screen.findByRole('table', { name: /Availability per Service/ })
    await userEvent.click(screen.getByRole('button', { name: /^Time window:/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Time window' })
    await userEvent.click(within(dialog).getByRole('button', { name: '24 h' }))
    await waitFor(() => {
      expect(lastReport(backend)?.get('from')).toBe('2026-11-06T10:00:00.000Z')
    })
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 24 h:')
  })
})

describe('Reports: old links', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    prefs('utc')
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('period=7d becomes the window now-7d, with a history replace', async () => {
    const { backend, router } = await open('/reports?period=7d&groupBy=tag')
    await screen.findByRole('table', { name: /Availability per Service tag/ })
    expect(backend.find('GET', /^\/reports\/availability$/)[0]?.query.get('from')).toBe('2026-10-31T10:00:00.000Z') // asked right away, not after the rewrite
    await waitFor(() => {
      expect(router.state.location.search).toEqual({ groupBy: 'tag', from: 'now-7d' })
    })
    expect(router.history.length).toBe(1)
    expect(screen.getByRole('button', { name: /^Time window:/ })).toHaveTextContent('Live · Last 7 d')
  })

  it('period=thisMonth and lastMonth keep their UTC month', async () => {
    const first = await open('/reports?period=thisMonth')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(first.backend)?.get('from')).toBe('2026-11-01T00:00:00.000Z')
    expect(lastReport(first.backend)?.has('to')).toBe(false)
    await waitFor(() => {
      expect(first.router.state.location.search).toEqual({ from: '2026-11-01T00:00:00Z' })
    })
  })

  it('period=lastMonth is a frozen window from the first to the first', async () => {
    const { backend, router } = await open('/reports?period=lastMonth')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(backend)?.get('from')).toBe('2026-10-01T00:00:00.000Z')
    expect(lastReport(backend)?.get('to')).toBe('2026-11-01T00:00:00.000Z')
    await waitFor(() => {
      expect(router.state.location.search).toEqual({ from: '2026-10-01T00:00:00Z', to: '2026-11-01T00:00:00Z' })
    })
    expect(screen.getByRole('button', { name: /^Time window:/ })).toHaveTextContent('Frozen')
  })

  it('an old period wins over a window that was carried into the same link', async () => {
    const { backend } = await open('/reports?period=24h&from=2026-11-01T00:00:00Z&to=2026-11-02T00:00:00Z')
    await screen.findByRole('table', { name: /Availability per Service/ })
    expect(lastReport(backend)?.get('from')).toBe('2026-11-06T10:00:00.000Z')
    expect(lastReport(backend)?.has('to')).toBe(false)
  })
})
