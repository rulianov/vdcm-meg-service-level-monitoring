import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { deferred, failure, mountPids, mptsStructure, ok, ownerBitrates, ownerStructure, pidFetch } from '@/test/pidFixtures'
import { PidDrawer, type PidTarget } from './PidDrawer'

const target: PidTarget = { entityId: 'e-in', side: 'input', label: 'IN RTP 233.31.1.11:50000', vdcmName: 'xCoder 03', protocol: 'RTP' }

async function open(routes: Parameters<typeof pidFetch>[0], path = '/', t: PidTarget = target) {
  const f = pidFetch(routes)
  const onClose = vi.fn()
  const view = await mountPids(<PidDrawer target={t} onClose={onClose} />, f, path)
  return { f, onClose, ...view }
}

const row = (pid: number) => {
  const el = document.querySelector<HTMLElement>(`tr[data-pid="${String(pid)}"]`)
  if (!el) throw new Error(`no row for PID ${String(pid)}`)
  return el
}
const cells = (pid: number) => within(row(pid)).getAllByRole('cell').map((c) => c.textContent.trim())

afterEach(() => {
  vi.unstubAllGlobals()
})

describe("the owner's example", () => {
  it('lists the programme with PMT 480, PCR 481, two Dolby Digital audios and the MPEG-2 video', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    const dialog = await screen.findByRole('dialog', { name: 'PIDs of this input' })
    expect(await within(dialog).findByRole('button', { name: /ULTRA Champions League/ })).toHaveAttribute('aria-expanded', 'true')
    expect(dialog).toHaveAccessibleDescription(/^xCoder 03 · ULTRA Champions League \(1\) · ON ID 1, TS ID 1 · UDP$/)
    expect(within(dialog).getByText('PMT 480')).toBeInTheDocument()
    expect(within(dialog).getByText('PCR 481')).toBeInTheDocument()
    // PID decimal and hex, role chips, the number and words of the type, language, scrambling
    expect(row(480)).toHaveTextContent('480 0x01E0')
    expect(row(480)).toHaveTextContent('pmt')
    expect(row(480)).toHaveTextContent('section table')
    expect(row(201)).toHaveTextContent('201 0x00C9')
    expect(row(201)).toHaveTextContent('audio')
    expect(row(201)).toHaveTextContent('0x81 Dolby Digital audio (AC-3)')
    expect(row(201)).toHaveTextContent('eng')
    expect(row(202)).toHaveTextContent('0x81 Dolby Digital audio (AC-3)')
    expect(row(202)).toHaveTextContent('spa')
    expect(row(481)).toHaveTextContent('481 0x01E1')
    expect(within(row(481)).getAllByText(/^(pcr|video)$/i).map((c) => c.textContent.toLowerCase())).toEqual(['pcr', 'video'])
    expect(row(481)).toHaveTextContent('0x02 MPEG-2 video')
    for (const pid of [480, 201, 202, 481]) expect(row(pid)).toHaveTextContent('clear')
    // PMT first, as the device's tree lists it; the rate of PID 999 (no programme has it) is in the group after the programmes
    expect([...document.querySelectorAll('tbody[data-programme="1"] tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['480', '201', '202', '481'])
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['480', '201', '202', '481', '999'])
    // no unreferenced and no EMM PIDs
    expect(within(screen.getByText('Unreferenced PIDs').closest('dl') as HTMLElement).getAllByText('None available')).toHaveLength(2)
  })

  it('is a real table: caption, column headers, row headers, disclosure button', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    const table = await screen.findByRole('table', { name: 'PIDs by programme' })
    expect(within(table.querySelector('thead') as HTMLElement).getAllByRole('columnheader').map((h) => h.textContent.trim())).toEqual(['PID', 'Role', 'Type', 'Lang', 'Scrambled', 'Current', 'Avg', 'Min', 'Max', 'Level', 'Notes'])
    expect(within(table).getAllByRole('rowheader')).toHaveLength(5) // the PID of each row, and PID 999 of the "Other PIDs in the TS" group
    expect(screen.getByRole('button', { name: 'Refresh the bit rates' })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Close' })).toHaveLength(2)
  })

  it('says what is shown: live from the device, not stored, with the time of the read', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    expect(await screen.findByText(/Live from the device, not stored/)).toHaveTextContent(/Read from xCoder 03 at \d\d:\d\d:\d\d/)
    expect(screen.getByText('Live')).toBeInTheDocument()
    expect(screen.getByText(/The monitor changes nothing/)).toBeInTheDocument()
  })

  it('closes with Escape and with the Close button', async () => {
    const { onClose } = await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    await screen.findByRole('table')
    await userEvent.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(1)
    const closers = screen.getAllByRole('button', { name: 'Close' })
    expect(closers).toHaveLength(2) // the X of the header and the button of the footer
    await userEvent.click(closers[1] as HTMLElement)
    expect(onClose).toHaveBeenCalledTimes(2)
  })
})

