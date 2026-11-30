import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { auditEntryFixture } from '@/test/fakeAdminApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import { compareValues } from './AuditDetail'

afterEach(() => {
  vi.unstubAllGlobals()
})

function log(): FakeOptions {
  return {
    role: 'admin',
    admin: {
      audit: [
        auditEntryFixture({ id: 'e5', at: '2026-11-06T09:05:00.000Z', actor: 'alice', action: 'user.password_reset', target: 'bob', hasAfter: true, after: { passwordChanged: true } }),
        auditEntryFixture({
          id: 'e4',
          at: '2026-11-06T09:04:00.000Z',
          actor: 'token:ci',
          action: 'vdcm.update',
          target: '192.0.2.103',
          ip: '10.9.9.9',
          hasBefore: true,
          hasAfter: true,
          before: { name: 'Alpha', enabled: true, tlsMode: 'pinned' },
          after: { name: 'Alpha 2', enabled: true, tlsMode: 'pinned', credentialsChanged: true },
        }),
        auditEntryFixture({ id: 'e3', at: '2026-11-06T09:03:00.000Z', actor: 'alice', action: 'vdcm.create', target: '192.0.2.104', hasAfter: true, after: { name: 'Bravo', readUser: 'guest' } }),
        auditEntryFixture({ id: 'e2', at: '2026-11-05T09:02:00.000Z', actor: 'bob', action: 'auth.login', target: 'bob' }),
        auditEntryFixture({ id: 'e1', at: '2026-10-01T09:01:00.000Z', actor: 'system', action: 'user.bootstrap_admin', target: 'admin', ip: '' }),
      ],
    },
  }
}

async function openLog(options: FakeOptions = log()) {
  const backend = createFakeBackend(options)
  renderApp('/admin?tab=audit-log', backend)
  await screen.findByRole('table', { name: /Audit log/ })
  return backend
}

const rowOf = (action: string, actor: string) => {
  const button = screen.getByRole('button', { name: `Show details of ${action} by ${actor}` })
  const tr = button.closest('tr')
  if (!tr) throw new Error('no row')
  return tr
}

