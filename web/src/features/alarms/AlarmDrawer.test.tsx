import { screen, within } from '@testing-library/react'
import type { AlarmEvent } from '@/api/alarms'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const MEASURE = { measureDetail: { TS: ['0.0.0.0:25004'], PID: ['481'], 'Port IP': ['10.1.2.3'], 'Source IP': ['10.9.9.9'], channel_id: ['AP-Bot'] } }

/** The alarm of the report: a Warning and its Cleared message one second apart. */
const ptsError = alarmFixture({
  id: 'pts1',
  name: 'PTS Error',
  severity: 'minor',
  category: 'etr290_p2',
  state: 'cleared',
  openedAt: '2026-11-05T22:00:00.000Z',
  clearedAt: '2026-11-05T22:00:01.000Z',
  durationSeconds: 1,
  clearedBy: 'device',
  raiseNumber: 120,
  clearNumber: 121,
  identityKey: 'XGRESS|933|1|0|1|65535|65535',
  identityText: 'type 933, board 1, port 0, TS ref 1',
  pids: ['481'],
  detail: MEASURE,
  subjectText: 'Board 1, Port 1, TS 1',
})

const ptsEvents: AlarmEvent[] = [
  { at: '2026-11-05T22:00:00.000Z', kind: 'raised', source: 'history', payload: { messageNumber: 120 } },
  { at: '2026-11-05T22:00:01.000Z', kind: 'cleared', source: 'history', payload: { messageNumber: 121, inferred: false } },
]

async function openDrawer(alarms: ReturnType<typeof alarmFixture>[], events: Record<string, AlarmEvent[]>, id: string, name: string) {
  renderApp(`/alarms?alarm=${id}`, createFakeBackend({ alarms, events }))
  return screen.findByRole('dialog', { name })
}

