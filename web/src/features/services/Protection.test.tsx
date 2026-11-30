import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ProtectionDevice, ProtectionLayer, ServiceRedundancy } from '@/api/services'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { IDENTITY_STATES, mux, redundancyFixture } from '@/test/redundancyFixtures'
import { relationFixture } from '@/test/relationFixtures'
import { renderApp } from '@/test/renderApp'
import { backupCount, deviceChip, onAirChip, protectionChip } from './protectionModel'

afterEach(() => {
  vi.unstubAllGlobals()
})

const layer = (patch: Partial<ProtectionLayer>): ProtectionLayer => ({ kind: 'group', backups: 1, status: 'protected', ...patch })

/** The protection view of a service whose only redundancy is the URLs of its ABR2TS source: no `onAir`, a passive layer. */
const urlsOnly = (configured: number): ServiceRedundancy =>
  configured === 4
    ? { status: 'protected', backups: 3, urls: { configured, of: 4 }, layers: [layer({ level: 'input_url', backups: 3 })], devices: [] }
    : { status: 'none', backups: 0, urls: { configured, of: 4 }, layers: [layer({ level: 'input_url', backups: configured - 1, status: 'none' })], devices: [] }

const row = (name: string) => {
  const r = screen.getAllByRole('row').find((x) => within(x).queryAllByRole('link')[0]?.textContent === name)
  if (!r) throw new Error(`no row ${name}`)
  return r
}

describe('protection words', () => {
  it('says protected, degraded, lost, unknown and none with a shield glyph each', () => {
    expect(protectionChip(redundancyFixture())).toMatchObject({ text: 'PROTECTED', tone: 'ok', icon: 'shield-check' })
    expect(protectionChip(redundancyFixture({ status: 'degraded' }))).toMatchObject({ text: 'PROTECTION DEGRADED', tone: 'warning', icon: 'shield-alert' })
    expect(protectionChip(redundancyFixture({ status: 'lost' }))).toMatchObject({ text: 'PROTECTION LOST', tone: 'alarm', icon: 'shield-x' })
    expect(protectionChip(redundancyFixture({ status: 'unknown' }))).toMatchObject({ text: 'PROTECTION UNKNOWN', icon: 'shield-question' })
    expect(protectionChip(IDENTITY_STATES.unprotected)).toMatchObject({ text: 'NOT PROTECTED', tone: 'neutral', icon: 'shield-off' })
    expect(backupCount(redundancyFixture({ backups: 1 }))).toBe('1 backup')
    expect(backupCount(IDENTITY_STATES.unprotected)).toBe('')
  })

  it('says how many URLs a source has instead of NOT PROTECTED, and says a source with all four is fully redundant', () => {
    expect(protectionChip(urlsOnly(2))).toMatchObject({ text: 'URLs 2/4', tone: 'neutral' })
    expect(protectionChip(urlsOnly(2)).title).toBe('2 of the 4 possible URLs are configured: main, backup, secondary main (backup CDN), secondary backup (backup CDN)')
    expect(protectionChip(urlsOnly(1)).text).toBe('URLs 1/4')
    expect(protectionChip(urlsOnly(4))).toMatchObject({ text: 'PROTECTED', tone: 'ok' })
    expect(protectionChip(urlsOnly(4)).title).toContain('Fully redundant: backup source and backup CDN at both sources')
    expect(protectionChip(urlsOnly(4)).title).toContain('3 backups')
    expect(onAirChip(urlsOnly(4), false)).toBeUndefined()
    expect(onAirChip(urlsOnly(2), false)).toBeUndefined()
    // a service with a reported switch keeps the switch's words, URLs or not
    const mixed = redundancyFixture({ urls: { configured: 2, of: 4 }, layers: [layer({ level: 'input_url', status: 'none', backups: 1 }), layer({ level: 'input_ts', onAir: 'main' })] })
    expect(protectionChip(mixed)).toMatchObject({ text: 'PROTECTED' })
    expect(protectionChip(mixed).title).not.toContain('Fully redundant')
    expect(protectionChip({ ...IDENTITY_STATES.unprotected, urls: { configured: 2, of: 4 }, layers: [layer({ level: 'input_ts', status: 'none', backups: 0 })] }).text).toBe('NOT PROTECTED')
  })

  it('says on main, on backup (information, or a warning when the device should return) and nothing for an unprotected service', () => {
    expect(onAirChip(IDENTITY_STATES.mainOnAir, false)).toMatchObject({ text: 'ON MAIN', marked: false })
    const back = onAirChip(IDENTITY_STATES.onBackup, false)
    expect(back).toMatchObject({ text: 'ON BACKUP', tone: 'info', marked: true, by: 'MUX 01: backup input 233.33.1.2:50000' })
    expect(back?.title).toContain('NonRevertive')
    expect(back?.title).toContain('not another channel')
    expect(onAirChip(IDENTITY_STATES.onBackup, true)).toMatchObject({ tone: 'warning' })
    expect(onAirChip(redundancyFixture({ onAir: 'backup', by: ['a', 'b'] }), false)?.by).toBe('a +1')
    expect(onAirChip(redundancyFixture({ onAir: 'alternate' }), false)).toMatchObject({ text: 'ON ALTERNATE' })
    // unknown is the header's statement about a REPORTED switch whose data is stale; a URL layer is never one
    expect(onAirChip(redundancyFixture({ onAir: 'unknown', layers: [layer({ level: 'input_ts', onAir: 'unknown' })] }), false)).toMatchObject({ text: 'ON AIR: UNKNOWN', tone: 'unknown' })
    expect(onAirChip(redundancyFixture({ onAir: 'unknown', layers: [layer({ level: 'input_url', onAir: 'unknown' })] }), false)).toBeUndefined()
    expect(onAirChip(redundancyFixture({ onAir: 'unknown', layers: [] }), false)).toBeUndefined()
    expect(onAirChip(IDENTITY_STATES.unprotected, false)).toBeUndefined()
  })

  it('gives every device its own role, on-air or standby state and health', () => {
    const [m1, m2] = IDENTITY_STATES.onBackup.devices as [ProtectionDevice, ProtectionDevice]
    expect(deviceChip(m1)).toMatchObject({ name: 'MUX 01', state: 'main on air', input: 'backup input', healthLabel: 'WARNING', standby: false })
    expect(deviceChip(m2)).toMatchObject({ name: 'MUX 02', state: 'standby', input: '', healthLabel: 'WARNING', standby: true })
    expect(deviceChip(m1).title).toContain('backup #1 233.33.1.2:50000: carrying, degraded')
    expect(deviceChip(mux({ name: 'X', carrying: false })).state).toBe('main standby')
    expect(deviceChip(mux({ name: 'Y', role: 'backup', carrying: true })).state).toBe('backup on air')
    expect(deviceChip(mux({ name: 'Z', reachable: false })).title).toContain('cannot be reached')
  })
})

