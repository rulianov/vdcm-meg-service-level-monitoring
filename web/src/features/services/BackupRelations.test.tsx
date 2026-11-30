import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend, serviceFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { relationFixture } from '@/test/relationFixtures'
import { renderApp } from '@/test/renderApp'
import { serviceQuery } from '@/api/services'

afterEach(() => {
  vi.unstubAllGlobals()
})

type Rel = Parameters<typeof relationFixture>[0]

/** FIESTA is backed up by Jackpot (a different programme); Jackpot is the backup of FIESTA. */
function pair(by: Partial<Rel> = {}, of: Partial<Rel> = {}, extra: Partial<FakeOptions> = {}) {
  return createFakeBackend({
    services: [
      serviceFixture({ id: 'fiesta', name: 'FIESTA', relations: [relationFixture({ serviceId: 'jeo', name: 'Jackpot', ...by })] }),
      serviceFixture({
        id: 'jeo',
        name: 'Jackpot',
        relations: [relationFixture({ kind: 'backup_of', serviceId: 'fiesta', name: 'FIESTA', ...of })],
      }),
      serviceFixture({ id: 'plain', name: 'Plain' }),
    ],
    ...extra,
  })
}

const row = (name: string) => {
  const r = screen.getAllByRole('row').find((x) => within(x).queryAllByRole('link')[0]?.textContent === name)
  if (!r) throw new Error(`no row ${name}`)
  return r
}

