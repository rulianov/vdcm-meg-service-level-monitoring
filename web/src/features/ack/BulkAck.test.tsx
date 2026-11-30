import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { incidentFleet } from '@/test/incidentFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const grid = (name: string) => screen.getByRole('grid', { name })
const rowCheckbox = (name: string) => screen.getByRole('checkbox', { name })

describe('Incidents: select several and acknowledge', () => {
  it('has a checkbox column for operators, select-all-visible, and a sticky action bar', async () => {
    renderApp('/alarms?view=incidents', createFakeBackend(incidentFleet({ role: 'operator' })))
    await screen.findByText('TS Loss')
    expect(screen.queryByRole('region', { name: /Actions for the selected/ })).not.toBeInTheDocument()

    await userEvent.click(rowCheckbox('Select TS Loss'))
    const bar = screen.getByRole('region', { name: 'Actions for the selected incidents' })
    expect(within(bar).getByRole('status')).toHaveTextContent('1 selected')
    const all = screen.getByRole('checkbox', { name: 'Select all 2 rows shown' })
    expect(all).toHaveProperty('indeterminate', true)

    await userEvent.click(all)
    expect(within(bar).getByRole('status')).toHaveTextContent('2 selected')
    expect(all).toBeChecked()
    expect(all).toHaveProperty('indeterminate', false)
    expect(screen.getByRole('row', { name: /TS Loss/ })).toHaveAttribute('aria-selected', 'true')
    // Ticking a box does not open the incident.
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    await userEvent.click(within(bar).getByRole('button', { name: 'Clear selection' }))
    expect(screen.queryByRole('region', { name: /Actions for the selected/ })).not.toBeInTheDocument()
    expect(all).not.toBeChecked()
  })

  it('shows viewers neither checkboxes nor bulk actions', async () => {
    renderApp('/alarms?view=incidents', createFakeBackend(incidentFleet({ role: 'viewer' })))
    await screen.findByText('TS Loss')
    expect(screen.queryByRole('checkbox', { name: /Select/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Acknowledge all matching/ })).not.toBeInTheDocument()
  })

  it('selects with the keyboard: Space, Shift+Space for a range, Ctrl+A, Escape', async () => {
    renderApp('/alarms?view=incidents&state=all', createFakeBackend(incidentFleet({ role: 'operator' })))
    await screen.findByText('Input loss')
    grid('Incidents').focus()
    const status = () => screen.queryByRole('region', { name: /Actions for the selected/ })?.textContent ?? ''

    await userEvent.keyboard(' ') // the first row
    expect(status()).toContain('1 selected')
    await userEvent.keyboard('{ArrowDown}{ArrowDown}')
    await userEvent.keyboard('{Shift>} {/Shift}') // extends to the third row
    expect(status()).toContain('3 selected')
    await userEvent.keyboard('{Escape}')
    expect(status()).toBe('')
    await userEvent.keyboard('{Control>}a{/Control}')
    expect(status()).toContain('3 selected')
  })

  it('selects a range with Shift+click', async () => {
    renderApp('/alarms?view=incidents&state=all', createFakeBackend(incidentFleet({ role: 'operator' })))
    await screen.findByText('Input loss')
    const user = userEvent.setup() // one instance, so that the held Shift reaches the click
    await user.click(rowCheckbox('Select TS Loss'))
    await user.keyboard('{Shift>}')
    await user.click(rowCheckbox('Select PTS Error'))
    await user.keyboard('{/Shift}')
    expect(screen.getByRole('region', { name: /Actions for the selected/ })).toHaveTextContent('3 selected')
  })

  it('acknowledges the selection with one comment and reports every item', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all 2 rows shown' }))
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))

    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 2 incidents' })
    await userEvent.type(within(dialog).getByLabelText('Comment (optional)'), 'Handled by the NOC')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 2' }))

    const report = await within(dialog).findByTestId('ack-report')
    expect(report).toHaveTextContent('Acknowledged 2 of 2 incidents')
    const req = backend.find('POST', /^\/incidents\/ack$/)[0]
    expect(req?.body).toEqual({ ids: ['i1', 'i2'], comment: 'Handled by the NOC' })
    expect(req?.csrf).toBe('csrf-1')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    // The selection is gone and the list shows the acknowledgement.
    expect(screen.queryByRole('region', { name: /Actions for the selected/ })).not.toBeInTheDocument()
    await waitFor(() => { expect(within(screen.getByRole('row', { name: /TS Loss/ })).getAllByText('alice').length).toBeGreaterThan(0) })
  })

  it('shows partial success: an incident that was acknowledged already, one that resolved, one that is gone', async () => {
    const options = incidentFleet({ role: 'operator' })
    const backend = createFakeBackend(options)
    renderApp('/alarms?view=incidents&state=all', backend)
    await screen.findByText('Input loss')
    // Somebody else acknowledges PTS Error after the list was loaded, and another incident disappears.
    const incidents = options.incidents?.incidents ?? []
    const pts = incidents.find((d) => d.incident.id === 'i2')
    if (!pts) throw new Error('fixture')
    pts.incident.state = 'acknowledged'
    pts.incident.ack = { by: 'bob', at: '2026-11-05T21:00:00.000Z', stale: false }

    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all 3 rows shown' }))
    incidents.splice(incidents.findIndex((d) => d.incident.id === 'i0'), 1) // gone before the request
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 3 incidents' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 3' }))

    const report = await within(dialog).findByTestId('ack-report')
    expect(report).toHaveTextContent('Acknowledged 1 of 3 incidents')
    expect(report).toHaveTextContent('1 already acknowledged')
    expect(report).toHaveTextContent('1 not found')
    const problems = within(report).getByRole('region', { name: 'Not acknowledged' })
    expect(within(problems).getByText('PTS Error')).toBeInTheDocument()
    expect(problems).toHaveTextContent('was already acknowledged, left as it was')
    expect(problems).toHaveTextContent('Input loss')
    expect(problems).toHaveTextContent('no longer exists')
    // The one that was acknowledged is listed too.
    await userEvent.click(within(report).getByText(/Acknowledged \(1\)/))
    expect(within(report).getByRole('list', { name: 'Acknowledged' })).toHaveTextContent('TS Loss')
  })

  it('keeps the report open with the error when the request fails, and says nothing was acknowledged', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (url.endsWith('/incidents/ack')) return Promise.resolve(Response.json({ title: 'x', status: 500, detail: 'could not acknowledge the incidents' }, { status: 500 }))
      return real ? real(input, init) : Promise.reject(new Error('no fake'))
    })
    renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all 2 rows shown' }))
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 2 incidents' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 2' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent('could not acknowledge the incidents')
    expect(within(dialog).getByTestId('ack-report')).toHaveTextContent('Acknowledged 0 of 2 incidents. Not acknowledged: 2 not sent.')
  })
})

