import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import type { Session } from '@/api/session'
import { storageKey } from '@/features/trail/storage'
import { createAppRouter } from './router'

const session = (role: Session['role'], username: string): Session => ({
  user: { id: `id-${username}`, username, displayName: username },
  role,
  csrfToken: 'csrf-1',
})

function mockApi(role: Session['role'] = 'admin', username = 'alice') {
  vi.stubGlobal(
    'fetch',
    vi.fn<typeof fetch>((input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.pathname : input.url
      return Promise.resolve(url.endsWith('/auth/session') ? Response.json(session(role, username)) : new Response(null, { status: 404 }))
    }),
  )
}

async function mount(initialPath: string) {
  const queryClient = createQueryClient(() => undefined)
  const history = createMemoryHistory({ initialEntries: [initialPath] })
  const router = createAppRouter(queryClient, history)
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await screen.findByRole('navigation', { name: 'Primary' })
  return { router, queryClient }
}

/** matchMedia that answers the trail's width query and lets a test change the answer. */
function fakeWidth(initial: boolean) {
  let wide = initial
  const listeners = new Set<() => void>()
  vi.stubGlobal('matchMedia', (query: string) => ({
    get matches() {
      return wide
    },
    media: query,
    addEventListener: (_: string, fn: () => void) => listeners.add(fn),
    removeEventListener: (_: string, fn: () => void) => listeners.delete(fn),
  }))
  return (next: boolean) => {
    wide = next
    act(() => {
      listeners.forEach((fn) => {
        fn()
      })
    })
  }
}

const bar = () => screen.getByRole('navigation', { name: 'Recent places' })
const chips = () => within(bar()).queryAllByRole('link').map((a) => a.getAttribute('aria-label'))
const stored = (user = 'alice') => (JSON.parse(localStorage.getItem(storageKey(user)) ?? '{"entries":[]}') as { entries: { url: string }[] }).entries.map((e) => e.url)
const go = (router: { history: { push: (url: string) => void } }, url: string) => {
  act(() => {
    router.history.push(url)
  })
}
const hrefOf = (router: { state: { location: { href: string } } }) => router.state.location.href

