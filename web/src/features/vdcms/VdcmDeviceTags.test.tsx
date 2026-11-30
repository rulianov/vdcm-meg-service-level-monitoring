import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture, type FakeBackend } from '@/test/fakeVdcmApi'
import { importRowFixture } from '@/test/fakeVdcmImportApi'
import { renderApp } from '@/test/renderApp'
import type { Role } from '@/domain/roles'

afterEach(() => {
  vi.unstubAllGlobals()
})

/** The list's own filter chip, not the global switcher pill ("Tags: all"). */
const TAG_FILTER = /^Tag\s*(\(\d+\))?$/

/** `lab` is carried by three devices, spelled `lab` on two and `Lab` on one; `prod` by one; Delta (a MEG) is the only one with two tags. */
const fleet = () => [
  vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1', tags: ['lab'], health: 'ALARM' }),
  vdcmFixture({ id: 'b', name: 'Bravo', mgmtHost: '10.0.0.2', tags: ['prod'] }),
  vdcmFixture({ id: 'c', name: 'Charlie', mgmtHost: '10.0.0.3', tags: ['Lab'] }),
  vdcmFixture({ id: 'd', name: 'Delta', mgmtHost: '10.0.0.4', product: 'meg', nodeType: 'MEG-X', tags: ['lab', 'Dallas'] }),
]

function setup(role: Role = 'engineer', path = '/devices', vdcms = fleet()) {
  const backend = createFakeBackend({ role, vdcms })
  const view = renderApp(path, backend)
  return { backend, ...view }
}

type User = ReturnType<typeof userEvent.setup>
const requestsTo = (b: FakeBackend, method: string, pattern: RegExp) => b.find(method, pattern)
const field = (dialog: HTMLElement, label: string) => within(dialog).getByLabelText(label)

async function openAdd(user: User) {
  await screen.findByText('Alpha')
  await user.click(screen.getAllByRole('button', { name: 'Add device' })[0] as HTMLElement)
  return screen.findByRole('dialog', { name: 'Add device' })
}

async function fillRequired(user: User, dialog: HTMLElement) {
  await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
  await user.type(field(dialog, 'Management IP or host name'), '10.0.0.9')
  await user.type(field(dialog, 'Read user name'), 'guest')
  await user.type(field(dialog, 'Read password'), 's3cr3t-pw')
}

describe('Add device: type', () => {
  it('defaults to vDCM, shows the MEG help only for MEG, and sends the product', async () => {
    const { backend } = setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    const group = within(dialog).getByRole('group', { name: 'Type' })
    expect(within(group).getByRole('radio', { name: 'vDCM' })).toBeChecked()
    expect(within(group).getByRole('radio', { name: 'MEG' })).not.toBeChecked()
    expect(within(dialog).queryByText(/MEG uses the same REST API/)).not.toBeInTheDocument()

    await user.click(within(group).getByRole('radio', { name: 'MEG' }))
    expect(within(dialog).getByText('MEG uses the same REST API; metric and alarm coverage for MEG is still being verified.')).toBeInTheDocument()

    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)[0]?.body).toMatchObject({ product: 'meg' })
  })

  it('sends vDCM when the type is left alone', async () => {
    const { backend } = setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)[0]?.body).toMatchObject({ product: 'vdcm' })
  })
})

