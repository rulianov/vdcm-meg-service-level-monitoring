import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RebuildJob, RebuildPlan } from '@/api/rebuild'
import type { Role } from '@/domain/roles'
import { ADMIN_SECTIONS } from '@/features/admin/sections'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const plan = (o: Partial<RebuildPlan> = {}): RebuildPlan => ({
  options: { rediscover: true, regroup: true },
  computedAt: '2026-11-23T10:00:00Z',
  model: 'groups',
  digest: 'd1',
  confirmWith: 'rebuild and change 2 services',
  inventory: { devices: 3, devicesEnabled: 3, entities: 40, servicesLive: 3, servicesRetired: 7, pathVersions: 12, oldestDiscovery: '2026-11-23T09:55:00Z', newestDiscovery: '2026-11-23T09:59:00Z' },
  services: {
    live: 3, after: 3, unchanged: 1, forwardsMoved: 1,
    changed: [{ id: 's1', name: 'Prog Alpha', added: 0, removed: 6, devices: ['dev-01', 'dev-02'], cause: 'history' }],
    created: [{ name: 'Prog Alpha B3', members: 7, devices: ['dev-01', 'dev-03'], from: [{ id: 's1', name: 'Prog Alpha' }], cause: 'history' }],
    retired: [],
  },
  paths: { services: 3, unchanged: 1, empty: 0, new: [{ serviceId: 's1', name: 'Prog Alpha', version: 4 }, { serviceId: '', name: 'Prog Alpha B3', version: 0 }] },
  kept: [{ key: 'masks', label: 'Alarm masks', count: 5 }, { key: 'operatorNames', label: 'Service names set by an operator', count: 1 }],
  history: [{ key: 'slaDays', label: 'SLA days of services', count: 2667 }],
  notes: ['The devices are read only when the rebuild runs (read-only requests).'],
  running: null,
  ...o,
})

const job = (state: RebuildJob['state'], o: Partial<RebuildJob> = {}): RebuildJob => ({
  id: 'j1', state, requestedBy: 'alice', options: { rediscover: true, regroup: true }, startedAt: '2026-11-23T10:01:00Z',
  finishedAt: state === 'running' ? null : '2026-11-23T10:02:00Z', error: '',
  plan: { digest: 'd1', servicesLive: 3, changed: 1, created: 1, retired: 0, pathsNew: 2, forwardsMoved: 1 },
  steps: [
    { id: 'snapshot', label: 'Save a snapshot point', state: 'done', detail: '3 services with 40 members saved', startedAt: null, finishedAt: null },
    { id: 'discover', label: 'Read every device again', state: state === 'running' ? 'running' : 'done', detail: '2 of 3 devices read', startedAt: null, finishedAt: null },
    { id: 'sync', label: 'Form the services of each device', state: state === 'running' ? 'pending' : 'done', detail: '', startedAt: null, finishedAt: null },
  ],
  result: state === 'running' ? null : { devices: 3, discovered: 3, discoverFailed: 0, servicesCreated: 1, servicesUpdated: 1, servicesRetired: 0, forwardsMoved: 1, pathsNew: 2, pathsUnchanged: 1, remaining: 0, settled: true },
  hasSnapshot: true,
  ...o,
})

interface Call { method: string; url: string; body: unknown }

function backendWith(role: Role, answers: { plan: (body: unknown) => RebuildPlan; start: (body: Record<string, unknown>) => Response; job: () => RebuildJob }) {
  const inner = createFakeBackend({ role })
  const calls: Call[] = []
  const json = (v: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json' } }))
  const fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    if (url.includes('/admin/rebuild')) {
      const body: unknown = init?.body ? JSON.parse(init.body as string) : undefined
      calls.push({ method: init?.method ?? 'GET', url, body })
      if (url.endsWith('/admin/rebuild/plan')) return json(answers.plan(body))
      if (url.endsWith('/admin/rebuild')) return Promise.resolve(answers.start(body as Record<string, unknown>))
      if (url.endsWith('/admin/rebuild/jobs')) return json({ items: [] })
      if (url.includes('/admin/rebuild/jobs/')) return json(answers.job())
    }
    return inner.fetch(input, init)
  }
  return { fetch: vi.fn(fetch) as unknown as typeof inner.fetch, calls }
}

