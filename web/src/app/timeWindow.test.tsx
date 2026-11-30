import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import type { Session } from '@/api/session'
import { validateServiceDetailSearch } from '@/features/services/search'
import { validateDetailSearch } from '@/features/vdcms/search'
import { saveCurrentWindow, loadMirroredWindow } from '@/lib/timeWindow/storage'
import { liveSpec, absoluteSpec, formatWindow } from '@/lib/timeWindow/spec'
import { createAppRouter } from './router'

const session = (role: Session['role']): Session => ({
  user: { id: 'u1', username: 'alice', displayName: 'Alice' },
  role,
  csrfToken: 'csrf-1',
})

function mockApi(role: Session['role'] = 'admin') {
  const fn = vi.fn<typeof fetch>((input) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.pathname : input.url
    return Promise.resolve(url.endsWith('/auth/session') ? Response.json(session(role)) : new Response(null, { status: 404 }))
  })
  vi.stubGlobal('fetch', fn)
  return fn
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
  return { router, history }
}

const urlsOf = (fn: ReturnType<typeof mockApi>) =>
  fn.mock.calls.map(([u]) => (typeof u === 'string' ? u : u instanceof URL ? u.href : u.url))

const href = (router: { state: { location: { href: string } } }) => router.state.location.href

afterEach(() => {
  vi.unstubAllGlobals()
  sessionStorage.clear()
})