describe('Raw alarms: select several and acknowledge', () => {
  const manyAlarms = (n: number) =>
    Array.from({ length: n }, (_, i) =>
      alarmFixture({ id: `m${String(i).padStart(3, '0')}`, name: `Alarm ${i}`, severity: 'minor', openedAt: new Date(Date.UTC(2026, 10, 5, 20, 0, 0) + i * 1000).toISOString() }),
    )

  it('has the checkbox column and acknowledges the selected alarms', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'operator' })
    renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    await userEvent.click(rowCheckbox('Select TS Loss'))
    await userEvent.click(rowCheckbox('Select PTS Error'))
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 2 alarms' })
    await userEvent.type(within(dialog).getByLabelText('Comment (optional)'), 'planned work')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 2' }))
    expect(await within(dialog).findByTestId('ack-report')).toHaveTextContent('Acknowledged 2 of 2 alarms')
    const req = backend.find('POST', /^\/alarms\/ack$/)[0]
    expect(req?.body).toMatchObject({ comment: 'planned work' })
    expect((req?.body as { ids: string[] }).ids.sort()).toEqual(['al1', 'al3'])
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(within(screen.getByRole('row', { name: /TS Loss/ })).getByText(', acknowledged')).toBeInTheDocument() })
  })

  it('reports an alarm that cleared before the request', async () => {
    const options = { ...labFleet(), role: 'operator' as const }
    const backend = createFakeBackend(options)
    renderApp('/alarms', backend)
    await screen.findByText('TS Loss')
    await userEvent.click(rowCheckbox('Select TS Loss'))
    await userEvent.click(rowCheckbox('Select PTS Error'))
    const lost = options.alarms?.find((a) => a.id === 'al1')
    if (lost) lost.state = 'cleared'
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 2 alarms' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 2' }))
    const report = await within(dialog).findByTestId('ack-report')
    expect(report).toHaveTextContent('Acknowledged 1 of 2 alarms')
    expect(within(report).getByRole('region', { name: 'Not acknowledged' })).toHaveTextContent('TS Loss')
    expect(within(report).getByRole('region', { name: 'Not acknowledged' })).toHaveTextContent('the alarm has cleared')
  })

  it('splits a large selection into requests of at most 200', async () => {
    const options = { ...labFleet(), alarms: manyAlarms(450), role: 'operator' as const, incidents: { failBulkAfter: 1 } }
    const backend = createFakeBackend(options)
    renderApp('/alarms', backend)
    await screen.findByRole('grid', { name: 'Alarms' })
    // Load every page: 100 per page.
    for (const shown of [200, 300, 400]) {
      await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
      await screen.findByText(`Showing ${shown} of 450`)
    }
    await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
    await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Select all 450 rows shown' }))
    await userEvent.click(within(screen.getByRole('region', { name: /Actions for the selected/ })).getByRole('button', { name: 'Acknowledge' }))
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge 450 alarms' })
    expect(dialog).toHaveTextContent('sent as 3 requests')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 450' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent('The items after the failure were not sent')
    const report = within(dialog).getByTestId('ack-report')
    expect(report).toHaveTextContent('Acknowledged 200 of 450 alarms. Not acknowledged: 250 not sent.')
    expect(backend.find('POST', /^\/alarms\/ack$/).map((r) => (r.body as { ids: string[] }).ids.length)).toEqual([200, 200]) // the second one was refused and the third never sent
  }, 30_000)
})