describe('Services list: the main name stays, the protection says the rest', () => {
  const backend = () =>
    createFakeBackend({
      services: [
        serviceFixture({ id: 'main', name: 'HD MPEG4 02', channelId: 'Wickmar', health: 'WARNING', redundancy: IDENTITY_STATES.onBackup, relations: [relationFixture({ serviceId: 'bk', name: 'Wickmart', active: true })] }),
        serviceFixture({ id: 'ok', name: 'Skiff Action', redundancy: IDENTITY_STATES.mainOnAir }),
        serviceFixture({ id: 'bare', name: 'Plain service', redundancy: IDENTITY_STATES.unprotected }),
        serviceFixture({ id: 'lost', name: 'Both lost', health: 'ALARM', redundancy: IDENTITY_STATES.bothLost }),
        serviceFixture({ id: 'stale', name: 'Stale switch', redundancy: redundancyFixture({ onAir: 'unknown', layers: [layer({ level: 'input_ts', onAir: 'unknown' })] }) }),
        serviceFixture({ id: 'url4', name: 'Four URLs', redundancy: urlsOnly(4) }),
        serviceFixture({ id: 'url2', name: 'Two URLs', redundancy: urlsOnly(2) }),
        serviceFixture({ id: 'old', name: 'Legacy row', protected: true }),
      ],
    })

  it('marks a service on its backup with ON BACKUP next to the unchanged main name, and a protected one with the shield', async () => {
    renderApp('/services', backend())
    await screen.findByText('Plain service')
    const main = row('HD MPEG4 02')
    expect(within(main).getByTestId('protection-chip')).toHaveTextContent('PROTECTED')
    expect(within(main).getByTestId('onair-chip')).toHaveTextContent('ON BACKUP')
    expect(within(main).getByTestId('onair-chip')).toHaveAttribute('data-on-air', 'backup')
    expect(within(main).getByText('Wickmar')).toBeInTheDocument() // the channel id stays
    expect(main.textContent).not.toContain('Wickmart') // the backup service's name is not shown in the row
    expect(within(main).queryByTestId('backup-chip')).not.toBeInTheDocument()
    const ok = row('Skiff Action')
    expect(within(ok).getByTestId('protection-chip')).toHaveAttribute('data-status', 'protected')
    expect(within(ok).queryByTestId('onair-chip')).not.toBeInTheDocument() // on main: the shield alone
    expect(within(row('Both lost')).getByTestId('protection-chip')).toHaveTextContent('PROTECTION LOST')
  })

  it('never shows ON AIR: UNKNOWN in the list, and nothing about on-air for a source with URLs', async () => {
    renderApp('/services', backend())
    await screen.findByText('Plain service')
    const stale = row('Stale switch')
    expect(within(stale).getByTestId('protection-chip')).toHaveTextContent('PROTECTED')
    expect(within(stale).queryByTestId('onair-chip')).not.toBeInTheDocument()
    expect(stale.textContent).not.toMatch(/unknown/i)
    const four = row('Four URLs')
    expect(within(four).getByTestId('protection-chip')).toHaveTextContent('PROTECTED')
    expect(within(four).queryByTestId('onair-chip')).not.toBeInTheDocument()
    expect(four.textContent).not.toMatch(/on air|on main|standby/i)
    const two = row('Two URLs') // status none: no mark at all, as for any service without a backup
    expect(within(two).queryByTestId('protection-chip')).not.toBeInTheDocument()
    expect(two.textContent).not.toMatch(/URLs 2\/4|not protected/i)
  })

  it('shows nothing for a service without a backup, and the old PROTECTED chip where the server does not say', async () => {
    renderApp('/services', backend())
    await screen.findByText('Plain service')
    const bare = row('Plain service')
    expect(within(bare).queryByTestId('protection-chip')).not.toBeInTheDocument()
    expect(within(bare).queryByText('PROTECTED')).not.toBeInTheDocument()
    const old = row('Legacy row')
    expect(within(old).getByText('PROTECTED')).toBeInTheDocument()
    expect(within(old).queryByTestId('protection-chip')).not.toBeInTheDocument()
  })

  it('has the glyph with the word (never colour alone) and a sentence for screen readers', async () => {
    renderApp('/services', backend())
    await screen.findByText('Plain service')
    const main = row('HD MPEG4 02')
    expect(within(main).getByTestId('protection-chip').querySelector('[data-icon="shield-check"]')).not.toBeNull()
    expect(within(main).getByTestId('onair-chip').querySelector('svg')).not.toBeNull()
    expect(main).toHaveTextContent(/on backup: MUX 01: backup input 233\.33\.1\.2:50000/i)
  })
})

