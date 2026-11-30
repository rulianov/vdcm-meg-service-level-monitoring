import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, serviceFixture, urlOf, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

/** Sports is carried by three services (counting the one under test when it has it), News by two, Premium and Special by one each. */
const fleet = (tags: string[] = ['Sports'], options: FakeOptions = {}): FakeOptions => ({
  services: [
    serviceFixture({ id: 's1', name: 'FIESTA', tags }),
    serviceFixture({ id: 's2', name: 'ESPORT', tags: ['Sports', 'News'] }),
    serviceFixture({ id: 's3', name: 'Eurosprint', tags: ['sports', 'Premium'] }),
    serviceFixture({ id: 's4', name: 'BBX', tags: ['News', 'Special'] }),
  ],
  ...options,
})

async function open(options: FakeOptions = fleet()) {
  const backend = createFakeBackend(options)
  const app = renderApp('/services/s1', backend)
  await screen.findByRole('heading', { level: 1, name: 'FIESTA' })
  const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
  return { backend, header, user: userEvent.setup(), ...app }
}

const chips = (root: HTMLElement) => within(within(root).getByRole('list', { name: 'Service tags' })).getAllByRole('listitem').map((li) => li.textContent)
const editor = (header: HTMLElement) => within(header).getByRole('group', { name: 'Edit service tags' })
const field = (header: HTMLElement) => within(editor(header)).getByRole('combobox', { name: 'Add a service tag' })
const edit = async (user: ReturnType<typeof userEvent.setup>, header: HTMLElement) => {
  await user.click(within(header).getByRole('button', { name: /^(Edit|Add) service tags$/ }))
  return field(header)
}
const editorChips = (header: HTMLElement) =>
  within(editor(header))
    .queryAllByRole('button', { name: /^Remove / })
    .map((b) => b.getAttribute('aria-label')?.replace('Remove ', ''))