// The router writes list values as JSON (validateAlarmsSearch makes severity a list), so that is the form that is saved.
const ALARMS_URL = '/alarms?state=open&severity=%5B%22critical%22%5D&from=now-6h&tags=lab'
const ALARMS = 'Alarms · tag lab · state open · severity critical · last 6 h'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('recent places: recording', () => {
  it('records the place after the debounce, with its filters, and keeps it in localStorage', async () => {
    mockApi()
    await mount(ALARMS_URL)
    await waitFor(() => { expect(chips()).toEqual([ALARMS]) })
    expect(stored()).toEqual([ALARMS_URL])
    expect(within(bar()).getByRole('link', { name: ALARMS })).toHaveAttribute('aria-current', 'page')
  })

  it('adds new places last, oldest first, and evicts the oldest beyond five', async () => {
    mockApi()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    for (const url of ['/services?state=ALARM', '/alarms', '/devices', '/reports']) {
      go(router, url)
      await waitFor(() => { expect(chips().length).toBeGreaterThan(0); expect(stored().at(-1)).toBe(url) })
    }
    expect(chips()).toEqual(['Overview', 'Services · state ALARM', 'Alarms · open now', 'Devices', 'Reports'])
    go(router, '/alarms?view=incidents')
    await waitFor(() => { expect(chips().at(-1)).toBe('Alarms › Incidents · open now') })
    expect(chips()).toEqual(['Services · state ALARM', 'Alarms · open now', 'Devices', 'Reports', 'Alarms › Incidents · open now'])
  })

  it('updates a known place in its position instead of adding one (changing a filter on the same page)', async () => {
    mockApi()
    const { router } = await mount('/alarms')
    await waitFor(() => { expect(chips()).toEqual(['Alarms · open now']) })
    go(router, '/services')
    await waitFor(() => { expect(chips()).toHaveLength(2) })
    go(router, '/alarms?q=srt')
    await waitFor(() => { expect(chips()).toEqual(['Alarms · open now · “srt”', 'Services']) })
    expect(stored()).toEqual(['/alarms?q=srt', '/services'])
  })

  it('records once for rapid changes (typing in a filter, redirect hops)', async () => {
    mockApi()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    for (const url of ['/services', '/alarms', '/devices', '/alarms?q=s', '/alarms?q=sr', '/alarms?q=srt']) go(router, url)
    await waitFor(() => { expect(chips()).toEqual(['Overview', 'Alarms · open now · “srt”']) })
  })

  it('does not record an old /vdcms path, only where it redirects to', async () => {
    mockApi()
    await mount('/vdcms?q=x')
    await waitFor(() => { expect(chips()).toEqual(['Devices · “x”']) })
    expect(stored()).toEqual(['/devices?q=x'])
  })

  it('does not record a 404', async () => {
    mockApi()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    go(router, '/no/such/page')
    await new Promise((r) => setTimeout(r, 450))
    expect(stored()).toEqual(['/'])
  })

  it('does not put a place back that left the trail (another tab moved on) when the page polls its data', async () => {
    mockApi()
    const { queryClient } = await mount('/alarms')
    await waitFor(() => { expect(chips()).toEqual(['Alarms · open now']) })
    localStorage.setItem(storageKey('alice'), JSON.stringify({ entries: [{ url: '/reports', title: 'Reports', summary: '', at: 1 }] }))
    act(() => {
      queryClient.setQueryData(['poll'], { n: 1 })
    })
    await new Promise((r) => setTimeout(r, 450))
    expect(stored()).toEqual(['/reports'])
  })

  it('upgrades "Service <id>" to the name once the detail query has loaded', async () => {
    mockApi()
    const { router, queryClient } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    go(router, '/services/s1?tab=metrics&from=now-6h')
    await waitFor(() => { expect(chips().at(-1)).toBe('Service s1 › Metrics · last 6 h') })
    act(() => {
      queryClient.setQueryData(['services', 'detail', 's1'], { service: { id: 's1', name: 'Halcyon Channel', health: 'OK', healthSince: '2026-11-08T10:00:00Z', protected: false, functions: [], vdcms: [], alarmCount: 0, tags: [] }, members: [] })
    })
    await waitFor(() => { expect(chips().at(-1)).toBe('Halcyon Channel › Metrics · last 6 h') })
    expect(chips()).toHaveLength(2)
  })
})