describe('the window stays in the URL', () => {
  it('survives a tab change made with navigate({search: validate…({tab})}), which replaces the whole search', async () => {
    mockApi()
    const { router } = await mount('/services/s1?from=now-6h&tab=metrics')
    await act(() => router.navigate({ to: '/services/$id', params: { id: 's1' }, search: validateServiceDetailSearch({ tab: 'path' }), replace: true }))
    expect(href(router)).toBe('/services/s1?tab=path&from=now-6h')
    await act(() => router.navigate({ to: '/devices/$id', params: { id: 'v1' }, search: validateDetailSearch({ tab: 'alarms' }) }))
    expect(href(router)).toBe('/devices/v1?tab=alarms&from=now-6h')
  })

  it('survives a click on a sidebar link, and the links carry it in their href', async () => {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/?from=2026-11-07T09:00:00Z&to=2026-11-07T10:00:00Z')
    const alarms = screen.getByRole('link', { name: 'Alarms' })
    expect(alarms).toHaveAttribute('href', '/alarms?from=2026-11-07T09%3A00%3A00Z&to=2026-11-07T10%3A00%3A00Z')
    await user.click(alarms)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(router.state.location.search).toMatchObject({ from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
    await user.click(screen.getByRole('link', { name: 'Services' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(href(router)).toContain('from=2026-11-07T09%3A00%3A00Z')
  })

  it('survives the shortcut navigation and an Admin tab click', async () => {
    mockApi()
    const user = userEvent.setup()
    const { router } = await mount('/admin?from=now-1h')
    await user.click(await screen.findByRole('tab', { name: 'Users' }))
    await waitFor(() => { expect(href(router)).toContain('tab=users') })
    expect(href(router)).toContain('from=now-1h')
    await user.keyboard('gs')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(href(router)).toBe('/services?from=now-1h')
  })

  it('is replaced when a navigation sets it, and removed when it explicitly clears it', async () => {
    mockApi()
    const { router } = await mount('/services?from=now-1h')
    await act(() => router.navigate({ to: '/services', search: { from: 'now-6h' } }))
    expect(href(router)).toBe('/services?from=now-6h')
    await act(() => router.navigate({ to: '/services', search: { from: undefined, to: undefined } }))
    expect(href(router)).toBe('/services')
    await act(() => router.navigate({ to: '/alarms' }))
    expect(href(router)).toBe('/alarms')
  })

  it('drops unusable values instead of carrying them around', async () => {
    mockApi()
    const { router } = await mount('/services?from=nonsense&to=2026-11-07T10:00:00Z')
    const search = router.state.matches.at(-1)?.search as Record<string, unknown>
    expect(search.from).toBeUndefined()
    expect(search.to).toBeUndefined()
    await act(() => router.navigate({ to: '/alarms' }))
    expect(href(router)).not.toContain('from=')
  })
})

describe('Alarms reads the shared window as its time filter', () => {
  const alarmUrls = (fn: ReturnType<typeof mockApi>) =>
    urlsOf(fn)
      .filter((u) => u.includes('/api/v1/alarms') || u.includes('/api/v1/incidents'))
      .map((u) => new URL(u, 'http://localhost'))

  it('turns a live relative window into an absolute `from` at every fetch, with state=all', async () => {
    const fn = mockApi()
    const before = Date.now()
    await mount('/alarms?from=now-6h')
    await waitFor(() => { expect(alarmUrls(fn).length).toBeGreaterThan(0) })
    for (const url of alarmUrls(fn)) {
      expect(url.href).not.toContain('now-6h')
      expect(Date.parse(url.searchParams.get('from') ?? '')).toBeGreaterThan(before - 6 * 3_600_000 - 5_000)
      expect(url.searchParams.has('to')).toBe(false)
      expect(url.searchParams.get('state')).toBe('all')
    }
  })

  it('sends a frozen window as both ends', async () => {
    const fn = mockApi()
    await mount('/alarms?from=2026-11-07T09:00:00Z&to=2026-11-07T10:00:00Z')
    await waitFor(() => {
      expect(alarmUrls(fn).some((u) => u.searchParams.get('from') === '2026-11-07T09:00:00Z' && u.searchParams.get('to') === '2026-11-07T10:00:00Z')).toBe(true)
    })
  })

  it('rewrites an old `range=24h` link to the shared window with a history replace', async () => {
    mockApi()
    const { router, history } = await mount('/alarms?range=24h&severity=%5B%22major%22%5D')
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ from: 'now-24h', severity: ['major'] }) })
    expect(router.state.location.search).not.toHaveProperty('range')
    expect(history.length).toBe(1)
  })
})

describe('restore from the session mirror', () => {
  it('puts the mirrored window into a URL that has none, once, with a replace (no extra history entry)', async () => {
    saveCurrentWindow('alice', absoluteSpec(Date.parse('2026-11-07T09:00:00Z'), Date.parse('2026-11-07T10:00:00Z')))
    mockApi()
    const { router, history } = await mount('/alarms?state=all')
    expect(router.state.location.search).toMatchObject({ state: 'all', from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
    expect(history.length).toBe(1)
  })

  it('does not touch a URL that has a window', async () => {
    saveCurrentWindow('alice', liveSpec(3600))
    mockApi()
    const { router } = await mount('/services?from=now-7d')
    expect(href(router)).toBe('/services?from=now-7d')
  })

  it('mirrors the window the URL has, and a cleared window stays cleared on the next load', async () => {
    mockApi()
    const { router } = await mount('/services?from=now-7d')
    await waitFor(() => { expect(loadMirroredWindow('alice') && formatWindow(loadMirroredWindow('alice') as never)).toEqual({ from: 'now-7d' }) })
    await act(() => router.navigate({ to: '/services', search: { from: undefined, to: undefined } }))
    await waitFor(() => { expect(loadMirroredWindow('alice')).toBeUndefined() })
  })

  it('does not restore on in-app navigation: Back to an address without a window stays without one', async () => {
    mockApi()
    const { router, history } = await mount('/services')
    await act(() => router.navigate({ to: '/services', search: { from: 'now-1h' } }))
    expect(href(router)).toBe('/services?from=now-1h')
    await act(async () => {
      history.back()
      await router.invalidate()
    })
    await waitFor(() => { expect(href(router)).toBe('/services') })
    await waitFor(() => { expect(loadMirroredWindow('alice')).toBeUndefined() })
    await act(() => router.navigate({ to: '/alarms' }))
    expect(href(router)).toBe('/alarms')
  })

  it('a new tab (empty sessionStorage) starts clean', async () => {
    mockApi()
    const { router } = await mount('/devices')
    expect(href(router)).toBe('/devices')
  })
})