const patches = (backend: ReturnType<typeof createFakeBackend>) => backend.find('PATCH', /^\/services\//)

describe('Service tags in the header', () => {
  it('shows them as chips under their own label, apart from the device tags', async () => {
    const { header } = await open({
      services: [serviceFixture({ id: 's1', name: 'FIESTA', tags: ['Sports', 'Premium'], deviceTags: ['lab'] })],
    })
    expect(chips(header)).toEqual(['Sports', 'Premium'])
    expect(within(header).getByText('Service tags')).toBeInTheDocument()
    expect(within(header).getByText('Device tags')).toBeInTheDocument()
    // The device tag is not among the service tags, and the other way round.
    expect(within(within(header).getByRole('list', { name: 'Service tags' })).queryByText('lab')).not.toBeInTheDocument()
    expect(within(header).getByTitle('Tags: lab')).not.toContainElement(within(header).getByText('Sports'))
  })

  describe('a viewer', () => {
    it('sees the chips and nothing to edit', async () => {
      const { header } = await open(fleet(['Sports', 'Premium'], { role: 'viewer' }))
      expect(chips(header)).toEqual(['Sports', 'Premium'])
      expect(within(header).queryByRole('button', { name: /service tags/i })).not.toBeInTheDocument()
      expect(within(header).queryByRole('combobox')).not.toBeInTheDocument()
    })

    it('sees nothing at all for a service without tags', async () => {
      const { header, backend } = await open(fleet([], { role: 'viewer' }))
      expect(within(header).queryByText('Service tags')).not.toBeInTheDocument()
      expect(backend.find('GET', /^\/service-tags$/)).toHaveLength(0)
    })
  })

  it('offers an engineer to add tags to a service that has none', async () => {
    const { header } = await open(fleet([]))
    expect(within(header).getByText('Service tags')).toBeInTheDocument()
    expect(within(header).getByText('none')).toBeInTheDocument()
    expect(within(header).getByRole('button', { name: 'Add service tags' })).toBeInTheDocument()
  })

  it('does not ask for the known tags until the editor is open', async () => {
    const { header, backend, user } = await open()
    expect(backend.find('GET', /^\/service-tags$/)).toHaveLength(0)
    await edit(user, header)
    await waitFor(() => { expect(backend.find('GET', /^\/service-tags$/).length).toBeGreaterThan(0) })
  })
})

describe('The tag editor', () => {
  it('adds a tag on Enter, then saves with the replaced list', async () => {
    const { header, backend, user } = await open()
    const input = await edit(user, header)
    expect(input).toHaveFocus()
    await user.type(input, 'Premium{Enter}')
    expect(editorChips(header)).toEqual(['Sports', 'Premium'])
    expect(input).toHaveValue('')
    expect(patches(backend)).toHaveLength(0) // nothing is sent until it is saved
    await user.click(within(header).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(patches(backend)).toHaveLength(1) })
    expect(patches(backend)[0]?.path).toBe('/services/s1')
    expect(patches(backend)[0]?.body).toEqual({ tags: ['Sports', 'Premium'] })
    expect(patches(backend)[0]?.csrf).toBe('csrf-1')
    await waitFor(() => { expect(chips(header)).toEqual(['Sports', 'Premium']) })
    expect(within(header).queryByRole('group', { name: 'Edit service tags' })).not.toBeInTheDocument()
    expect(within(header).getByRole('button', { name: 'Edit service tags' })).toHaveFocus()
  })

  it('saves with Enter on the empty field', async () => {
    const { header, backend, user } = await open()
    const input = await edit(user, header)
    await user.type(input, 'News{Enter}{Enter}')
    await waitFor(() => { expect(patches(backend)[0]?.body).toEqual({ tags: ['Sports', 'News'] }) })
  })

  it('takes what is typed into the field when Save is clicked', async () => {
    const { header, backend, user } = await open()
    await user.type(await edit(user, header), 'Late')
    await user.click(within(header).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(patches(backend)[0]?.body).toEqual({ tags: ['Sports', 'Late'] }) })
  })

  it('adds a tag on a comma, and several from pasted text', async () => {
    const { header, user } = await open(fleet([]))
    const input = await edit(user, header)
    await user.type(input, 'one,')
    expect(editorChips(header)).toEqual(['one'])
    expect(input).toHaveValue('')
    await user.paste('two, three ,four')
    expect(editorChips(header)).toEqual(['one', 'two', 'three'])
    expect(input).toHaveValue('four')
  })

  it('removes the last tag on Backspace in the empty field, and only then', async () => {
    const { header, user } = await open(fleet(['Sports', 'Premium']))
    const input = await edit(user, header)
    await user.type(input, 'ab{Backspace}')
    expect(input).toHaveValue('a')
    expect(editorChips(header)).toEqual(['Sports', 'Premium'])
    await user.keyboard('{Backspace}{Backspace}')
    expect(editorChips(header)).toEqual(['Sports'])
    await user.keyboard('{Backspace}{Backspace}')
    expect(editorChips(header)).toEqual([])
    expect(input).toHaveFocus()
  })

  it('removes a tag with its ×, and keeps the focus in the field', async () => {
    const { header, backend, user } = await open(fleet(['Sports', 'Premium', 'News']))
    const input = await edit(user, header)
    await user.click(within(header).getByRole('button', { name: 'Remove Premium' }))
    expect(editorChips(header)).toEqual(['Sports', 'News'])
    expect(input).toHaveFocus()
    await user.click(within(header).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(patches(backend)[0]?.body).toEqual({ tags: ['Sports', 'News'] }) })
  })

  it('clears all the tags with an empty list', async () => {
    const { header, backend, user } = await open()
    await edit(user, header)
    await user.click(within(header).getByRole('button', { name: 'Remove Sports' }))
    await user.click(within(header).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(patches(backend)[0]?.body).toEqual({ tags: [] }) })
    await waitFor(() => { expect(within(header).getByText('none')).toBeInTheDocument() })
  })

  it('cancels with Escape: nothing is sent, the old tags stay, the focus goes back to Edit', async () => {
    const { header, backend, user } = await open()
    const input = await edit(user, header)
    await user.type(input, 'Premium{Enter}typing')
    await user.keyboard('{Escape}')
    expect(within(header).queryByRole('group', { name: 'Edit service tags' })).not.toBeInTheDocument()
    expect(chips(header)).toEqual(['Sports'])
    expect(patches(backend)).toHaveLength(0)
    expect(within(header).getByRole('button', { name: 'Edit service tags' })).toHaveFocus()
    // The next edit starts from the saved tags, not from the cancelled ones.
    await edit(user, header)
    expect(editorChips(header)).toEqual(['Sports'])
  })

  it('cancels with the Cancel button too, and sends nothing when nothing changed', async () => {
    const { header, backend, user } = await open()
    await edit(user, header)
    await user.click(within(header).getByRole('button', { name: 'Cancel' }))
    await edit(user, header)
    await user.click(within(header).getByRole('button', { name: 'Save' }))
    expect(within(header).queryByRole('group', { name: 'Edit service tags' })).not.toBeInTheDocument()
    expect(patches(backend)).toHaveLength(0)
  })

  describe('normalisation and limits', () => {
    it('trims, collapses spaces and keeps the first spelling of a repeat in another case', async () => {
      const { header, backend, user } = await open()
      const input = await edit(user, header)
      await user.type(input, '  Prime    time  {Enter}')
      await user.type(input, 'prime TIME{Enter}')
      await user.type(input, 'SPORTS{Enter}')
      await user.type(input, '   {Enter}') // empty: this is a save, not a tag
      expect(within(header).queryByRole('group', { name: 'Edit service tags' })).toBeNull()
      await waitFor(() => { expect(patches(backend)[0]?.body).toEqual({ tags: ['Sports', 'Prime time'] }) })
    })

    it('does not take a tag of more than 40 characters, and says so as it is typed', async () => {
      const { header, backend, user } = await open()
      const input = await edit(user, header)
      const long = 'x'.repeat(41)
      await user.type(input, long)
      expect(await within(header).findByText(/A tag is at most 40 characters/)).toBeInTheDocument()
      expect(input).toHaveAttribute('aria-invalid', 'true')
      await user.keyboard('{Enter}')
      expect(editorChips(header)).toEqual(['Sports'])
      expect(input).toHaveValue(long)
      await user.click(within(header).getByRole('button', { name: 'Save' }))
      expect(patches(backend)).toHaveLength(0)
      await user.click(input)
      await user.keyboard('{Backspace}')
      expect(within(header).queryByText(/A tag is at most 40 characters/)).not.toBeInTheDocument()
      expect(input).toHaveAttribute('aria-invalid', 'false')
      await user.keyboard('{Enter}')
      expect(editorChips(header)).toEqual(['Sports', 'x'.repeat(40)])
    })

    it('does not take a 21st tag', async () => {
      const twenty = Array.from({ length: 20 }, (_, i) => `tag${String(i + 1)}`)
      const { header, user } = await open(fleet(twenty))
      const input = await edit(user, header)
      await user.type(input, 'one more')
      expect(await within(header).findByText(/A service has at most 20 tags/)).toBeInTheDocument()
      await user.keyboard('{Enter}')
      expect(editorChips(header)).toHaveLength(20)
      // Taking one away makes room.
      await user.click(within(header).getByRole('button', { name: 'Remove tag7' }))
      await user.click(input)
      await user.keyboard('{Enter}')
      expect(editorChips(header)).toHaveLength(20)
      expect(editorChips(header)).toContain('one more')
    })

    it('says that a repeat is not a new tag instead of refusing it', async () => {
      const twenty = Array.from({ length: 20 }, (_, i) => `tag${String(i + 1)}`)
      const { header, user } = await open(fleet(twenty))
      const input = await edit(user, header)
      await user.type(input, 'TAG3{Enter}')
      expect(within(header).queryByText(/A service has at most 20 tags/)).not.toBeInTheDocument()
      expect(input).toHaveValue('')
    })
  })

  describe('suggestions', () => {
    it('lists the known tags that contain what is typed, most used first, in any case, without the ones already chosen', async () => {
      const { header, user } = await open(fleet([]))
      const input = await edit(user, header)
      await user.type(input, 'SP')
      const list = await within(header).findByRole('listbox')
      expect(within(list).getAllByRole('option').map((o) => o.textContent)).toEqual(['Sports2 services', 'Special1 service'])
      expect(input).toHaveAttribute('aria-expanded', 'true')
      expect(input).toHaveAttribute('aria-controls', list.id)
      await user.clear(input)
      await user.type(input, 'e')
      // Everything that contains an "e", the most used first; ties alphabetically (Sports has none).
      expect(within(await within(header).findByRole('listbox')).getAllByRole('option').map((o) => o.textContent.replace(/\d+ services?$/, ''))).toEqual(['News', 'Premium', 'Special'])
    })

    it('moves with the arrow keys, picks with Enter and keeps the typing free', async () => {
      const { header, user } = await open(fleet([]))
      const input = await edit(user, header)
      await user.type(input, 'sp')
      const options = await within(header).findAllByRole('option')
      expect(options.map((o) => o.getAttribute('aria-selected'))).toEqual(['false', 'false'])
      await user.keyboard('{ArrowDown}')
      expect(input).toHaveAttribute('aria-activedescendant', (options[0] as HTMLElement).id)
      await user.keyboard('{ArrowDown}')
      expect(within(header).getAllByRole('option').map((o) => o.getAttribute('aria-selected'))).toEqual(['false', 'true'])
      await user.keyboard('{ArrowDown}') // wraps
      expect(within(header).getAllByRole('option')[0]).toHaveAttribute('aria-selected', 'true')
      await user.keyboard('{ArrowUp}{Enter}')
      expect(editorChips(header)).toEqual(['Special'])
      expect(within(header).queryByRole('listbox')).not.toBeInTheDocument()
      expect(input).toHaveValue('')
      // With nothing highlighted Enter adds what was typed, even when it is not a known tag.
      await user.type(input, 'Brand new{Enter}')
      expect(editorChips(header)).toEqual(['Special', 'Brand new'])
    })

    it('adds the tag the way the server spells it, and offers it no more', async () => {
      const { header, user } = await open(fleet([]))
      const input = await edit(user, header)
      await user.type(input, 'news')
      await user.click(await within(header).findByRole('option', { name: /^News/ }))
      expect(editorChips(header)).toEqual(['News'])
      await user.type(input, 'new')
      expect(within(header).queryByRole('option', { name: /^News/ })).not.toBeInTheDocument()
    })

    it('opens the whole list with the arrow down on an empty field', async () => {
      const { header, user } = await open(fleet([]))
      const input = await edit(user, header)
      await within(header).findByRole('group', { name: 'Edit service tags' })
      await waitFor(() => { expect(input).toBeEnabled() })
      await user.keyboard('{ArrowDown}')
      expect(within(await within(header).findByRole('listbox')).getAllByRole('option')).toHaveLength(4)
    })

    it('closes the list with the first Escape and cancels the edit with the second', async () => {
      const { header, user } = await open(fleet([]))
      const input = await edit(user, header)
      await user.type(input, 'sp')
      await within(header).findByRole('listbox')
      await user.keyboard('{Escape}')
      expect(within(header).queryByRole('listbox')).not.toBeInTheDocument()
      expect(within(header).getByRole('group', { name: 'Edit service tags' })).toBeInTheDocument()
      expect(input).toHaveValue('sp')
      await user.keyboard('{Escape}')
      expect(within(header).queryByRole('group', { name: 'Edit service tags' })).not.toBeInTheDocument()
    })

    it('still works when the list of known tags cannot be read', async () => {
      const backend = createFakeBackend(fleet([]))
      const asked = backend.fetch.getMockImplementation()
      backend.fetch.mockImplementation((input, init) =>
        urlOf(input).includes('/service-tags') ? Promise.resolve(new Response('{}', { status: 500 })) : (asked?.(input, init) ?? Promise.reject(new Error('no fake'))),
      )
      renderApp('/services/s1', backend)
      await screen.findByRole('heading', { level: 1, name: 'FIESTA' })
      const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
      const user = userEvent.setup()
      const input = await edit(user, header)
      await user.type(input, 'sp{Enter}')
      expect(within(header).queryByRole('listbox')).not.toBeInTheDocument()
      expect(editorChips(header)).toEqual(['sp'])
    })
  })

  describe('saving', () => {
    it('shows the new tags at once, before the server has answered, and keeps them', async () => {
      const { header, backend, user, queryClient } = await open()
      const release = backend.serviceTags.hold()
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      await user.type(await edit(user, header), 'Premium{Enter}{Enter}')
      await waitFor(() => { expect(chips(header)).toEqual(['Sports', 'Premium']) })
      expect(within(header).getByRole('button', { name: 'Edit service tags' })).toHaveAttribute('aria-disabled', 'true')
      expect(header.querySelector('[aria-busy="true"]')).not.toBeNull()
      expect(invalidate).not.toHaveBeenCalled()
      release()
      await waitFor(() => { expect(invalidate).toHaveBeenCalled() })
      expect(chips(header)).toEqual(['Sports', 'Premium'])
      expect(header.querySelector('[aria-busy="true"]')).toBeNull()
    })

    it('refreshes the service detail, the services list and the known tags after a save', async () => {
      const { header, backend, user, queryClient } = await open()
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      const before = backend.find('GET', /^\/services\/s1$/).length
      await user.type(await edit(user, header), 'Premium{Enter}{Enter}')
      await waitFor(() => { expect(invalidate).toHaveBeenCalledTimes(2) })
      const keys = invalidate.mock.calls.map((c) => c[0]?.queryKey)
      expect(keys).toContainEqual(['services']) // the detail and every list, `tag` filter included
      expect(keys).toContainEqual(['service-tags'])
      await waitFor(() => { expect(backend.find('GET', /^\/services\/s1$/).length).toBeGreaterThan(before) })
      expect(backend.serviceTags.handle('GET', '/service-tags', undefined)).not.toBeNull()
    })

    it('goes back to the old tags on a 400, shows the server’s message and reopens the editor with what was typed', async () => {
      const { header, backend, user } = await open()
      const release = backend.serviceTags.hold()
      backend.serviceTags.failNext = { status: 400, detail: 'invalid tags', errors: [{ field: 'tags', code: 'invalid', message: 'a tag is at most 40 characters: “bad”' }] }
      await user.type(await edit(user, header), 'bad{Enter}{Enter}')
      await waitFor(() => { expect(chips(header)).toEqual(['Sports', 'bad']) }) // optimistic
      release()
      expect(await within(header).findByRole('alert')).toHaveTextContent('a tag is at most 40 characters: “bad”')
      expect(editorChips(header)).toEqual(['Sports', 'bad'])
      expect(field(header)).toHaveFocus()
      await user.keyboard('{Escape}')
      expect(chips(header)).toEqual(['Sports']) // rolled back
      expect(within(header).queryByRole('alert')).not.toBeInTheDocument()
    })

    it('lets the user fix a refused list and save again', async () => {
      const { header, backend, user } = await open()
      backend.serviceTags.failNext = { status: 400, detail: 'invalid tags', errors: [{ field: 'tags', code: 'invalid', message: 'nope' }] }
      await user.type(await edit(user, header), 'bad{Enter}{Enter}')
      await within(header).findByRole('alert')
      await user.click(within(header).getByRole('button', { name: 'Remove bad' }))
      await user.type(field(header), 'good{Enter}{Enter}')
      await waitFor(() => { expect(patches(backend)).toHaveLength(2) })
      expect(patches(backend)[1]?.body).toEqual({ tags: ['Sports', 'good'] })
      await waitFor(() => { expect(chips(header)).toEqual(['Sports', 'good']) })
      expect(within(header).queryByRole('alert')).not.toBeInTheDocument()
    })

    it('goes back to the old tags on a 500 and says the save failed', async () => {
      const { header, backend, user } = await open()
      backend.serviceTags.failNext = { status: 500, detail: 'database is locked' }
      await user.type(await edit(user, header), 'Premium{Enter}{Enter}')
      expect(await within(header).findByRole('alert')).toHaveTextContent('Could not save the tags: database is locked')
      await user.click(within(header).getByRole('button', { name: 'Cancel' }))
      expect(chips(header)).toEqual(['Sports'])
    })

    it('says so when the monitor cannot be reached', async () => {
      const { header, backend, user } = await open()
      const asked = backend.fetch.getMockImplementation()
      backend.fetch.mockImplementation((input, init) => (init?.method === 'PATCH' ? Promise.reject(new TypeError('Failed to fetch')) : (asked?.(input, init) ?? Promise.reject(new Error('no fake')))))
      await user.type(await edit(user, header), 'Premium{Enter}{Enter}')
      expect(await within(header).findByRole('alert')).toHaveTextContent('Could not reach the monitor to save the tags.')
      await user.click(within(header).getByRole('button', { name: 'Cancel' }))
      expect(chips(header)).toEqual(['Sports'])
    })

    it('names the role when the server answers 403 (the role changed since the page opened)', async () => {
      const { header, backend, user } = await open()
      backend.serviceTags.failNext = { status: 403, detail: 'requires the engineer role' }
      await user.type(await edit(user, header), 'Premium{Enter}{Enter}')
      expect(await within(header).findByRole('alert')).toHaveTextContent('Your role does not allow you to change service tags.')
    })
  })
})