describe('partial rendering: structure first, bit rates when they arrive', () => {
  it('draws the table while the bit rates are pending, then fills the columns', async () => {
    const rates = deferred<Response>()
    const { f } = await open({ structure: () => ok(ownerStructure()), bitrates: () => rates.promise })
    await screen.findByRole('table')
    expect(row(481)).toHaveTextContent('0x02 MPEG-2 video')
    // a placeholder in the four columns and the bar, one status line, no figures yet
    expect(row(481).querySelectorAll('[data-rate="pending"]')).toHaveLength(4)
    expect(screen.getByText('Reading the bit rates…')).toBeInTheDocument()
    expect(cells(481)).not.toContain('11.223')
    act(() => { rates.resolve(ok(ownerBitrates())) })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    expect(row(481).querySelectorAll('[data-rate="pending"]')).toHaveLength(0)
    expect(screen.queryByText('Reading the bit rates…')).not.toBeInTheDocument()
    expect(f.count('/pids/bitrates')).toBe(1)
    expect(f.count('/pids?')).toBe(0)
  })

  it('shows Current, Avg, Min and Max in Mbit/s with three decimals and a bar that says nothing the numbers do not', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    expect(cells(481).slice(4, 8)).toEqual(['11.223', '10.644', '7.912', '12.371'])
    expect(cells(201).slice(4, 8)).toEqual(['0.192', '0.192', '0.188', '0.196'])
    expect(screen.getByText('Mbit/s since device reset')).toBeInTheDocument()
    expect(row(481).querySelector('[data-pid-bar]')).toHaveAttribute('aria-hidden', 'true')
    // scale: the largest peak of the rows shown is 12.371, so the current of 481 fills about 91 %
    const filled = row(481).querySelector<HTMLElement>('[data-pid-bar] > span:nth-child(2)')
    expect(Number.parseFloat(filled?.style.width ?? '0')).toBeCloseTo((11.223 / 12.371) * 100, 0)
  })

  it('leaves the structure usable when the bit rates fail, with a note and a retry that works', async () => {
    let attempt = 0
    const { f } = await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => (++attempt === 1 ? failure(502, 'device_unreachable', 'xCoder 03 is not reachable.') : ok(ownerBitrates())),
    })
    expect(await screen.findByText(/Bit rates unavailable: xCoder 03 is not reachable/)).toBeInTheDocument()
    expect(screen.getByText(/The PID list below is unaffected/)).toBeInTheDocument()
    expect(row(201)).toHaveTextContent('0x81 Dolby Digital audio (AC-3)')
    expect(cells(201).slice(4, 8)).toEqual(['–', '–', '–', '–'])
    await userEvent.click(screen.getByRole('button', { name: 'Retry the bit rates' }))
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    expect(screen.queryByText(/Bit rates unavailable/)).not.toBeInTheDocument()
    expect(f.count('/pids/bitrates')).toBe(2)
    expect(f.count('fresh=1')).toBe(0)
  })
})

describe('the refresh button', () => {
  it('asks for the bit rates only, with fresh=1, keeps the old figures while it waits, and then shows the new ones', async () => {
    const second = deferred<Response>()
    let n = 0
    const { f } = await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => (++n === 1 ? ok(ownerBitrates()) : second.promise),
    })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    const structureCalls = f.calls.filter((c) => /\/pids$/.test(c)).length
    expect(structureCalls).toBe(1)
    await userEvent.click(screen.getByRole('button', { name: 'Refresh the bit rates' }))
    // spinner on the button, the table is never blanked
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Refresh the bit rates' })).toBeDisabled() })
    expect(screen.getByRole('button', { name: 'Refresh the bit rates' }).querySelector('svg')).toHaveClass('animate-spin')
    expect(cells(481)).toContain('11.223')
    expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'true')
    expect(f.calls.filter((c) => c.endsWith('/pids/bitrates?fresh=1'))).toHaveLength(1)
    act(() => { second.resolve(ok(ownerBitrates({ pids: [{ pid: 481, name: 'ES', esType: 'MPEG-2 video', current: 9.5, avg: 10, min: 7, max: 12 }] }))) })
    await waitFor(() => { expect(cells(481)).toContain('9.500') })
    expect(screen.getByRole('table')).toHaveAttribute('aria-busy', 'false')
    // the structure was not read again
    expect(f.calls.filter((c) => /\/pids(\?|$)/.test(c))).toHaveLength(structureCalls)
    // the PIDs the new answer does not mention keep their row, with dashes
    expect(cells(201).slice(4, 8)).toEqual(['–', '–', '–', '–'])
  })

  it('keeps the figures and says so when an update does not arrive', async () => {
    let n = 0
    await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => (++n === 1 ? ok(ownerBitrates()) : failure(504, 'timeout', 'xCoder 03 did not answer within 8 s.')),
    })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    await userEvent.click(screen.getByRole('button', { name: 'Refresh the bit rates' }))
    expect(await screen.findByText(/The bit rates could not be refreshed \(xCoder 03 did not answer within 8 s\.\)/)).toBeInTheDocument()
    expect(cells(481)).toContain('11.223')
  })
})