describe('Service header', () => {
  const detail = (redundancy: ReturnType<typeof redundancyFixture>, extra: Partial<Parameters<typeof serviceFixture>[0]> = {}) =>
    createFakeBackend({
      services: [
        serviceFixture({
          id: 'main',
          name: 'HD MPEG4 02',
          channelId: 'Wickmar',
          health: 'WARNING',
          redundancy,
          protected: false,
          relations: [relationFixture({ serviceId: 'bk', name: 'Wickmart', active: true })],
          ...extra,
        }),
      ],
    })

  it('titles the page with the main name and says on backup next to it, with one chip per device', async () => {
    renderApp('/services/main', detail(IDENTITY_STATES.onBackup))
    expect(await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })).toBeInTheDocument()
    const strip = screen.getByTestId('protection-strip')
    expect(within(strip).getByTestId('protection-chip')).toHaveTextContent('PROTECTED')
    expect(within(strip).getByTestId('protection-chip')).toHaveTextContent('2 backups')
    expect(within(strip).getByTestId('onair-chip')).toHaveTextContent('ON BACKUP')
    expect(within(strip).getByTestId('onair-chip')).toHaveTextContent('MUX 01: backup input 233.33.1.2:50000')
    const [m1, m2] = within(strip).getAllByTestId('device-chip')
    expect(m1).toHaveTextContent('MUX 01 · main on air · backup input · WARNING')
    expect(m2).toHaveTextContent('MUX 02 · standby · WARNING')
    expect(m1).toHaveAttribute('data-standby', 'false')
    expect(m2).toHaveAttribute('data-standby', 'true')
  })

  it('does not show the backup service next to the main, and has it one click away', async () => {
    renderApp('/services/main', detail(IDENTITY_STATES.onBackup))
    await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })
    expect(screen.queryByText(/Backup service:/)).not.toBeInTheDocument()
    expect(screen.queryByText(/is on air with/)).not.toBeInTheDocument()
    expect(screen.queryByTestId('backup-chip')).not.toBeInTheDocument()
    expect(screen.queryByText('Wickmart')).not.toBeInTheDocument()
    await userEvent.click(screen.getByTestId('protection-chip'))
    const pop = await screen.findByTestId('protection-popover')
    expect(within(pop).getByRole('link', { name: 'Wickmart' })).toHaveAttribute('href', '/services/bk')
    expect(within(pop).getByText(/Legs per device|backup 233\.33\.1\.2:50000/, { selector: 'li, ul' })).toBeInTheDocument()
  })

  it('says on main for a protected service with its main on air, and the standby device warning alone does not move it', async () => {
    renderApp('/services/main', detail(IDENTITY_STATES.standbyWarning, { health: 'OK' }))
    await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })
    expect(screen.getByTestId('onair-chip')).toHaveTextContent('ON MAIN')
    expect(screen.getByTestId('protection-chip')).toHaveAttribute('data-status', 'protected')
    expect(screen.getAllByTestId('device-chip')[1]).toHaveTextContent('MUX 02 · standby · WARNING')
    expect(screen.getAllByTestId('device-chip')[0]).not.toHaveTextContent('WARNING')
  })

  it('says NOT PROTECTED for a service without a backup, and PROTECTION LOST when both legs are lost', async () => {
    renderApp('/services/main', detail(IDENTITY_STATES.unprotected, { relations: [] }))
    await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })
    expect(screen.getByTestId('protection-chip')).toHaveTextContent('NOT PROTECTED')
    expect(screen.queryByTestId('onair-chip')).not.toBeInTheDocument()
    cleanup()
    renderApp('/services/main', detail(IDENTITY_STATES.bothLost, { health: 'ALARM' }))
    await waitFor(() => { expect(screen.getByTestId('protection-chip')).toHaveTextContent('PROTECTION LOST') })
    expect(screen.getAllByTestId('device-chip')[0]).toHaveTextContent('ALARM')
  })

  it('shows ON AIR: UNKNOWN only for a reported switch whose data is stale', async () => {
    renderApp('/services/main', detail(redundancyFixture({ onAir: 'unknown', layers: [layer({ level: 'input_ts', onAir: 'unknown' })] }), { relations: [] }))
    await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })
    expect(screen.getByTestId('onair-chip')).toHaveTextContent('ON AIR: UNKNOWN')
    cleanup()
    renderApp('/services/main', detail(redundancyFixture({ onAir: 'unknown', layers: [layer({ level: 'input_url', onAir: 'unknown' })] }), { relations: [] }))
    await waitFor(() => { expect(screen.getByTestId('protection-chip')).toBeInTheDocument() })
    expect(screen.queryByTestId('onair-chip')).not.toBeInTheDocument()
  })

  it('says URLs 2/4 for a source with some URLs, and PROTECTED without an on-air chip or device chip for one with all four', async () => {
    renderApp('/services/main', detail(urlsOnly(2), { relations: [] }))
    await screen.findByRole('heading', { level: 1, name: 'HD MPEG4 02' })
    const chip = screen.getByTestId('protection-chip')
    expect(chip).toHaveTextContent('URLs 2/4')
    expect(chip).toHaveAttribute('data-status', 'none')
    expect(chip).toHaveAttribute('title', '2 of the 4 possible URLs are configured: main, backup, secondary main (backup CDN), secondary backup (backup CDN)')
    expect(screen.getByTestId('protection-strip')).not.toHaveTextContent(/not protected|on air|standby/i)
    cleanup()
    // the source's own device may be listed by the server: it says nothing of a standby for a URL group
    renderApp('/services/main', detail({ ...urlsOnly(4), devices: [mux({ name: 'xCoder 05', carrying: false })] }, { relations: [] }))
    await waitFor(() => { expect(screen.getByTestId('protection-chip')).toHaveTextContent('PROTECTED') })
    expect(screen.getByTestId('protection-chip')).toHaveTextContent('3 backups')
    expect(screen.getByTestId('protection-chip')).toHaveAttribute('title', expect.stringContaining('Fully redundant: backup source and backup CDN at both sources'))
    const strip = screen.getByTestId('protection-strip')
    expect(within(strip).queryByTestId('onair-chip')).not.toBeInTheDocument()
    expect(within(strip).queryByTestId('device-chip')).not.toBeInTheDocument()
    expect(strip).not.toHaveTextContent(/on air|on main|standby|unknown/i)
  })

  it('keeps the old PROTECTED chip and the backup banner when the server does not say the protection', async () => {
    renderApp('/services/main', createFakeBackend({
      services: [serviceFixture({ id: 'main', name: 'FIESTA', protected: true, relations: [relationFixture({ serviceId: 'bk', name: 'Jackpot' })] })],
    }))
    await screen.findByRole('heading', { level: 1, name: 'FIESTA' })
    expect(screen.getByText('PROTECTED')).toBeInTheDocument()
    expect(screen.queryByTestId('protection-strip')).not.toBeInTheDocument()
    expect(screen.getByText(/Backup service:/)).toBeInTheDocument()
  })
})