describe('Service tags of a merged service', () => {
  const member = (id: string, name: string) => ({ id, name, functions: ['passthrough'], health: 'OK', alarmCount: 0, devices: ['MEG Gridcast'] })
  const merged = () =>
    createFakeBackend({
      services: [
        serviceFixture({
          id: 'h1', name: 'Halcyon Channel', tags: ['Movies'], memberCount: 2, names: ['Halcyon Channel HD'], healthCounts: { OK: 2 },
          members: [member('h2', 'Halcyon Channel HD'), member('h1', 'Halcyon Channel')],
        }),
        serviceFixture({ id: 'x1', name: 'Other', tags: ['Movies', 'Kids'] }),
      ],
    })

  it('shows the tags once and says the edit goes on every service of it', async () => {
    const { router } = renderApp('/services/h2', merged())
    await screen.findByRole('heading', { level: 1, name: 'Halcyon Channel' })
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/h1') })
    const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
    expect(chips(header)).toEqual(['Movies'])
    const user = userEvent.setup()
    await edit(user, header)
    expect(within(header).getByText(/The tags go on all 2 services of this merged service/)).toBeInTheDocument()
  })

  it('saves with the canonical id even when the page was opened with another member’s id', async () => {
    const backend = merged()
    const { router } = renderApp('/services/h2', backend)
    await screen.findByRole('heading', { level: 1, name: 'Halcyon Channel' })
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/h1') })
    const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
    const user = userEvent.setup()
    await user.type(await edit(user, header), 'Kids{Enter}{Enter}')
    await waitFor(() => { expect(patches(backend)).toHaveLength(1) })
    expect(patches(backend)[0]?.path).toBe('/services/h1')
    expect(patches(backend)[0]?.body).toEqual({ tags: ['Movies', 'Kids'] })
    await waitFor(() => { expect(chips(header)).toEqual(['Movies', 'Kids']) })
  })

  it('is accepted by the server on any member id, and the tags are counted once for the merged service', async () => {
    const backend = merged()
    const answer = backend.serviceTags.handle('PATCH', '/services/h2', { tags: ['Movies', 'movies', ' Drama '] })
    expect(await answer?.json()).toEqual({ id: 'h1', tags: ['Movies', 'Drama'] })
    const list = (await backend.serviceTags.handle('GET', '/service-tags', undefined)?.json()) as { tags: { tag: string; services: number }[] }
    expect(list.tags).toEqual([
      { tag: 'Movies', services: 2 },
      { tag: 'Drama', services: 1 },
      { tag: 'Kids', services: 1 },
    ])
  })
})
