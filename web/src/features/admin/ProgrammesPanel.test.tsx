import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { OverrideCreated, OverrideItem } from '@/api/correlation'
import { createFakeBackend, memberFixture, serviceFixture, urlOf } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const ent = (id: string, kind: string, name: string, vdcmId = 'src', vdcmName = 'Source') => ({ entityId: id, kind, name, vdcmId, vdcmName })

const item = (o: Partial<OverrideItem> & { id: string }): OverrideItem => ({
  type: 'different_programme',
  entities: [ent('p1', 'processing_service', 'Soccer'), ent('p2', 'processing_service', 'OCI')],
  createdBy: 'ann',
  createdAt: '2026-11-14T09:00:00Z',
  result: 'applied',
  reason: 'split into separate services at an input service that feeds them both',
  sentence: 'operator override: "Soccer" and "OCI" are separate services (different programmes): applied, split into separate services at an input service that feeds them both.',
  ...o,
})

interface Written {
  method: string
  url: string
  body: unknown
  csrf: string | null
}

function backendWith(
  initial: OverrideItem[],
  opts: { createError?: { status: number; field?: string; message: string }; patchError?: { status: number; field?: string; message: string }; created?: OverrideCreated } = {},
) {
  const inner = createFakeBackend({
    role: 'engineer',
    services: [serviceFixture({ id: 'svc-oci', name: 'OCI', vdcms: [{ id: 'src', name: 'Source' }] }), serviceFixture({ id: 'svc-other', name: 'Other' })],
    members: {
      'svc-oci': [
        memberFixture({ entityId: 'p1', kind: 'processing_service', label: 'Soccer', vdcmId: 'src', vdcmName: 'Source' }),
        memberFixture({ entityId: 'p2', kind: 'processing_service', label: 'OCI', vdcmId: 'src', vdcmName: 'Source' }),
        memberFixture({ entityId: 'o1', kind: 'output_ts', label: 'SRT :26015', vdcmId: 'src', vdcmName: 'Source' }),
        memberFixture({ entityId: 'x1', kind: 'output_service', label: 'OCI out', vdcmId: 'dst', vdcmName: 'Other device' }),
      ],
    },
  })
  let items = initial
  const written: Written[] = []
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': status >= 400 ? 'application/problem+json' : 'application/json' } })
  const fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    if (url.includes('/correlation/overrides')) {
      const method = (init?.method ?? 'GET').toUpperCase()
      if (method === 'GET') return Promise.resolve(json(200, { items, total: items.length }))
      const headers = new Headers(init?.headers)
      written.push({ method, url, body: init?.body ? JSON.parse(init.body as string) : undefined, csrf: headers.get('X-CSRF-Token') })
      if (method === 'POST') {
        if (opts.createError) {
          const e = opts.createError
          return Promise.resolve(json(e.status, { title: 'Unprocessable Entity', status: e.status, detail: e.message, errors: e.field ? [{ field: e.field, code: 'invalid', message: e.message }] : [] }))
        }
        const body = written[written.length - 1]?.body as { type: OverrideItem['type']; entityIds: string[] }
        const made = item({ id: 'new1', type: body.type, entities: body.entityIds.map((id) => ent(id, 'processing_service', id)) })
        items = [...items, made]
        return Promise.resolve(json(201, opts.created ?? { override: made, existing: false, supersedes: [] }))
      }
      if (method === 'PATCH') {
        if (opts.patchError) {
          const e = opts.patchError
          return Promise.resolve(json(e.status, { title: 'Unprocessable Entity', status: e.status, detail: e.message, errors: e.field ? [{ field: e.field, code: 'invalid', message: e.message }] : [] }))
        }
        const id = decodeURIComponent(url.split('/correlation/overrides/')[1] ?? '')
        const body = written[written.length - 1]?.body as { serviceName: string | null }
        let updated: OverrideItem | undefined
        items = items.map((i) => {
          if (i.id !== id) return i
          const next: OverrideItem = { ...i }
          delete next.serviceName
          if (body.serviceName !== null) Object.assign(next, { serviceName: body.serviceName, named: true })
          updated = next
          return next
        })
        return Promise.resolve(json(200, { override: updated, changed: true }))
      }
      if (method === 'DELETE') {
        const id = decodeURIComponent(url.split('/correlation/overrides/')[1] ?? '')
        items = items.filter((i) => i.id !== id)
        return Promise.resolve(json(200, { id, removed: true }))
      }
    }
    return inner.fetch(input, init)
  }
  return { fetch: vi.fn(fetch) as unknown as typeof inner.fetch, written }
}

