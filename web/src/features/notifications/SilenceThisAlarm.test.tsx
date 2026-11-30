import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Alarm drawer: Silence…', () => {
  it('silences this alarm on its device and says it is not a mask', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'operator', notify: {} })
    renderApp('/alarms?alarm=al1', backend)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await userEvent.click(await within(drawer).findByRole('button', { name: 'Silence…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Silence notifications' })
    expect(dialog).toHaveTextContent('only stops notifications')
    expect(dialog).toHaveTextContent('alarm mask')
    expect(within(dialog).getByLabelText('Alarm name')).toHaveValue('TS Loss')
    await waitFor(() => {
      expect(within(dialog).getByLabelText('Device')).toHaveValue(alarmVdcm())
    })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'Only this alarm' }))
    await userEvent.type(within(dialog).getByLabelText(/^Reason/), 'Known issue')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Silence' }))
    expect(await screen.findByText(/^Notifications for this alarm are silenced\./)).toBeInTheDocument()
    const [post] = backend.find('POST', /^\/silences$/)
    expect(post?.body).toMatchObject({ matcher: { alarmName: 'TS Loss', alarmId: 'al1', vdcmId: alarmVdcm() }, durationSeconds: 3600, reason: 'Known issue' })
  })

  it('is not offered to viewers or for a cleared alarm', async () => {
    const viewer = createFakeBackend({ ...labFleet(), role: 'viewer' })
    renderApp('/alarms?alarm=al1', viewer)
    const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
    await within(drawer).findByText('Affected services')
    expect(within(drawer).queryByRole('button', { name: 'Silence…' })).not.toBeInTheDocument()
  })

  it('is not offered for an alarm that has cleared', async () => {
    const fleet = labFleet()
    const cleared = alarmFixture({ id: 'gone', name: 'Old alarm', state: 'cleared', clearedAt: '2026-11-05T21:00:00.000Z' })
    const backend = createFakeBackend({ ...fleet, role: 'operator', alarms: [...(fleet.alarms ?? []), cleared] })
    renderApp('/alarms?alarm=gone', backend)
    const drawer = await screen.findByRole('dialog', { name: 'Old alarm' })
    await within(drawer).findByText('Affected services')
    expect(within(drawer).queryByRole('button', { name: 'Silence…' })).not.toBeInTheDocument()
  })
})

/** The vDCM of the alarm al1 in the lab fleet. */
function alarmVdcm(): string {
  const al1 = labFleet().alarms?.find((a) => a.id === 'al1')
  return al1?.subject.vdcmId ?? ''
}