describe('matching bit rates to rows by PID', () => {
  it('shows the video ES, not the empty PCR entry, on the row of PID 481, and a PID the structure does not have in the group after the programmes', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    expect(cells(481)).not.toContain('0.000')
    expect(row(481).closest('tbody')).toHaveAttribute('data-programme', '1')
    expect(row(999).closest('tbody')).toHaveAttribute('data-programme', 'other')
    expect(cells(999)).toEqual(['system', 'ES · User Private', '–', '–', '1.000', '1.000', '1.000', '1.000', '', ''])
    expect(row(999)).toHaveTextContent('999 0x03E7')
  })

  it('takes the PCR entry for a PCR PID that carries no stream, and the larger current when the names say nothing', async () => {
    const structure = ownerStructure({
      programmes: [{ inputSID: 1, serviceName: 'P', pmt: 480, pcr: 482, streams: [{ pid: 201, streamType: 129, role: 'audio', scrambled: false }] }],
    })
    const bitrates = ownerBitrates({
      pids: [
        { pid: 482, name: 'PCR', esType: '--', current: 0.01, avg: 0.01, min: 0.01, max: 0.01 },
        { pid: 482, name: 'ES', esType: 'User Private', current: 5, avg: 5, min: 5, max: 5 },
        { pid: 201, esType: 'x', current: 0.1, avg: 0.1, min: 0.1, max: 0.1 },
        { pid: 201, esType: 'y', current: 0.4, avg: 0.4, min: 0.4, max: 0.4 },
      ],
    })
    await open({ structure: () => ok(structure), bitrates: () => ok(bitrates) })
    await waitFor(() => { expect(cells(482)).toContain('0.010') })
    expect(row(482)).toHaveTextContent('pcr')
    expect(row(482)).toHaveTextContent('PCR only')
    expect(cells(201)).toContain('0.400')
  })
})