describe('Add device: tags', () => {
  const suggestions = (dialog: HTMLElement) => within(within(dialog).getByRole('group', { name: 'Tags other devices carry' })).getAllByRole('button')

  it('offers the tags other devices carry, with their counts, and states the limits', async () => {
    setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await within(dialog).findByRole('group', { name: 'Tags other devices carry' })
    expect(suggestions(dialog).map((b) => b.textContent)).toEqual(['Dallas1', 'lab3', 'prod1'])
    expect(within(dialog).getByText(/Up to 20 tags of 40 characters; upper and lower case are the same tag/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('combobox', { name: 'Location' })).not.toBeInTheDocument()
    expect(within(dialog).queryByText('Location')).not.toBeInTheDocument()
  })

  it('completes the word being typed from a suggestion and sends the tags', async () => {
    const { backend } = setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await within(dialog).findByRole('group', { name: 'Tags other devices carry' })
    const tags = field(dialog, 'Tags')
    await user.type(tags, 'pr')
    expect(suggestions(dialog).map((b) => b.textContent)).toEqual(['prod1'])
    await user.click(suggestions(dialog)[0] as HTMLElement)
    expect(tags).toHaveValue('prod, ')
    await user.type(tags, 'new')
    expect(within(dialog).queryByRole('group', { name: 'Tags other devices carry' })).not.toBeInTheDocument() // nothing matches "new"
    await user.clear(tags)
    await user.type(tags, 'prod, ')
    expect(suggestions(dialog).map((b) => b.textContent)).toEqual(['Dallas1', 'lab3']) // prod is entered already
    await user.click(suggestions(dialog)[1] as HTMLElement)
    expect(tags).toHaveValue('prod, lab, ')

    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)[0]?.body).toMatchObject({ tags: ['prod', 'lab'] })
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)[0]?.body).not.toHaveProperty('location')
  })

  it('sends the tags trimmed and without repeats in any case; the server answer is what the list shows', async () => {
    const { backend } = setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await user.type(field(dialog, 'Tags'), ' Edge,  edge , Spare ,')
    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)[0]?.body).toMatchObject({ tags: ['Edge', 'Spare'] })
    expect(backend.vdcms.at(-1)?.tags).toEqual(['Edge', 'Spare'])
  })

  it('refuses more than 20 tags or a tag over 40 characters before sending', async () => {
    const { backend } = setup()
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await fillRequired(user, dialog)
    const tags = field(dialog, 'Tags')
    await user.type(tags, 'x'.repeat(41))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByText(/Each tag is at most 40 characters/)).toBeInTheDocument()
    expect(tags).toHaveAttribute('aria-invalid', 'true')
    await user.clear(tags)
    await user.type(tags, Array.from({ length: 21 }, (_, i) => `t${i}`).join(','))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByText(/At most 20 tags per device/)).toBeInTheDocument()
    expect(requestsTo(backend, 'POST', /^\/vdcms$/)).toHaveLength(0)
  })

  it('shows the message of a 400 from the server', async () => {
    const { backend } = setup()
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      init?.method === 'POST' && (typeof input === 'string' ? input : '').endsWith('/vdcms')
        ? Promise.resolve(Response.json({ title: '400', status: 400, detail: 'at most 20 tags per device' }, { status: 400 }))
        : (real?.(input, init) ?? Promise.reject(new Error('no impl'))),
    )
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await user.type(field(dialog, 'Tags'), 'a')
    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByText('at most 20 tags per device')).toBeInTheDocument()
  })
})

describe('Edit device: type and tags', () => {
  it('starts from the stored values and sends only the change', async () => {
    const { backend } = setup('engineer', '/devices/a')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit Alpha' })
    expect(field(dialog, 'Tags')).toHaveValue('lab')
    expect(within(dialog).getByRole('radio', { name: 'vDCM' })).toBeChecked()
    await user.type(field(dialog, 'Tags'), ', Dallas')
    await user.click(within(dialog).getByRole('radio', { name: 'MEG' }))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'PATCH', /^\/vdcms\/a$/)[0]?.body).toEqual({ tags: ['lab', 'Dallas'], product: 'meg' })
    expect(backend.vdcms.find((v) => v.id === 'a')).toMatchObject({ tags: ['lab', 'Dallas'], product: 'meg' })
  })

  it('removes the tags with an empty field and refreshes the tag list', async () => {
    const { backend } = setup('engineer', '/devices/b')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit Bravo' })
    await user.clear(field(dialog, 'Tags'))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(requestsTo(backend, 'PATCH', /^\/vdcms\/b$/)[0]?.body).toEqual({ tags: [] })
    await waitFor(() => { expect(requestsTo(backend, 'GET', /^\/device-tags$/).length).toBeGreaterThan(1) })
  })
})

