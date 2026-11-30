import { QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory, type RouterHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import type { Session } from '@/api/session'
import { createAppRouter } from '@/app/router'
import { rememberWindow } from '@/lib/timeWindow/storage'
import { absoluteSpec, liveSpec } from '@/lib/timeWindow/spec'
import { pageTime } from './timeSupport'

const NOW = new Date('2026-11-07T10:00:00Z')
const session: Session = { user: { id: 'u1', username: 'alice', displayName: 'Alice' }, role: 'admin', csrfToken: 'c' }
const original = process.env.TZ

function prefs(timeZone: 'utc' | 'local') {
  localStorage.setItem('vdcm.preferences.v1.alice', JSON.stringify({ theme: 'dark', density: 'compact', timeZone, railCollapsed: false }))
}

async function mount(path: string): Promise<{ router: ReturnType<typeof createAppRouter>; history: RouterHistory }> {
  vi.stubGlobal(
    'fetch',
    vi.fn<typeof fetch>((input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.pathname : input.url
      return Promise.resolve(url.endsWith('/auth/session') ? Response.json(session) : new Response(null, { status: 404 }))
    }),
  )
  const queryClient = createQueryClient(() => undefined)
  const history = createMemoryHistory({ initialEntries: [path] })
  const router = createAppRouter(queryClient, history)
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await screen.findByRole('navigation', { name: 'Primary' })
  return { router, history }
}

const pill = () => screen.getByRole('button', { name: /^Time window:/ })
const search = (router: { state: { location: { search: unknown } } }) => router.state.location.search as Record<string, unknown>

async function open(user: ReturnType<typeof userEvent.setup>) {
  await user.click(pill())
  return screen.getByRole('dialog', { name: 'Time window' })
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(NOW)
  prefs('utc')
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  sessionStorage.clear()
  if (original === undefined) delete process.env.TZ
  else process.env.TZ = original
})