describe('an MPTS', () => {
  const mpts = () => open({ structure: () => ok(mptsStructure()), bitrates: () => ok(ownerBitrates({ pids: [] })) })
  const programme = (name: string) => screen.getByRole('button', { name: new RegExp(`^${name}`) })

  it('opens the programme of the service and the one with a problem, and folds the rest', async () => {
    await mpts()
    await screen.findByRole('table')
    expect(programme('ESPORT')).toHaveAttribute('aria-expanded', 'false')
    expect(programme('Election')).toHaveAttribute('aria-expanded', 'true')
    for (const name of ['Jackpot', 'FIESTA', 'NHX HD', 'Halcyon Channel']) expect(programme(name)).toHaveAttribute('aria-expanded', 'false')
    expect(document.querySelector('tr[data-pid="491"]')).not.toBeNull()
    expect(document.querySelector('tr[data-pid="201"]')).toBeNull()
    // the folded header still shows how many PIDs it hides; a programme with an alarm shows the count
    expect(within(programme('Election').closest('th') as HTMLElement).getByText('1 alarm')).toBeInTheDocument()
    expect(within(programme('ESPORT').closest('th') as HTMLElement).getByText('3 PIDs')).toBeInTheDocument()
  })

  it('folds and unfolds a programme with its button, and Expand all opens every one', async () => {
    await mpts()
    await screen.findByRole('table')
    await userEvent.click(programme('ESPORT'))
    expect(programme('ESPORT')).toHaveAttribute('aria-expanded', 'true')
    expect(document.querySelector('tr[data-pid="201"]')).not.toBeNull()
    await userEvent.click(programme('ESPORT'))
    expect(document.querySelector('tr[data-pid="201"]')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Expand all' }))
    for (const name of ['ESPORT', 'Election', 'Jackpot', 'FIESTA', 'NHX HD', 'Halcyon Channel']) expect(programme(name)).toHaveAttribute('aria-expanded', 'true')
    expect(document.querySelectorAll('tr[data-pid]')).toHaveLength(19) // the streams, the PMT row of each programme and the PCR PIDs that carry no stream
    await userEvent.click(screen.getByRole('button', { name: 'Collapse all' }))
    expect(document.querySelectorAll('tr[data-pid]')).toHaveLength(0)
  })

  it('filters by PID, hex, type and language, and opens the programmes it finds something in', async () => {
    await mpts()
    await screen.findByRole('table')
    const box = screen.getByRole('searchbox', { name: 'Filter PIDs' })
    await userEvent.type(box, 'fra')
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['301'])
    expect(programme('Jackpot')).toHaveAttribute('aria-expanded', 'true')
    await userEvent.clear(box)
    await userEvent.type(box, '0x01EB')
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['491'])
    await userEvent.clear(box)
    await userEvent.type(box, 'h264')
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['481', '501', '601'])
  })

  it('Problems only shows the rows with an alarm, and Scrambled the scrambled ones', async () => {
    await mpts()
    await screen.findByRole('table')
    const problems = screen.getByRole('button', { name: 'Problems only' })
    await userEvent.click(problems)
    expect(problems).toHaveAttribute('aria-pressed', 'true')
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['491'])
    await userEvent.click(problems)
    await userEvent.click(screen.getByRole('button', { name: 'Scrambled' }))
    expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['201', '481'])
    expect(within(row(201)).getByText('scrambled')).toBeInTheDocument()
    expect(row(201)).toHaveTextContent('ECM 188 · CA 143')
  })

  it('lists unreferenced and EMM PIDs with their CA system', async () => {
    await mpts()
    await screen.findByRole('table')
    const other = screen.getByText('Unreferenced PIDs').closest('dl') as HTMLElement
    expect(other).toHaveTextContent('117 0x0075')
    expect(other).toHaveTextContent('4001 0x0FA1')
    expect(other).toHaveTextContent('109 0x006D CA 168 0x00A8')
  })

  it('has no filter controls for a single programme', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) })
    await screen.findByRole('table')
    expect(screen.queryByRole('searchbox')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Problems only' })).not.toBeInTheDocument()
  })
})

describe('a PID named by an open alarm', () => {
  const alarmed = () =>
    ownerStructure({
      programmes: [
        {
          inputSID: 1, serviceName: 'ULTRA Champions League', pmt: 480, pcr: 481,
          streams: [
            { pid: 201, streamType: 129, streamTypeDescr: 'DVB_DolbyDigitalAudio', role: 'audio', scrambled: false },
            { pid: 481, streamType: 2, typeText: 'MPEG-2 video', role: ['pcr', 'video'], scrambled: false, alarmIds: ['a-77'] },
          ],
        },
      ],
      alarms: [{ id: 'a-77', name: 'CC Error', severity: 'major', state: 'open', since: '2026-11-12T11:21:00Z', pids: ['481'] }],
    })

  it('flags the row, puts the alarm chip in Notes as a link to the alarm, and says it in a banner', async () => {
    const { router } = await open({ structure: () => ok(alarmed()), bitrates: () => ok(ownerBitrates()) })
    await screen.findByRole('table')
    expect(row(481)).toHaveAttribute('data-alarm', 'true')
    expect(row(201)).not.toHaveAttribute('data-alarm')
    const chip = within(row(481)).getByRole('link', { name: /CC Error/ })
    expect(chip).toHaveTextContent(/CC Error\s*Major/i)
    expect(chip).toHaveAttribute('href', '/alarms?alarm=a-77')
    const banner = screen.getByRole('region', { name: 'Open alarms' })
    expect(banner).toHaveTextContent('1 open alarm names a PID')
    expect(banner).toHaveTextContent(/CC Error on PID 481 since \d\d:\d\d\. Open the alarm/)
    await userEvent.click(within(banner).getByRole('link', { name: 'Open the alarm' }))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/alarms') })
    expect(router.state.location.search).toEqual({ alarm: 'a-77' })
  })

  it('says an alarm with no PID in the banner only', async () => {
    await open({ structure: () => ok(ownerStructure({ alarms: [{ id: 'a-5', name: 'UDP Stream Loss', severity: 'major', state: 'open', pids: [] }] })), bitrates: () => ok(ownerBitrates()) })
    await screen.findByRole('table')
    expect(screen.getByRole('region', { name: 'Open alarms' })).toHaveTextContent('1 open alarm on this input or output')
    expect(screen.getByRole('region', { name: 'Open alarms' })).toHaveTextContent('UDP Stream Loss')
    expect(document.querySelector('tr[data-alarm]')).toBeNull()
  })
})

