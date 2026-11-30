import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { incidentFleet } from '@/test/incidentFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const open = () => userEvent.click(screen.getByRole('button', { name: 'Acknowledge all matching…' }))

describe('Acknowledge all matching the current filters', () => {
  it('previews the count the server found, needs the typed phrase, and reports the result', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching incidents' })
    expect(await within(dialog).findByText(/will be acknowledged, for example/)).toHaveTextContent('2 incidents')
    expect(within(dialog).getByRole('list', { name: 'Examples' })).toHaveTextContent('TS Loss')
    expect(within(dialog).getByText(/open incidents/)).toBeInTheDocument() // the filters in words
    // The preview was a dry run and wrote nothing.
    expect(backend.find('POST', /^\/incidents\/ack-matching$/)[0]?.body).toEqual({ filter: {}, dryRun: true })

    const submit = within(dialog).getByRole('button', { name: 'Acknowledge 2' })
    expect(submit).toBeDisabled()
    await userEvent.type(within(dialog).getByLabelText(/Type/), 'ACK 3')
    expect(submit).toBeDisabled()
    await userEvent.clear(within(dialog).getByLabelText(/Type/))
    await userEvent.type(within(dialog).getByLabelText(/Type/), 'ACK 2')
    await userEvent.type(within(dialog).getByLabelText(/Comment/), 'storm over')
    expect(submit).toBeEnabled()
    await userEvent.click(submit)

    const report = await within(dialog).findByTestId('ack-report')
    expect(report).toHaveTextContent('Acknowledged 2 of 2 incidents')
    const real = backend.find('POST', /^\/incidents\/ack-matching$/).at(-1)
    expect(real?.body).toEqual({ filter: {}, expectedCount: 2, confirm: 'ACK 2', comment: 'storm over' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(within(screen.getByRole('row', { name: /TS Loss/ })).getAllByText('alice').length).toBeGreaterThan(0) })
  })

  it('sends the filters of the page, and counts only what an acknowledge can still change', async () => {
    const backend = createFakeBackend(incidentFleet({ role: 'operator' }))
    renderApp('/alarms?view=incidents&severity=critical&unacked=true', backend)
    await screen.findByText('TS Loss')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching incidents' })
    await within(dialog).findByText(/will be acknowledged, for example/)
    expect(dialog).toHaveTextContent('severity critical')
    expect(dialog).toHaveTextContent('unacknowledged only')
    expect(backend.find('POST', /^\/incidents\/ack-matching$/)[0]?.body).toEqual({
      filter: { severity: ['critical'], acknowledged: ['false'] },
      dryRun: true,
    })
    expect(within(dialog).getByRole('button', { name: 'Acknowledge 1' })).toBeDisabled()
  })

  it('refuses a stale preview: the set changed, the operator counts again and gets a new phrase', async () => {
    const options = incidentFleet({ role: 'operator' })
    const backend = createFakeBackend(options)
    renderApp('/alarms?view=incidents', backend)
    await screen.findByText('TS Loss')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching incidents' })
    await within(dialog).findByText(/will be acknowledged, for example/)
    // Somebody else acknowledges PTS Error between the preview and the confirmation.
    const pts = options.incidents?.incidents?.find((d) => d.incident.id === 'i2')
    if (!pts) throw new Error('fixture')
    pts.incident.state = 'acknowledged'
    pts.incident.ack = { by: 'bob', at: '2026-11-05T21:00:00.000Z', stale: false }

    await userEvent.type(within(dialog).getByLabelText(/Type/), 'ACK 2')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 2' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent('the filter matches 1 incidents now, not 2')
    // Nothing was acknowledged by the refused call.
    expect(pts.incident.ack.by).toBe('bob')
    expect(options.incidents?.incidents?.find((d) => d.incident.id === 'i1')?.incident.state).toBe('open')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Count again' }))
    expect(await within(dialog).findByText(/will be acknowledged, for example/)).toHaveTextContent('1 incident')
    await userEvent.type(within(dialog).getByLabelText(/Type/), 'ACK 1')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 1' }))
    expect(await within(dialog).findByTestId('ack-report')).toHaveTextContent('Acknowledged 1 of 1 incident')
  })

  it('does not offer to acknowledge more than the server allows at once', async () => {
    const options = incidentFleet({ role: 'operator' })
    options.incidents = { ...options.incidents, matchLimit: 1 }
    renderApp('/alarms?view=incidents', createFakeBackend(options))
    await screen.findByText('TS Loss')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching incidents' })
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('2 incidents match, more than the 1 that can be acknowledged at once. Narrow the filters')
    expect(within(dialog).queryByLabelText(/Type/)).not.toBeInTheDocument()
  })

  it('says so when nothing is left to acknowledge', async () => {
    const options = incidentFleet({ role: 'operator' })
    for (const d of options.incidents?.incidents ?? []) {
      if (d.incident.state === 'open') {
        d.incident.state = 'acknowledged'
        d.incident.ack = { by: 'bob', at: '2026-11-05T21:00:00.000Z', stale: false }
      }
    }
    renderApp('/alarms?view=incidents', createFakeBackend(options))
    await screen.findByText('TS Loss')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching incidents' })
    expect(await within(dialog).findByText(/Nothing to acknowledge/)).toBeInTheDocument()
  })

  it('works for raw alarms with the filters of the page, and is hidden from viewers', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'operator' })
    renderApp('/alarms?severity=minor', backend)
    await screen.findByText('PTS Error')
    await open()
    const dialog = await screen.findByRole('dialog', { name: 'Acknowledge all matching alarms' })
    await within(dialog).findByText(/will be acknowledged, for example/)
    expect(backend.find('POST', /^\/alarms\/ack-matching$/)[0]?.body).toEqual({ filter: { severity: ['minor'] }, dryRun: true })
    await userEvent.type(within(dialog).getByLabelText(/Type/), 'ACK 1')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Acknowledge 1' }))
    expect(await within(dialog).findByTestId('ack-report')).toHaveTextContent('Acknowledged 1 of 1 alarm')

    vi.unstubAllGlobals()
    renderApp('/alarms', createFakeBackend({ ...labFleet(), role: 'viewer' }))
    await screen.findAllByText('TS Loss')
    expect(screen.queryByRole('button', { name: 'Acknowledge all matching…' })).not.toBeInTheDocument()
  })
})