const waitForRow = async (id: string): Promise<HTMLElement> => {
  await screen.findByRole('heading', { name: 'Programme overrides' })
  await waitFor(() => { expect(document.querySelector(`[data-override-row="${id}"]`)).not.toBeNull() })
  return document.querySelector(`[data-override-row="${id}"]`) as HTMLElement
}

describe('Programme overrides panel', () => {
  it('lists the overrides with the entities, what the engine made of each, and who made it', async () => {
    const backend = backendWith([
      item({ id: 'a' }),
      item({ id: 'b', type: 'one_programme', result: 'overridden', by: 'c', sentence: 'operator override: "Soccer" and "OCI" are one service (one programme): not applied, a newer override says the opposite for the same entities; it wins (override c).' }),
      item({ id: 'c', type: 'never_merge', result: undefined, sentence: undefined }),
      item({ id: 'd', result: 'not_possible', sentence: 'operator override: ... cannot be applied, there is nothing to split at; the automatic result stays.' }),
    ])
    renderApp('/admin?tab=programmes', backend)
    expect(await screen.findByRole('heading', { name: 'Programme overrides' })).toBeInTheDocument()
    expect(screen.getByText('4 overrides')).toBeInTheDocument()
    const a = document.querySelector('[data-override-row="a"]') as HTMLElement
    expect(within(a).getByText('Different programmes')).toBeInTheDocument()
    expect(within(a).getByText('Applied')).toBeInTheDocument()
    expect(a).toHaveTextContent('Soccer (processing service, Source)')
    expect(a).toHaveTextContent('OCI (processing service, Source)')
    expect(a).toHaveTextContent('operator override')
    expect(a).toHaveTextContent('ann')
    const b = document.querySelector('[data-override-row="b"]') as HTMLElement
    expect(within(b).getByText('Overridden by a newer one')).toBeInTheDocument()
    expect(b).toHaveTextContent('a newer override says the opposite')
    expect(within(document.querySelector('[data-override-row="c"]') as HTMLElement).getByText('Never merge')).toBeInTheDocument()
    expect(within(document.querySelector('[data-override-row="d"]') as HTMLElement).getByText('Cannot be applied')).toBeInTheDocument()
  })

  it('says so when there are none, and offers the form', async () => {
    renderApp('/admin?tab=programmes', backendWith([]))
    expect(await screen.findByText('No overrides')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Add override' })).toBeDisabled()
  })

  it('adds an override: find a service, tick two entities, send the type and the entity ids with the CSRF token', async () => {
    const user = userEvent.setup()
    const backend = backendWith([])
    renderApp('/admin?tab=programmes', backend)
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    // Only the entities that carry or deliver a programme can be named: the output TS is not offered.
    expect(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ })).toBeInTheDocument()
    expect(screen.queryByRole('checkbox', { name: /SRT :26015/ })).not.toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    expect(screen.getByRole('button', { name: 'Add override' })).toBeDisabled() // one is not enough
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    expect(within(screen.getByRole('list', { name: 'Chosen entities' })).getAllByRole('listitem')).toHaveLength(2)
    await user.selectOptions(screen.getByLabelText('These entities are'), 'one_programme')
    await user.click(screen.getByRole('button', { name: 'Add override' }))
    await waitFor(() => { expect(backend.written).toHaveLength(1) })
    const w = backend.written[0] as Written
    expect(w.method).toBe('POST')
    expect(w.body).toEqual({ type: 'one_programme', entityIds: ['p1', 'p2'] })
    expect(w.csrf).toBeTruthy()
    expect(await screen.findByText(/Override stored/)).toBeInTheDocument()
    await waitFor(() => { expect(document.querySelector('[data-override-row="new1"]')).not.toBeNull() })
  })

  it('refuses entities of two devices before asking the server', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=programmes', backendWith([]))
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /OCI out \(output service, Other device\)/ }))
    expect(screen.getByRole('alert')).toHaveTextContent('different devices')
    expect(screen.getByRole('button', { name: 'Add override' })).toBeDisabled()
  })

  it('shows the reason of a refusal by the server', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=programmes', backendWith([], { createError: { status: 422, field: 'entityIds', message: 'no such entity (or it was removed): p2' } }))
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    await user.click(screen.getByRole('button', { name: 'Add override' }))
    expect(await screen.findByText('no such entity (or it was removed): p2')).toBeInTheDocument()
  })

  it('says which older overrides a new one hides', async () => {
    const user = userEvent.setup()
    const created: OverrideCreated = { override: item({ id: 'n' }), existing: false, supersedes: ['a'] }
    renderApp('/admin?tab=programmes', backendWith([item({ id: 'a' })], { created }))
    await screen.findByText('1 override')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    await user.click(screen.getByRole('button', { name: 'Add override' }))
    expect(await screen.findByText(/It contradicts 1 older override: the newer one wins/)).toBeInTheDocument()
  })

  it('starts from the service named in the link (the shortcut of the service header and of Service identity)', async () => {
    renderApp('/admin?tab=programmes&service=svc-oci', backendWith([]))
    expect(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ })).toBeInTheDocument()
    expect(screen.getByText(/Entities of OCI/)).toBeInTheDocument()
  })

  it('removes an override after a confirmation that says what happens', async () => {
    const user = userEvent.setup()
    const backend = backendWith([item({ id: 'a' })])
    renderApp('/admin?tab=programmes', backend)
    await user.click(await screen.findByRole('button', { name: /Remove the different programmes override of Soccer and OCI/ }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('gives the automatic result back')
    expect(dialog).not.toHaveTextContent('new service') // only a one-programme override comes back as a new service
    await user.click(within(dialog).getByRole('button', { name: 'Remove override' }))
    await waitFor(() => { expect(backend.written.map((w) => w.method)).toEqual(['DELETE']) })
    expect((backend.written[0] as Written).url).toContain('/correlation/overrides/a')
    expect((backend.written[0] as Written).csrf).toBeTruthy()
    expect(await screen.findByText('No overrides')).toBeInTheDocument()
  })

  it('warns, when a one-programme override is removed, that the merged-away part comes back as a new service', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=programmes', backendWith([item({ id: 'o1', type: 'one_programme', result: 'applied' })]))
    await user.click(await screen.findByRole('button', { name: /Remove the one programme override of Soccer and OCI/ }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('new service')
    expect(dialog).toHaveTextContent('stay with it')
  })
  it('shows the name of the service of a one-programme override, and what became of it', async () => {
    const backend = backendWith([
      item({ id: 'n1', type: 'one_programme', serviceName: 'ESPORT', named: true, sentence: 'operator override: "Soccer" and "OCI" are one service (one programme): applied, joined; named "ESPORT".' }),
      item({ id: 'n2', type: 'one_programme', result: 'already' }),
      item({ id: 'n3', type: 'one_programme', serviceName: 'Lost', named: false, nameNote: 'its entities are in different services', sentence: 'operator override: ...; the name "Lost" is not used: its entities are in different services.' }),
      item({ id: 'n4', type: 'different_programme' }),
    ])
    renderApp('/admin?tab=programmes', backend)
    const n1 = await waitForRow('n1')
    expect(n1.querySelector('[data-service-name]')).toHaveTextContent('ESPORT')
    expect(n1).toHaveTextContent('named "ESPORT"')
    expect((await waitForRow('n2')).querySelector('[data-service-name]')).toHaveTextContent('Automatic')
    const n3 = await waitForRow('n3')
    expect(n3.querySelector('[data-service-name]')).toHaveTextContent('Lost')
    expect(n3.querySelector('[data-service-name]')).toHaveTextContent('Not used: its entities are in different services')
    expect((await waitForRow('n4')).querySelector('[data-service-name]')).toHaveTextContent('–')
    // Only a one-programme override has a name to edit.
    expect(within(n1).getByRole('button', { name: /Edit the service name/ })).toBeInTheDocument()
    expect(within(await waitForRow('n4')).queryByRole('button', { name: /Edit the service name/ })).not.toBeInTheDocument()
  })

  it('adds a one-programme override with a service name (trimmed); a different-programme override has no name field', async () => {
    const user = userEvent.setup()
    const backend = backendWith([])
    renderApp('/admin?tab=programmes', backend)
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    expect(screen.queryByLabelText(/Name of the service/)).not.toBeInTheDocument() // different programmes is the default
    await user.selectOptions(screen.getByLabelText('These entities are'), 'one_programme')
    await user.type(screen.getByLabelText(/Name of the service/), '  ESPORT  ')
    await user.click(screen.getByRole('button', { name: 'Add override' }))
    await waitFor(() => { expect(backend.written).toHaveLength(1) })
    expect((backend.written[0] as Written).body).toEqual({ type: 'one_programme', entityIds: ['p1', 'p2'], serviceName: 'ESPORT' })
    // The field is empty again for the next override.
    await waitFor(() => { expect(screen.getByLabelText(/Name of the service/)).toHaveValue('') })
  })

  it('does not send a name that was typed and then left behind by choosing different programmes', async () => {
    const user = userEvent.setup()
    const backend = backendWith([])
    renderApp('/admin?tab=programmes', backend)
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    await user.selectOptions(screen.getByLabelText('These entities are'), 'one_programme')
    await user.type(screen.getByLabelText(/Name of the service/), 'ESPORT')
    await user.selectOptions(screen.getByLabelText('These entities are'), 'different_programme')
    await user.click(screen.getByRole('button', { name: 'Add override' }))
    await waitFor(() => { expect(backend.written).toHaveLength(1) })
    expect((backend.written[0] as Written).body).toEqual({ type: 'different_programme', entityIds: ['p1', 'p2'] })
  })

  it('refuses a name that is too long or has a line break before asking the server', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=programmes', backendWith([]))
    await screen.findByText('No overrides')
    await user.type(screen.getByLabelText('Find a service'), 'OCI')
    await user.selectOptions(await screen.findByLabelText('Service'), 'svc-oci')
    await user.click(await screen.findByRole('checkbox', { name: /Soccer \(processing service, Source\)/ }))
    await user.click(screen.getByRole('checkbox', { name: /^OCI \(processing service, Source\)/ }))
    await user.selectOptions(screen.getByLabelText('These entities are'), 'one_programme')
    const field = screen.getByLabelText(/Name of the service/)
    await user.click(field)
    await user.paste('x'.repeat(121))
    expect(screen.getByText('At most 120 characters.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Add override' })).toBeDisabled()
    await user.clear(field)
    await user.paste('x'.repeat(120))
    expect(screen.getByRole('button', { name: 'Add override' })).toBeEnabled()
    await user.clear(field)
    await user.paste('ES\u0007PN')
    expect(screen.getByText(/No line breaks, tabs or other control characters/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Add override' })).toBeDisabled()
  })

  it('edits the service name of an override with PATCH and the CSRF token, and clears it with null', async () => {
    const user = userEvent.setup()
    const backend = backendWith([item({ id: 'o1', type: 'one_programme', result: 'applied' })])
    renderApp('/admin?tab=programmes', backend)
    await user.click(await screen.findByRole('button', { name: /Edit the service name of the one programme override of Soccer and OCI/ }))
    const dialog = await screen.findByRole('dialog')
    const save = within(dialog).getByRole('button', { name: 'Save name' })
    expect(save).toBeDisabled() // nothing changed yet
    await user.type(within(dialog).getByLabelText('Service name'), ' ESPORT ')
    await user.click(save)
    await waitFor(() => { expect(backend.written).toHaveLength(1) })
    const w = backend.written[0] as Written
    expect(w.method).toBe('PATCH')
    expect(w.url).toContain('/correlation/overrides/o1')
    expect(w.body).toEqual({ serviceName: 'ESPORT' })
    expect(w.csrf).toBeTruthy()
    expect(await screen.findByText(/Service name saved/)).toBeInTheDocument()
    await waitFor(() => { expect(document.querySelector('[data-override-row="o1"] [data-service-name]')).toHaveTextContent('ESPORT') })
    // Clearing: the button says what it does, and null goes to the server.
    await user.click(screen.getByRole('button', { name: /Edit the service name of the one programme override of Soccer and OCI/ }))
    const again = await screen.findByRole('dialog')
    expect(within(again).getByLabelText('Service name')).toHaveValue('ESPORT')
    await user.clear(within(again).getByLabelText('Service name'))
    await user.click(within(again).getByRole('button', { name: 'Use the automatic name' }))
    await waitFor(() => { expect(backend.written).toHaveLength(2) })
    expect((backend.written[1] as Written).body).toEqual({ serviceName: null })
    expect(await screen.findByText(/automatic name comes back/)).toBeInTheDocument()
    await waitFor(() => { expect(document.querySelector('[data-override-row="o1"] [data-service-name]')).toHaveTextContent('Automatic') })
  })

  it('shows the reason when the server refuses the name, and keeps the dialog open', async () => {
    const user = userEvent.setup()
    renderApp('/admin?tab=programmes', backendWith([item({ id: 'o1', type: 'one_programme', result: 'applied' })], { patchError: { status: 422, field: 'serviceName', message: 'the name has a control character' } }))
    await user.click(await screen.findByRole('button', { name: /Edit the service name/ }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText('Service name'), 'ESPORT')
    await user.click(within(dialog).getByRole('button', { name: 'Save name' }))
    expect(await within(dialog).findByText('the name has a control character')).toBeInTheDocument()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })
})