describe('Alarm drawer: raised and cleared', () => {
  it('shows one alarm with its raise, its clear and the time between them', async () => {
    const drawer = await openDrawer([ptsError], { pts1: ptsEvents }, 'pts1', 'PTS Error')
    const block = await within(drawer).findByRole('region', { name: 'Raised and cleared' })
    expect(within(block).getByText('Raised').parentElement).toHaveTextContent('device message #120')
    expect(within(block).getByText('Duration').parentElement).toHaveTextContent('Lasted 1 s')
    const cleared = within(block).getByText('Cleared').parentElement
    expect(cleared).toHaveTextContent('device message #121')
    expect(cleared).toHaveTextContent('Cleared message from the device')
    // The block is Raised, Duration, Cleared in that order.
    expect(Array.from(block.querySelectorAll('dt')).map((e) => e.textContent)).toEqual(['Raised', 'Duration', 'Cleared'])
  })

  it('puts the PID next to the alarm name and lists the details with labels', async () => {
    const drawer = await openDrawer([ptsError], { pts1: ptsEvents }, 'pts1', 'PTS Error')
    const header = drawer.querySelector('header') as HTMLElement
    expect(within(header).getByText('PID 481')).toBeInTheDocument()
    const details = await within(drawer).findByRole('region', { name: 'Details' })
    const rows = Array.from(details.querySelectorAll('dt')).map((dt) => [dt.textContent, dt.nextElementSibling?.textContent])
    expect(rows).toEqual([
      ['PID', '481'],
      ['TS', '0.0.0.0:25004'],
      ['Port IP', '10.1.2.3'],
      ['Source IP', '10.9.9.9'],
      ['Channel id', 'AP-Bot'],
      ['Device identity', 'type 933, board 1, port 0, TS ref 1'],
    ])
    expect(details).toHaveTextContent('XGRESS|933|1|0|1|65535|65535')
  })

  it('labels the event history raised and cleared, each with its time and message number', async () => {
    const drawer = await openDrawer([ptsError], { pts1: ptsEvents }, 'pts1', 'PTS Error')
    const items = within(await within(drawer).findByRole('list', { name: 'Alarm events' })).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(items[0]).toHaveTextContent('raised')
    expect(items[0]).toHaveTextContent('Device message #120')
    expect(items[1]).toHaveTextContent('cleared')
    expect(items[1]).toHaveTextContent('Device message #121')
    expect(items[0]?.querySelector('time')).toHaveAttribute('datetime', '2026-11-05T22:00:00.000Z')
    expect(items[1]?.querySelector('time')).toHaveAttribute('datetime', '2026-11-05T22:00:01.000Z')
  })

  it('says how long an open alarm has been open', async () => {
    const open = alarmFixture({ id: 'o1', name: 'TS Loss', openedAt: new Date(Date.now() - 3 * 60_000 - 5_000).toISOString(), raiseNumber: 7 })
    const drawer = await openDrawer([open], {}, 'o1', 'TS Loss')
    const block = await within(drawer).findByRole('region', { name: 'Raised and cleared' })
    expect(within(block).getByText('Duration').parentElement).toHaveTextContent(/Open since .* \(for 3 min 05 s\)/)
    expect(within(block).getByText('Cleared').parentElement).toHaveTextContent('Not cleared')
    expect(within(drawer).queryByRole('region', { name: 'Details' })).not.toBeInTheDocument()
  })

  it('says that an inferred clear is the time the monitor noticed, and that a blip never counted', async () => {
    const inferred = alarmFixture({
      id: 'i1',
      name: 'Input bitrate low',
      state: 'cleared',
      clearInferred: true,
      clearedBy: 'inferred',
      suppressed: true,
      openedAt: '2026-11-05T19:00:00.000Z',
      clearedAt: '2026-11-05T19:10:00.000Z',
    })
    const drawer = await openDrawer([inferred], {}, 'i1', 'Input bitrate low')
    const cleared = (await within(drawer).findByText('Cleared')).parentElement
    expect(cleared).toHaveTextContent('Inferred: the device stopped reporting the alarm')
    expect(cleared).toHaveTextContent('never counted as an open alarm')
    expect(cleared).not.toHaveTextContent('Device message #')
  })

  it('shows a clear that is held for the clear soak as cleared on the device, still counting', async () => {
    const held = alarmFixture({ id: 'h1', name: 'CC Error', state: 'clearing', raised: false, stateSince: '2026-11-05T20:31:00.000Z' })
    const drawer = await openDrawer([held], {}, 'h1', 'CC Error')
    const cleared = (await within(drawer).findByText('Cleared')).parentElement
    expect(cleared).toHaveTextContent('Cleared on the device at')
    expect(cleared).toHaveTextContent('still counts as open')
  })

  it('labels the soak, the blip and the flapping for what they are', async () => {
    const a = alarmFixture({ id: 'f1', name: 'PAT Error', state: 'flapping', flapCount: 6 })
    const events: Record<string, AlarmEvent[]> = {
      f1: [
        { at: '2026-11-05T20:30:00.000Z', kind: 'soaking', source: 'history', payload: { soakSeconds: 15 } },
        { at: '2026-11-05T20:30:21.000Z', kind: 'raised', source: 'engine', payload: { soaked: true } },
        { at: '2026-11-05T20:31:00.000Z', kind: 'flap_start', source: 'history', payload: { transitions: 5 } },
        { at: '2026-11-05T20:32:00.000Z', kind: 'blip', source: 'history', payload: { inferred: false } },
      ],
    }
    const drawer = await openDrawer([a], events, 'f1', 'PAT Error')
    const items = within(await within(drawer).findByRole('list', { name: 'Alarm events' })).getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('raised')
    expect(items[0]).toHaveTextContent('held back by the raise soak')
    expect(items[1]).toHaveTextContent('confirmed: still there after the raise soak')
    expect(items[2]).toHaveTextContent('flapping')
    expect(items[2]).toHaveTextContent('started, 5 changes')
    expect(items[3]).toHaveTextContent('cleared')
    expect(items[3]).toHaveTextContent('never counted as an open alarm')
  })
})