describe('Services list: backup chip', () => {
  it('shows Backup: <name> on the main and Backup for <name> on the backup, as separate rows without a health change', async () => {
    renderApp('/services', pair())
    await screen.findByText('Plain')
    expect(screen.getAllByRole('row')).toHaveLength(4) // header + FIESTA + Jackpot + Plain: both services stay in the list
    const fiesta = row('FIESTA')
    const chip = within(fiesta).getByTestId('backup-chip')
    expect(chip).toHaveTextContent(/^Backup: Jackpot/)
    expect(chip.querySelector('[data-icon]')).toBeNull() // OK: no icon
    expect(within(fiesta).getAllByText('OK')).toHaveLength(1) // the row's own health badge only; the chip adds no word
    expect(chip).toHaveAttribute('title', expect.stringContaining('Backup service Jackpot: OK, standby'))
    expect(within(row('Jackpot')).getByTestId('backup-chip')).toHaveTextContent(/^Backup for FIESTA/)
    expect(within(row('Plain')).queryByTestId('backup-chip')).not.toBeInTheDocument()
  })

  it('shows a backup with an issue as a triangle and its word, apart from the health badge', async () => {
    renderApp('/services', pair({ health: 'ALARM', alarmCount: 2, worstIssue: { name: 'TS Loss', severity: 'critical', category: 'loss' } }))
    await screen.findByText('Plain')
    const fiesta = row('FIESTA')
    const chip = within(fiesta).getByTestId('backup-chip')
    expect(chip).toHaveTextContent('Backup: Jackpot')
    expect(chip).toHaveTextContent('ALARM')
    expect(chip.querySelector('[data-icon="triangle-alert"]')).not.toBeNull()
    expect(chip).toHaveClass('tone-alarm', 'border-dashed')
    // The row's own badge is still OK: the backup on standby does not change it.
    expect(fiesta.querySelector('[data-state]')).toHaveAttribute('data-state', 'OK')
    expect(chip.closest('[data-state]')).toBeNull()
    expect(chip).toHaveAttribute('title', expect.stringContaining('2 open alarms, worst issue: TS Loss'))
    expect(chip).toHaveAttribute('title', expect.stringContaining('not affected while the backup is on standby'))
  })

  it('uses a triangle for WARNING too', async () => {
    renderApp('/services', pair({ health: 'WARNING' }))
    await screen.findByText('Plain')
    const chip = within(row('FIESTA')).getByTestId('backup-chip')
    expect(chip).toHaveTextContent('WARNING')
    expect(chip.querySelector('[data-icon="triangle-alert"]')).not.toBeNull()
  })

  it('shows UNKNOWN as such, without an icon', async () => {
    renderApp('/services', pair({ health: 'UNKNOWN' }))
    await screen.findByText('Plain')
    const unknown = within(row('FIESTA')).getByTestId('backup-chip')
    expect(unknown).toHaveTextContent('UNKNOWN')
    expect(unknown.querySelector('[data-icon]')).toBeNull()
  })

  it('counts several backups and several mains, with the names in the tooltip', async () => {
    const backend = createFakeBackend({
      services: [
        serviceFixture({
          id: 'fiesta',
          name: 'FIESTA',
          relations: [relationFixture({ serviceId: 'jeo', name: 'Jackpot' }), relationFixture({ serviceId: 'wof', name: 'Wheel', index: 2 })],
        }),
        serviceFixture({
          id: 'jeo',
          name: 'Jackpot',
          relations: [relationFixture({ kind: 'backup_of', serviceId: 'fiesta', name: 'FIESTA' }), relationFixture({ kind: 'backup_of', serviceId: 'nhx', name: 'NHX' })],
        }),
      ],
    })
    renderApp('/services', backend)
    await screen.findByText('Jackpot')
    const by = within(row('FIESTA')).getByTestId('backup-chip')
    expect(by).toHaveTextContent('Backup: 2 services')
    expect(by).toHaveAttribute('title', expect.stringContaining('Backup service Jackpot'))
    expect(by).toHaveAttribute('title', expect.stringContaining('Backup service Wheel'))
    expect(by.tagName).toBe('SPAN') // nothing to open: there are two
    const of = within(row('Jackpot')).getByTestId('backup-chip')
    expect(of).toHaveTextContent('Backup for 2 services')
    expect(of).toHaveAttribute('title', expect.stringContaining('Backup for NHX'))
  })

  it('says Backup active on the main and On air as backup for <name> on the backup', async () => {
    renderApp('/services', pair({ active: true }, { active: true }))
    await screen.findByText('Plain')
    const main = within(row('FIESTA')).getByTestId('backup-chip')
    expect(main).toHaveTextContent('Backup active')
    expect(main).toHaveClass('tone-warning')
    expect(main).toHaveAttribute('title', expect.stringContaining('Backup service Jackpot: OK, on air'))
    expect(within(row('Jackpot')).getByTestId('backup-chip')).toHaveTextContent('On air as backup for FIESTA')
  })

  it('has the same truncating behaviour as the merged chip, for narrow screens', async () => {
    renderApp('/services', pair({ name: 'A very long programme name that cannot fit into a row at 375 pixels', health: 'ALARM' }))
    await screen.findByText('Plain')
    const chip = within(row('FIESTA')).getByTestId('backup-chip')
    expect(chip).toHaveClass('min-w-0', 'max-w-[16rem]', 'shrink')
    const words = chip.firstElementChild as HTMLElement
    expect(words).toHaveClass('truncate', 'min-w-0')
    expect(words).toHaveTextContent('Backup: A very long programme name')
    expect(chip.children[1]).toHaveClass('shrink-0') // the health word stays when the name is cut
  })

  it('has an accessible name with the names, the health and the state', async () => {
    renderApp('/services', pair({ health: 'ALARM', alarmCount: 1, active: false, worstIssue: { name: 'TS Loss', severity: 'critical', category: 'loss' } }))
    await screen.findByText('Plain')
    const chip = within(row('FIESTA')).getByRole('link', { name: /Backup: Jackpot\. Backup service Jackpot: ALARM, 1 open alarm, worst issue: TS Loss, standby/ })
    expect(chip).toHaveAttribute('href', '/services/jeo')
  })

  it('opens the other service from the chip and not the row\'s own page', async () => {
    const { router } = renderApp('/services', pair())
    await screen.findByText('Plain')
    await userEvent.click(within(row('FIESTA')).getByTestId('backup-chip'))
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services/jeo') })
  })

  it('leaves the state filter on the health of the row itself', async () => {
    const backend = createFakeBackend({
      services: [
        serviceFixture({ id: 'fiesta', name: 'FIESTA', relations: [relationFixture({ serviceId: 'jeo', name: 'Jackpot', health: 'ALARM' })] }),
        serviceFixture({ id: 'jeo', name: 'Jackpot', health: 'ALARM', relations: [relationFixture({ kind: 'backup_of', serviceId: 'fiesta', name: 'FIESTA' })] }),
      ],
    })
    renderApp('/services?state=ALARM', backend)
    await screen.findByRole('link', { name: 'Jackpot' })
    // FIESTA is OK although its backup is in ALARM: it is not an ALARM row. The chip does not count.
    expect(screen.queryByRole('link', { name: 'FIESTA' })).not.toBeInTheDocument()
    expect(screen.getAllByRole('row')).toHaveLength(2)
  })

  it('renders a service with empty relations like one without', async () => {
    const backend = createFakeBackend({ services: [serviceFixture({ id: 'x', name: 'Same name', relations: [] }), serviceFixture({ id: 'y', name: 'Other' })] })
    renderApp('/services', backend)
    await screen.findByText('Other')
    expect(screen.queryByTestId('backup-chip')).not.toBeInTheDocument()
  })
})