describe('Rebuild panel', () => {
  it('is an administrator-only tab', () => {
    expect(ADMIN_SECTIONS.find((s) => s.id === 'rebuild')?.minRole).toBe('admin')
  })

  it('shows the dry run, then starts the run with its digest and the exact text, and follows the steps', async () => {
    let jobState: RebuildJob['state'] = 'running'
    const backend = backendWith('admin', {
      plan: () => plan(),
      start: () => new Response(JSON.stringify(job('running')), { status: 202, headers: { 'Content-Type': 'application/json' } }),
      job: () => job(jobState),
    })
    renderApp('/admin?tab=rebuild', backend)
    expect(await screen.findByRole('heading', { name: 'Rebuild discovery, services and paths' })).toBeInTheDocument()
    expect(screen.getByText(/It is not a wipe/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Check what would change' }))

    const section = await screen.findByRole('region', { name: 'What the rebuild would do' })
    expect(backend.calls.find((c) => c.url.endsWith('/admin/rebuild/plan'))).toMatchObject({ method: 'POST', body: { rediscover: true, regroup: true } })
    expect(within(section).getByText('Services: 1 change, 1 new, 0 retired; 1 stay as they are.')).toBeInTheDocument()
    expect(within(section).getByText('Paths: 2 services get a new path version; 1 stay.')).toBeInTheDocument()
    const change = section.querySelector('[data-change-row]') as HTMLElement
    expect(change).toHaveTextContent('Prog Alpha: 6 members removed · dev-01, dev-02 · kept today only because of an earlier grouping')
    expect(section.querySelector('[data-created-row]')).toHaveTextContent('taken from Prog Alpha')
    expect(within(section).getByText('SLA days of services')).toBeInTheDocument()
    expect(within(section).getByText('SLA days of services').nextElementSibling).toHaveTextContent(/^2.?667$/)

    const run = within(section).getByRole('button', { name: 'Rebuild now' })
    expect(run).toBeDisabled()
    const field = within(section).getByLabelText('Type rebuild and change 2 services to confirm')
    await userEvent.type(field, 'rebuild')
    expect(run).toBeDisabled()
    await userEvent.type(field, ' and change 2 services')
    expect(run).toBeEnabled()
    await userEvent.click(run)
    await waitFor(() => { expect(backend.calls.some((c) => c.method === 'POST' && c.url.endsWith('/admin/rebuild'))).toBe(true) })
    const startCall = backend.calls.find((c) => c.method === 'POST' && c.url.endsWith('/admin/rebuild'))
    expect(startCall?.body).toEqual({ rediscover: true, regroup: true, digest: 'd1', confirm: 'rebuild and change 2 services' })

    const progress = await screen.findByRole('region', { name: 'Rebuild: Running' })
    expect(progress.querySelector('[data-step="discover"]')).toHaveTextContent('Running')
    expect(progress.querySelector('[data-step="discover"]')).toHaveTextContent('2 of 3 devices read')
    jobState = 'done'
    expect(await screen.findByRole('region', { name: 'Rebuild: Done' }, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.getByText('The services and paths are now what a fresh computation of the device data gives.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Snapshot point/ })).toHaveAttribute('href', '/api/v1/admin/rebuild/jobs/j1/snapshot')
  })

  it('asks for the new plan when the server says it changed, and sends the options as chosen', async () => {
    const backend = backendWith('admin', {
      plan: (body) => plan({ options: body as RebuildPlan['options'], confirmWith: 'rebuild', services: { live: 3, after: 3, unchanged: 3, forwardsMoved: 0, changed: [], created: [], retired: [] }, paths: { services: 3, unchanged: 3, empty: 0, new: [] } }),
      start: () => new Response(JSON.stringify({ title: 'Conflict', status: 409, detail: 'the plan changed since it was reviewed: review the new plan and confirm again', errors: [{ field: 'digest', code: 'plan_changed', message: 'x' }] }),
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } }),
      job: () => job('done'),
    })
    renderApp('/admin?tab=rebuild', backend)
    await userEvent.click(await screen.findByRole('checkbox', { name: /Read every device again first/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Check what would change' }))
    const section = await screen.findByRole('region', { name: 'What the rebuild would do' })
    expect(backend.calls.find((c) => c.url.endsWith('/admin/rebuild/plan'))?.body).toEqual({ rediscover: false, regroup: true })
    expect(within(section).getByText('Services: no change (3 stay as they are).')).toBeInTheDocument()
    expect(within(section).getByText('Paths: no new version.')).toBeInTheDocument()
    await userEvent.type(within(section).getByLabelText('Type rebuild to confirm'), 'rebuild')
    await userEvent.click(within(section).getByRole('button', { name: 'Rebuild now' }))
    expect(await within(section).findByText(/the plan changed since it was reviewed/)).toBeInTheDocument()
    await userEvent.click(within(section).getByRole('button', { name: 'Show the new plan' }))
    await waitFor(() => { expect(backend.calls.filter((c) => c.url.endsWith('/admin/rebuild/plan'))).toHaveLength(2) })
  })

  it('does not offer a run while another one is in progress', async () => {
    const backend = backendWith('admin', {
      plan: () => plan({ running: { id: 'j0', state: 'running', requestedBy: 'bob', options: { rediscover: false, regroup: true }, startedAt: '2026-11-23T10:00:00Z', finishedAt: null, error: '' } }),
      start: () => new Response('{}', { status: 500 }),
      job: () => job('running'),
    })
    renderApp('/admin?tab=rebuild', backend)
    await userEvent.click(await screen.findByRole('button', { name: 'Check what would change' }))
    expect(await screen.findByText(/A rebuild started by bob is running/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Rebuild now' })).not.toBeInTheDocument()
  })

  it('is not shown to an engineer', async () => {
    const backend = backendWith('engineer', { plan: () => plan(), start: () => new Response('{}'), job: () => job('done') })
    renderApp('/admin?tab=rebuild', backend)
    expect(await screen.findByRole('tablist', { name: 'Admin sections' })).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'Rebuild' })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Rebuild discovery, services and paths' })).not.toBeInTheDocument()
  })
})