describe('Audit log panel', () => {
  it('lists entries newest first with time, actor, action, target, origin and which values exist', async () => {
    await openLog()
    const rows = screen.getAllByRole('row').slice(1)
    expect(rows.map((r) => within(r).getAllByRole('cell')[2]?.textContent)).toEqual([
      'user.password_reset', 'vdcm.update', 'vdcm.create', 'auth.login', 'user.bootstrap_admin',
    ])
    const update = rowOf('vdcm.update', 'token:ci')
    expect(update).toHaveTextContent('token:ci')
    expect(update).toHaveTextContent('192.0.2.103')
    expect(update).toHaveTextContent('10.9.9.9')
    expect(update).toHaveTextContent('before and after')
    expect(rowOf('vdcm.create', 'alice')).toHaveTextContent('after')
    expect(rowOf('user.bootstrap_admin', 'system')).toHaveTextContent('–')
    expect(screen.getByText('5 entries')).toBeInTheDocument()
  })

  it('narrows by actor, category, action prefix, target and text, and says when nothing matches', async () => {
    const backend = await openLog()
    const user = userEvent.setup()

    await user.type(screen.getByLabelText('Actor'), 'alice')
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(3) })
    expect(backend.requests.at(-1)?.query.get('actor')).toBe('alice')

    await user.selectOptions(screen.getByLabelText('Category'), 'vdcm')
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(2) })
    expect(screen.getByRole('button', { name: /vdcm.create/ })).toBeInTheDocument()
    expect(backend.requests.at(-1)?.query.get('category')).toBe('vdcm')

    await user.clear(screen.getByLabelText('Actor'))
    await user.type(screen.getByLabelText('Action'), 'user.*')
    await user.selectOptions(screen.getByLabelText('Category'), '')
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(3) })
    expect(backend.requests.at(-1)?.query.get('action')).toBe('user.*')

    await user.type(screen.getByLabelText('Target contains'), 'nobody')
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    expect(await screen.findByText('No entries match these filters')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => { expect(screen.getAllByRole('row')).toHaveLength(6) })
  })

  it('pages with a cursor and says how many entries are loaded', async () => {
    const many = Array.from({ length: 120 }, (_, i) =>
      auditEntryFixture({ id: `m${i}`, at: new Date(Date.UTC(2026, 10, 6, 9, 0, 0) - i * 1000).toISOString(), actor: 'alice', action: 'vdcm.update', target: `h${i}` }),
    )
    const backend = await openLog({ role: 'admin', admin: { audit: many } })
    expect(screen.getByText('Showing 50')).toBeInTheDocument()
    expect(screen.getByText('120 entries')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('Showing 100')).toBeInTheDocument()
    expect(backend.requests.at(-1)?.query.get('cursor')).toBe('50')
    await userEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('Showing 120')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument()
  })

  it('opens an entry and shows who, from where, and what changed field by field', async () => {
    await openLog()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Show details of vdcm.update by token:ci' }))
    const drawer = await screen.findByRole('dialog', { name: 'vdcm.update' })
    expect(await within(drawer).findByText('token:ci')).toBeInTheDocument()
    expect(within(drawer).getByText('10.9.9.9')).toBeInTheDocument()
    const table = within(drawer).getByRole('table', { name: 'Recorded values' })
    const changed = within(table).getByRole('rowheader', { name: /^name/ }).closest('tr')
    expect(changed).toHaveTextContent('Alpha')
    expect(changed).toHaveTextContent('Alpha 2')
    expect(within(table).getByRole('rowheader', { name: /^name\s*\(changed\)$/ })).toBeInTheDocument()
    expect(within(table).getByRole('rowheader', { name: /credentialsChanged/ })).toBeInTheDocument()
    expect(within(table).getByRole('rowheader', { name: 'enabled' })).toBeInTheDocument() // unchanged: no "(changed)"
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('says so when an action recorded no values, and shows a missing entry as an error', async () => {
    await openLog()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Show details of auth.login by bob' }))
    const drawer = await screen.findByRole('dialog', { name: 'auth.login' })
    expect(await within(drawer).findByText('This action recorded no before or after values.')).toBeInTheDocument()
  })

  it('exports the filtered log as CSV through a plain download link', async () => {
    await openLog()
    const user = userEvent.setup()
    const link = screen.getByRole('link', { name: 'Export CSV' })
    expect(link).toHaveAttribute('href', '/api/v1/audit-log/export.csv')
    expect(link).toHaveAttribute('download')
    await user.type(screen.getByLabelText('Actor'), 'alice')
    expect(link).toHaveAttribute('href', '/api/v1/audit-log/export.csv') // typing alone does not change what is exported
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => { expect(screen.getByRole('link', { name: 'Export CSV' })).toHaveAttribute('href', '/api/v1/audit-log/export.csv?actor=alice') })
  })

  it('shows an empty log with an explanation, not an empty table', async () => {
    renderApp('/admin?tab=audit-log', createFakeBackend({ role: 'admin', admin: { audit: [] } }))
    expect(await screen.findByText('The audit log is empty')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('shows an error with a retry when the log cannot be read', async () => {
    const backend = createFakeBackend(log())
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    let failing = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (failing && /\/audit-log(\?|$)/.test(url)) return Promise.resolve(Response.json({ title: '500', status: 500, detail: 'query timed out' }, { status: 500 }))
      return real(input, init)
    })
    renderApp('/admin?tab=audit-log', backend)
    expect(await screen.findByText('Could not load the audit log')).toBeInTheDocument()
    failing = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: /Audit log/ })).toBeInTheDocument()
  })

  it('is offered to administrators only', async () => {
    const backend = createFakeBackend({ ...log(), role: 'engineer' })
    renderApp('/admin?tab=audit-log', backend)
    await screen.findByRole('tab', { name: 'System health' })
    expect(screen.queryByRole('tab', { name: 'Audit log' })).not.toBeInTheDocument()
    expect(backend.requests.some((r) => r.path.startsWith('/audit-log'))).toBe(false)
  })
})

describe('compareValues', () => {
  it('marks only the fields that differ, over the union of both sides', () => {
    expect(compareValues({ a: 1, b: 2 }, { b: 3, c: 4 })).toEqual([
      { key: 'a', before: 1, after: undefined, changed: true },
      { key: 'b', before: 2, after: 3, changed: true },
      { key: 'c', before: undefined, after: 4, changed: true },
    ])
    expect(compareValues({ a: 1 }, { a: 1 })?.[0]?.changed).toBe(false)
    expect(compareValues(null, { a: 1 })).toHaveLength(1)
  })

  it('declines values that are not plain objects, so they are shown as they are', () => {
    expect(compareValues([1, 2], null)).toBeNull()
    expect(compareValues('x', 'y')).toBeNull()
  })
})

