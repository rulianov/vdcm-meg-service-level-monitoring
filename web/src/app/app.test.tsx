import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import type { Session } from '@/api/session'
import { createAppRouter } from './router'

type Handler = (init: RequestInit | undefined) => Response

const urlOf = (input: RequestInfo | URL) =>
  typeof input === 'string' ? input : input instanceof URL ? input.pathname : input.url
const bodyOf = (init: RequestInit | undefined) => (typeof init?.body === 'string' ? init.body : '')

function mockApi(routes: Record<string, Handler>) {
  const fn = vi.fn<typeof fetch>((input, init) => {
    const path = urlOf(input).replace('/api/v1', '')
    const handler = routes[`${init?.method ?? 'GET'} ${path}`]
    return Promise.resolve(handler ? handler(init) : new Response(null, { status: 404 }))
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

const session = (role: Session['role']): Session => ({
  user: { id: 'u1', username: 'alice', displayName: 'Alice' },
  role,
  csrfToken: 'csrf-1',
})
const unauthorized = () => Response.json({ title: 'Unauthorized', status: 401 }, { status: 401 })

function mount(initialPath: string) {
  const queryClient = createQueryClient(() => undefined)
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [initialPath] }))
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return router
}

afterEach(() => { vi.unstubAllGlobals() })

describe('app shell', () => {
  it('redirects to /login with the original target when the session is 401', async () => {
    mockApi({ 'GET /auth/session': unauthorized })
    const router = mount('/alarms?state=ALARM')
    expect(await screen.findByRole('heading', { name: 'Sign in to Service Health Monitor' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/login')
    expect(router.state.location.search).toEqual({ redirect: '/alarms?state=ALARM' })
  })

  it('renders the frame with the Reports page for a viewer', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('viewer')) })
    mount('/reports')
    expect(await screen.findByRole('heading', { name: 'Reports' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Availability', selected: true })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: /Search/ })).toBeInTheDocument()
    expect(screen.getByTitle('No live feed connection: pages refresh by polling')).toHaveTextContent('Polling') // no live feed yet
    expect(screen.getByRole('button', { name: /Time zone/ })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Switch to light theme/ })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /User menu for Alice/ })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Admin' })).not.toBeInTheDocument()
  })

  it('sends a viewer who types /admin back to Overview', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('viewer')) })
    const router = mount('/admin')
    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/')
  })

  it('lets an admin open /admin', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('admin')) })
    mount('/admin')
    expect(await screen.findByRole('heading', { name: 'Admin' })).toBeInTheDocument()
  })

  it('/ focuses the search box and g a goes to Alarms', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('viewer')) })
    const user = userEvent.setup()
    const router = mount('/')
    await screen.findByRole('heading', { name: 'Overview' })
    await user.keyboard('/')
    expect(screen.getByRole('combobox')).toHaveFocus()
    await user.keyboard('{Escape}')
    screen.getByRole('combobox').blur()
    await user.keyboard('ga')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
  })

  it('toggles the theme and persists it per user', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('viewer')) })
    const user = userEvent.setup()
    mount('/')
    await user.click(await screen.findByRole('button', { name: 'Switch to light theme' }))
    expect(document.documentElement.dataset.theme).toBe('light')
    expect(JSON.parse(localStorage.getItem('vdcm.preferences.v1.alice') ?? '{}')).toMatchObject({ theme: 'light' })
    expect(screen.getByRole('button', { name: 'Switch to dark theme' })).toBeInTheDocument()
  })

  it('collapses the rail from the top bar', async () => {
    mockApi({ 'GET /auth/session': () => Response.json(session('viewer')) })
    const user = userEvent.setup()
    mount('/')
    const nav = await screen.findByRole('navigation', { name: 'Primary' })
    expect(nav).toHaveClass('lg:w-55') // 220 px from the lg breakpoint, the 56 px rail below it (Rail.tsx)
    await user.click(screen.getByRole('button', { name: 'Collapse navigation' }))
    expect(nav).toHaveClass('w-14')
    expect(nav).not.toHaveClass('lg:w-55')
  })

  it('signs out through POST /auth/logout with the CSRF token and returns to the login page', async () => {
    const logout = vi.fn(() => new Response(null, { status: 204 }))
    const fn = mockApi({
      'GET /auth/session': () => Response.json(session('viewer')),
      'POST /auth/logout': logout,
    })
    const user = userEvent.setup()
    mount('/')
    await user.click(await screen.findByRole('button', { name: /User menu/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Service Health Monitor' })).toBeInTheDocument()
    const call = fn.mock.calls.find(([url]) => urlOf(url).endsWith('/auth/logout'))
    expect(call?.[1]?.headers).toMatchObject({ 'X-CSRF-Token': 'csrf-1' })
  })
})

describe('login page', () => {
  it('posts {username,password}, loads the session and goes to the requested page', async () => {
    let loggedIn = false
    const fn = mockApi({
      'GET /auth/session': () => (loggedIn ? Response.json(session('operator')) : unauthorized()),
      'POST /auth/login': () => {
        loggedIn = true
        return new Response(null, { status: 204 })
      },
    })
    const user = userEvent.setup()
    const router = mount('/login?redirect=%2Falarms')
    await user.type(await screen.findByLabelText('Username'), 'alice')
    await user.type(screen.getByLabelText('Password'), 's3cret')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('heading', { name: 'Alarms' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/alarms')
    const login = fn.mock.calls.find(([url]) => urlOf(url).endsWith('/auth/login'))
    expect(login?.[1]?.method).toBe('POST')
    expect(JSON.parse(bodyOf(login?.[1]))).toEqual({ username: 'alice', password: 's3cret' })
  })

  it('shows an alert on wrong credentials and stays on the page', async () => {
    mockApi({
      'GET /auth/session': unauthorized,
      'POST /auth/login': unauthorized,
    })
    const user = userEvent.setup()
    const router = mount('/login')
    await user.type(await screen.findByLabelText('Username'), 'alice')
    await user.type(screen.getByLabelText('Password'), 'bad')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Invalid username or password.')
    expect(router.state.location.pathname).toBe('/login')
  })

  it('shows a network error message when the monitor is unreachable', async () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('Failed to fetch'))))
    const user = userEvent.setup()
    mount('/login')
    await user.type(await screen.findByLabelText('Username'), 'alice')
    await user.type(screen.getByLabelText('Password'), 'x')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not reach the monitor')
  })
})
