import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { IncidentDetail } from '@/api/incidents'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { incidentFleet } from '@/test/incidentFixtures'
import { installIntersectionObserver } from '@/test/mockIntersectionObserver'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const rowOf = (name: string) => screen.getByRole('row', { name: new RegExp(name) })
// Operators get a checkbox column first, so the name is in the third cell.
const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('gridcell')[2]?.querySelector('button')?.textContent)

describe('Alarms page: incidents mode', () => {
  it('is reached from the raw alarm list and shows the open incidents, worst first', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms', backend)
    await screen.findByRole('grid', { name: 'Alarms' })
    await userEvent.click(screen.getByRole('button', { name: 'Incidents' }))
    await screen.findByRole('grid', { name: 'Incidents' })
    await screen.findByText('TS Loss')
    expect(router.state.location.search).toEqual({ view: 'incidents' })
    expect(names()).toEqual(['TS Loss', 'PTS Error']) // the resolved one is not open

    const loss = rowOf('TS Loss')
    expect(within(loss).getByText('Critical')).toBeInTheDocument()
    expect(loss).toHaveTextContent('Alpha › Source 233.1.1.1:50000') // root cause at
    expect(loss).toHaveTextContent('2 · Skiff Action HD') // affected services
    expect(within(loss).getByText('Open')).toBeInTheDocument()
    expect(within(rowOf('PTS Error')).getByText(/flapping/)).toBeInTheDocument()
    expect(screen.getByLabelText('2 incidents')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Raw alarms' }))
    await screen.findByRole('grid', { name: 'Alarms' })
    expect(router.state.location.search).toEqual({})
  })

  it('filters by state, severity and unacknowledged', async () => {
    const backend = createFakeBackend(incidentFleet())
    renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Resolved')
    await waitFor(() => { expect(names()).toEqual(['Input loss']) })
    expect(rowOf('Input loss')).toHaveTextContent('Resolved')
    expect(backend.requests.some((r) => r.path === '/incidents' && r.query.get('state') === 'resolved')).toBe(true)
    await userEvent.selectOptions(screen.getByLabelText('State'), 'Open')
    await waitFor(() => { expect(names()).toHaveLength(2) })

    await userEvent.click(screen.getByRole('button', { name: /Severity/ }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Critical' }))
    await waitFor(() => { expect(screen.queryByText('PTS Error')).not.toBeInTheDocument() })
    await userEvent.keyboard('{Escape}') // while the menu is open the page is hidden from assistive technology
    expect(names()).toEqual(['TS Loss'])

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await waitFor(() => { expect(names()).toHaveLength(2) })
    await userEvent.click(screen.getByLabelText('Unacknowledged only'))
    await waitFor(() => { expect(backend.requests.some((r) => r.path === '/incidents' && r.query.get('acknowledged') === 'false')).toBe(true) })
  })

  it('opens the incident drawer with the root cause, the consequential alarms by hop and the affected services', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await userEvent.click(within(rowOf('TS Loss')).getByRole('button', { name: 'TS Loss' }))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    expect(router.state.location.search).toMatchObject({ view: 'incidents', incident: 'i1' })

    const root = await within(drawer).findByRole('heading', { name: 'Root-cause alarm' })
    expect(root).toBeInTheDocument()
    expect(within(drawer).getByRole('heading', { name: 'Consequential alarms (2)' })).toBeInTheDocument()
    expect(within(drawer).getByText('Service loss at output')).toBeInTheDocument()
    expect(within(drawer).getByText('TS Out Loss')).toBeInTheDocument()
    expect(within(drawer).getByRole('heading', { name: 'Affected services (2)' })).toBeInTheDocument()
    expect(within(drawer).getByRole('link', { name: 'Skiff Action HD' })).toBeInTheDocument()
    expect(within(drawer).getByText('redundancy only')).toBeInTheDocument()
    expect(within(drawer).getByRole('list', { name: 'Incident timeline' })).toHaveTextContent('Incident opened')
  })

  it('says when a service is affected only through a device that receives its stream and forwards none of it', async () => {
    const fleet = incidentFleet()
    const incidents = (fleet.incidents?.incidents ?? []).map((d) =>
      d.incident.id === 'i1' ? { ...d, services: [...d.services, { serviceId: 's5', name: 'AP Bot', health: 'WARNING', impact: 'receiver' as const }] } : d,
    )
    renderApp('/alarms?view=incidents&incident=i1', createFakeBackend({ ...fleet, incidents: { incidents } }))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await within(drawer).findByRole('heading', { name: 'Affected services (3)' })
    const li = within(drawer).getByRole('link', { name: 'AP Bot' }).closest('li') as HTMLElement
    expect(within(li).getByText('receiver only')).toHaveAttribute('title', expect.stringContaining('forwards none of it'))
    expect(within(drawer).getAllByText('redundancy only')).toHaveLength(1)
  })

  it('acknowledges with a comment and shows who did, in the list as well', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/alarms?view=incidents&incident=i1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await within(drawer).findByText('Nobody has acknowledged this incident.')
    await userEvent.type(within(drawer).getByLabelText('Comment (optional)'), 'Called the contribution site')
    await userEvent.click(within(drawer).getByRole('button', { name: 'Acknowledge' }))

    await within(drawer).findByText(/Acknowledged by/)
    expect(within(drawer).getByText('alice', { selector: 'strong' })).toBeInTheDocument()
    expect(within(drawer).getByText('“Called the contribution site”')).toBeInTheDocument()
    const ack = backend.find('POST', /^\/incidents\/i1\/ack$/)[0]
    expect(ack?.body).toEqual({ comment: 'Called the contribution site' })
    expect(ack?.csrf).toBe('csrf-1')
    // The alarm list says the same.
    await waitFor(() => { expect(within(drawer).getByRole('button', { name: 'Remove acknowledgement' })).toBeInTheDocument() })

    await userEvent.click(within(drawer).getByRole('button', { name: 'Remove acknowledgement' }))
    await within(drawer).findByText('Nobody has acknowledged this incident.')
    expect(backend.find('DELETE', /^\/incidents\/i1\/ack$/)).toHaveLength(1)
  })

  it('lets an operator comment, and a viewer only read', async () => {
    const op = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/alarms?view=incidents&incident=i1', op)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await userEvent.type(await within(drawer).findByLabelText('Add a comment'), 'Source team informed')
    await userEvent.click(within(drawer).getByRole('button', { name: 'Add comment' }))
    await within(drawer).findByText('Source team informed', { selector: 'p' })
    expect(op.find('POST', /^\/incidents\/i1\/comments$/)[0]?.body).toEqual({ text: 'Source team informed' })
  })

  it('shows a viewer the acknowledgement state but no way to change it', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'viewer' }))
    renderApp('/alarms?view=incidents&incident=i1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await within(drawer).findByText('Nobody has acknowledged this incident.')
    expect(within(drawer).queryByRole('button', { name: 'Acknowledge' })).not.toBeInTheDocument()
    expect(within(drawer).queryByLabelText('Add a comment')).not.toBeInTheDocument()
  })

  it('opens a raw alarm from the incident and returns to the incident when it is closed', async () => {
    const backend = createFakeBackend(incidentFleet())
    renderApp('/alarms?view=incidents&incident=i1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await userEvent.click(await within(drawer).findByRole('button', { name: /Service loss at output/ }))
    const alarm = await screen.findByRole('dialog', { name: 'Service loss at output' })
    expect(within(alarm).getByText(/Consequential: grouped under the root-cause alarm of its incident/)).toBeInTheDocument()
    expect(within(alarm).getByRole('link', { name: 'Open the incident' })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await screen.findByRole('dialog', { name: 'TS Loss' })
  })

  it('says so when there is nothing to work on, and when the incident is gone', async () => {
    renderApp('/alarms?view=incidents', createFakeBackend({ ...incidentFleet(), incidents: { incidents: [] } }))
    expect(await screen.findByText('No open incidents')).toBeInTheDocument()
    vi.unstubAllGlobals()
    renderApp('/alarms?view=incidents&incident=nope', createFakeBackend(incidentFleet()))
    expect(await screen.findByText('This incident does not exist (any more).')).toBeInTheDocument()
  })

  it('reports a failed load and offers a retry', async () => {
    const backend = createFakeBackend(incidentFleet())
    const real = backend.fetch.getMockImplementation()
    let fail = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (fail && url.includes('/incidents')) return Promise.resolve(Response.json({ title: 'x', status: 500, detail: 'boom' }, { status: 500 }))
      return real ? real(input, init) : Promise.reject(new Error('no fake'))
    })
    renderApp('/alarms?view=incidents', backend)
    expect(await screen.findByRole('alert')).toHaveTextContent(/incidents/i)
    fail = false
    await userEvent.click(screen.getByRole('button', { name: /retry|try again/i }))
    await screen.findByRole('grid', { name: 'Incidents' })
    await screen.findByText('PTS Error')
  })

  it('takes its time filter from the shared window: `from` sent to the server, the state All, a line saying so', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms?view=incidents&from=now-15m', backend)
    await screen.findByText('TS Loss')
    expect(router.state.location.search).toEqual({ view: 'incidents', from: 'now-15m' })
    const req = backend.requests.filter((r) => r.path === '/incidents' && r.query.has('from')).at(-1)
    expect(Date.parse(req?.query.get('from') ?? '')).toBeGreaterThan(Date.now() - 15 * 60_000 - 10_000)
    expect(Date.parse(req?.query.get('from') ?? '')).toBeLessThan(Date.now() - 15 * 60_000 + 10_000)
    expect(req?.query.has('to')).toBe(false)
    expect(req?.query.get('state')).toBe('all')
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('Incidents active in the last 15 min (live)')
    expect(screen.queryByRole('button', { name: '15 min' })).not.toBeInTheDocument() // the page has no preset row of its own
    // The two open incidents are still going; the one that resolved on 2026-11-05 is out of the last 15 minutes.
    await waitFor(() => { expect(names()).toEqual(['TS Loss', 'PTS Error']) })
  })

  it('"Show open now" releases the window and goes back to the open incidents', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms?view=incidents&from=2026-11-05T17:05:00Z&to=2026-11-05T17:10:00Z', backend)
    await screen.findByText('Input loss')
    expect(names()).toEqual(['Input loss'])
    expect(screen.getByTestId('time-window-note')).toHaveTextContent(/Incidents active between 05 Nov \d\d:05 and \d\d:10 (UTC|Local), .* ago, frozen/)
    await userEvent.click(screen.getByRole('button', { name: 'Show open now' }))
    await waitFor(() => { expect(names()).toEqual(['TS Loss', 'PTS Error']) })
    expect(router.state.location.search).toEqual({ view: 'incidents' })
    expect(screen.getByTestId('time-window-note')).toHaveTextContent('No time window')
  })

  it('takes a frozen window from a shared link and sends both ends', async () => {
    const backend = createFakeBackend(incidentFleet())
    renderApp('/alarms?view=incidents&state=all&from=2026-11-05T17:05:00Z&to=2026-11-05T17:10:00Z', backend)
    await screen.findByText('Input loss')
    expect(names()).toEqual(['Input loss'])
    expect(backend.requests.some((r) => r.path === '/incidents' && r.query.get('from') === '2026-11-05T17:05:00Z' && r.query.get('to') === '2026-11-05T17:10:00Z')).toBe(true)
  })

  it('limits the list to a service from the link ("Alarms in this window") and shows it as a chip that can be removed', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms?view=incidents&serviceId=s1', backend)
    await screen.findByText('TS Loss')
    expect(backend.requests.some((r) => r.path === '/incidents' && r.query.get('serviceId') === 's1')).toBe(true)
    expect(await screen.findByTestId('service-filter-chip')).toHaveTextContent('Skiff Action HD')
    await userEvent.click(screen.getByRole('button', { name: /Remove the service filter/ }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ view: 'incidents' }) })
  })

  it('the incident drawer jumps to the metrics of an affected service at the time of the incident, frozen', async () => {
    const { router } = renderApp('/alarms?view=incidents&incident=i1', createFakeBackend(incidentFleet()))
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await userEvent.click(await within(drawer).findByRole('button', { name: /Jump to this alarm's time/ }))
    const item = await screen.findByRole('menuitem', { name: 'RTX2' }) // two services are affected: the user picks one
    expect(within(screen.getByRole('menu')).getAllByRole('menuitem').map((e) => e.textContent)).toEqual(['Skiff Action HD', 'RTX2'])
    await userEvent.click(item)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s4') })
    const search = router.state.location.search as Record<string, string>
    expect(search).toMatchObject({ tab: 'metrics', alarm: 'al1', at: '2026-11-05T20:55:00Z' })
    expect(Date.parse(search.from ?? '')).toBeLessThan(Date.parse('2026-11-05T20:55:00Z')) // a frozen window around the incident
    expect(Date.parse(search.to ?? '')).toBeGreaterThan(Date.parse('2026-11-05T20:55:00Z'))
  })

  it('filters by the text of the top bar: title, root cause, vDCM or service, server side', async () => {
    const backend = createFakeBackend(incidentFleet())
    const { router } = renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    const user = userEvent.setup()
    const box = screen.getByRole('searchbox', { name: 'Filter incidents' })
    await user.type(box, 'ultra')
    await waitFor(() => { expect(names()).toEqual(['PTS Error']) })
    expect(router.state.location.search).toEqual({ view: 'incidents', q: 'ultra' })
    expect(backend.requests.some((r) => r.path === '/incidents' && r.query.get('q') === 'ultra')).toBe(true)
    expect(await screen.findByText('1 incidents')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Clear filter incidents' }))
    await waitFor(() => { expect(names()).toHaveLength(2) })
    expect(router.state.location.search).toEqual({ view: 'incidents' })
  })

  it('loads the next page when the end of the list comes near, and keeps the button', async () => {
    const io = installIntersectionObserver()
    const base = incidentFleet()
    const proto = base.incidents?.incidents?.[1]
    if (!proto) throw new Error('fixture')
    const many: IncidentDetail[] = Array.from({ length: 130 }, (_, n) => ({
      ...proto,
      incident: { ...proto.incident, id: `m${String(n)}`, title: `Incident ${String(n).padStart(3, '0')}`, flapping: false },
    }))
    const backend = createFakeBackend({ ...base, incidents: { incidents: many } })
    renderApp('/alarms?view=incidents', backend)
    expect(await screen.findByText('Showing 100 of 130')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Load more' })).toBeInTheDocument()
    await waitFor(() => { expect(io.live()).toHaveLength(1) })
    expect(screen.getByRole('grid', { name: 'Incidents' })).toContainElement(screen.getByTestId('load-more-sentinel'))
    io.intersect(true)
    expect(await screen.findByText('Showing 130 of 130')).toBeInTheDocument()
    expect(backend.requests.filter((r) => r.path === '/incidents' && r.query.get('cursor') === '100')).toHaveLength(1)
  })
})
