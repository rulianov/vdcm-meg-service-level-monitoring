import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { searchItem } from '@/test/fakeSearchApi'
import { alarmFixture, createFakeBackend, serviceFixture, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import { Highlight } from './highlight'
import { targetOf } from './targets'
import { render } from '@testing-library/react'

afterEach(() => {
  vi.unstubAllGlobals()
})

const search: NonNullable<FakeOptions['search']> = {
  items: {
    service: [
      searchItem({ id: 's1', title: 'MUX 1 Main', subtitle: 'CH-001', health: 'ALARM', serviceId: 's1' }),
      searchItem({ id: 's2', title: 'News HD', subtitle: 'muxfeed', matchedOn: 'channel ID', matched: 'muxfeed', health: 'OK', serviceId: 's2' }),
    ],
    vdcm: [searchItem({ id: 'v1', title: 'MUX-Rack-1', subtitle: '10.1.1.5', health: 'OK', vdcmId: 'v1' })],
    address: [
      searchItem({ id: 'e1', title: '233.5.5.5:50000', subtitle: 'source in MUX 1 Main', matchedOn: 'TS address', matched: '233.5.5.5:50000', entityId: 'e1', vdcmId: 'v1', serviceId: 's1' }),
      searchItem({ id: 'e2', title: '233.9.9.9:5000', subtitle: 'output ts mux-out', matchedOn: 'TS address', matched: '233.9.9.9:5000', entityId: 'e2', vdcmId: 'v1' }),
    ],
    alarm: [searchItem({ id: 'al1', title: 'MUX buffer underflow', subtitle: 'board 3 · MUX-Rack-1', severity: 'major', vdcmId: 'v1' })],
  },
}

function mount(options: FakeOptions = {}, path = '/') {
  const backend = createFakeBackend({ role: 'viewer', vdcms: [vdcmFixture({ id: 'v1', name: 'MUX-Rack-1' })], search, ...options })
  const { router } = renderApp(path, backend)
  return { backend, router, user: userEvent.setup() }
}

const input = () => screen.findByRole('combobox', { name: /Search services/ })
const searchRequests = (b: ReturnType<typeof createFakeBackend>) => b.find('GET', /^\/search$/)

describe('top-bar search', () => {
  it('is a combobox that lists grouped, highlighted results after one debounced request', async () => {
    const { backend, user } = mount()
    const box = await input()
    expect(box).toHaveAttribute('aria-autocomplete', 'list')
    expect(box).toHaveAttribute('aria-expanded', 'false')
    await user.type(box, 'MUX')
    const list = await screen.findByRole('listbox', { name: 'Search results' })
    expect(box).toHaveAttribute('aria-expanded', 'true')
    expect(box).toHaveAttribute('aria-controls', list.id)
    expect(searchRequests(backend)).toHaveLength(1) // the keystrokes were debounced into one request
    expect(searchRequests(backend)[0]?.query.get('q')).toBe('MUX')

    const groups = within(list).getAllByRole('group')
    expect(groups.map((g) => g.getAttribute('aria-labelledby'))).toHaveLength(4)
    expect(within(groups[0] as HTMLElement).getAllByRole('option')).toHaveLength(2)
    expect(within(list).getByText('Services')).toBeInTheDocument()
    expect(within(list).getByText('Open alarms')).toBeInTheDocument()
    // the typed text is marked in titles
    const first = screen.getByRole('option', { name: /^MUX 1 Main/ })
    expect(first.querySelector('mark')).toHaveTextContent('MUX')
    // why a hit matched, when it is not the name
    expect(screen.getByRole('option', { name: /News HD/ })).toHaveTextContent('channel ID: muxfeed')
    expect(screen.getByRole('option', { name: /See all services matching “MUX”/ })).toBeInTheDocument()
  })

  it('asks for two characters and sends nothing for fewer', async () => {
    const { backend, user } = mount()
    await user.type(await input(), 'M')
    expect(await screen.findByText('Type at least 2 characters.')).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 300))
    expect(searchRequests(backend)).toHaveLength(0)
  })

  it('moves with the arrows, wraps, and opens the highlighted service with Enter', async () => {
    const { router, user } = mount()
    const box = await input()
    await user.type(box, 'MUX')
    await screen.findByRole('listbox')
    expect(box).not.toHaveAttribute('aria-activedescendant')

    await user.keyboard('{ArrowDown}')
    const opts = screen.getAllByRole('option')
    expect(opts[0]).toHaveAttribute('aria-selected', 'true')
    expect(box).toHaveAttribute('aria-activedescendant', opts[0]?.id)
    await user.keyboard('{ArrowDown}{ArrowUp}{ArrowUp}')
    // up from the first row wraps to the footer row
    expect(screen.getByRole('option', { name: /See all services/ })).toHaveAttribute('aria-selected', 'true')
    await user.keyboard('{ArrowDown}{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
    expect(box).toHaveValue('') // cleared after opening
  })

  it('Enter with nothing highlighted goes to the services list filtered by the text', async () => {
    const { router, user } = mount()
    await user.type(await input(), 'mux feed{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(router.state.location.search).toEqual({ q: 'mux feed' })
  })

  it('Enter does not wait for the debounce', async () => {
    const { router, user } = mount()
    await user.type(await input(), 'ab{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(router.state.location.search).toEqual({ q: 'ab' })
  })

  it('Escape closes the popover and clears the text', async () => {
    const { user } = mount()
    const box = await input()
    await user.type(box, 'MUX')
    await screen.findByRole('listbox')
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(box).toHaveValue('')
    expect(box).toHaveAttribute('aria-expanded', 'false')
    expect(box).toHaveFocus()
  })

  it('/ focuses the box, and a / typed inside it is just text', async () => {
    const { user } = mount()
    const box = await input()
    await screen.findByRole('heading', { name: 'Overview' })
    await user.keyboard('/')
    expect(box).toHaveFocus()
    expect(box).toHaveValue('')
    await user.keyboard('a/b')
    expect(box).toHaveValue('a/b')
  })

  it.each([
    ['Device', /Rack-1.*10\.1\.1\.5/, '/devices/v1'],
    ['alarm', /MUX buffer underflow/, '/alarms'],
    ['address owned by a service', /233\.5\.5\.5/, '/services/s1'],
    ['address of no service', /233\.9\.9\.9/, '/devices/v1'],
  ])('clicking a %s opens it', async (_, name, pathname) => {
    const { router, user } = mount()
    await user.type(await input(), 'MUX')
    await user.click(await screen.findByRole('option', { name }))
    await waitFor(() => { expect(router.state.location.pathname).toBe(pathname) })
    if (pathname === '/alarms') expect(router.state.location.search).toMatchObject({ alarm: 'al1' })
  }, 20_000) // the first target page is loaded cold

  it('the footer row opens the services list with ?q=', async () => {
    const { router, user } = mount()
    await user.type(await input(), '233.5')
    await user.click(await screen.findByRole('option', { name: /See all services matching “233.5”/ }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(router.state.location.search).toEqual({ q: '233.5' })
  })

  it('says when nothing matches, and still offers the services list', async () => {
    const { user } = mount()
    await user.type(await input(), 'zzz')
    expect(await screen.findByText('No match for “zzz”')).toBeInTheDocument()
    expect(screen.getByRole('option', { name: /See all services matching “zzz”/ })).toBeInTheDocument()
  })

  it('shows the real total when a group is cut', async () => {
    const many = Array.from({ length: 12 }, (_, i) => searchItem({ id: `b${String(i)}`, title: `bulk-${String(i).padStart(2, '0')}`, serviceId: `b${String(i)}` }))
    const { user } = mount({ search: { items: { service: many } } })
    await user.type(await input(), 'bulk')
    const list = await screen.findByRole('listbox')
    expect(within(list).getAllByRole('option')).toHaveLength(8 + 1) // 8 hits and the footer
    expect(screen.getByText('8 of 12')).toBeInTheDocument()
  })

  it('shows a failed search with a way to retry', async () => {
    const { backend, user } = mount({ search: { items: search.items, failWith: 500 } })
    await user.type(await input(), 'MUX')
    expect(await screen.findByRole('alert')).toHaveTextContent('Search failed: search is unavailable')
    backend.searchApi.setFailWith(undefined)
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('listbox')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows a searching state while the answer is on its way', async () => {
    const { user } = mount()
    await user.type(await input(), 'MUX')
    expect(within(screen.getByTestId('search-popover')).getByRole('status')).toHaveTextContent('Searching…')
    await screen.findByRole('listbox')
  })

  it('closes when focus leaves the box, after the two match switches that sit in it', async () => {
    const { user } = mount()
    await user.type(await input(), 'MUX')
    await screen.findByRole('listbox')
    await user.tab()
    expect(screen.getByRole('button', { name: 'Match whole words' })).toHaveFocus()
    expect(screen.getByRole('listbox')).toBeInTheDocument() // still inside the box
    await user.tab()
    await user.tab()
    await waitFor(() => { expect(screen.queryByRole('listbox')).not.toBeInTheDocument() })
  })
})

describe('top-bar search that follows the page', () => {
  const filterBox = (name: string) => screen.findByRole('searchbox', { name })

  it('is the global search with its own placeholder on a page that has no list to filter', async () => {
    mount()
    const box = await input()
    expect(box).toHaveAttribute('placeholder', expect.stringContaining('Search services, devices, alarms'))
    expect(screen.queryByRole('button', { name: 'Search everywhere' })).not.toBeInTheDocument()
  })

  it('filters the alarm list in place on the Alarms page instead of opening a dropdown', async () => {
    const alarms = [alarmFixture({ id: 'a1', name: 'PTS Error' }), alarmFixture({ id: 'a2', name: 'TS Loss' })]
    const { backend, router, user } = mount({ alarms }, '/alarms')
    const box = await filterBox('Filter alarms')
    expect(box).toHaveAttribute('placeholder', expect.stringContaining('Filter alarms'))
    await user.type(box, 'loss')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'loss' }) })
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(searchRequests(backend)).toHaveLength(0) // the global search was not asked
    await waitFor(() => { expect(screen.queryByText('PTS Error')).not.toBeInTheDocument() })
    expect(screen.getByText('TS Loss')).toBeInTheDocument()
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
  })

  it('"Search everywhere" turns it into the global search for one go, and Escape comes back to the filter', async () => {
    const alarms = [alarmFixture({ id: 'a1', name: 'PTS Error' })]
    const { router, user } = mount({ alarms }, '/alarms?q=pts')
    expect(await filterBox('Filter alarms')).toHaveValue('pts')
    await screen.findByText('PTS Error')

    await user.click(screen.getByRole('button', { name: 'Search everywhere' }))
    const box = await input()
    expect(box).toHaveValue('pts')
    expect(box).toHaveFocus()
    await user.clear(box)
    await user.type(box, 'MUX')
    expect(await screen.findByRole('listbox', { name: 'Search results' })).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ q: 'pts' }) // typing did not change the filter of the page

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
    expect(await filterBox('Filter alarms')).toHaveValue('pts') // the page's filter is back in the box
    expect(screen.getByRole('button', { name: 'Search everywhere' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('opens a result of the global search from the Alarms page', async () => {
    const { router, user } = mount({}, '/alarms')
    await filterBox('Filter alarms')
    await user.click(screen.getByRole('button', { name: 'Search everywhere' }))
    await user.type(await input(), 'MUX')
    await user.click(await screen.findByRole('option', { name: /^MUX 1 Main/ }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
  }, 20_000)

  it('the button goes back to filtering with the text that was typed', async () => {
    const alarms = [alarmFixture({ id: 'a1', name: 'PTS Error' }), alarmFixture({ id: 'a2', name: 'TS Loss' })]
    const { router, user } = mount({ alarms }, '/alarms')
    await filterBox('Filter alarms')
    await user.click(screen.getByRole('button', { name: 'Search everywhere' }))
    await user.type(await input(), 'loss')
    await user.click(screen.getByRole('button', { name: 'Filter alarms' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'loss' }) })
    expect(await filterBox('Filter alarms')).toHaveValue('loss')
  })

  it('filters services and devices on their pages in the same way', async () => {
    const services = [serviceFixture({ id: 's1', name: 'Skiff Sports' }), serviceFixture({ id: 's2', name: 'RTX2' })]
    const { router, user } = mount({ services }, '/services')
    await user.type(await filterBox('Filter services'), 'rtx')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'rtx' }) })
    await waitFor(() => { expect(screen.queryByText('Skiff Sports')).not.toBeInTheDocument() })
    expect(await screen.findByText('1 channels')).toBeInTheDocument()

    await user.click(screen.getByRole('link', { name: /Devices/ }))
    const box = await filterBox('Filter devices')
    expect(box).toHaveValue('') // another page starts without the text of the previous one
  })

  it('follows the URL: back to an unfiltered list empties the box', async () => {
    const { router } = mount({}, '/alarms?q=loss')
    expect(await filterBox('Filter alarms')).toHaveValue('loss')
    await router.navigate({ to: '/alarms', search: {} as never })
    await waitFor(() => { expect(screen.getByRole('searchbox', { name: 'Filter alarms' })).toHaveValue('') })
  })

  it('Enter in the global box on another page lands on the services list with the text filtering it', async () => {
    const services = [serviceFixture({ id: 's1', name: 'Skiff Sports' }), serviceFixture({ id: 's2', name: 'RTX2' })]
    const { router, user } = mount({ services }, '/')
    await user.type(await input(), 'rtx{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(await filterBox('Filter services')).toHaveValue('rtx')
    await waitFor(() => { expect(screen.queryByText('Skiff Sports')).not.toBeInTheDocument() })
  })
})

describe('highlight', () => {
  it('marks every occurrence, ignoring case, and treats the query as plain text', () => {
    const { container } = render(<Highlight text="Mux mux (MUX)" query="mux" />)
    expect([...container.querySelectorAll('mark')].map((m) => m.textContent)).toEqual(['Mux', 'mux', 'MUX'])
    const { container: c2 } = render(<Highlight text="a.b a*b" query=".*" />)
    expect(c2.querySelectorAll('mark')).toHaveLength(0)
  })
})

describe('targets', () => {
  it('routes an address to its service, else to its device', () => {
    expect(targetOf('address', searchItem({ id: 'e', title: 't', serviceId: 's', vdcmId: 'v' }))).toEqual({ to: '/services/$id', params: { id: 's' } })
    expect(targetOf('address', searchItem({ id: 'e', title: 't', vdcmId: 'v' }))).toEqual({ to: '/devices/$id', params: { id: 'v' } })
    expect(targetOf('alarm', searchItem({ id: 'a', title: 't' }))).toEqual({ to: '/alarms', search: { alarm: 'a' } })
  })
})
