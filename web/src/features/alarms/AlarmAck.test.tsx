import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Alarm drawer: acknowledge and comments', () => {
  it('acknowledges an alarm with a comment and updates the list behind the drawer', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'operator' })
    renderApp('/alarms?alarm=al1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await within(drawer).findByText('Nobody has acknowledged this alarm.')
    await userEvent.type(within(drawer).getByLabelText('Comment (optional)'), 'on it')
    await userEvent.click(within(drawer).getByRole('button', { name: 'Acknowledge' }))
    await within(drawer).findByText(/Acknowledged by/)
    expect(backend.find('POST', /^\/alarms\/al1\/ack$/)[0]?.body).toEqual({ comment: 'on it' })
    // The row in the list is marked acknowledged for assistive technology too.
    await userEvent.keyboard('{Escape}')
    const row = await screen.findByRole('row', { name: /TS Loss/ })
    expect(within(row).getByText(', acknowledged')).toBeInTheDocument()
  })

  it('adds a comment to an alarm', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'operator' })
    renderApp('/alarms?alarm=al1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    expect(await within(drawer).findByText('No comments yet.')).toBeInTheDocument()
    await userEvent.type(within(drawer).getByLabelText('Add a comment'), 'Looks like the encoder')
    await userEvent.click(within(drawer).getByRole('button', { name: 'Add comment' }))
    await within(drawer).findByText('Looks like the encoder')
    expect(backend.find('POST', /^\/alarms\/al1\/comments$/)[0]?.body).toEqual({ text: 'Looks like the encoder' })
  })

  it('does not offer acknowledge on a cleared alarm, or to a viewer', async () => {
    renderApp('/alarms?alarm=al4', createFakeBackend({ ...labFleet(), role: 'operator' }))
    const cleared = await screen.findByRole('dialog', { name: 'Input bitrate low' })
    await within(cleared).findByText('Nobody has acknowledged this alarm.')
    expect(within(cleared).queryByRole('button', { name: 'Acknowledge' })).not.toBeInTheDocument()

    vi.unstubAllGlobals()
    renderApp('/alarms?alarm=al1', createFakeBackend({ ...labFleet(), role: 'viewer' }))
    const open = await screen.findAllByRole('dialog', { name: 'TS Loss' })
    expect(within(open[open.length - 1] as HTMLElement).queryByRole('button', { name: 'Acknowledge' })).not.toBeInTheDocument()
  })

  it('shows the states soaking, flapping and clearing with what they mean', async () => {
    const options = labFleet()
    options.alarms = [
      alarmFixture({ id: 'sk', name: 'CC Error', severity: 'major', state: 'soaking', category: 'etr290_p1' }),
      alarmFixture({ id: 'fl', name: 'PTS Discontinuity', severity: 'minor', state: 'flapping', flapCount: 9, category: 'etr290_p2' }),
      alarmFixture({ id: 'cl', name: 'Service Loss', severity: 'critical', state: 'clearing', raised: false }),
    ]
    const backend = createFakeBackend(options)
    renderApp('/alarms?state=all', backend)
    await screen.findByText('CC Error')
    const soaking = within(screen.getByRole('row', { name: /CC Error/ })).getByText('Soaking').closest('[data-state]')
    expect(soaking).toHaveAttribute('data-state', 'soaking')
    expect(soaking?.getAttribute('title')).toContain('does not count')
    expect(within(screen.getByRole('row', { name: /PTS Discontinuity/ })).getByText(/↯ 9×/)).toBeInTheDocument()
    expect(within(screen.getByRole('row', { name: /Service Loss/ })).getByText('Clearing')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'CC Error' }))
    const drawer = await screen.findByRole('dialog', { name: 'CC Error' })
    expect(within(drawer).getByText(/Raised on the device but held back/)).toBeInTheDocument()
  })
})