describe('the pill', () => {
  it('shows the page default, dimmed text only on pages that do not use a window', async () => {
    await mount('/alarms')
    expect(pill()).toHaveTextContent('Open now')
    expect(pill()).toHaveAttribute('title', expect.stringContaining('uses its own default'))
    expect(pill().className).not.toContain('opacity-60')
  })

  it('is dimmed with an explanation on a page that shows current state, and still keeps the window', async () => {
    const { router } = await mount('/services?from=now-6h')
    expect(pill()).toHaveTextContent('Live · Last 6 h')
    expect(pill()).toHaveAccessibleName('Time window: Live · Last 6 h (not used on this page)')
    expect(pill()).toHaveAttribute('title', 'This page shows current state. Your window is kept for Alarms and Metrics.')
    expect(pill().className).toContain('opacity-60')
    expect(search(router).from).toBe('now-6h')
  })

  it('says Frozen with the range in the zone of the top bar, and the toggle changes only the text', async () => {
    process.env.TZ = 'Europe/Berlin'
    const user = userEvent.setup()
    const { router } = await mount('/alarms?from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    expect(pill()).toHaveTextContent('Frozen · 07 Nov 08:00–09:00 UTC')
    await user.click(screen.getByRole('button', { name: /Time zone: UTC/ }))
    expect(pill()).toHaveTextContent('Frozen · 07 Nov 09:00–10:00 Local')
    expect(search(router)).toMatchObject({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T09:00:00Z' })
  })

  it('is on every page, including Login-free pages with no window support', async () => {
    await mount('/alarm-audit')
    expect(pill()).toHaveTextContent('Time window')
    expect(pill()).toHaveAttribute('title', expect.stringContaining('no time range'))
  })
})

describe('the popover', () => {
  it('opens as a dialog with focus inside, closes on Escape and gives focus back', async () => {
    const user = userEvent.setup()
    await mount('/alarms')
    expect(pill()).toHaveAttribute('aria-expanded', 'false')
    const dialog = await open(user)
    expect(pill()).toHaveAttribute('aria-expanded', 'true')
    expect(dialog.contains(document.activeElement)).toBe(true)
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(pill()).toHaveFocus()
  })

  it('closes on a click outside, and on the close button', async () => {
    const user = userEvent.setup()
    await mount('/alarms')
    await open(user)
    await user.click(screen.getByRole('heading', { name: 'Alarms' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await open(user)
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('a preset sets a live window and pushes history so Back undoes it', async () => {
    const user = userEvent.setup()
    const { router, history } = await mount('/alarms')
    const dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: '6 h' }))
    expect(search(router).from).toBe('now-6h')
    expect(search(router).to).toBeUndefined()
    expect(pill()).toHaveTextContent('Live · Last 6 h')
    expect(history.length).toBe(2)
    expect(within(screen.getByRole('dialog')).getByRole('button', { name: '6 h' })).toHaveAttribute('aria-pressed', 'true')
    await act(async () => {
      history.back()
      await router.invalidate()
    })
    await waitFor(() => { expect(pill()).toHaveTextContent('Open now') })
  })

  it('keeps the page\'s other filters when the window changes', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/vdcms?q=abc')
    const dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: '24 h' }))
    expect(search(router)).toMatchObject({ q: 'abc', from: 'now-24h' })
  })

  it('applies a custom range typed in the app zone and echoes UTC under local inputs', async () => {
    process.env.TZ = 'Europe/Berlin'
    prefs('local')
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    const dialog = await open(user)
    const form = within(dialog).getByRole('form', { name: 'Custom range' })
    const from = within(form).getByLabelText('From')
    const to = within(form).getByLabelText('To')
    fireEvent.click(within(form).getByLabelText('Ends now (live)'))
    fireEvent.change(from, { target: { value: '2026-11-07T09:00' } })
    fireEvent.change(to, { target: { value: '2026-11-07T10:30' } })
    expect(within(form).getByText('= 07 Nov 08:00 UTC')).toBeInTheDocument()
    expect(within(form).getByText('= 07 Nov 09:30 UTC')).toBeInTheDocument()
    await user.click(within(form).getByRole('button', { name: 'Apply' }))
    expect(search(router)).toMatchObject({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T09:30:00Z' })
    expect(pill()).toHaveTextContent('Frozen · 07 Nov 09:00–10:30 Local')
  })

  it('warns about the hour that repeats when clocks go back', async () => {
    process.env.TZ = 'Europe/Berlin'
    prefs('local')
    const user = userEvent.setup()
    await mount('/alarms')
    const dialog = await open(user)
    fireEvent.change(within(dialog).getByLabelText('From'), { target: { value: '2026-10-25T02:30' } })
    expect(within(dialog).getByText(/This hour happens twice; using the first \(25 Oct 00:30 UTC\)/)).toBeInTheDocument()
  })

  it('rejects an end before the start and a window under a minute, and changes nothing', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    const dialog = await open(user)
    fireEvent.click(within(dialog).getByLabelText('Ends now (live)'))
    fireEvent.change(within(dialog).getByLabelText('From'), { target: { value: '2026-11-07T09:00' } })
    fireEvent.change(within(dialog).getByLabelText('To'), { target: { value: '2026-11-07T08:00' } })
    await user.click(within(dialog).getByRole('button', { name: 'Apply' }))
    expect(within(dialog).getByRole('alert')).toHaveTextContent('The start must be before the end.')
    fireEvent.change(within(dialog).getByLabelText('To'), { target: { value: '2026-11-07T09:00' } })
    await user.click(within(dialog).getByRole('button', { name: 'Apply' }))
    expect(within(dialog).getByRole('alert')).toHaveTextContent('start must be before')
    expect(search(router).from).toBeUndefined()
  })

  it('Ends now makes a "since" window that keeps sliding', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    const dialog = await open(user)
    fireEvent.change(within(dialog).getByLabelText('From'), { target: { value: '2026-11-07T08:00' } })
    await user.click(within(dialog).getByRole('button', { name: 'Apply' }))
    expect(search(router)).toMatchObject({ from: '2026-11-07T08:00:00Z' })
    expect(search(router).to).toBeUndefined()
    expect(pill()).toHaveTextContent('Live · Since 07 Nov 08:00 UTC')
  })

  it('calendar presets are cut in the app zone and frozen', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    let dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: 'Yesterday' }))
    expect(search(router)).toMatchObject({ from: '2026-11-06T00:00:00Z', to: '2026-11-07T00:00:00Z' })
    dialog = screen.getByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'This month' }))
    expect(search(router)).toMatchObject({ from: '2026-11-01T00:00:00Z', to: '2026-11-07T10:00:00Z' })
    await user.click(within(dialog).getByRole('button', { name: 'Last month' }))
    expect(search(router)).toMatchObject({ from: '2026-10-01T00:00:00Z', to: '2026-11-01T00:00:00Z' })
  })

  it('shifts, zooms out, makes absolute and goes back to live', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms?from=now-1h')
    const dialog = await open(user)
    const settle = async (expected: Record<string, unknown>) => {
      await waitFor(() => { expect(search(router)).toMatchObject(expected) })
    }
    expect(within(dialog).getByRole('button', { name: 'Shift forward by half the window' })).toBeDisabled()
    await user.click(within(dialog).getByRole('button', { name: 'Zoom out ×2' }))
    await settle({ from: 'now-2h' })
    await user.click(within(dialog).getByRole('button', { name: 'Make absolute' }))
    await settle({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T10:00:00Z' })
    expect(pill()).toHaveTextContent('Frozen')
    await user.click(within(dialog).getByRole('button', { name: 'Shift back by half the window' }))
    await settle({ from: '2026-11-07T07:00:00Z', to: '2026-11-07T09:00:00Z' })
    await user.click(within(dialog).getByRole('button', { name: 'Shift back by half the window' }))
    await settle({ from: '2026-11-07T06:00:00Z', to: '2026-11-07T08:00:00Z' })
    await user.click(within(dialog).getByRole('button', { name: 'Shift forward by half the window' }))
    await settle({ from: '2026-11-07T07:00:00Z', to: '2026-11-07T09:00:00Z' })
    // Forward again would pass now: the window becomes a live one of the same length.
    await user.click(within(dialog).getByRole('button', { name: 'Shift forward by half the window' }))
    await settle({ from: 'now-2h' })
    expect(search(router).to).toBeUndefined()
    await user.click(within(dialog).getByRole('button', { name: 'Shift back by half the window' }))
    await settle({ from: '2026-11-07T07:00:00Z', to: '2026-11-07T09:00:00Z' })
    await user.click(within(dialog).getByRole('button', { name: 'Back to live' }))
    await settle({ from: 'now-2h' })
  })

  it('actions called in quick succession build on each other, not on the old URL', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms?from=now-1h')
    const dialog = await open(user)
    const zoom = within(dialog).getByRole('button', { name: 'Zoom out ×2' })
    fireEvent.click(zoom)
    fireEvent.click(zoom)
    await waitFor(() => { expect(search(router).from).toBe('now-4h') })
  })

  it('Clear window releases the window', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms?from=now-1h')
    const dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: 'Clear window' }))
    expect(search(router).from).toBeUndefined()
    expect(pill()).toHaveTextContent('Open now')
  })

  it('lists previous windows (newest first, not the current one) and applies one on click', async () => {
    rememberWindow('alice', liveSpec(900))
    rememberWindow('alice', absoluteSpec(Date.parse('2026-11-05T09:00:00Z'), Date.parse('2026-11-05T10:00:00Z')))
    const user = userEvent.setup()
    const { router } = await mount('/alarms?from=now-6h')
    const dialog = await open(user)
    const list = within(within(dialog).getByRole('region', { name: 'Previous windows' })).getAllByRole('button')
    expect(list.map((b) => b.textContent)).toEqual(['05 Nov 09:00–10:00 UTC (frozen)', 'Last 15 min (live)'])
    await user.click(list[0] as HTMLElement)
    expect(search(router)).toMatchObject({ from: '2026-11-05T09:00:00Z', to: '2026-11-05T10:00:00Z' })
    // The window just left joins the list when it is chosen again.
    expect((JSON.parse(sessionStorage.getItem('vdcm.window.v1.alice') ?? '{}') as { recent: unknown[] }).recent[0]).toEqual({ from: '2026-11-05T09:00:00Z', to: '2026-11-05T10:00:00Z' })
  })

  it('copies the link and the range', async () => {
    const writeText = vi.fn(() => Promise.resolve())
    const user = userEvent.setup()
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    await mount('/alarms?from=now-6h')
    const dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: 'Copy range' }))
    expect(writeText).toHaveBeenLastCalledWith('now-6h/now')
    expect(await within(dialog).findByText('Range copied.')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Copy link' }))
    expect(writeText).toHaveBeenCalledTimes(2)
  })

  it('shows the text to copy by hand when the clipboard is not available', async () => {
    const writeText = vi.fn(() => Promise.reject(new Error('denied')))
    const user = userEvent.setup()
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    await mount('/alarms?from=now-6h')
    const dialog = await open(user)
    await user.click(within(dialog).getByRole('button', { name: 'Copy range' }))
    expect(await within(dialog).findByLabelText('Text to copy')).toHaveValue('now-6h/now')
  })

  it('pastes a range with Enter, and says what is wrong with text that is no range', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    const dialog = await open(user)
    const box = within(dialog).getByLabelText('Paste range')
    await user.type(box, 'hello{Enter}')
    expect(within(dialog).getByText(/That is not a range/)).toBeInTheDocument()
    await user.clear(box)
    await user.type(box, '2026-11-07T08:00:00Z/2026-11-07T09:00:00Z{Enter}')
    expect(search(router)).toMatchObject({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T09:00:00Z' })
    expect(within(dialog).getByText('Range applied.')).toBeInTheDocument()
  })

  it('is operable from the keyboard alone: Tab reaches the presets, Space applies one', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/alarms')
    pill().focus()
    await user.keyboard('{Enter}')
    const dialog = screen.getByRole('dialog')
    expect(dialog.contains(document.activeElement)).toBe(true)
    // Focus starts on the first preset: 15 min.
    expect(document.activeElement).toHaveTextContent('15 min')
    await user.keyboard('{Tab}{Tab} ') // 1 h, 6 h
    expect(search(router).from).toBe('now-6h')
  })
})