describe('recent places: going back and forth', () => {
  it('a chip opens its place with the filters, window and tags it was saved with, and the strip does not move', async () => {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount(ALARMS_URL)
    await waitFor(() => { expect(chips()).toEqual([ALARMS]) })
    await user.click(screen.getByRole('link', { name: 'Services' })) // the rail: keeps from and tags, not the Alarms filters
    await waitFor(() => { expect(chips()).toHaveLength(2) })
    expect(hrefOf(router)).toBe('/services?from=now-6h&tags=lab')
    go(router, '/services?from=now-1h&tags=dallas')
    await waitFor(() => { expect(stored().at(-1)).toBe('/services?from=now-1h&tags=dallas') })
    const before = chips()

    await user.click(within(bar()).getByRole('link', { name: ALARMS }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(hrefOf(router)).toBe(ALARMS_URL) // its own severity, window and tags: now the current ones
    await waitFor(() => { expect(within(bar()).getByRole('link', { name: ALARMS })).toHaveAttribute('aria-current', 'page') })
    await new Promise((r) => setTimeout(r, 450))
    expect(chips()).toEqual(before) // nothing reordered, nothing dropped
    expect(stored()).toEqual([ALARMS_URL, '/services?from=now-1h&tags=dallas'])

    await user.click(within(bar()).getByRole('link', { name: /^Services/ }))
    await waitFor(() => { expect(hrefOf(router)).toBe('/services?from=now-1h&tags=dallas') })
    expect(chips()).toEqual(before)
  })

  it('tells what a chip restores in its tooltip', async () => {
    mockApi()
    await mount(ALARMS_URL)
    const chip = await within(await screen.findByRole('navigation', { name: 'Recent places' })).findByRole('link', { name: ALARMS })
    expect(chip.getAttribute('title')).toContain('Restores filters, time window and tags')
    expect(chip.getAttribute('title')).toContain('Severity: critical')
    expect(chip).toHaveAttribute('href', ALARMS_URL)
  })

  it('removes one place with its cross; the current place has none', async () => {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    expect(within(bar()).queryByRole('button', { name: /^Remove/ })).toBeNull()
    go(router, '/services')
    await waitFor(() => { expect(chips()).toEqual(['Overview', 'Services']) })
    expect(within(bar()).queryByRole('button', { name: 'Remove Services from the trail' })).toBeNull()
    await user.click(within(bar()).getByRole('button', { name: 'Remove Overview from the trail' }))
    expect(chips()).toEqual(['Services'])
    expect(stored()).toEqual(['/services'])
    expect(hrefOf(router)).toBe('/services')
  })
})

describe('recent places: the list', () => {
  it('Clear trail empties the list and leaves the place you are on', async () => {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    go(router, '/services')
    await waitFor(() => { expect(chips()).toEqual(['Overview', 'Services']) })
    await user.click(screen.getByRole('button', { name: 'Recent places' }))
    const menu = await screen.findByRole('menu', { name: 'Recent places' })
    expect(within(menu).getAllByRole('menuitem').map((i) => i.getAttribute('aria-label') ?? i.textContent)).toEqual(['Services', 'Overview', 'Remove Overview from the trail', 'Clear trail'])
    await user.click(within(menu).getByRole('menuitem', { name: 'Clear trail' }))
    await waitFor(() => { expect(chips()).toEqual(['Services']) })
    expect(stored()).toEqual(['/services'])
  })

  it('g r opens the list', async () => {
    mockApi()
    const user = userEvent.setup()
    await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    await user.keyboard('gr')
    const menu = await screen.findByRole('menu', { name: 'Recent places' })
    expect(within(menu).getByText('Overview')).toBeInTheDocument()
    expect(within(menu).getByText('Restores filters, time window and tags.')).toBeInTheDocument()
  })
})

describe('recent places: narrow screens', () => {
  it('shows one "Recent" dropdown instead of the chips, and the list opens the places with their filters', async () => {
    fakeWidth(false)
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount(ALARMS_URL)
    const trigger = await screen.findByRole('button', { name: 'Recent places' })
    expect(trigger).toHaveTextContent('Recent')
    expect(chips()).toEqual([]) // no chip links in the bar
    go(router, '/services')
    await waitFor(() => { expect(stored()).toHaveLength(2) })

    await user.click(trigger)
    const menu = await screen.findByRole('menu', { name: 'Recent places' })
    expect(menu.className).toContain('w-[calc(100vw-1rem)]') // full width at 375 px
    const rows = within(menu).getAllByRole('menuitem')
    expect(rows[0]).toHaveAttribute('aria-current', 'page') // newest first; Services is where we are
    await user.click(within(menu).getByRole('menuitem', { name: new RegExp(`^${ALARMS.slice(0, 6)}`) }))
    await waitFor(() => { expect(hrefOf(router)).toBe(ALARMS_URL) })
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('removes a place from the list and keeps the list open', async () => {
    fakeWidth(false)
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/')
    await waitFor(() => { expect(stored()).toEqual(['/']) })
    go(router, '/services')
    await waitFor(() => { expect(stored()).toHaveLength(2) })
    await user.click(await screen.findByRole('button', { name: 'Recent places' }))
    const menu = await screen.findByRole('menu', { name: 'Recent places' })
    await user.click(within(menu).getByRole('menuitem', { name: 'Remove Overview from the trail' }))
    expect(stored()).toEqual(['/services'])
    expect(screen.getByRole('menu', { name: 'Recent places' })).toBeInTheDocument()
  })

  it('follows the screen width when it changes', async () => {
    const setWide = fakeWidth(true)
    mockApi()
    await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    setWide(false)
    expect(chips()).toEqual([])
    expect(screen.getByRole('button', { name: 'Recent places' })).toBeInTheDocument()
    setWide(true)
    expect(chips()).toEqual(['Overview'])
  })
})

describe('recent places: keyboard', () => {
  async function threePlaces() {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    go(router, '/services?state=ALARM')
    await waitFor(() => { expect(chips()).toHaveLength(2) })
    go(router, '/alarms?q=srt')
    await waitFor(() => { expect(chips()).toHaveLength(3) })
    return { user, router }
  }

  it('alt+← and alt+→ step through the strip without changing it', async () => {
    const { user, router } = await threePlaces()
    const before = chips()
    await user.keyboard('{Alt>}{ArrowLeft}{/Alt}')
    await waitFor(() => { expect(hrefOf(router)).toBe('/services?state=ALARM') })
    await user.keyboard('{Alt>}{ArrowLeft}{/Alt}')
    await waitFor(() => { expect(hrefOf(router)).toBe('/') })
    await user.keyboard('{Alt>}{ArrowLeft}{/Alt}') // at the start: stays
    expect(hrefOf(router)).toBe('/')
    await user.keyboard('{Alt>}{ArrowRight}{/Alt}')
    await waitFor(() => { expect(hrefOf(router)).toBe('/services?state=ALARM') })
    await user.keyboard('{Alt>}{ArrowRight}{/Alt}')
    await waitFor(() => { expect(hrefOf(router)).toBe('/alarms?q=srt') })
    await user.keyboard('{Alt>}{ArrowRight}{/Alt}') // at the end: stays
    expect(hrefOf(router)).toBe('/alarms?q=srt')
    await new Promise((r) => setTimeout(r, 450))
    expect(chips()).toEqual(before)
  })

  it('is ignored while typing in a field', async () => {
    const { user, router } = await threePlaces()
    await user.click(document.getElementById('global-search') as HTMLElement)
    await user.keyboard('{Alt>}{ArrowLeft}{/Alt}')
    expect(hrefOf(router)).toBe('/alarms?q=srt')
  })
})

describe('recent places: who sees what', () => {
  it('shows a returning user the trail they left, before they navigate', async () => {
    localStorage.setItem(storageKey('alice'), JSON.stringify({ entries: [{ url: '/devices?health=ALARM', title: 'Devices · health ALARM', summary: 'Health: ALARM', at: 1 }] }))
    mockApi()
    await mount('/')
    expect(chips()).toEqual(['Devices · health ALARM'])
    await waitFor(() => { expect(chips()).toEqual(['Devices · health ALARM', 'Overview']) })
  })

  it('keeps users apart', async () => {
    localStorage.setItem(storageKey('bob'), JSON.stringify({ entries: [{ url: '/reports', title: 'Reports', summary: '', at: 1 }] }))
    mockApi('admin', 'alice')
    await mount('/')
    await waitFor(() => { expect(chips()).toEqual(['Overview']) })
    expect(stored('alice')).toEqual(['/'])
    expect(stored('bob')).toEqual(['/reports'])
  })

  it('leaves out stored places this role cannot open', async () => {
    localStorage.setItem(
      storageKey('alice'),
      JSON.stringify({
        entries: [
          { url: '/admin?tab=users', title: 'Admin › Users', summary: '', at: 1 },
          { url: '/notifications', title: 'Notifications', summary: '', at: 1 },
          { url: '/reports', title: 'Reports', summary: '', at: 1 },
          { url: 'https://evil.example/', title: 'Evil', summary: '', at: 1 },
        ],
      }),
    )
    mockApi('viewer', 'alice')
    await mount('/')
    expect(chips()).toEqual(['Reports'])
    await waitFor(() => { expect(chips()).toEqual(['Reports', 'Overview']) })
  })

  it('carries on with a corrupt stored trail', async () => {
    localStorage.setItem(storageKey('alice'), '][')
    mockApi()
    await mount('/alarms')
    await waitFor(() => { expect(chips()).toEqual(['Alarms · open now']) })
  })
})
