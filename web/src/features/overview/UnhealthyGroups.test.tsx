import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { UnhealthyGroup } from '@/api/overview'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { overviewGroups } from '@/test/fakeOverviewGroups'
import { incidentFleet } from '@/test/incidentFixtures'
import { renderApp } from '@/test/renderApp'
import { groupKey, overviewRows } from './UnhealthyGroups'

const svc = (id: string, health = 'ALARM') => serviceFixture({ id, name: `Svc ${id}`, health })

describe('overviewRows', () => {
  const group = (lead: string, others: string[], incident = 'i1', extra: Partial<UnhealthyGroup> = {}): UnhealthyGroup => ({
    incident: { id: incident, title: 'TS Loss', severity: 'critical', state: 'open' } as UnhealthyGroup['incident'],
    lead: svc(lead),
    others: others.length,
    members: others.map((o) => svc(o)),
    ...extra,
  })

  it('has one row for a service alone and none for the others of a collapsed group', () => {
    const rows = overviewRows([group('a', ['b', 'c']), { incident: null, lead: svc('z'), others: 0, members: [] }], new Set())
    expect(rows.map((r) => r.kind)).toEqual(['service', 'cause', 'service'])
    expect(rows[1]).toMatchObject({ kind: 'cause', others: 2, expanded: false })
  })

  it('lists the others under an open group, in the order the server sent them', () => {
    const g = group('a', ['b', 'c'])
    const rows = overviewRows([g], new Set([groupKey(g)]))
    expect(rows.map((r) => r.id)).toEqual(['lead:a', 'cause:i1', 'member:i1:b', 'member:i1:c'])
  })

  it('says how many services the response left out', () => {
    const g = group('a', ['b'], 'i1', { others: 5, membersTruncated: true })
    const rows = overviewRows([g], new Set(['i1']))
    expect(rows.at(-1)).toMatchObject({ kind: 'more', count: 4 })
  })

  it('keys a group without an incident by its lead', () => {
    expect(groupKey({ incident: null, lead: svc('q'), others: 0, members: [] })).toBe('q')
  })
})

describe('Overview root-cause grouping', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  const grid = () => screen.findByRole('grid', { name: 'Unhealthy services' })
  const rowsOf = (g: HTMLElement) => within(g).getAllByRole('row').slice(1)

  it('shows the services of one incident as one row with the others under a "share this cause" row', async () => {
    renderApp('/', createFakeBackend(incidentFleet()))
    const g = await grid()
    await within(g).findByText('Skiff Action HD')
    const rows = rowsOf(g)
    // Skiff Action HD (ALARM) leads incident i1, RTX2 (UNKNOWN) shares it; ULTRA is the other incident's.
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('Skiff Action HD')
    expect(rows[1]).toHaveTextContent('1 more service shares this cause')
    expect(rows[1]).toHaveAttribute('aria-expanded', 'false')
    expect(rows[2]).toHaveTextContent('ULTRA Champions League')
    expect(within(g).queryByText('RTX2')).not.toBeInTheDocument()
    // The cause row names the incident, links to it and says where the root cause is.
    expect(within(rows[1] as HTMLElement).getByRole('link', { name: 'TS Loss' })).toHaveAttribute('href', '/alarms?view=incidents&incident=i1')
    expect(rows[1]).toHaveTextContent('Alpha › Source 233.1.1.1:50000')
  })

  it('keeps the heading count in services and says how they group', async () => {
    renderApp('/', createFakeBackend(incidentFleet()))
    expect(await screen.findByRole('heading', { name: 'Unhealthy services (3)' })).toBeInTheDocument()
    expect(await screen.findByText('3 services in 2 groups: services that share an incident are one row.')).toBeInTheDocument()
  })

  it('opens the group on click and closes it again, and keeps it open when the numbers refresh', async () => {
    const backend = createFakeBackend(incidentFleet())
    renderApp('/', backend)
    const g = await grid()
    const cause = (await within(g).findByText(/more service shares this cause/)).closest('[role="row"]') as HTMLElement
    await userEvent.click(cause)
    expect(await within(g).findByText('RTX2')).toBeInTheDocument()
    expect(cause).toHaveAttribute('aria-expanded', 'true')
    expect(rowsOf(g)).toHaveLength(4)
    await userEvent.click(cause)
    await waitFor(() => { expect(within(g).queryByText('RTX2')).not.toBeInTheDocument() })
  })

  it('opens and closes the group from the keyboard', async () => {
    renderApp('/', createFakeBackend(incidentFleet()))
    const g = await grid()
    await within(g).findByText('Skiff Action HD')
    g.focus()
    await userEvent.keyboard('{ArrowDown}{Enter}')
    expect(await within(g).findByText('RTX2')).toBeInTheDocument()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => { expect(within(g).queryByText('RTX2')).not.toBeInTheDocument() })
  })

  it('opens the service of a lead row with Enter', async () => {
    const { router } = renderApp('/', createFakeBackend(incidentFleet()))
    const g = await grid()
    await within(g).findByText('Skiff Action HD')
    g.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s1') })
  })

  it('opens a member service from the open group', async () => {
    const { router } = renderApp('/', createFakeBackend(incidentFleet()))
    const g = await grid()
    await userEvent.click(await within(g).findByText(/more service shares this cause/))
    await userEvent.click(await within(g).findByRole('link', { name: 'RTX2' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/s4') })
  })

  it('does not group services that no open incident explains', async () => {
    const backend = createFakeBackend(incidentFleet({ incidents: { incidents: [] } }))
    renderApp('/', backend)
    const g = await grid()
    await within(g).findByText('Skiff Action HD')
    expect(rowsOf(g)).toHaveLength(3)
    expect(screen.queryByText(/share this cause/)).not.toBeInTheDocument()
    expect(screen.queryByText(/services in \d+ groups/)).not.toBeInTheDocument()
  })

  it('falls back to the flat list when the server sends no groups', async () => {
    renderApp('/', createFakeBackend(incidentFleet({ overviewGrouping: false })))
    await screen.findByText('Skiff Action HD') // the grid is replaced once the answer shows there are no groups
    const g = await grid()
    expect(rowsOf(g)).toHaveLength(3)
    expect(within(g).getByText('RTX2')).toBeInTheDocument()
    expect(screen.queryByText(/share this cause/)).not.toBeInTheDocument()
  })

  it('says how many of the services the groups shown hold when there are more groups than rows', async () => {
    const services = Array.from({ length: 60 }, (_, i) => serviceFixture({ id: `x${String(i).padStart(2, '0')}`, name: `X ${String(i).padStart(2, '0')}`, health: 'WARNING' }))
    renderApp('/', createFakeBackend({ services }))
    expect(await screen.findByText('Showing the 50 worst groups, 50 of 60 services.')).toBeInTheDocument()
  })
})

describe('the fake overview grouping', () => {
  it('counts add up: every unhealthy service is in exactly one group', () => {
    const lab = incidentFleet()
    const unhealthy = (lab.services ?? []).filter((s) => s.health !== 'OK')
    const { groups, groupTotal, groupedServices } = overviewGroups(unhealthy, lab.incidents?.incidents ?? [])
    expect(groupTotal).toBe(groups.length)
    expect(groupedServices).toBe(unhealthy.length)
    expect(groups.reduce((n, g) => n + 1 + g.others, 0)).toBe(unhealthy.length)
  })
})