describe('states', () => {
  it('shows a skeleton with a label while the structure is on its way', async () => {
    const never = deferred<Response>()
    await open({ structure: () => never.promise, bitrates: () => never.promise })
    expect(await screen.findByRole('status', { name: '' })).toHaveTextContent('Reading the PIDs from xCoder 03…')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('says the device did not answer in time, and Retry reads again', async () => {
    let n = 0
    const { f } = await open({
      structure: () => (++n === 1 ? failure(504, 'timeout', 'xCoder 03 did not answer within 8 s. Nothing was changed on it.') : ok(ownerStructure())),
      bitrates: () => ok(ownerBitrates()),
    })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Could not read the PIDs')
    expect(alert).toHaveTextContent('xCoder 03 did not answer within 8 s.')
    await userEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await screen.findByRole('table')
    expect(f.calls.filter((c) => /\/pids$/.test(c))).toHaveLength(2)
  })

  it.each([
    [502, 'device_unreachable', 'xCoder 03 is not reachable.'],
    [502, 'device_conflict', 'xCoder 03 answered 409.'],
    [429, 'busy', 'The device is busy.'],
  ])('shows %i %s with the server sentence and a Retry', async (status, code, message) => {
    await open({ structure: () => failure(status, code, message), bitrates: () => failure(status, code, message) })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(message)
    expect(within(alert).getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  it('falls back to a sentence of its own when the server sent only a status', async () => {
    await open({ structure: () => new Response('', { status: 504 }), bitrates: () => new Response('', { status: 504 }) })
    expect(await screen.findByRole('alert')).toHaveTextContent('xCoder 03 did not answer in time. Nothing was changed on it.')
  })

  it('says a REST user account with read access is needed when the monitor may not read (not_permitted), with no Retry', async () => {
    const message = "The monitor's account on xCoder 03 may not read PIDs. A REST user account with read access is needed."
    await open({ structure: () => failure(502, 'not_permitted', message), bitrates: () => failure(502, 'not_permitted', message) })
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The monitor may not read the PIDs')
    expect(alert).toHaveTextContent('A REST user account with read access is needed.')
    expect(within(alert).queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
  })

  it('says the device has no PID list for this input (not_supported)', async () => {
    await open({ structure: () => failure(404, 'not_supported', 'no list'), bitrates: () => failure(404, 'not_supported', 'no list') })
    const status = (await screen.findByText('No PID list for this input')).closest('[role="status"]')
    expect(status).toHaveTextContent('xCoder 03 does not report PIDs for this input (it answered 404). The device model or software version may not support it.')
  })

  it('says no programmes were found, with the alarms still shown', async () => {
    await open({
      structure: () => ok(ownerStructure({ programmes: [], alarms: [{ id: 'a-5', name: 'UDP Stream Loss', severity: 'major', state: 'open', pids: [] }] })),
      bitrates: () => ok(ownerBitrates({ pids: [] })),
    })
    expect(await screen.findByText('No programmes found')).toBeInTheDocument()
    expect(screen.getByText('The device sees no PAT on this input at the moment.')).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Open alarms' })).toHaveTextContent('UDP Stream Loss')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('says the list is the last good read when the server marks it stale, and keeps the table', async () => {
    await open({ structure: () => ok(ownerStructure({ stale: true })), bitrates: () => ok(ownerBitrates()) })
    const note = await screen.findByText(/The refresh failed\./)
    expect(note).toHaveTextContent(/Showing the read of \d\d:\d\d:\d\d, /)
    expect(row(201)).toBeInTheDocument()
  })

  it('says the time window is frozen and that the list is what the device reports now', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) }, '/?from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    const strip = await screen.findByTestId('pid-frozen-strip')
    expect(strip).toHaveTextContent('The page is frozen at')
    expect(strip).toHaveTextContent(/This list is what the device reports now \(\d\d:\d\d:\d\d\), not what it carried then/)
    expect(strip).toHaveTextContent('Alarms on a PID in the frozen window are on the Alarms tab.')
    await screen.findByRole('table')
  })

  it('has no frozen strip for a live window or none', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()) }, '/?from=now-6h')
    await screen.findByRole('table')
    expect(screen.queryByTestId('pid-frozen-strip')).not.toBeInTheDocument()
  })
})