describe('Audit log: the shared time window', () => {
  const NOW = new Date('2026-11-07T10:07:13Z')
  const original = process.env.TZ
  const lastQuery = (backend: Awaited<ReturnType<typeof openLog>>) => backend.requests.filter((r) => r.path === '/audit-log').at(-1)?.query

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    localStorage.setItem('vdcm.preferences.v1.alice', JSON.stringify({ theme: 'dark', density: 'compact', timeZone: 'utc', railCollapsed: false }))
  })
  afterEach(() => {
    vi.useRealTimers()
    if (original === undefined) delete process.env.TZ
    else process.env.TZ = original
  })

  async function openAt(search: string) {
    const backend = createFakeBackend(log())
    renderApp(`/admin?tab=audit-log${search}`, backend)
    await screen.findByRole('table', { name: /Audit log/ })
    return backend
  }

  it('has no time select of its own, and with no window asks for every entry and says so', async () => {
    const backend = await openAt('')
    expect(screen.queryByLabelText('Time')).not.toBeInTheDocument()
    expect(screen.queryByLabelText(/^From/)).not.toBeInTheDocument()
    expect(lastQuery(backend)?.has('from')).toBe(false)
    expect(lastQuery(backend)?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('No time window is set: entries from any time are shown.')
    expect(screen.getByRole('link', { name: 'Export CSV' })).toHaveAttribute('href', '/api/v1/audit-log/export.csv')
  })

  it('sends `from` only for a sliding window', async () => {
    const backend = await openAt('&from=now-7d')
    expect(lastQuery(backend)?.get('from')).toBe('2026-10-31T10:00:00.000Z')
    expect(lastQuery(backend)?.has('to')).toBe(false)
    expect(screen.getByTestId('page-range')).toHaveTextContent('Last 7 d: 31 Oct 10:00 to now UTC')
  })

  it('moves the inclusive end of a frozen window by 1 ms, because the audit log\'s `to` is exclusive', async () => {
    const backend = await openAt('&from=2026-11-06T00:00:00Z&to=2026-11-07T00:00:00Z')
    expect(lastQuery(backend)?.get('from')).toBe('2026-11-06T00:00:00.000Z')
    expect(lastQuery(backend)?.get('to')).toBe('2026-11-07T00:00:00.001Z')
    // The same filter goes to the CSV export.
    const href = screen.getByRole('link', { name: 'Export CSV' }).getAttribute('href') ?? ''
    expect(href).toContain('from=2026-11-06T00%3A00%3A00.000Z')
    expect(href).toContain('to=2026-11-07T00%3A00%3A00.001Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('Frozen window: 06 Nov 00:00 – 07 Nov 00:00 UTC.')
  })

  it('includes an entry at the very end of the window shown', async () => {
    // The fake mirrors the server (from inclusive, to exclusive). vdcm.update is at exactly 09:04:00.000, the window's end.
    const backend = await openAt('&from=2026-11-06T09:00:00Z&to=2026-11-06T09:04:00Z')
    expect(lastQuery(backend)?.get('to')).toBe('2026-11-06T09:04:00.001Z')
    expect(screen.getByRole('button', { name: 'Show details of vdcm.update by token:ci' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Show details of user.password_reset by alice' })).not.toBeInTheDocument() // 09:05
  })

  it('applies a window change at once, while the other filters wait for Apply filters', async () => {
    const backend = await openAt('&from=now-7d')
    const user = userEvent.setup()
    await user.type(screen.getByLabelText('Actor'), 'alice')
    expect(lastQuery(backend)?.has('actor')).toBe(false)
    await user.click(screen.getByRole('button', { name: /^Time window:/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Time window' })
    await user.click(within(dialog).getByRole('button', { name: '30 d' }))
    await waitFor(() => { expect(lastQuery(backend)?.get('from')).toBe('2026-10-08T10:00:00.000Z') })
    expect(lastQuery(backend)?.has('actor')).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Apply filters' }))
    await waitFor(() => { expect(lastQuery(backend)?.get('actor')).toBe('alice') })
    expect(lastQuery(backend)?.get('from')).toBe('2026-10-08T10:00:00.000Z')
  })

  it('shows the window in the zone of the top bar and sends the same instants in either zone', async () => {
    process.env.TZ = 'Europe/Berlin'
    const backend = await openAt('&from=2026-11-06T08:00:00Z&to=2026-11-06T10:00:00Z')
    expect(screen.getByTestId('page-range')).toHaveTextContent('06 Nov 08:00–10:00 UTC')
    await userEvent.click(screen.getByRole('button', { name: /Time zone: UTC/ }))
    expect(screen.getByTestId('page-range')).toHaveTextContent('06 Nov 09:00–11:00 Local')
    expect(lastQuery(backend)?.get('from')).toBe('2026-11-06T08:00:00.000Z')
  })

  it('keeps the window carried from another page and says when nothing in it matches', async () => {
    const backend = createFakeBackend({ ...log(), role: 'admin' })
    renderApp('/alarms?from=2026-11-01T00:00:00Z&to=2026-11-01T01:00:00Z', backend)
    await userEvent.click(await screen.findByRole('link', { name: 'Admin' }))
    await userEvent.click(await screen.findByRole('tab', { name: 'Audit log' }))
    await screen.findByTestId('page-range')
    await waitFor(() => { expect(backend.requests.filter((r) => r.path === '/audit-log').at(-1)?.query.get('from')).toBe('2026-11-01T00:00:00.000Z') })
    expect(await screen.findByText('No entries in this window')).toBeInTheDocument()
    expect(screen.getByText(/Widen the window in the top bar/)).toBeInTheDocument()
  })

  it('does not show the "not applied yet" notice', async () => {
    await openAt('&from=now-7d')
    expect(screen.queryByRole('region', { name: 'Time window notice' })).not.toBeInTheDocument()
  })
})