describe('Devices list: type and tags', () => {
  it('shows the type badge and the tags of every row', async () => {
    setup()
    await screen.findByText('Alpha')
    const alpha = screen.getByRole('row', { name: /Alpha/ })
    expect(alpha.querySelector('[data-product="vdcm"]')).toHaveTextContent('vDCM')
    expect(within(alpha).getByText('lab')).toBeInTheDocument()
    const delta = screen.getByRole('row', { name: /Delta/ })
    expect(delta.querySelector('[data-product="meg"]')).toHaveTextContent('MEG')
    expect(within(delta).getByText('Dallas')).toBeInTheDocument()
    expect(within(delta).getByText('lab')).toBeInTheDocument()
  })

  it('filters by type through the URL and sends product', async () => {
    const { backend, router } = setup()
    await screen.findByText('Alpha')
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Type/ }))
    expect((await screen.findAllByRole('menuitemcheckbox')).map((o) => o.textContent)).toEqual(['vDCM', 'MEG'])
    await user.click(screen.getByRole('menuitemcheckbox', { name: 'MEG' }))
    await waitFor(() => { expect(screen.queryByText('Alpha')).not.toBeInTheDocument() })
    expect(screen.getByText('Delta')).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ product: ['meg'] })
    expect(backend.requests.some((r) => r.path === '/vdcms' && r.query.get('product') === 'meg')).toBe(true)
  })

  it('sends no product when both types are chosen', async () => {
    const backend = createFakeBackend({ vdcms: fleet() })
    renderApp(`/devices?product=${encodeURIComponent('["vdcm","meg"]')}`, backend)
    await screen.findByText('Alpha')
    expect(screen.getByText('Delta')).toBeInTheDocument()
    expect(backend.requests.some((r) => r.path === '/vdcms' && r.query.has('product'))).toBe(false)
  })

  it('shows at most three tags as chips and counts the rest', async () => {
    const many = vdcmFixture({ id: 'm', name: 'Mike', mgmtHost: '10.0.0.9', tags: ['t1', 't2', 't3', 't4', 't5'] })
    setup('viewer', '/devices', [many])
    const row = await screen.findByRole('row', { name: /Mike/ })
    for (const t of ['t1', 't2', 't3']) expect(within(row).getByText(t)).toBeInTheDocument()
    expect(within(row).queryByText('t4')).not.toBeInTheDocument()
    expect(within(row).getByText('+2')).toHaveAttribute('title', 't4, t5')
  })

  it('has no Location filter and no Manage locations button any more', async () => {
    setup()
    await screen.findByText('Alpha')
    expect(screen.queryByRole('button', { name: /Location/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Manage locations' })).not.toBeInTheDocument()
    expect(screen.queryByRole('columnheader', { name: 'Location' })).not.toBeInTheDocument()
  })

  it('has its own Tag filter fed by the device tags, with counts', async () => {
    const { backend, router } = setup()
    await screen.findByText('Alpha')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: TAG_FILTER }))
    expect((await screen.findAllByRole('menuitemcheckbox')).map((o) => o.textContent)).toEqual(['Dallas (1)', 'lab (3)', 'prod (1)'])
    await user.click(screen.getByRole('menuitemcheckbox', { name: 'lab (3)' }))
    await waitFor(() => { expect(screen.queryByText('Bravo')).not.toBeInTheDocument() })
    // lab, Lab: the server matches without regard to case, and so does the list
    for (const name of ['Alpha', 'Charlie', 'Delta']) expect(screen.getByText(name)).toBeInTheDocument()
    expect(router.state.location.search).toEqual({ tag: ['lab'] })
    const last = backend.requests.filter((r) => r.path === '/vdcms' && r.query.has('tag')).at(-1)
    expect(last?.query.get('tag')).toBe('lab')
  })

  it('is not pre-filled and does not follow the global tag filter', async () => {
    const { backend } = setup('engineer', '/devices?tags=prod')
    await screen.findByText('Alpha')
    for (const name of ['Bravo', 'Charlie', 'Delta']) expect(screen.getByText(name)).toBeInTheDocument()
    expect(backend.requests.filter((r) => r.path === '/vdcms').every((r) => !r.query.has('deviceTag') && !r.query.has('tag'))).toBe(true)
    expect(screen.getByRole('button', { name: /^Tags: prod \(not applied on Devices\)/ })).toHaveClass('opacity-60')
  })

  it('keeps a Tag filter that no device carries any more visible, so that it can be removed', async () => {
    const { router } = setup('engineer', '/devices?tag=Gone')
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: TAG_FILTER }))
    expect(await screen.findByRole('menuitemcheckbox', { name: 'Gone' })).toBeChecked()
    await user.keyboard('{Escape}')
    expect(await screen.findByText('No devices match these filters')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByText('Alpha')).toBeInTheDocument()
    expect(router.state.location.search).toEqual({})
  })
})

describe('Device detail: type and tags', () => {
  it('shows the badge and the tags as chips in the header, and the full list in the Overview', async () => {
    setup('viewer', '/devices/d')
    const heading = await screen.findByRole('heading', { name: 'Delta' })
    const header = heading.parentElement as HTMLElement
    expect(header.querySelector('[data-product="meg"]')).toHaveTextContent('MEG')
    expect(within(header).getByText('lab')).toBeInTheDocument()
    expect(within(header).getByText('Dallas')).toBeInTheDocument()
    const overview = screen.getByRole('tabpanel')
    expect(within(overview).getByText('Tags').nextElementSibling).toHaveTextContent('lab, Dallas')
    expect(within(overview).queryByText('Location')).not.toBeInTheDocument()
    expect(within(overview).getByText('Type').nextElementSibling).toHaveTextContent('MEG')
    expect(within(overview).getByText('Node type (reported by the device)').nextElementSibling).toHaveTextContent('MEG-X')
  })

  it('shows no tag chips for a device without tags', async () => {
    setup('viewer', '/devices/x', [vdcmFixture({ id: 'x', name: 'Xray' })])
    const header = (await screen.findByRole('heading', { name: 'Xray' })).parentElement as HTMLElement
    expect(header.querySelector('[title^="Tags:"]')).toBeNull()
    expect(within(screen.getByRole('tabpanel')).getByText('Tags').nextElementSibling).toHaveTextContent('None')
  })
})

