import { QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import { legacyStorageKey, loadStoredTags, saveStoredTags, storageKey } from '@/lib/deviceTags/storage'
import { searchItem } from '@/test/fakeSearchApi'
import { vdcmFixture } from '@/test/fakeVdcmApi'
import { createTagBackend, tagFleet, type TagBackend } from '@/test/tagHarness'
import { createAppRouter } from './router'

afterEach(() => {
  vi.unstubAllGlobals()
  document.title = ''
})

/** The whole application at `path` against the tag fleet. */
async function mount(path: string, backend: TagBackend = createTagBackend()) {
  vi.stubGlobal('fetch', backend.fetch)
  const queryClient = createQueryClient(() => undefined)
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [path] }))
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await screen.findByRole('navigation', { name: 'Primary', hidden: true }) // hidden: an open drawer makes the page inert
  return { router, backend, queryClient, user: userEvent.setup() }
}

type User = ReturnType<typeof userEvent.setup>

const pill = () => screen.findByRole('button', { name: /^Tags:/ })
const tagsOf = (router: { state: { location: { search: unknown } } }) => (router.state.location.search as { tags?: unknown }).tags
const lastRead = (backend: TagBackend, path: RegExp) => backend.reads(path).at(-1)
const sent = (call: { query: URLSearchParams } | undefined) => call?.query.getAll('deviceTag')

async function openMenu(user: User) {
  if (!screen.queryByRole('menu')) await user.click(await pill())
  return screen.findByRole('menu')
}

/** Ticks or unticks a tag in the open (or opened) menu; the menu stays open. */
async function toggleTag(user: User, name: RegExp | string) {
  await openMenu(user)
  await user.click(await screen.findByRole('menuitemcheckbox', { name }))
}

async function chooseOnly(user: User, name: RegExp | string) {
  await toggleTag(user, name)
  await user.keyboard('{Escape}')
}

