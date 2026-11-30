import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { incidentFleet } from '@/test/incidentFixtures'
import { renderApp } from '@/test/renderApp'
import { groupIssues } from './IssueGroups'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('groupIssues', () => {
  const root = alarmFixture({ id: 'r', role: 'root' })
  const kid = (id: string, rootCauseId: string) => alarmFixture({ id, role: 'consequential', rootCauseId })

  it('folds the consequential alarms under their root cause, in the order given', () => {
    const groups = groupIssues([root, kid('c1', 'r'), alarmFixture({ id: 'q', role: 'standalone' }), kid('c2', 'r')])
    expect(groups.map((g) => [g.root.id, g.below.map((a) => a.id)])).toEqual([
      ['r', ['c1', 'c2']],
      ['q', []],
    ])
  })

  it('keeps an alarm whose root cause is outside the list on its own', () => {
    const groups = groupIssues([kid('c1', 'elsewhere')])
    expect(groups).toHaveLength(1)
    expect(groups[0]?.below).toEqual([])
  })
})

describe('Service issues, grouped by root cause', () => {
  it('shows the root cause with “N consequential alarms downstream” folded, and opens them on demand', async () => {
    renderApp('/services/s1', createFakeBackend(incidentFleet()))
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    const rootLine = (await within(issues).findByText('TS Loss')).closest('li')
    expect(rootLine).not.toBeNull()
    expect(within(rootLine as HTMLElement).getByText('ROOT CAUSE')).toBeInTheDocument()

    const toggle = within(issues).getByRole('button', { name: /2 consequential alarms downstream \(Service loss at output, TS Out Loss\)/ })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    // Folded: the consequential alarms are not listed yet.
    expect(within(issues).queryByRole('list', { name: 'Alarms explained by TS Loss' })).not.toBeInTheDocument()
    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    const explained = within(issues).getByRole('list', { name: 'Alarms explained by TS Loss' })
    expect(within(explained).getAllByRole('listitem')).toHaveLength(2)
    expect(within(explained).getByText('Service loss at output')).toBeInTheDocument()
    await userEvent.click(toggle)
    expect(within(issues).queryByRole('list', { name: 'Alarms explained by TS Loss' })).not.toBeInTheDocument()
  })

  it('calls siblings on the root cause\'s own item related alarms, not consequences downstream', async () => {
    const fleet = incidentFleet()
    const root = fleet.alarms?.find((a) => a.id === 'al1')
    if (!root) throw new Error('fixture')
    fleet.alarms = (fleet.alarms ?? []).map((a) => (a.role === 'consequential' && a.rootCauseId === 'al1' ? { ...a, subject: root.subject } : a))
    renderApp('/services/s1', createFakeBackend(fleet))
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    expect(await within(issues).findByRole('button', { name: /2 related alarms on this item/ })).toBeInTheDocument()
    expect(within(issues).queryByText(/downstream/)).not.toBeInTheDocument()
  })

  it('links a root cause to its incident', async () => {
    const { router } = renderApp('/services/s1', createFakeBackend(incidentFleet()))
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    await userEvent.click(await within(issues).findByRole('link', { name: 'Incident' }))
    await screen.findByRole('dialog', { name: 'TS Loss' })
    expect(router.state.location.pathname).toBe('/alarms')
    expect(router.state.location.search).toMatchObject({ view: 'incidents', incident: 'i1' })
  })

  it('opens the alarm drawer from a root cause', async () => {
    renderApp('/services/s1', createFakeBackend(incidentFleet()))
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    await userEvent.click(await within(issues).findByRole('button', { name: 'TS Loss' }))
    expect(await screen.findByRole('dialog', { name: 'TS Loss' })).toBeInTheDocument()
  })

  it('acknowledges the incident from the issue line, for an operator', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/services/s1', backend)
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    await userEvent.click(await within(issues).findByRole('button', { name: 'Acknowledge TS Loss' }))
    await within(issues).findByText('Ack: alice')
    expect(backend.find('POST', /^\/incidents\/i1\/ack$/)).toHaveLength(1)
    expect(backend.find('POST', /^\/alarms\/al1\/ack$/)).toHaveLength(0) // the incident is what is acknowledged
  })

  it('offers no acknowledge button to a viewer', async () => {
    renderApp('/services/s1', createFakeBackend(incidentFleet({ role: 'viewer' })))
    const issues = await screen.findByRole('list', { name: 'Open issues' })
    await within(issues).findByText('TS Loss')
    expect(within(issues).queryByRole('button', { name: /Acknowledge/ })).not.toBeInTheDocument()
  })
})