describe('Service detail: backup banner', () => {
  const banner = () => screen.findByRole('list', { name: 'Backup services' })
  const heading = (name: string) => screen.findByRole('heading', { level: 1, name })

  it('names a standby backup that has an issue, and says the main is not affected', async () => {
    renderApp('/services/fiesta', pair({ health: 'ALARM', alarmCount: 1, worstIssue: { name: 'TS Loss', severity: 'critical', category: 'loss' } }))
    await heading('FIESTA')
    const item = within(await banner()).getByRole('listitem')
    expect(item).toHaveTextContent('Backup service Jackpot has an issue: TS Loss. FIESTA is not affected while it is on standby.')
    expect(within(item).getByRole('link', { name: 'Jackpot' })).toHaveAttribute('href', '/services/jeo')
    expect(item.querySelector('[data-icon="triangle-alert"]')).not.toBeNull()
    // The health of FIESTA in the header is its own.
    const header = screen.getByRole('heading', { level: 1 }).closest('header') as HTMLElement
    expect(header.querySelector('[data-state]')).toHaveAttribute('data-state', 'OK')
  })

  it('is a quiet line for a healthy standby backup', async () => {
    renderApp('/services/fiesta', pair())
    await heading('FIESTA')
    const item = within(await banner()).getByRole('listitem')
    expect(item).toHaveTextContent('Backup service: Jackpot (standby)')
    expect(item).toHaveAttribute('data-relation', 'standby')
    expect(item).not.toHaveClass('border')
  })

  it('says the main is on air with the backup, in a warning tone', async () => {
    renderApp('/services/fiesta', pair({ active: true }))
    await heading('FIESTA')
    const item = within(await banner()).getByRole('listitem')
    expect(item).toHaveTextContent('FIESTA is on air with Jackpot')
    expect(item).toHaveClass('border-state-warning')
    expect(within(item).getByRole('link', { name: 'Jackpot' })).toHaveAttribute('href', '/services/jeo')
  })

  it('says on the backup side that the service is used as the backup (standby)', async () => {
    renderApp('/services/jeo', pair())
    await heading('Jackpot')
    const a = within(await banner()).getByRole('listitem')
    expect(a).toHaveTextContent('Used as backup for FIESTA (standby)')
    expect(within(a).getByRole('link', { name: 'FIESTA' })).toHaveAttribute('href', '/services/fiesta')
  })

  it('says on the backup side that the service is ON AIR as the backup', async () => {
    renderApp('/services/jeo', pair({ active: true }, { active: true }))
    await heading('Jackpot')
    const b = within(await banner()).getByRole('listitem')
    expect(b).toHaveTextContent('Used as backup for FIESTA (ON AIR)')
    expect(b).toHaveClass('border-state-warning')
  })

  it('has no banner without relations', async () => {
    renderApp('/services/plain', pair())
    await heading('Plain')
    expect(screen.queryByRole('list', { name: 'Backup services' })).not.toBeInTheDocument()
  })

  it('reads relations from the top level of the detail as well', () => {
    const r = relationFixture({ serviceId: 'jeo', name: 'Jackpot' })
    const detail = { service: serviceFixture({ id: 'fiesta', name: 'FIESTA' }), members: [], relations: [r] }
    expect(serviceQuery('fiesta').select?.(detail).service.relations).toEqual([r])
    expect(serviceQuery('fiesta').select?.({ ...detail, relations: undefined }).service.relations).toBeUndefined()
  })
})

