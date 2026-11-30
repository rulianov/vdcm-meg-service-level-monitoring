import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TimelineItem } from '@/api/history'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { historyFleet, timelineBands, timelineItems } from '@/test/historyFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const open = async (path: string, options = historyFleet()) => {
  const backend = createFakeBackend(options)
  renderApp(path, backend)
  await screen.findByRole('heading', { level: 1, name: /Skiff Action HD|Halcyon Channel/ })
  return backend
}

describe('History tab', () => {
  it('shows the health band with the time in each state and the events newest first', async () => {
    const backend = await open('/services/s1?tab=history')
    const list = await screen.findByRole('list', { name: 'Service history' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(6)
    expect(within(rows[0] as HTMLElement).getByText('modified output service Skiff Action HD')).toBeInTheDocument() // 14:00 is the newest
    expect(within(rows[rows.length - 1] as HTMLElement).getAllByText(/ALARM/).length).toBeGreaterThan(0)

    const band = screen.getByRole('img', { name: /^Health over the period:/ })
    expect(band).toHaveAccessibleName(/ALARM 2 min/)
    expect(band).toHaveAccessibleName(/NOT MONITORED 8 h 00 min/)
    expect(band.querySelectorAll('[data-band]')).toHaveLength(4)
    expect(screen.getByText('6 events')).toBeInTheDocument()
    expect(backend.find('GET', /^\/services\/s1\/timeline$/)[0]?.query.get('from')).toMatch(/^\d{4}-\d\d-\d\dT\d\d:00:00\.000Z$/)
  })

  it('says since when it is collecting instead of counting earlier time as healthy', async () => {
    const fleet = historyFleet()
    const t = fleet.history?.timelines?.s1
    if (t) t.collectingSince = new Date(Date.now() - 3600_000).toISOString()
    await open('/services/s1?tab=history', fleet)
    expect(await screen.findByText(/Collecting since/)).toBeInTheDocument()
    expect(screen.getByText(/not counted as available/)).toBeInTheDocument()
  })

  it('says there is no history yet for a service nothing was recorded for', async () => {
    await open('/services/s3?tab=history')
    expect(await screen.findByText('No health history yet.')).toBeInTheDocument()
    expect(screen.getByText(/This is not a healthy service/)).toBeInTheDocument()
    expect(screen.queryByRole('img', { name: /Health over the period/ })).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'No events in this period' })).toBeInTheDocument()
  })

  it('filters by kind and by text on the server', async () => {
    const backend = await open('/services/s1?tab=history')
    await screen.findByRole('list', { name: 'Service history' })
    await userEvent.click(screen.getByRole('button', { name: /^Kind/ }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Failover' }))
    await userEvent.keyboard('{Escape}')
    await waitFor(() => {
      expect(within(screen.getByRole('list', { name: 'Service history' })).getAllByRole('listitem')).toHaveLength(1)
    })
    expect(backend.requests.some((r) => r.path === '/services/s1/timeline' && r.query.getAll('kind').join() === 'failover')).toBe(true)

    await userEvent.type(screen.getByRole('searchbox', { name: 'Search history' }), 'zzz{Enter}')
    expect(await screen.findByRole('heading', { name: 'Nothing matches these filters' })).toBeInTheDocument()
  })

  it('opens the alarm of an alarm event in the drawer', async () => {
    await open('/services/s1?tab=history')
    const list = await screen.findByRole('list', { name: 'Service history' })
    await userEvent.click(within(list).getAllByRole('button', { name: 'TS Loss' })[0] as HTMLElement)
    expect(await screen.findByRole('dialog', { name: 'TS Loss' })).toBeInTheDocument()
  })

  it('has no period picker of its own: the period is the window of the top bar', async () => {
    await open('/services/s1?tab=history')
    await screen.findByRole('list', { name: 'Service history' })
    expect(screen.queryByRole('group', { name: 'Period' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Last 7 d' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Custom' })).not.toBeInTheDocument()
  })

  it('pages a long history with Load more', async () => {
    const many = Array.from({ length: 450 }, (_, i) => ({
      ...(timelineItems()[1] as TimelineItem),
      id: `m${String(i)}`,
      at: new Date(Date.UTC(2026, 10, 5, 0, 0, 0) + i * 60_000).toISOString(),
      title: `Alarm ${String(i)}`,
    }))
    const fleet = historyFleet()
    if (fleet.history?.timelines)
      fleet.history.timelines.s1 = { items: many, bands: timelineBands(), collectingSince: '2026-11-05T00:00:00.000Z' }
    await open('/services/s1?tab=history', fleet)
    const list = await screen.findByRole('list', { name: 'Service history' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(200)
    expect(screen.getByText('Showing 200 of 450')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => {
      expect(within(screen.getByRole('list', { name: 'Service history' })).getAllByRole('listitem')).toHaveLength(400)
    })
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await waitFor(() => {
      expect(within(screen.getByRole('list', { name: 'Service history' })).getAllByRole('listitem')).toHaveLength(450)
    })
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
  })

  it('shows a loading state while the history is on its way', async () => {
    const fleet = historyFleet({ hangTimeline: true })
    const backend = createFakeBackend(fleet)
    renderApp('/services/s1?tab=history', backend)
    expect(await screen.findByRole('status', { name: '' })).toBeInTheDocument()
    expect(await screen.findByText('Loading history…')).toBeInTheDocument()
  })

  it('shows an error with a retry when the history cannot be read', async () => {
    const fleet = historyFleet()
    delete fleet.history?.timelines?.s1 // the fake answers 404 for it
    await open('/services/s1?tab=history', fleet)
    expect(await screen.findByRole('heading', { name: 'Could not load the history' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })
})

const NOW = new Date('2026-11-07T10:07:13Z')
const lastTimeline = (backend: Awaited<ReturnType<typeof open>>) => backend.find('GET', /^\/services\/s1\/timeline$/).at(-1)?.query

describe('History tab: the shared time window', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    localStorage.setItem('vdcm.preferences.v1.alice', JSON.stringify({ theme: 'dark', density: 'compact', timeZone: 'utc', railCollapsed: false }))
  })

  it('keeps its own 24 hours, rounded down to the hour, when there is no window, and says so', async () => {
    const backend = await open('/services/s1?tab=history')
    await screen.findByRole('list', { name: 'Service history' })
    const q = lastTimeline(backend)
    expect(q?.get('from')).toBe('2026-11-06T10:00:00.000Z')
    expect(q?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('No time window is set, so this page shows the last 24 h, 06 Nov 10:00 to now UTC')
  })

  it('reads a sliding window of the top bar: from only, hour-floored for a day or more', async () => {
    const backend = await open('/services/s1?tab=history&from=now-7d')
    await screen.findByRole('list', { name: 'Service history' })
    expect(lastTimeline(backend)?.get('from')).toBe('2026-10-31T10:00:00.000Z')
    expect(lastTimeline(backend)?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 7 d: 31 Oct 10:00 to now UTC')
  })

  it('reads a window shorter than a day without rounding it to the hour', async () => {
    const backend = await open('/services/s1?tab=history&from=now-15m')
    await screen.findByRole('list', { name: 'Service history' })
    expect(lastTimeline(backend)?.get('from')).toBe('2026-11-07T09:52:00.000Z')
  })

  it('asks for both ends of a frozen window', async () => {
    const backend = await open('/services/s1?tab=history&from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    await screen.findByRole('list', { name: 'Service history' })
    expect(lastTimeline(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(lastTimeline(backend)?.get('to')).toBe('2026-11-07T09:00:00.000Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 07 Nov 08:00–09:00 UTC.')
  })

  it('offers the old presets, this and last month included, through the pill, and cuts the months in the zone of the top bar', async () => {
    const backend = await open('/services/s1?tab=history')
    await screen.findByRole('list', { name: 'Service history' })
    await userEvent.click(screen.getByRole('button', { name: /^Time window:/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Time window' })
    for (const name of ['24 h', '7 d', '30 d', '90 d', 'This month', 'Last month']) {
      expect(within(dialog).getByRole('button', { name })).toBeInTheDocument()
    }
    await userEvent.click(within(dialog).getByRole('button', { name: 'Last month' }))
    await waitFor(() => {
      expect(lastTimeline(backend)?.get('from')).toBe('2026-10-01T00:00:00.000Z')
    })
    expect(lastTimeline(backend)?.get('to')).toBe('2026-11-01T00:00:00.000Z')
    await userEvent.click(within(dialog).getByRole('button', { name: '30 d' }))
    await waitFor(() => {
      expect(lastTimeline(backend)?.get('from')).toBe('2026-10-08T10:00:00.000Z')
    })
    expect(lastTimeline(backend)?.has('to')).toBe(false)
  })

  it('keeps the window of another tab of the same service', async () => {
    const backend = await open('/services/s1?tab=issues&from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    await userEvent.click(await screen.findByRole('tab', { name: /History/ }))
    await screen.findByRole('list', { name: 'Service history' })
    expect(lastTimeline(backend)?.get('from')).toBe('2026-11-07T08:00:00.000Z')
    expect(lastTimeline(backend)?.get('to')).toBe('2026-11-07T09:00:00.000Z')
  })

  it('does not show the "not applied yet" notice', async () => {
    await open('/services/s1?tab=history&from=now-6h')
    await screen.findByRole('list', { name: 'Service history' })
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })
})

describe('History tab: the focus view of the health band', () => {
  it('has an Expand button; the focus view is the same band, taller, with the same time in each state', async () => {
    const backend = await open('/services/s1?tab=history')
    await screen.findByRole('list', { name: 'Service history' })
    const region = screen.getByRole('region', { name: 'Health over the period' })
    const requests = backend.find('GET', /^\/services\/s1\/timeline$/).length
    await userEvent.click(within(region).getByRole('button', { name: 'Expand Health over the period' }))
    const dialog = await screen.findByRole('dialog', { name: 'Health over the period' })
    const band = within(dialog).getByRole('img', { name: /^Health over the period:/ })
    expect(band).toHaveAccessibleName(/ALARM 2 min/)
    expect(band).toHaveAccessibleName(/NOT MONITORED 8 h 00 min/)
    expect(band.querySelectorAll('[data-band]')).toHaveLength(4)
    expect(band).toHaveClass('h-20')
    expect(within(dialog).queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    // The page's own band is the small one, and nothing was asked again.
    expect(within(region).getByRole('img', { hidden: true, name: /^Health over the period:/ })).toHaveClass('h-6')
    expect(backend.find('GET', /^\/services\/s1\/timeline$/)).toHaveLength(requests)
    const link = within(dialog).getByRole('link', { name: 'Open in new tab' })
    expect(link.getAttribute('href')).toMatch(/^\/chart\/service\/s1\/health-band\?/)
    expect(new URL(link.getAttribute('href') ?? '', 'http://x').searchParams.get('from')).toBe('now-24h')
  })

  it('opens for an address that carries it, and closes with Esc', async () => {
    await open('/services/s1?tab=history&focus=health-band')
    expect(await screen.findByRole('dialog', { name: 'Health over the period' })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('has a page of its own: the band in the window of the address, with Back to the History tab', async () => {
    const backend = createFakeBackend(historyFleet())
    renderApp('/chart/service/s1/health-band?tab=history&from=now-6h', backend)
    expect(await screen.findByRole('heading', { level: 1, name: 'Health over the period' })).toBeInTheDocument()
    const band = await screen.findByRole('img', { name: /^Health over the period:/ })
    expect(band).toHaveClass('h-20')
    expect(screen.getByTestId('page-range')).toHaveTextContent(/6 h/)
    expect(screen.getByRole('link', { name: 'Back to History' }).getAttribute('href')).toMatch(/^\/services\/s1\?tab=history/)
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
  })

  it('says so on its page when nothing was recorded, and "Chart not found" for a device', async () => {
    const backend = createFakeBackend(historyFleet())
    renderApp('/chart/service/s3/health-band', backend)
    expect(await screen.findByRole('heading', { level: 2, name: 'No health history in this window' })).toBeInTheDocument()
    cleanup()
    renderApp('/chart/device/a/health-band', createFakeBackend(historyFleet()))
    expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
  })
})
