import { screen, waitFor, within } from '@testing-library/react'
import { EP } from '@/test/endpointFixtures'
import { mountPids, ok, ownerBitrates, ownerStructure, pidFetch } from '@/test/pidFixtures'
import { PidDrawer, type PidTarget } from './PidDrawer'

/* The network endpoint in the header of the PID window (docs/DESIGN_STREAM_ENDPOINTS.md section 5.3, item 8). */

const target: PidTarget = { entityId: 'e-out', side: 'output', label: 'OUT RIST listener :26000', vdcmName: 'xCoder 03', protocol: 'RIST' }

async function open(structure: Record<string, unknown>) {
  const f = pidFetch({ structure: () => ok(structure), bitrates: () => ok(ownerBitrates()) })
  await mountPids(<PidDrawer target={target} onClose={vi.fn()} />, f, '/')
  return screen.findByRole('dialog', { name: 'PIDs of this output' })
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('the PID window of an SRT or RIST stream', () => {
  it('names the mode and puts the network endpoint in its own segment of the header', async () => {
    const dialog = await open(ownerStructure({ side: 'output', protocol: 'RIST', endpoint: EP.ristListenerOut }))
    await waitFor(() => { expect(dialog).toHaveAccessibleDescription('xCoder 03 · ULTRA Champions League (1) · ON ID 1, TS ID 1 · RIST listener · net :34004') })
  })

  it('says the sentence under the header', async () => {
    const dialog = await open(ownerStructure({ side: 'output', protocol: 'SRT', endpoint: EP.srtCallerOut }))
    await waitFor(() => { expect(dialog).toHaveAccessibleDescription(/· SRT caller · net → 203\.0\.113\.12:5000$/) })
    expect(await within(dialog).findByTestId('pid-endpoint')).toHaveTextContent('SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port.')
  })

  it.each([
    ['sends none', undefined],
    ['sends null', null],
    ['sends one it cannot read', { mode: 'listener' }],
  ])('is the header it always was when the server %s', async (_name, endpoint) => {
    const dialog = await open(ownerStructure({ side: 'output', protocol: 'UDP', ...(endpoint !== undefined && { endpoint }) }))
    await waitFor(() => { expect(dialog).toHaveAccessibleDescription('xCoder 03 · ULTRA Champions League (1) · ON ID 1, TS ID 1 · UDP') })
    expect(within(dialog).queryByTestId('pid-endpoint')).toBeNull()
  })
})