describe('the strip', () => {
  it('is absent in normal states', async () => {
    await mount('/services?from=now-6h')
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })

  it('reminds of an old frozen window and offers Back to live and Clear', async () => {
    const user = userEvent.setup()
    const { router } = await mount('/services?from=2026-11-04T09:00:00Z&to=2026-11-04T10:00:00Z')
    const strip = screen.getByRole('region', { name: 'Time window notice' })
    expect(strip).toHaveTextContent('Frozen 04 Nov 09:00–10:00 UTC · 3 d ago')
    await user.click(within(strip).getByRole('button', { name: 'Back to live' }))
    expect(search(router).from).toBe('now-1h')
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })

  it('does not nag about a frozen window that ends within the hour', async () => {
    await mount('/services?from=2026-11-07T09:00:00Z&to=2026-11-07T09:30:00Z')
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })

  it('says when a window page does not apply the window yet', async () => {
    // Pages flip `adopted` one by one; test with whichever window page is still waiting (nothing to test when all have).
    const waiting = (
      [
        ['/reports', undefined],
        ['/services/s1', 'history'],
        ['/notifications', 'deliveries'],
        ['/admin', 'audit-log'],
      ] as const
    ).find(([path, tab]) => {
      const row = pageTime(path, tab)
      return row?.support === 'window' && !row.adopted
    })
    if (!waiting) return
    const user = userEvent.setup()
    const { router } = await mount(`${waiting[0]}?${waiting[1] ? `tab=${waiting[1]}&` : ''}from=now-6h`)
    const strip = screen.getByRole('region', { name: 'Time window notice' })
    expect(strip).toHaveTextContent('This page does not apply the time window yet.')
    await user.click(within(strip).getByRole('button', { name: 'Clear window' }))
    expect(search(router).from).toBeUndefined()
  })

  it('says when the window is cut to what the page can show, keeping the newest end', async () => {
    await mount('/services/s1?tab=metrics&from=now-90d')
    expect(screen.getByRole('region', { name: 'Time window notice' })).toHaveTextContent('This page shows at most 31 d: 07 Oct 10:00 – 07 Nov 10:00 UTC.')
  })

  it('stays quiet when the window fits the page, and on pages that apply the window', async () => {
    await mount('/alarms?from=now-90d')
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })
})