describe('Generic wording', () => {
  /** Text and attribute values of a region, without the product-type badges where "vDCM" and "MEG" are allowed. */
  function words(root: Element): string {
    const copy = root.cloneNode(true) as Element
    copy.querySelectorAll('[data-product]').forEach((e) => { e.remove() })
    // The Type control is where the product labels are chosen.
    copy.querySelectorAll('fieldset').forEach((f) => { if (f.querySelector('legend')?.textContent === 'Type') f.remove() })
    const attrs = [...copy.querySelectorAll('[aria-label],[title],[placeholder]')].flatMap((e) => ['aria-label', 'title', 'placeholder'].map((a) => e.getAttribute(a) ?? ''))
    return `${copy.textContent}\n${attrs.join('\n')}`
  }
  const ours = (root: Element) => words(root)
  const page = () => (document.getElementById('page-title') as HTMLElement).closest('section') as HTMLElement

  it('the Devices page, its dialogs and its empty states do not say vDCM outside the type labels', async () => {
    setup('admin')
    await screen.findByText('Alpha')
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Devices')
    expect(ours(page())).not.toMatch(/vDCM/)
    const user = userEvent.setup()

    await user.click(screen.getAllByRole('button', { name: 'Add device' })[0] as HTMLElement)
    expect(ours(await screen.findByRole('dialog', { name: 'Add device' }))).not.toMatch(/vDCM/)
    await user.keyboard('{Escape}')

    await user.click(screen.getByRole('button', { name: /Import…/ }))
    // The help names the column values in lower case (`vdcm`, `meg`), which is the file format, not the product label.
    expect(ours(await screen.findByRole('dialog', { name: 'Import devices from Excel' }))).not.toMatch(/vDCM/)
  })

  it('the detail page, all its tab names and its dialogs do not say vDCM outside the badge', async () => {
    setup('engineer', '/devices/a')
    await screen.findByRole('heading', { name: 'Alpha' })
    expect(ours(page())).not.toMatch(/vDCM/)
    expect(screen.getByRole('tablist', { name: 'Device sections' })).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Delete' }))
    expect(ours(await screen.findByRole('alertdialog'))).not.toMatch(/vDCM/)
  })

  it.each(['alarms', 'services'] as const)('the %s tab names the device, not the product', async (tab) => {
    setup('viewer', `/devices/a?tab=${tab}`)
    await screen.findByRole('heading', { name: 'Alpha' })
    await waitFor(() => { expect(screen.getByRole('tabpanel')).toHaveTextContent(/No (open )?(alarms|services)/) })
    expect(ours(screen.getByRole('tabpanel'))).not.toMatch(/vDCM/)
  })

  it.each(['/', '/alarms', '/services', '/alarms?view=incidents', '/alarm-audit', '/reports', '/notifications', '/admin?tab=system'])(
    'the page %s says device, not vDCM, in its labels, filters and empty states',
    async (path) => {
      setup('admin', path)
      await waitFor(() => { expect(document.getElementById('page-title')).toBeInTheDocument() })
      await waitFor(() => { expect(screen.queryByText(/Loading/)).not.toBeInTheDocument() })
      expect(ours(page())).not.toMatch(/vDCM/)
    },
  )

  it('the empty list says devices', async () => {
    setup('viewer', '/devices', [])
    expect(await screen.findByRole('heading', { name: 'No devices registered yet' })).toBeInTheDocument()
    expect(screen.getByText('An engineer can register devices here.')).toBeInTheDocument()
    expect(ours(page())).not.toMatch(/vDCM/)
  })
})

describe('Import help', () => {
  it('lists the Tags and Product columns and shows a row error for a refused tag', async () => {
    const backend = createFakeBackend({
      role: 'admin',
      vdcms: fleet(),
      vdcmImport: {
        rows: [
          importRowFixture({
            row: 4,
            action: 'error',
            name: 'Echo',
            errors: [{ field: 'tags', message: 'at most 20 tags per device' }],
          }),
        ],
      },
    })
    renderApp('/devices', backend)
    const user = userEvent.setup()
    await screen.findByText('Alpha')
    await user.click(screen.getByRole('button', { name: /Import…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Import devices from Excel' })
    const help = within(dialog).getByText(/are separated by commas/)
    expect(help).toHaveTextContent('Product is vdcm or meg')
    expect(help).toHaveTextContent('a blank cell keeps the stored value')
    expect(within(dialog).queryByText(/location/i)).not.toBeInTheDocument()

    await user.upload(within(dialog).getByLabelText(/Excel \(\.xlsx\) or CSV file/), new File(['x'], 'devices.xlsx'))
    const table = await within(dialog).findByRole('table', { name: 'Import plan' })
    expect(within(table).getByText('Tags:')).toBeInTheDocument()
    expect(within(table).getByText(/at most 20 tags per device/)).toBeInTheDocument()
  })
})