describe('Service detail: Backup service issues', () => {
  const heading = (name: string) => screen.findByRole('heading', { level: 1, name })
  const withAlarms = (by: Partial<Rel> = {}) =>
    pair({ health: 'ALARM', alarmCount: 2, ...by }, {}, {
      alarms: [
        alarmFixture({ id: 'a1', name: 'Input TS loss', severity: 'critical' }),
        alarmFixture({ id: 'a2', name: 'Output bitrate low', severity: 'minor' }),
        alarmFixture({ id: 'a3', name: 'Cleared one', state: 'cleared' }),
        alarmFixture({ id: 'a4', name: 'FIESTA own alarm' }),
      ],
      alarmsOfService: { a1: ['jeo'], a2: ['jeo'], a3: ['jeo'], a4: ['fiesta'] },
    })

  it('lists the open alarms of the backup service, loaded by its id, under a heading', async () => {
    const backend = withAlarms()
    renderApp('/services/fiesta', backend)
    await heading('FIESTA')
    const section = await screen.findByRole('region', { name: 'Backup service issues' })
    const list = await within(section).findByRole('list', { name: 'Open issues' })
    expect(within(list).getByText('Input TS loss')).toBeInTheDocument()
    expect(within(list).getByText('Output bitrate low')).toBeInTheDocument()
    expect(within(list).queryByText('Cleared one')).not.toBeInTheDocument()
    expect(within(list).queryByText('FIESTA own alarm')).not.toBeInTheDocument()
    expect(within(section).getByRole('link', { name: 'Jackpot' })).toHaveAttribute('href', '/services/jeo')
    expect(section).toHaveTextContent('FIESTA is not affected while its backup service is on standby.')
    const asked = backend.requests.filter((r) => r.path === '/alarms' && r.query.get('serviceId') === 'jeo' && r.query.get('state') === 'open')
    expect(asked.length).toBeGreaterThan(0)
    // FIESTA's own issues are not mixed into it.
    expect(backend.find('GET', /^\/services\/fiesta\/issues$/)).toHaveLength(1)
  })

  it('stays under the service\'s own issues, which keep their own list', async () => {
    renderApp('/services/fiesta', withAlarms())
    await heading('FIESTA')
    const section = await screen.findByRole('region', { name: 'Backup service issues' })
    const lists = await screen.findAllByRole('list', { name: 'Open issues' })
    expect(lists).toHaveLength(2)
    expect(lists[0]).toHaveTextContent('FIESTA own alarm')
    expect(section.contains(lists[1] as HTMLElement)).toBe(true)
    expect(lists[0]?.compareDocumentPosition(section) ?? 0).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  })

  it('does not say the main is unaffected while the backup is on air', async () => {
    renderApp('/services/fiesta', withAlarms({ active: true }))
    await heading('FIESTA')
    const section = await screen.findByRole('region', { name: 'Backup service issues' })
    expect(section).not.toHaveTextContent('not affected')
    expect(within(section).getByRole('heading', { level: 3 })).toHaveTextContent('(on air)')
  })

  it('opens an alarm of the backup in the drawer', async () => {
    renderApp('/services/fiesta', withAlarms())
    await userEvent.click(await screen.findByRole('button', { name: 'Input TS loss' }))
    expect(await screen.findByRole('dialog', { name: 'Input TS loss' })).toBeInTheDocument()
  })

  it('has no section when the backup has no alarm', async () => {
    renderApp('/services/fiesta', pair({ health: 'WARNING', alarmCount: 0 }))
    await heading('FIESTA')
    await screen.findByRole('heading', { name: 'No open issues' })
    expect(screen.queryByRole('region', { name: 'Backup service issues' })).not.toBeInTheDocument()
  })

  it('has no section on the backup side, even when the backup service has alarms', async () => {
    renderApp('/services/jeo', withAlarms())
    await heading('Jackpot')
    await screen.findByRole('list', { name: 'Open issues' })
    expect(screen.queryByRole('region', { name: 'Backup service issues' })).not.toBeInTheDocument()
  })
})