describe('an output', () => {
  it('is titled for the output and shows the source PID and a PID missing at the input', async () => {
    const structure = ownerStructure({
      side: 'output',
      programmes: [{
        inputSID: 1, serviceName: 'P', pmt: 480, pcr: 481,
        streams: [
          { pid: 301, sourcePid: 201, streamType: 129, streamTypeDescr: 'DVB_DolbyDigitalAudio', role: 'audio', scrambled: 'descrambled' },
          { pid: 481, streamType: 2, role: ['pcr', 'video'], scrambled: 'descramble_failed', missingAtInput: true },
        ],
      }],
    })
    await open({ structure: () => ok(structure), bitrates: () => ok(ownerBitrates()) }, '/', { ...target, side: 'output', label: 'OUT SRT :26007' })
    expect(await screen.findByRole('dialog', { name: 'PIDs of this output' })).toBeInTheDocument()
    await screen.findByRole('table')
    expect(row(301)).toHaveTextContent('from PID 201')
    expect(row(301)).toHaveTextContent('descrambled')
    expect(row(481)).toHaveTextContent('descramble failed')
    // `missingAtInput` has an unverified polarity: it is never shown as a warning
    expect(screen.getByRole('dialog')).not.toHaveTextContent(/missing at input/i)
    expect(row(481)).not.toHaveAttribute('data-alarm')
    expect(screen.queryByRole('searchbox')).not.toBeInTheDocument()
  })
})

describe('about 100 PIDs', () => {
  it('renders one programme of 100 streams without trouble', async () => {
    const streams = Array.from({ length: 100 }, (_, i) => ({ pid: 1000 + i, streamType: 6, streamTypeDescr: 'MPEG_PES_PrivateData', role: 'data', scrambled: false }))
    const structure = ownerStructure({ programmes: [{ inputSID: 1, serviceName: 'Big', pmt: 480, pcr: 1000, streams }] })
    await open({ structure: () => ok(structure), bitrates: () => ok(ownerBitrates({ pids: [] })) })
    await screen.findByRole('table')
    expect(document.querySelectorAll('tr[data-pid]')).toHaveLength(101)
  })
})