describe('the tag switcher', () => {
  it('is not shown while no device has a tag, but the rest of the bar is', async () => {
    const options = { ...tagFleet(), vdcms: [vdcmFixture({ id: 'a', name: 'Alpha' })] }
    const { backend } = await mount('/', createTagBackend(options))
    await waitFor(() => { expect(backend.calls.some((c) => c.path === '/device-tags')).toBe(true) })
    await screen.findByRole('button', { name: /Time window/ })
    expect(screen.queryByRole('button', { name: /^Tags:/ })).not.toBeInTheDocument()
  })

  it('says All tags, lists the tags with their device counts, then Untagged and All devices', async () => {
    const { user } = await mount('/')
    const button = await pill()
    expect(button).toHaveAccessibleName('Tags: all')
    expect(button).toHaveTextContent('All tags')
    expect(button).not.toHaveClass('bg-accent')
    await user.click(button)
    const boxes = await screen.findAllByRole('menuitemcheckbox')
    expect(boxes.map((i) => i.textContent)).toEqual(['Austin1', 'Dallas1', 'Lab2', 'Untagged1'])
    for (const box of boxes) expect(box).not.toBeChecked()
    expect(screen.getByRole('menuitem', { name: 'All devices' })).toHaveAttribute('aria-disabled', 'true') // nothing to clear
  })

  it('leaves Untagged out when every device has a tag', async () => {
    const base = tagFleet()
    const options = { ...base, vdcms: (base.vdcms ?? []).map((v) => (v.tags.length === 0 ? { ...v, tags: ['Spare'] } : v)) }
    const { user } = await mount('/', createTagBackend(options))
    await user.click(await pill())
    const names = (await screen.findAllByRole('menuitemcheckbox')).map((i) => i.textContent)
    expect(names).toEqual(['Austin1', 'Dallas1', 'Lab2', 'Spare1'])
  })

  it('sits immediately before the time window pill', async () => {
    await mount('/')
    const tags = await pill()
    const time = screen.getByRole('button', { name: /^Time window/ })
    expect(tags.parentElement).toBe(time.closest('.relative')?.parentElement)
    expect(tags.compareDocumentPosition(time) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('applies a tag to the URL, the pill, the requests and the data', async () => {
    const { user, router, backend } = await mount('/')
    await screen.findByText('RTX2') // All tags: every unhealthy service
    await chooseOnly(user, /^Dallas/)
    await waitFor(() => { expect(tagsOf(router)).toBe('Dallas') })
    expect(await pill()).toHaveAccessibleName('Tags: Dallas')
    expect(await pill()).toHaveClass('bg-accent') // accent when active
    await waitFor(() => { expect(sent(lastRead(backend, /^\/overview$/))).toEqual(['Dallas']) })
    await screen.findByText('Skiff Action HD')
    await waitFor(() => { expect(screen.queryByText('RTX2')).not.toBeInTheDocument() })
    expect(screen.getByText('ULTRA Champions League')).toBeInTheDocument() // runs on a Dallas device too
  })

  it('selects several tags (ORed): the menu stays open, the URL lists them, the pill reads "Dallas +1"', async () => {
    const { user, router, backend } = await mount('/services')
    await screen.findByText('RTX2')
    await toggleTag(user, /^Dallas/)
    await toggleTag(user, /^Austin/)
    expect(screen.getByRole('menu')).toBeInTheDocument() // multi-select: still open
    await waitFor(() => { expect(tagsOf(router)).toBe('Dallas,Austin') })
    expect(screen.getByRole('menuitemcheckbox', { name: /^Dallas/ })).toBeChecked()
    expect(screen.getByRole('menuitemcheckbox', { name: /^Austin/ })).toBeChecked()
    expect(screen.getByRole('menuitemcheckbox', { name: /^Lab/ })).not.toBeChecked()
    await user.keyboard('{Escape}')
    const button = await pill()
    expect(button).toHaveTextContent('Dallas +1')
    expect(button).toHaveAccessibleName('Tags: Dallas, Austin')
    expect(button).toHaveAttribute('title', expect.stringContaining('Dallas, Austin'))
    await waitFor(() => { expect(sent(lastRead(backend, /^\/services$/))).toEqual(['Dallas', 'Austin']) })
    await screen.findByText('Halcyon Channel') // Austin only
    expect(screen.getByText('Skiff Action HD')).toBeInTheDocument() // Dallas only
    expect(screen.queryByText('RTX2')).not.toBeInTheDocument()
  })

  it('unticking one of two leaves the other', async () => {
    const { user, router } = await mount('/?tags=Dallas,Austin')
    await toggleTag(user, /^Dallas/)
    await waitFor(() => { expect(tagsOf(router)).toBe('Austin') })
    await user.keyboard('{Escape}')
    expect(await pill()).toHaveTextContent('Austin')
  })

  it('Untagged selects the devices without a tag, and can be combined with a tag', async () => {
    const { user, router, backend } = await mount('/')
    await chooseOnly(user, /^Untagged/)
    await waitFor(() => { expect(tagsOf(router)).toBe('none') })
    expect(await pill()).toHaveAccessibleName('Tags: Untagged')
    await waitFor(() => { expect(sent(lastRead(backend, /^\/overview$/))).toEqual(['none']) })
    await screen.findByText('RTX2')
    expect(screen.queryByText('Skiff Action HD')).not.toBeInTheDocument()

    await toggleTag(user, /^Austin/)
    await waitFor(() => { expect(tagsOf(router)).toBe('none,Austin') })
    await waitFor(() => { expect(sent(lastRead(backend, /^\/overview$/))).toEqual(['none', 'Austin']) })
    await screen.findByText('ULTRA Champions League') // runs on an Austin device
    expect(screen.getByText('RTX2')).toBeInTheDocument()
    expect(screen.queryByText('Skiff Action HD')).not.toBeInTheDocument()
  })

  it('All devices goes back to everything: drops the URL value, sends no tag, remembers the choice', async () => {
    const { user, router, backend } = await mount('/?tags=Dallas')
    await waitFor(() => { expect(screen.queryByText('RTX2')).not.toBeInTheDocument() })
    await openMenu(user)
    await user.click(await screen.findByRole('menuitem', { name: 'All devices' }))
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
    await screen.findByText('RTX2')
    expect(sent(lastRead(backend, /^\/overview$/))).toEqual([])
    expect(loadStoredTags('alice')).toEqual([])
  })

  it('takes the server\'s spelling and matches without regard to case', async () => {
    const { backend } = await mount('/?tags=dallas')
    expect(await pill()).toHaveAccessibleName('Tags: Dallas')
    await waitFor(() => { expect(sent(lastRead(backend, /^\/overview$/))).toEqual(['dallas']) })
    await screen.findByText('Skiff Action HD')
    expect(screen.queryByText('RTX2')).not.toBeInTheDocument()
  })

  it('works from the keyboard and stays open for the next tag', async () => {
    const { user, router } = await mount('/')
    ;(await pill()).focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('menu')).toBeInTheDocument()
    await user.keyboard('{Enter}') // the first item, Austin
    await waitFor(() => { expect(tagsOf(router)).toBe('Austin') })
    await user.keyboard('{ArrowDown}{Enter}') // Dallas
    await waitFor(() => { expect(tagsOf(router)).toBe('Austin,Dallas') })
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  })

  it('is a full-width sheet on a phone', async () => {
    const { user } = await mount('/')
    const menu = await openMenu(user)
    expect(menu.className).toContain('max-sm:w-[calc(100vw-1rem)]')
    expect(menu.className).toContain('overflow-y-auto')
  })
})

describe('a tag that no device carries (any more)', () => {
  it('is not an error: it is shown in the menu as "no devices" and can be removed', async () => {
    const { user, router, backend } = await mount('/services?tags=Nowhere')
    const button = await pill()
    expect(button).toHaveAccessibleName('Tags: Nowhere')
    await waitFor(() => { expect(sent(lastRead(backend, /^\/services$/))).toEqual(['Nowhere']) })
    expect(screen.queryByRole('alert')).not.toBeInTheDocument() // no error strip, no error state
    await screen.findByRole('heading', { name: 'No services for tag Nowhere' })

    await user.click(button)
    const stale = await screen.findByRole('menuitemcheckbox', { name: 'Remove Nowhere from the filter (no devices)' })
    expect(stale).toBeChecked()
    expect(stale).toHaveTextContent('no devices')
    await user.click(stale)
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
    await screen.findByText('Skiff Action HD')
  })

  it('the rest of the selection still applies', async () => {
    const { router } = await mount('/services?tags=Nowhere,Dallas')
    await screen.findByText('Skiff Action HD')
    expect(screen.queryByText('Halcyon Channel')).not.toBeInTheDocument()
    expect(tagsOf(router)).toBe('Nowhere,Dallas')
  })
})

describe('where the choice comes from', () => {
  it('a stored choice is restored on the first load when the URL has none', async () => {
    saveStoredTags('alice', ['Austin', 'Lab'])
    const { router, backend } = await mount('/alarms')
    await waitFor(() => { expect(tagsOf(router)).toBe('Austin,Lab') })
    await waitFor(() => { expect(sent(lastRead(backend, /^\/alarms$/))).toEqual(['Austin', 'Lab']) })
    expect(await pill()).toHaveAccessibleName('Tags: Austin, Lab')
  })

  it('the tags in the URL win over the stored ones, and are not stored by themselves', async () => {
    saveStoredTags('alice', ['Austin'])
    const { router } = await mount('/alarms?tags=Dallas')
    await pill()
    expect(tagsOf(router)).toBe('Dallas')
    expect(loadStoredTags('alice')).toEqual(['Austin']) // a link applies to that tab only
  })

  it('the old single-location key is read once, as one tag, and written under the new key', async () => {
    localStorage.setItem(legacyStorageKey('alice'), JSON.stringify({ names: ['Dallas'] }))
    const { router, backend } = await mount('/alarms')
    await waitFor(() => { expect(tagsOf(router)).toBe('Dallas') })
    await waitFor(() => { expect(sent(lastRead(backend, /^\/alarms$/))).toEqual(['Dallas']) })
    expect(JSON.parse(localStorage.getItem(storageKey('alice')) ?? '{}')).toEqual({ tags: ['Dallas'] })
  })

  it('the old key is ignored once the new one exists', async () => {
    localStorage.setItem(legacyStorageKey('alice'), JSON.stringify({ names: ['Dallas'] }))
    saveStoredTags('alice', [])
    const { router } = await mount('/alarms')
    await pill()
    expect(tagsOf(router)).toBeUndefined()
  })

  it('an old ?loc= link is not read', async () => {
    const { router } = await mount('/alarms?loc=Dallas')
    await pill()
    expect(tagsOf(router)).toBeUndefined()
    await screen.findByText('Licensing Warning') // nothing is filtered: the alarm on Bravo (Austin) is there
  })

  it('is kept per user and read only once: a later address without tags stays without them', async () => {
    saveStoredTags('bob', ['Austin'])
    localStorage.setItem(storageKey('alice'), '{ not json')
    const { router } = await mount('/alarms') // alice: unreadable storage is no storage
    await pill()
    expect(tagsOf(router)).toBeUndefined()
    expect(loadStoredTags('alice')).toBeUndefined()
  })

  it('what the user chose is there on the next visit, All included', async () => {
    const first = await mount('/')
    await toggleTag(first.user, /^Lab/)
    await toggleTag(first.user, /^Austin/)
    await waitFor(() => { expect(tagsOf(first.router)).toBe('Lab,Austin') })
    cleanup()
    const second = await mount('/alarms')
    await waitFor(() => { expect(tagsOf(second.router)).toBe('Lab,Austin') })
    await openMenu(second.user)
    await second.user.click(await screen.findByRole('menuitem', { name: 'All devices' }))
    await waitFor(() => { expect(tagsOf(second.router)).toBeUndefined() })
    cleanup()
    const third = await mount('/services')
    await pill()
    expect(tagsOf(third.router)).toBeUndefined()
  })

  it('still works when storage cannot be written', async () => {
    const { user, router } = await mount('/')
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota') })
    try {
      await chooseOnly(user, /^Dallas/)
      await waitFor(() => { expect(tagsOf(router)).toBe('Dallas') })
    } finally {
      set.mockRestore()
    }
  })
})

describe('across the pages', () => {
  it('Overview -> Alarms -> Services -> Reports keep the tags in the URL, the links and the requests', async () => {
    const { user, router, backend } = await mount('/?tags=Dallas,Lab')
    const nav = screen.getByRole('navigation', { name: 'Primary' })
    expect(within(nav).getByRole('link', { name: /Alarms/ })).toHaveAttribute('href', expect.stringMatching(/tags=Dallas(%2C|,)Lab/))

    for (const [name, path, api] of [
      ['Alarms', '/alarms', /^\/alarms$/],
      ['Services', '/services', /^\/services$/],
      ['Reports', '/reports', /^\/reports\/availability$/],
    ] as const) {
      await user.click(within(nav).getByRole('link', { name: new RegExp(name) }))
      await waitFor(() => { expect(router.state.location.pathname).toBe(path) })
      expect(tagsOf(router)).toBe('Dallas,Lab')
      await waitFor(() => { expect(sent(lastRead(backend, api))).toEqual(['Dallas', 'Lab']) })
    }
    expect(await pill()).toHaveAccessibleName('Tags: Dallas, Lab')
  })

  it('is dimmed on Devices, which lists every device, and applies again on the way back', async () => {
    const { user, router, backend } = await mount('/services?tags=Dallas')
    await screen.findByText('Skiff Action HD')
    expect(screen.queryByText('Halcyon Channel')).not.toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: 'Primary' })

    await user.click(within(nav).getByRole('link', { name: /Devices/ }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices') })
    expect(tagsOf(router)).toBe('Dallas') // stays in the URL
    const dimmed = await screen.findByRole('button', { name: 'Tags: Dallas (not applied on Devices)' })
    expect(dimmed).toHaveClass('opacity-60')
    expect(dimmed).toHaveAttribute('title', expect.stringContaining('Not applied on Devices'))
    await screen.findByText('Delta') // every device, not only Dallas
    for (const name of ['Alpha', 'Bravo', 'Charlie', 'Delta']) expect(screen.getAllByText(name).length).toBeGreaterThan(0)
    expect(backend.calls.filter((c) => c.path === '/vdcms').every((c) => !c.query.has('deviceTag'))).toBe(true)
    await waitFor(() => { expect(sent(lastRead(backend, /^\/overview$/))).toEqual([]) }) // the badges are global there
    expect(document.title).toBe('Devices · Service Health Monitor')

    await user.click(within(nav).getByRole('link', { name: /Services/ }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    await waitFor(() => { expect(sent(lastRead(backend, /^\/services$/))).toEqual(['Dallas']) })
    await waitFor(() => { expect(screen.queryByText('Halcyon Channel')).not.toBeInTheDocument() })
    expect(await screen.findByRole('button', { name: 'Tags: Dallas' })).not.toHaveClass('opacity-60')
  })

  it('a device detail page is not filtered either', async () => {
    const { backend } = await mount('/devices/b?tags=Dallas&tab=alarms')
    await screen.findByRole('button', { name: 'Tags: Dallas (not applied on Devices)' })
    await waitFor(() => { expect(backend.reads(/^\/alarms$/).length).toBeGreaterThan(0) })
    expect(backend.reads(/^\/alarms$/).every((c) => c.query.get('vdcmId') === 'b' && !c.query.has('deviceTag'))).toBe(true)
  })
})

describe('what is cached for one selection is never shown for another', () => {
  it('shows nothing of the old tags while the new ones load, and nothing of the new ones when going back', async () => {
    const { user, router, backend } = await mount('/services?tags=Dallas')
    await screen.findByText('Skiff Action HD')
    expect(screen.getByText('ULTRA Champions League')).toBeInTheDocument()

    const release = backend.hold('Austin')
    await toggleTag(user, /^Dallas/) // off
    await toggleTag(user, /^Austin/) // on
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(tagsOf(router)).toBe('Austin') })
    await waitFor(() => { expect(backend.reads(/^\/services$/).some((c) => sent(c)?.join() === 'Austin')).toBe(true) })
    // The Austin answer is held back: the Dallas rows must not be on screen in the meantime.
    expect(screen.queryByText('Skiff Action HD')).not.toBeInTheDocument()
    release()
    await screen.findByText('Halcyon Channel')
    expect(screen.queryByText('Skiff Action HD')).not.toBeInTheDocument()
    expect(screen.getByText('ULTRA Champions League')).toBeInTheDocument()

    await toggleTag(user, /^Austin/) // off
    await toggleTag(user, /^Dallas/) // on
    await user.keyboard('{Escape}')
    await screen.findByText('Skiff Action HD')
    await waitFor(() => { expect(screen.queryByText('Halcyon Channel')).not.toBeInTheDocument() })
  })
})

describe('an object outside the filter', () => {
  it('a service page says which tags its devices carry and offers to widen the filter', async () => {
    const { user, router } = await mount('/services/s3?tags=Dallas')
    const banner = await screen.findByText("This service's devices are tagged Austin, outside your filter (Dallas).")
    expect(screen.getByRole('heading', { name: 'Halcyon Channel' })).toBeInTheDocument() // shown, not a 404
    const box = banner.parentElement as HTMLElement
    await user.click(within(box).getByRole('button', { name: 'Add Austin to filter' }))
    await waitFor(() => { expect(tagsOf(router)).toBe('Dallas,Austin') })
    await waitFor(() => { expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument() })
  })

  it('Show all devices on the banner clears the filter', async () => {
    const { user, router } = await mount('/services/s3?tags=Dallas')
    const banner = await screen.findByText(/outside your filter/)
    await user.click(within(banner.parentElement as HTMLElement).getByRole('button', { name: 'Show all devices' }))
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
    expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument()
  })

  it('no banner when one of the service\'s tags is inside the filter, or when nothing is filtered', async () => {
    await mount('/services/s2?tags=Dallas') // devices tagged Austin, Dallas and Lab
    await screen.findByRole('heading', { name: 'ULTRA Champions League' })
    expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument()
    cleanup()
    await mount('/services/s3')
    await screen.findByRole('heading', { name: 'Halcyon Channel' })
    expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument()
  })

  it('the alarm drawer says it too', async () => {
    await mount('/alarms?alarm=al2&tags=Dallas')
    expect(await screen.findByText("This alarm's device is tagged Austin, outside your filter (Dallas).")).toBeInTheDocument()
  })

  it('a service whose devices have no tags gets no banner', async () => {
    await mount('/services/s4?tags=Dallas')
    await screen.findByRole('heading', { name: 'RTX2' })
    expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument()
  })

  it('shows the device tags of a service as chips', async () => {
    await mount('/services/s2')
    const header = (await screen.findByRole('heading', { name: 'ULTRA Champions League' })).closest('header') as HTMLElement
    expect(within(header).getByText('Device tags')).toBeInTheDocument()
    for (const tag of ['Austin', 'Dallas', 'Lab']) expect(within(header).getByText(tag)).toBeInTheDocument()
  })
})

describe('empty states name the tags', () => {
  it.each([
    ['/?tags=Waco', 'No services for tag Waco'],
    ['/services?tags=Waco', 'No services for tag Waco'],
    ['/alarms?tags=Waco', 'No open alarms for tag Waco'],
    ['/alarms?view=incidents&tags=Waco', 'No open incidents for tag Waco'],
    ['/reports?tags=Waco', 'Nothing to report for tag Waco'],
    ['/alarms?tags=none,Waco', 'No open alarms for tags Untagged, Waco'],
    ['/alarms?tags=Waco,Nowhere,Gone', 'No open alarms for tags Waco, Nowhere +1'],
  ])('%s says "%s" and offers Show all devices', async (path, title) => {
    const { user, router } = await mount(path)
    expect(await screen.findByRole('heading', { name: title })).toBeInTheDocument()
    const status = screen.getByRole('heading', { name: title }).parentElement as HTMLElement
    await user.click(within(status).getByRole('button', { name: 'Show all devices' }))
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
  })

  it('reads Untagged alone as "untagged devices"', async () => {
    const base = tagFleet()
    await mount('/alarms?tags=none', createTagBackend({ ...base, alarms: [] }))
    expect(await screen.findByRole('heading', { name: 'No open alarms for untagged devices' })).toBeInTheDocument()
  })

  it('keeps the plain wording without a filter', async () => {
    await mount('/alarms', createTagBackend({ ...tagFleet(), alarms: [] }))
    expect(await screen.findByRole('heading', { name: 'No open alarms' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Show all devices' })).not.toBeInTheDocument()
  })

  it('does not name a tag on Devices, where it is not applied', async () => {
    await mount('/devices?tags=Waco')
    await screen.findByText('Delta')
    expect(screen.queryByText(/for tag Waco/)).not.toBeInTheDocument()
  })

  it('an all-OK overview says which tag it is about', async () => {
    const options = { ...tagFleet(), services: (tagFleet().services ?? []).filter((s) => s.health === 'OK') }
    await mount('/?tags=Austin', createTagBackend(options))
    expect(await screen.findByRole('heading', { name: 'All 1 services OK for tag Austin' })).toBeInTheDocument()
  })
})

describe('Acknowledge all matching', () => {
  it('carries the tags to the server and says it in the words', async () => {
    const { user, backend } = await mount('/alarms?tags=Dallas,Lab')
    await screen.findByText('TS Loss')
    await user.click(screen.getByRole('button', { name: 'Acknowledge all matching…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching alarms' })
    await waitFor(() => { expect(backend.calls.some((c) => c.method === 'POST' && /ack-matching$/.test(c.path))).toBe(true) })
    const call = backend.calls.filter((c) => c.method === 'POST' && c.path === '/alarms/ack-matching')[0]
    expect((call?.body as { filter: Record<string, unknown> }).filter).toMatchObject({ deviceTag: ['Dallas', 'Lab'] })
    expect(dialog).toHaveTextContent('devices tagged Dallas, Lab')
  })

  it('sends no tags without a filter', async () => {
    const { user, backend } = await mount('/alarms')
    await screen.findByText('TS Loss')
    await user.click(screen.getByRole('button', { name: 'Acknowledge all matching…' }))
    await screen.findByRole('dialog', { name: 'Acknowledge all matching alarms' })
    await waitFor(() => { expect(backend.calls.some((c) => c.path === '/alarms/ack-matching')).toBe(true) })
    expect((backend.calls.find((c) => c.path === '/alarms/ack-matching')?.body as { filter: Record<string, unknown> }).filter).not.toHaveProperty('deviceTag')
  })
})

describe('the document title', () => {
  it('names the page, the tags (two at most, then +N) and the product', async () => {
    const { user } = await mount('/alarms')
    await waitFor(() => { expect(document.title).toBe('Alarms · Service Health Monitor') })
    await toggleTag(user, /^Dallas/)
    await waitFor(() => { expect(document.title).toBe('Alarms · Dallas · Service Health Monitor') })
    await toggleTag(user, /^Lab/)
    await waitFor(() => { expect(document.title).toBe('Alarms · Dallas, Lab · Service Health Monitor') })
    await toggleTag(user, /^Austin/)
    await waitFor(() => { expect(document.title).toBe('Alarms · Dallas, Lab +1 · Service Health Monitor') })
    await toggleTag(user, /^Untagged/)
    await toggleTag(user, /^Dallas/)
    await toggleTag(user, /^Lab/)
    await toggleTag(user, /^Austin/)
    await waitFor(() => { expect(document.title).toBe('Alarms · Untagged · Service Health Monitor') })
  })
})

describe('search', () => {
  it('says that only the tagged devices were searched and can search everything', async () => {
    const hits = { service: [searchItem({ id: 's1', title: 'Skiff Action HD', serviceId: 's1' })] }
    const options = { ...tagFleet(), search: { items: hits } }
    const { user, router } = await mount('/?tags=Dallas', createTagBackend(options))
    await user.type(screen.getByRole('combobox'), 'skiff')
    expect(await screen.findByText('Only devices tagged Dallas are searched.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Search all devices' }))
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
  })
})

describe('the old /vdcms paths', () => {
  it.each([
    ['/vdcms', '/devices', {}],
    ['/vdcms/a?tab=alarms&from=now-6h&tags=Dallas', '/devices/a', { tab: 'alarms', from: 'now-6h', tags: 'Dallas' }],
    ['/vdcms/a/alarm-audit?profile=p1', '/devices/a/alarm-audit', { profile: 'p1' }],
    ['/vdcms?health=%5B%22ALARM%22%5D', '/devices', { health: ['ALARM'] }],
  ])('%s redirects to %s and keeps the search', async (from, to, search) => {
    const { router } = await mount(from)
    await waitFor(() => { expect(router.state.location.pathname).toBe(to) })
    expect(router.state.location.search).toMatchObject(search)
    expect(router.history.location.pathname).toBe(to) // replaced, not pushed: Back does not bounce
  })

  it('the rail links to /devices and the g d shortcut still goes there', async () => {
    const { user, router } = await mount('/')
    expect(screen.getByRole('link', { name: /^Devices(?! down)/ })).toHaveAttribute('href', '/devices')
    await user.keyboard('gd')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/devices') })
  })
})
