import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PurgePlan } from '@/api/retention'
import type { MemberBrief } from '@/api/services'
import { maskFixture } from '@/test/fakeMaskApi'
import { silenceFixture, windowFixture } from '@/test/fakeNotifyApi'
import { alarmFixture, createFakeBackend, serviceFixture, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import { mergedLabel } from './mergedLabel'

/*
 * The pickers that attach something to a service list merged services: a rule, silence, window, mask or purge attached
 * to "Halcyon Channel · 2 services" applies to both services. The UI stores the id it was given (no fan-out into one
 * object per member); the server expands it (internal/servicegroup).
 */

afterEach(() => {
  vi.unstubAllGlobals()
})

const brief = (id: string, functions: string[]): MemberBrief => ({ id, name: 'Halcyon Channel', functions, health: 'OK', alarmCount: 0, devices: ['Alpha'] })

/** Two services that read one input service, shown as one; and a service of its own. */
function fleet(extra: Partial<FakeOptions> = {}): FakeOptions {
  return {
    role: 'admin',
    vdcms: [vdcmFixture({ id: 'a', name: 'Alpha' })],
    services: [
      serviceFixture({ id: 'm1', name: 'Halcyon Channel', memberCount: 2, members: [brief('m1', ['passthrough']), brief('m2', ['transcode', 'hls'])], healthCounts: { OK: 2 } }),
      serviceFixture({ id: 's1', name: 'Skiff Action HD' }),
    ],
    ...extra,
  }
}

const labels = { m1: { kind: 'service' as const, name: 'Halcyon Channel', memberCount: 2 }, s1: { kind: 'service' as const, name: 'Skiff Action HD', memberCount: 1 } }

function setup(path: string, options: FakeOptions) {
  const backend = createFakeBackend(options)
  const app = renderApp(path, backend)
  return { backend, ...app, user: userEvent.setup() }
}

/** No request of the page asked for the services one by one. */
const asksForMergedServices = (backend: ReturnType<typeof createFakeBackend>) => {
  const lists = backend.find('GET', /^\/services$/)
  expect(lists.length).toBeGreaterThan(0)
  expect(lists.every((r) => !r.query.has('merge'))).toBe(true)
}

describe('mergedLabel', () => {
  it('names a merged service with its size and a single service by its name', () => {
    expect(mergedLabel('Halcyon Channel', 2)).toBe('Halcyon Channel · 2 services')
    expect(mergedLabel('Halcyon Channel', 7)).toBe('Halcyon Channel · 7 services')
    expect(mergedLabel('Skiff Action HD', 1)).toBe('Skiff Action HD')
    expect(mergedLabel('Skiff Action HD', undefined)).toBe('Skiff Action HD')
  })
})

describe('Maintenance window: the service picker', () => {
  it('lists the merged service, stores the one id picked, and shows the name with its size', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', fleet({ notify: { labels, windows: [] } }))
    await user.click((await screen.findAllByRole('button', { name: /New window/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'New maintenance window' })
    await user.type(within(dialog).getByLabelText('Services'), 'Halc')
    const hit = await within(dialog).findByRole('button', { name: 'Add Halcyon Channel · 2 services' })
    await user.click(hit)
    const chips = within(dialog).getByRole('list', { name: 'Selected services' })
    expect(chips).toHaveTextContent('Halcyon Channel · 2 services')
    expect(within(dialog).getByText(/covers all of those services/)).toBeInTheDocument()
    // It cannot be added twice, also not by another member's id.
    await user.type(within(dialog).getByLabelText('Services'), 'Halc')
    expect(await within(dialog).findByText('No other service matches')).toBeInTheDocument()

    await user.type(within(dialog).getByLabelText(/^Reason/), 'Encoder swap')
    await user.click(within(dialog).getByRole('button', { name: 'Create window' }))
    expect(await screen.findByText('Maintenance window saved.')).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/maintenance-windows$/)
    // One id, not one entry per member: the server follows the group when it evaluates the window.
    expect((post?.body as { scope: { serviceIds: string[] } }).scope.serviceIds).toEqual(['m1'])
    asksForMergedServices(backend)
  })

  it('shows a stored scope as the merged name with its size, and the plain name for a service on its own', async () => {
    setup('/notifications?tab=maintenance', {
      ...fleet(),
      notify: {
        labels,
        windows: [windowFixture({ id: 'w1', reason: 'Encoder swap', scope: { serviceIds: ['m1', 's1'], vdcmIds: [], haGroupIds: [], tags: [] } })],
      },
    })
    const table = await screen.findByRole('table', { name: 'Maintenance windows' })
    expect(within(table).getByRole('row', { name: /Encoder swap/ })).toHaveTextContent('Services: Halcyon Channel · 2 services, Skiff Action HD')
  })

  it('opens an existing window with its merged service in the picker', async () => {
    const { user } = setup('/notifications?tab=maintenance', {
      ...fleet(),
      notify: { labels, windows: [windowFixture({ id: 'w1', reason: 'Encoder swap', scope: { serviceIds: ['m1'], vdcmIds: [], haGroupIds: [], tags: [] } })] },
    })
    await user.click(await screen.findByRole('button', { name: /Edit the window/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit maintenance window' })
    expect(within(dialog).getByRole('list', { name: 'Selected services' })).toHaveTextContent('Halcyon Channel · 2 services')
  })
})

describe('Silence: the service picker', () => {
  it('lists the merged service and sends the one id as the service of the matcher', async () => {
    const { backend, user } = setup('/notifications?tab=maintenance', fleet({ notify: { labels, silences: [] } }))
    await user.click((await screen.findAllByRole('button', { name: /New silence/ }))[0] as HTMLElement)
    const dialog = await screen.findByRole('dialog', { name: 'Silence notifications' })
    await user.type(within(dialog).getByLabelText('Services'), 'Halc')
    await user.click(await within(dialog).findByRole('button', { name: 'Add Halcyon Channel · 2 services' }))
    expect(within(dialog).getByRole('list', { name: 'Selected services' })).toHaveTextContent('Halcyon Channel · 2 services')
    await user.type(within(dialog).getByLabelText(/^Reason/), 'Known issue')
    await user.click(within(dialog).getByRole('button', { name: 'Silence' }))
    expect(await screen.findByText('Silence created.')).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/silences$/)
    expect((post?.body as { matcher: unknown }).matcher).toEqual({ serviceId: 'm1' })
    asksForMergedServices(backend)
  })

  it('shows a stored silence and its edit form with the merged name and size', async () => {
    const silence = silenceFixture({ id: 'sl1', matcher: { alarmName: 'SRT*', serviceId: 'm1' }, reason: 'Known issue' })
    const { user } = setup('/notifications?tab=maintenance', { ...fleet(), notify: { labels, silences: [silence] } })
    const table = await screen.findByRole('table', { name: 'Silences' })
    expect(table).toHaveTextContent('affecting Halcyon Channel · 2 services')
    await user.click(within(table).getByRole('button', { name: /Edit the silence/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Edit silence' })
    expect(within(dialog).getByRole('list', { name: 'Selected services' })).toHaveTextContent('Halcyon Channel · 2 services')
  })
})

describe('Alarm mask: the service and source pickers', () => {
  const entities = [
    { entityId: 'e-shared', vdcmId: 'a', vdcmName: 'Alpha', kind: 'input_service', label: 'Input 239.1.1.1:5000', role: 'input', serviceIds: ['m1', 'm2'] },
    { entityId: 'e-out1', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Gateway source', role: 'source', serviceIds: ['m1'] },
    { entityId: 'e-out2', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Encoder source', role: 'source', serviceIds: ['m2'] },
  ]

  it('lists the merged service in the service scope and sends one service id', async () => {
    const { backend, user } = setup('/admin?tab=masks', fleet({ role: 'engineer', masks: { masks: [] } }))
    await user.click(await screen.findByRole('button', { name: /New mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New alarm mask' })
    await user.click(within(dialog).getByRole('radio', { name: /A service/ }))
    await user.type(within(dialog).getByLabelText('Find a service'), 'Halc')
    const select = within(dialog).getByLabelText('Service')
    await waitFor(() => { expect(within(select).queryByRole('option', { name: 'Skiff Action HD' })).not.toBeInTheDocument() }) // the search filtered it
    await within(dialog).findByRole('option', { name: 'Halcyon Channel · 2 services' })
    await user.selectOptions(select, 'm1')
    expect(within(dialog).getByText(/stands for all of those services/)).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText('Alarm name'), 'PID Error')
    await user.type(within(dialog).getByLabelText('Reason'), 'Known on this channel')
    await user.click(within(dialog).getByRole('button', { name: /Create mask/ }))
    await waitFor(() => { expect(backend.masks.masks).toHaveLength(1) })
    expect(backend.find('POST', /^\/alarm-masks$/)[0]?.body).toMatchObject({ selector: { name: 'PID Error' }, scope: { kind: 'service', serviceId: 'm1' } })
    asksForMergedServices(backend)
  })

  it('lists the sources of every service of the merged service, each with the service that owns it', async () => {
    const { user, backend } = setup('/admin?tab=masks', fleet({ role: 'engineer', masks: { masks: [] }, members: { m1: entities } }))
    await user.click(await screen.findByRole('button', { name: /New mask/ }))
    const dialog = await screen.findByRole('dialog', { name: 'New alarm mask' })
    // The source scope is the first one; find the merged service, then its sources.
    await user.type(within(dialog).getByLabelText('Find a service'), 'Halc')
    await within(dialog).findByRole('option', { name: 'Halcyon Channel · 2 services' })
    await user.selectOptions(within(dialog).getByLabelText('Service'), 'm1')
    const source = within(dialog).getByLabelText('Source')
    expect(await within(dialog).findByRole('option', { name: /Input 239\.1\.1\.1:5000 \(input service\) · shared by all 2 services/ })).toBeInTheDocument()
    expect(within(source).getByRole('option', { name: /Gateway source \(source\) · Halcyon Channel \(GW\)/ })).toBeInTheDocument()
    expect(within(source).getByRole('option', { name: /Encoder source \(source\) · Halcyon Channel \(XC HLS\)/ })).toBeInTheDocument()
    await user.selectOptions(source, 'e-out2')
    await user.type(within(dialog).getByLabelText('Alarm name'), 'PID Error')
    await user.type(within(dialog).getByLabelText('Reason'), 'Encoder side only')
    await user.click(within(dialog).getByRole('button', { name: /Create mask/ }))
    await waitFor(() => { expect(backend.masks.masks).toHaveLength(1) })
    // The mask stores the entity, not the service: it keeps working when the group changes.
    expect(backend.find('POST', /^\/alarm-masks$/)[0]?.body).toMatchObject({ scope: { kind: 'source', entityId: 'e-out2' } })
  })

  it('shows the scope of a stored mask as the merged service with its size, and falls back to the plain name', async () => {
    setup('/admin?tab=masks', {
      ...fleet({ role: 'engineer' }),
      masks: {
        masks: [
          maskFixture({ id: 'k1', selector: { name: 'TS Loss' }, scope: { kind: 'service', serviceId: 'm1' }, scopeRefs: { serviceName: 'Halcyon Channel', serviceMemberCount: 2 } }),
          maskFixture({ id: 'k2', selector: { name: 'PTS Error' }, scope: { kind: 'service', serviceId: 's1' }, scopeRefs: { serviceName: 'Skiff Action HD', serviceMemberCount: 1 } }),
          maskFixture({ id: 'k3', selector: { name: 'CC Error' }, scope: { kind: 'service', serviceId: 's9' }, scopeRefs: { serviceName: 'Old service' } }),
        ],
      },
    })
    expect(await screen.findByRole('rowheader', { name: 'TS Loss' })).toBeInTheDocument()
    expect(screen.getByRole('rowheader', { name: 'TS Loss' }).closest('tr')).toHaveTextContent('Service Halcyon Channel · 2 services')
    expect(screen.getByRole('rowheader', { name: 'PTS Error' }).closest('tr')).toHaveTextContent('Service Skiff Action HD')
    expect(screen.getByRole('rowheader', { name: 'PTS Error' }).closest('tr')).not.toHaveTextContent('1 services')
    expect(screen.getByRole('rowheader', { name: 'CC Error' }).closest('tr')).toHaveTextContent('Service Old service')
  })

  it('offers the merged service once for an alarm that affects both of its services', async () => {
    const options = fleet({ role: 'engineer', masks: { masks: [] } })
    options.alarms = [alarmFixture({ id: 'al1', name: 'TS Loss', subject: { entityId: 'e-shared', vdcmId: 'a', vdcmName: 'Alpha', kind: 'input_service', label: 'Input 239.1.1.1:5000' } })]
    options.alarmServices = { al1: [{ id: 'm1', name: 'Halcyon Channel', health: 'OK' }, { id: 'm2', name: 'Halcyon Channel', health: 'OK' }] }
    const { user } = setup('/alarms?alarm=al1', options)
    const drawer = await screen.findByRole('dialog', { name: /TS Loss/ })
    await user.click(await within(drawer).findByRole('button', { name: /Mask this alarm/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Mask this alarm' })
    await user.click(within(dialog).getByRole('radio', { name: /This service/ }))
    const select = within(dialog).getByLabelText('Service')
    await within(select).findByRole('option', { name: 'Halcyon Channel · 2 services' })
    expect(within(select).getAllByRole('option').filter((o) => o.textContent !== 'Choose a service')).toHaveLength(1)
    expect(select).toHaveValue('m1')
  })
})

describe('Purge: the service picker, the plan and the confirmation', () => {
  const plan = (members: string[]): PurgePlan => ({
    scope: {
      kind: 'services',
      services: members.map((id) => ({ id, name: 'Halcyon Channel' })),
      requested: [{ id: 'm1', name: 'Halcyon Channel', serviceCount: members.length }],
      serviceCount: members.length,
      digest: `d${members.length}`,
    },
    confirmWith: `purge ${members.length} services`,
    tables: [{ key: 'alarm', title: 'Alarms (open and cleared)', rows: 10 * members.length }],
    totalRows: 10 * members.length,
    metrics: { enabled: false, selectors: [], series: null },
  })

  async function openWizard(options: FakeOptions) {
    const { backend, user } = setup('/admin?tab=data', options)
    await screen.findByRole('table', { name: 'Retention periods' })
    await user.click(screen.getByRole('button', { name: /Purge data…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Purge data' })
    await user.type(within(dialog).getByLabelText('Find a service'), 'Halc')
    await user.click(await within(dialog).findByRole('checkbox', { name: /Halcyon Channel · 2 services/ }))
    return { backend, user, dialog }
  }

  it('picks the merged service, lists every service it will purge by name and id, and counts them in the confirmation', async () => {
    const { backend, user, dialog } = await openWizard(
      fleet({
        masks: {
          purgeGroups: { m1: { name: 'Halcyon Channel', members: [{ id: 'm1', name: 'Halcyon Channel' }, { id: 'm2', name: 'Halcyon Channel' }] } },
          retention: { items: [] },
        },
      }),
    )
    expect(within(dialog).getByText(/1 selected: Halcyon Channel · 2 services/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: /Show what would be removed/ }))
    expect(await within(dialog).findByRole('table', { name: 'Rows that would be removed' })).toBeInTheDocument()
    const list = within(dialog).getByRole('region', { name: 'Services that will be purged' })
    expect(list).toHaveTextContent('Services that will be purged (2)')
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    expect(list).toHaveTextContent('m1')
    expect(list).toHaveTextContent('m2')
    expect(dialog).toHaveTextContent('a merged service is purged as a whole')
    expect(dialog).toHaveTextContent('2 services')

    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    const confirm = within(dialog).getByLabelText('Type purge 2 services to confirm')
    await user.type(confirm, 'purge 2 services')
    await user.click(within(dialog).getByRole('button', { name: /Purge now/ }))
    expect(await within(dialog).findByText('The purge is done.', undefined, { timeout: 8000 })).toBeInTheDocument()
    // The request names the service that was picked and ties itself to the plan that was reviewed.
    const real = backend.find('POST', /^\/admin\/purge$/).filter((r) => !(r.body as { dryRun: boolean }).dryRun)
    expect(real).toHaveLength(1)
    expect((real[0]?.body as { scope: unknown }).scope).toEqual({ kind: 'services', serviceIds: ['m1'], expectDigest: 'digest:m1,m2' })
    asksForMergedServices(backend)
  }, 20000)

  it('refuses a purge whose services changed since the preview, removes nothing, and shows the new list', async () => {
    let members = ['m1', 'm2']
    const { backend, user, dialog } = await openWizard(
      fleet({ masks: { purgePlan: () => plan(members), retention: { items: [] } } }),
    )
    await user.click(within(dialog).getByRole('button', { name: /Show what would be removed/ }))
    expect(await within(dialog).findByText('Services that will be purged (2)')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    await user.type(within(dialog).getByLabelText('Type purge 2 services to confirm'), 'purge 2 services')

    members = ['m1', 'm2', 'm3'] // a third service joined the merged service in the meantime
    await user.click(within(dialog).getByRole('button', { name: /Purge now/ }))
    const alert = await within(dialog).findByText(/changed since the preview/)
    expect(alert).toHaveTextContent('Nothing was removed')
    expect(within(dialog).getByRole('button', { name: /Purge now/ })).toBeDisabled()
    expect(backend.find('POST', /^\/admin\/purge$/).filter((r) => !(r.body as { dryRun: boolean }).dryRun)).toHaveLength(1) // the refused attempt; it carried the old digest
    expect((backend.find('POST', /^\/admin\/purge$/).at(-1)?.body as { scope: { expectDigest: string } }).scope.expectDigest).toBe('d2')

    await user.click(within(dialog).getByRole('button', { name: 'Show the new preview' }))
    expect(await within(dialog).findByText('Services that will be purged (3)')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to confirmation' }))
    expect(within(dialog).getByLabelText('Type purge 3 services to confirm')).toBeInTheDocument()
  }, 20000)
})