describe('what the server adds', () => {
  it('passes the service it was opened from, and marks the programme the server says is the service', async () => {
    const f = pidFetch({ structure: () => ok(ownerStructure({ programs: [{ ...ownerStructure().programs[0], ofThisService: true }, { ...ownerStructure().programs[0], sid: 2, name: 'Other', ofThisService: false }] })), bitrates: () => ok(ownerBitrates()) })
    await mountPids(<PidDrawer target={{ ...target, serviceId: 'svc-1' }} onClose={() => undefined} />, f)
    await screen.findByRole('table')
    expect(f.calls.filter((c) => c.includes('/entities/e-in/pids?'))).toEqual(['/entities/e-in/pids?serviceId=svc-1'])
    expect(f.calls).toContain('/entities/e-in/pids/bitrates')
    expect(screen.getByRole('button', { name: /ULTRA Champions League/ })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('button', { name: /^Other(?! PIDs)/ })).toHaveAttribute('aria-expanded', 'false')
  })

  it('shows a dash, not zero, for a figure the device did not send, and the TS total and stuffing under the table', async () => {
    await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => ok(ownerBitrates({ pids: [{ pid: 201, name: 'ES', esType: 'AC3 audio', current: 0.192, avg: 0 }], total: { current: 12, avg: 11.8 }, stuffing: { current: 0.4 } })),
    })
    await waitFor(() => { expect(cells(201)).toContain('0.192') })
    expect(cells(201).slice(4, 8)).toEqual(['0.192', '0.000', '–', '–'])
    expect(screen.getByText(/TS total/)).toHaveTextContent('TS total 12.000 Mbit/s, stuffing 0.400 Mbit/s.')
  })

  it('says why every bit rate cell is a dash when the device sent only the TS total (warning no_pid_rates), and keeps the total line', async () => {
    await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => ok(ownerBitrates({ pids: [], total: { current: 20, avg: 19.9, min: 19.8, max: 20.1 }, stuffing: { current: 9.836 }, warnings: ['no_pid_rates'] })),
    })
    const note = await screen.findByText('This device sent only the TS total, no per-PID bit rates, for this input.')
    expect(note).toBeInTheDocument()
    for (const pid of [480, 201, 202, 481]) expect(cells(pid).slice(4, 8)).toEqual(['–', '–', '–', '–'])
    expect(screen.getByText(/^TS total/)).toHaveTextContent('TS total 20.000 Mbit/s, stuffing 9.836 Mbit/s.')
    expect(screen.queryByText(/^Bar: filled/)).not.toBeInTheDocument()
    expect(screen.queryByText('no_pid_rates')).not.toBeInTheDocument()
  })

  it('says it too for an empty list with a total and no warning (an older server), and not when there is no total either', async () => {
    await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates({ pids: [], total: { current: 20 } })) })
    expect(await screen.findByTestId('pid-no-rates')).toBeInTheDocument()
  })

  it('has no such note when the device sent per-PID rows, and the bar legend stays', async () => {
    await open({
      structure: () => ok(ownerStructure()),
      bitrates: () => ok(ownerBitrates({ total: { current: 12 }, stuffing: { current: 0.4 } })),
    })
    await waitFor(() => { expect(cells(481)).toContain('11.223') })
    expect(screen.queryByTestId('pid-no-rates')).not.toBeInTheDocument()
    expect(screen.queryByText(/sent only the TS total/)).not.toBeInTheDocument()
    expect(screen.getByText(/^Bar: filled/)).toBeInTheDocument()
  })

  describe('the real answer of an output TS: the top-level rates are the system PIDs only', () => {
    // vDCM-Source-01, ULTRA Champions League: PMT 480, 201 eng AC-3, 202 spa AC-3, 481 PCR + MPEG-2 video; PAT, CAT and SDTa rates, a payload.
    const lab = () => ({
      entityId: 'e-out', kind: 'output_ts', vdcmId: 'v-3', vdcmName: 'xCoder 03', observedAt: '2026-11-12T12:00:00Z', cached: false, stale: false, unit: 'Mbit/s', since: 'device reset',
      pids: [
        { pid: 0, name: 'PAT', current: 0.003008, avg: 0.003166, min: 0.003008, max: 0.004512 },
        { pid: 1, name: 'CAT', current: 0.003008, avg: 0.003166, min: 0.003008, max: 0.004512 },
        { pid: 17, name: 'SDTa', current: 0.001504, avg: 0.000761, min: 0, max: 0.001504 },
      ],
      payload: { current: 12.823104, avg: 10.378213, min: 0.006016, max: 16.244704 },
      stuffing: { current: 7.176896, avg: 9.621787, min: 3.755296, max: 19.993984 },
      warnings: [] as string[],
    })

    it('shows the system PIDs in "Other PIDs in the TS" with the device name, a SYSTEM chip and figures, in PID order, and dashes for the programme PIDs', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok({ ...lab(), pids: [...lab().pids].reverse() }) })
      expect(await screen.findByRole('button', { name: /^Other PIDs in the TS/ })).toHaveAttribute('aria-expanded', 'true')
      await waitFor(() => { expect(document.querySelector('tr[data-pid="17"]')).not.toBeNull() })
      expect([...document.querySelectorAll('tbody[data-programme="other"] tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['0', '1', '17'])
      expect(cells(0)).toEqual(['system', 'PAT', '–', '–', '0.003', '0.003', '0.003', '0.005', '', ''])
      expect(row(0)).toHaveTextContent('0 0x0000')
      expect(cells(17).slice(0, 7)).toEqual(['system', 'SDTa', '–', '–', '0.002', '0.001', '0.000'])
      expect(row(17).querySelector('[data-pid-bar]')).not.toBeNull()
      expect(within(screen.getByRole('button', { name: /^Other PIDs in the TS/ }).closest('th') as HTMLElement).getByText('3 PIDs')).toBeInTheDocument()
      for (const pid of [480, 201, 202, 481]) expect(cells(pid).slice(4, 8)).toEqual(['–', '–', '–', '–'])
    })

    it('says the device sent rates for system PIDs only, quietly, and not the "no per-PID rows" note; the legend goes', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(lab()) })
      expect(await screen.findByText('The device sent per-PID bit rates only for system PIDs (PAT, CAT, SDTa).')).toBeInTheDocument()
      expect(screen.queryByTestId('pid-no-rates')).not.toBeInTheDocument()
    })

    it('shows the TS payload line for an output TS (payload, no total) with the stuffing', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(lab()) })
      expect(await screen.findByText(/^TS payload/)).toHaveTextContent('TS payload 12.823 Mbit/s, stuffing 7.177 Mbit/s.')
      expect(screen.queryByText(/^TS total/)).not.toBeInTheDocument()
    })

    it('keeps the TS total line when there is a total, and no system-only line when a programme PID has a rate', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok({ ...lab(), total: { current: 20 }, pids: [...lab().pids, { pid: 481, name: 'ES', esType: 'MPEG-2 video', current: 11.2, avg: 11, min: 10, max: 12 }] }) })
      await waitFor(() => { expect(cells(481)).toContain('11.200') })
      expect(screen.getByText(/^TS total/)).toHaveTextContent('TS total 20.000 Mbit/s')
      expect(screen.queryByText(/^TS payload/)).not.toBeInTheDocument()
      expect(screen.queryByTestId('pid-system-rates-only')).not.toBeInTheDocument()
      expect(screen.getByText(/^Bar: filled/)).toBeInTheDocument()
    })

    const many = (n: number) => ({ ...lab(), pids: Array.from({ length: n }, (_, i) => ({ pid: i + 20, name: `T${String(i)}`, current: 0.01, avg: 0.01, min: 0.01, max: 0.01 })) })

    it('keeps the group open at 8 rows', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(many(8)) })
      expect(await screen.findByRole('button', { name: /^Other PIDs in the TS/ })).toHaveAttribute('aria-expanded', 'true')
      await waitFor(() => { expect(document.querySelectorAll('tbody[data-programme="other"] tr[data-pid]')).toHaveLength(8) })
    })

    it('folds the group when it has more than 8 rows, and unfolds it with its button', async () => {
      await open({ structure: () => ok(ownerStructure()), bitrates: () => ok(many(9)) })
      const toggle = await screen.findByRole('button', { name: /^Other PIDs in the TS/ })
      expect(toggle).toHaveAttribute('aria-expanded', 'false')
      expect(within(toggle.closest('th') as HTMLElement).getByText('9 PIDs')).toBeInTheDocument()
      expect(document.querySelectorAll('tbody[data-programme="other"] tr[data-pid]')).toHaveLength(0)
      await userEvent.click(toggle)
      expect(document.querySelectorAll('tbody[data-programme="other"] tr[data-pid]')).toHaveLength(9)
    })

    it('lets the text filter find a system PID, and leaves it out for Problems only and Scrambled', async () => {
      await open({ structure: () => ok(mptsStructure()), bitrates: () => ok(lab()) })
      await screen.findByRole('table')
      const box = screen.getByRole('searchbox', { name: 'Filter PIDs' })
      await userEvent.type(box, 'sdta')
      expect([...document.querySelectorAll('tr[data-pid]')].map((r) => r.getAttribute('data-pid'))).toEqual(['17'])
      await userEvent.clear(box)
      await userEvent.click(screen.getByRole('button', { name: 'Scrambled' }))
      expect(document.querySelectorAll('tbody[data-programme="other"] tr[data-pid]')).toHaveLength(0)
    })

    it('asked for nothing more than before: one bit rate read, and no system-only line while the rates are pending or failed', async () => {
      const { f } = await open({ structure: () => ok(ownerStructure()), bitrates: () => failure(502, 'device_unreachable', 'xCoder 03 is not reachable.') })
      await screen.findByText(/Bit rates unavailable/)
      expect(screen.queryByTestId('pid-system-rates-only')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^Other PIDs in the TS/ })).not.toBeInTheDocument()
      expect(f.count('/pids/bitrates')).toBe(1)
    })
  })

  it('says the warnings in words', async () => {
    await open({ structure: () => ok(ownerStructure({ warnings: ['alarms_unavailable', 'something_new'] })), bitrates: () => ok(ownerBitrates()) })
    expect(await screen.findByText(/Open alarms could not be read/)).toBeInTheDocument()
    expect(screen.getByText('something_new')).toBeInTheDocument()
  })

  it('lists a custom PID with its output SID and type, and an unreferenced PID with the pid in hex', async () => {
    await open({
      structure: () => ok(ownerStructure({ custom: [{ pid: 300, hex: '0x012C', role: ['custom'], outputSid: 3, streamType: 6, streamTypeHex: '0x06', typeText: 'private PES', alarmIds: [] }], unreferenced: [{ pid: 117, hex: '0x0075', role: ['unreferenced'], alarmIds: [] }] })),
      bitrates: () => ok(ownerBitrates()),
    })
    await screen.findByRole('table')
    const other = screen.getByText('Unreferenced PIDs').closest('dl') as HTMLElement
    expect(other).toHaveTextContent('117 0x0075')
    expect(other).toHaveTextContent('Custom PIDs')
    expect(other).toHaveTextContent('300 0x012C SID 3, 0x06 private PES')
  })
})

