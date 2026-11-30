import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import type { ServicePath, SharedPath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { FIESTA, JEO, backedUpBy, backupOf, fiestaBackupNotDrawn, fiestaUnresolvedNoRelation, fiestaWithBackup, jackpotOwnPath, withRelations } from '@/test/backupFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { buildFlow } from './flowModel'
import { buildModel, linkRows, pathAsText, type SharedContext } from './model'

/*
 * A service that is protected by a backup service, a different programme (docs/PROPOSAL_BACKUP_SERVICE.md): the path of
 * FIESTA draws the whole chain of Jackpot (Source and the link into the backup input), dashed while Jackpot is on standby
 * with its health marks kept, live when it is on air; a chain that cannot be drawn is a dashed box; a service without
 * relations is drawn as it always was.
 */

afterEach(() => {
  vi.unstubAllGlobals()
})

const fiestaDetail = (relations: ServiceRelation[]) => withRelations(serviceFixture({ id: FIESTA, name: 'FIESTA', functions: ['transcode'] }), relations)
const jeoDetail = (relations: ServiceRelation[]) => withRelations(serviceFixture({ id: JEO, name: 'Jackpot', functions: ['passthrough'] }), relations)

function fiestaBackend(shared: SharedPath, relations: ServiceRelation[] = [backedUpBy({ active: shared.backups?.[0]?.active === true })]) {
  return createFakeBackend({ ...labFleet(), services: [fiestaDetail(relations)], path: { paths: { [FIESTA]: fiestaUnresolvedNoRelation() }, shared: { [FIESTA]: shared } } })
}

async function openFlow(backend: ReturnType<typeof createFakeBackend>, id = FIESTA) {
  preferPathView('flow')
  const view = renderApp(`/services/${id}?tab=path`, backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return view
}

async function openTable(backend: ReturnType<typeof createFakeBackend>, id = FIESTA) {
  preferPathView('table')
  const view = renderApp(`/services/${id}?tab=path`, backend)
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
  return view
}

const node = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no block ${id}`)
  return el
}
const row = (id: string) => {
  const el = document.querySelector<HTMLElement>(`button[data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no row ${id}`)
  return el
}
const wire = (id: string) => document.querySelector<SVGGElement>(`g[data-edge="${CSS.escape(id)}"]`)
const pill = (id: string) => document.querySelector<HTMLElement>(`button[data-wire="${CSS.escape(id)}"]`)
const toolbarLinks = () => screen.getByRole('button', { name: /^Links \(/ })

describe('the Path tab of a service that has a backup service', () => {
  it('reads the whole-input path, not the stored one, as soon as the detail says it is backed up', async () => {
    const backend = fiestaBackend(fiestaWithBackup())
    await openFlow(backend)
    expect(backend.find('GET', /\/services\/fiesta\/shared-path$/).length).toBeGreaterThan(0)
    expect(backend.find('GET', /\/services\/fiesta\/path$/)).toHaveLength(0)
  })

  it('draws the standby chain dashed, with the ribbon, the owner chip and the Open link, and keeps the health marks', async () => {
    await openFlow(fiestaBackend(fiestaWithBackup({ chainHealth: 'WARNING', linkHealth: 'WARNING' })))
    const source = screen.getByRole('group', { name: 'Source' })
    // The ribbon of the backup service on the card that holds its chain, with a link to that service.
    const ribbon = source.querySelector<HTMLElement>('[data-backup-ribbon="jeo"]')
    expect(ribbon).toHaveTextContent('BACKUP SERVICE · Jackpot')
    expect(ribbon).toHaveAttribute('data-active', 'false')
    expect(within(ribbon as HTMLElement).getByRole('link', { name: 'Open Jackpot' })).toHaveAttribute('href', '/services/jeo')
    // Source is shared with FIESTA itself, so its header says whose chain is in it; the xCoder holds none of it.
    expect(source.querySelector('header [data-backup-owner="jeo"]')).toHaveTextContent('Backup: Jackpot')
    expect(screen.getByRole('group', { name: 'xCoder 01' }).querySelector('[data-backup-ribbon]')).toBeNull()
    // The chain's blocks are dashed standby and named; their health stays in words and in the border.
    const out = node('o-jeo')
    expect(out).toHaveAttribute('data-backup', 'jeo')
    expect(out).toHaveAttribute('data-standby', 'true')
    expect(out).toHaveAttribute('data-health', 'WARNING')
    expect(out).toHaveClass('border-dashed', 'border-state-warning')
    expect(out).toHaveTextContent('STANDBY')
    expect(out).toHaveTextContent('WARNING')
    expect(out).toHaveTextContent('Backup: Jackpot')
    expect(out).toHaveAccessibleName(/backup service Jackpot, standby/)
    // FIESTA's own blocks are untouched.
    expect(node('o-fiesta')).not.toHaveAttribute('data-backup')
    expect(node('o-fiesta')).not.toHaveClass('border-dashed')
    // The link into the backup input is drawn, dashed as standby, with its health word.
    expect(wire('x:o-jeo>x-bak')).toHaveAttribute('data-state', 'standby')
    expect(wire('x:o-jeo>x-bak')?.querySelector('path[stroke-dasharray]')?.getAttribute('style')).toContain('var(--state-warning)')
    expect(pill('x:o-jeo>x-bak')).toHaveAccessibleName(/standby, WARNING$/)
    // The backup is listed under the toolbar, with its own health.
    const list = screen.getByRole('list', { name: 'Backup services in this path' })
    expect(within(list).getByText('backup service, standby')).toBeInTheDocument()
    expect(within(list).getByRole('link', { name: 'Open Jackpot' })).toHaveAttribute('href', '/services/jeo')
    // The path still reads as FIESTA's: one service, the usual version line.
    expect(screen.getByText(/Path version 9/)).toBeInTheDocument()
  })

  it('counts the links that are drawn, the cross-device link of the backup chain included', async () => {
    await openFlow(fiestaBackend(fiestaWithBackup()))
    expect(toolbarLinks()).toHaveTextContent('Links (2)')
    expect(document.querySelectorAll('button[data-wire]')).toHaveLength(2)
    const path = fiestaWithBackup()
    expect(linkRows(path)).toHaveLength(2)
    expect(linkRows(path).find((r) => r.id === 'x:o-jeo>x-bak')).toMatchObject({ role: 'backup', active: false })
  })

  it('draws the chain live and writes ACTIVE on the ribbon while the backup is on air', async () => {
    await openFlow(fiestaBackend(fiestaWithBackup({ active: true })))
    const ribbon = screen.getByRole('group', { name: 'Source' }).querySelector<HTMLElement>('[data-backup-ribbon="jeo"]')
    expect(ribbon).toHaveTextContent('ACTIVE: FIESTA is carrying Jackpot')
    expect(ribbon).toHaveAttribute('data-active', 'true')
    expect(ribbon).not.toHaveTextContent('BACKUP SERVICE')
    const out = node('o-jeo')
    expect(out).not.toHaveAttribute('data-standby')
    expect(out).not.toHaveClass('border-dashed')
    expect(out).not.toHaveTextContent('STANDBY')
    expect(wire('x:o-jeo>x-bak')).toHaveAttribute('data-state', 'ok')
    expect(screen.getByRole('list', { name: 'Backup services in this path' })).toHaveTextContent('backup service, on air')
    // The main input is the one on standby now.
    expect(node('x-main')).toHaveAttribute('data-standby', 'true')
  })

  it('shows the lost backup input on the xCoder as the backup chain\'s own problem', async () => {
    await openFlow(fiestaBackend(fiestaWithBackup({ inputHealth: 'WARNING' })))
    expect(node('x-bak')).toHaveAttribute('data-health', 'WARNING')
    expect(node('x-bak')).toHaveAttribute('data-standby', 'true')
    expect(node('x-bak')).not.toHaveAttribute('data-affected')
  })

  it('names the backup in the text form and the links table', () => {
    const lines = pathAsText(fiestaWithBackup(), ctx()).flatMap((h) => h.lines)
    expect(lines).toContain('BACKUP SERVICE · Jackpot (standby, OK)')
    expect(lines.some((l) => l.startsWith('Output: OUT 233.30.1.4:50000') && l.endsWith('backup service Jackpot, standby'))).toBe(true)
    expect(linkRows(fiestaWithBackup(), ctx()).find((r) => r.id === 'x:o-jeo>x-bak')?.backup).toBe('Jackpot')
    expect(linkRows(fiestaWithBackup(), ctx()).find((r) => r.id === 'x:o-fiesta>x-main')?.backup).toBeUndefined()
  })
})

function ctx(backups = fiestaWithBackup().backups ?? []): SharedContext {
  return { services: new Map(), backups: new Map(backups.map((b) => [b.serviceId, b])), main: 'FIESTA', relations: [backedUpBy()] }
}

describe('the backup chain in the Table view', () => {
  it('draws the ribbon with the Open link, the dashed standby rows with their health, and the owner chips', async () => {
    await openTable(fiestaBackend(fiestaWithBackup({ chainHealth: 'ALARM' })))
    const source = screen.getByRole('group', { name: 'Source' })
    const ribbon = source.querySelector<HTMLElement>('[data-backup-ribbon="jeo"]')
    expect(ribbon).toHaveTextContent('BACKUP SERVICE · Jackpot')
    expect(within(ribbon as HTMLElement).getByRole('link', { name: 'Open Jackpot' })).toHaveAttribute('href', '/services/jeo')
    const out = row('o-jeo')
    expect(out).toHaveAttribute('data-backup', 'jeo')
    expect(out).toHaveAttribute('data-health', 'ALARM')
    expect(out).toHaveTextContent('ALARM')
    expect(out.style.outline).toContain('dashed')
    expect(out).toHaveTextContent('Backup: Jackpot')
    expect(row('o-fiesta')).not.toHaveAttribute('data-backup')
    expect(toolbarLinks()).toHaveTextContent('Links (2)')
  })

  it('reads ACTIVE on the ribbon and draws the rows solid when the backup is on air', async () => {
    await openTable(fiestaBackend(fiestaWithBackup({ active: true })))
    expect(screen.getByRole('group', { name: 'Source' }).querySelector('[data-backup-ribbon="jeo"]')).toHaveTextContent('ACTIVE: FIESTA is carrying Jackpot')
    expect(row('o-jeo').style.outline).not.toContain('dashed')
  })

  it('shows the box when the chain is not drawn', async () => {
    await openTable(fiestaBackend(fiestaBackupNotDrawn()))
    const box = document.querySelector<HTMLElement>('[data-backup-box="jeo"]')
    expect(box).toHaveTextContent('BACKUP SERVICE · Jackpot · from Source OUT 233.30.1.4:50000 · OK')
    expect(within(box as HTMLElement).getByRole('link', { name: 'Open Jackpot' })).toHaveAttribute('href', '/services/jeo')
    expect(within(box as HTMLElement).getByRole('button', { name: 'Why?' })).toBeInTheDocument()
    expect(screen.queryByText(/Unresolved upstream/)).not.toBeInTheDocument()
  })
})

describe('a backup chain that cannot be drawn', () => {
  it('puts a dashed box with Open and Why? on the input, in place of the Unresolved stub', async () => {
    await openFlow(fiestaBackend(fiestaBackupNotDrawn()))
    const card = screen.getByRole('group', { name: 'xCoder 01' })
    const box = card.querySelector<HTMLElement>('[data-backup-box="jeo"]')
    expect(box).toHaveAttribute('role', 'note')
    expect(box).toHaveTextContent('BACKUP SERVICE · Jackpot · from Source OUT 233.30.1.4:50000 · OK')
    expect(box).toHaveTextContent('STANDBY')
    expect(within(box as HTMLElement).getByRole('link', { name: 'Open Jackpot' })).toHaveAttribute('href', '/services/jeo')
    expect(within(box as HTMLElement).getByRole('button', { name: 'Why?' })).toBeInTheDocument()
    expect(within(card).queryByText('Unresolved')).not.toBeInTheDocument()
    expect(within(card).queryByText(/Unresolved upstream/)).not.toBeInTheDocument()
    expect(card.querySelectorAll('[data-stub]')).toHaveLength(1)
    // No chain, no cross-device link of the backup: only FIESTA's own link is counted.
    expect(toolbarLinks()).toHaveTextContent('Links (1)')
  })

  it('says why when the backup was left out of the response (skipped), and still draws the box', async () => {
    await openFlow(fiestaBackend(fiestaBackupNotDrawn({ skipped: true })))
    expect(screen.getByText(/Backup service Jackpot is not drawn here: its path has no lane for this input/)).toBeInTheDocument()
    expect(document.querySelector('[data-backup-box="jeo"]')).not.toBeNull()
  })

  it('keeps the box on an active backup and uses the health the relation says', async () => {
    await openFlow(fiestaBackend(fiestaBackupNotDrawn(), [backedUpBy({ active: true, health: 'WARNING' })]))
    const box = document.querySelector<HTMLElement>('[data-backup-box="jeo"]')
    expect(box).toHaveTextContent('· WARNING')
    expect(box).toHaveTextContent('ON AIR')
  })

  it('draws a box on the input even when the path stores no stub for it', async () => {
    const shared = fiestaBackupNotDrawn()
    shared.unresolved = []
    await openFlow(fiestaBackend(shared))
    // Without a candidate the box names the input the stream goes through.
    expect(document.querySelector('[data-backup-box="jeo"]')).toHaveTextContent('from IN UDP 233.30.1.4:50000')
  })

  it('says how many backup chains the cap left out', async () => {
    await openFlow(fiestaBackend({ ...fiestaWithBackup(), backupsOmitted: 2 }))
    expect(screen.getByText(/2 more backup services are not drawn/)).toBeInTheDocument()
  })

  it('says it in the text form', () => {
    const lines = pathAsText(fiestaBackupNotDrawn(), { services: new Map(), main: 'FIESTA', relations: [backedUpBy()] }).flatMap((h) => h.lines)
    expect(lines).toContain('BACKUP SERVICE · Jackpot · from Source OUT 233.30.1.4:50000 · OK, standby')
    expect(lines.some((l) => l.startsWith('Unresolved upstream'))).toBe(false)
  })
})

describe('an unresolved input with no relation', () => {
  it('keeps the Unresolved stub, says another programme is on the input, and names the candidate\'s output', async () => {
    const backend = createFakeBackend({ ...labFleet(), services: [fiestaDetail([])], path: { paths: { [FIESTA]: fiestaUnresolvedNoRelation() } } })
    await openFlow(backend)
    const stub = screen.getByRole('note')
    expect(stub).toHaveTextContent('Unresolved')
    expect(stub).toHaveTextContent('Unresolved upstream: the stream on this input carries a service that is not part of this one')
    expect(stub).toHaveTextContent('Source OUT 233.30.1.4:50000')
    expect(within(stub).getByRole('button', { name: 'Why is this unresolved?' })).toBeInTheDocument()
    expect(stub).not.toHaveTextContent('BACKUP SERVICE')
    expect(backend.find('GET', /\/shared-path$/)).toHaveLength(0)
  })

  it('says the same in the Table view and in the text form', async () => {
    await openTable(createFakeBackend({ ...labFleet(), services: [fiestaDetail([])], path: { paths: { [FIESTA]: fiestaUnresolvedNoRelation() } } }))
    const stub = within(screen.getByRole('group', { name: 'Service path diagram' })).getByRole('note')
    expect(stub).toHaveTextContent('the stream on this input carries a service that is not part of this one')
    expect(stub).toHaveTextContent('Source OUT 233.30.1.4:50000')
    const lines = pathAsText(fiestaUnresolvedNoRelation()).flatMap((h) => h.lines)
    expect(lines).toContain('Unresolved upstream: the stream on this input carries a service that is not part of this one: Source OUT 233.30.1.4:50000')
  })
})

describe('the path of the backup service itself', () => {
  function jeoBackend(relations: ServiceRelation[]) {
    return createFakeBackend({ ...labFleet(), services: [jeoDetail(relations)], path: { paths: { [JEO]: jackpotOwnPath() } } })
  }

  it('says the receive-only input is the backup input of the main service, on standby', async () => {
    const backend = jeoBackend([backupOf()])
    await openFlow(backend, JEO)
    const card = screen.getByRole('group', { name: 'xCoder 01' })
    expect(card).toHaveTextContent('Receive only')
    expect(card).toHaveTextContent('Used as backup input for FIESTA · standby')
    expect(card).not.toHaveTextContent('Received, not forwarded')
    expect(backend.find('GET', /\/services\/jeo\/path$/).length).toBeGreaterThan(0)
    expect(backend.find('GET', /\/shared-path$/)).toHaveLength(0)
  })

  it('says ON AIR while the backup is taken', async () => {
    await openFlow(jeoBackend([backupOf({ active: true })]), JEO)
    expect(screen.getByRole('group', { name: 'xCoder 01' })).toHaveTextContent('Used as backup input for FIESTA · ON AIR')
  })

  it('says it in the Table view and the text form', async () => {
    await openTable(jeoBackend([backupOf()]), JEO)
    expect(screen.getByRole('group', { name: 'xCoder 01' })).toHaveTextContent('Used as backup input for FIESTA · standby')
    const lines = pathAsText(jackpotOwnPath(), { services: new Map(), relations: [backupOf({ active: true })] }).flatMap((h) => h.lines)
    expect(lines).toContain('Used as backup input for FIESTA · ON AIR')
  })

  it('keeps "Received, not forwarded" when no relation goes through that input', async () => {
    await openFlow(jeoBackend([]), JEO)
    const card = screen.getByRole('group', { name: 'xCoder 01' })
    expect(card).toHaveTextContent('Received, not forwarded')
    expect(card).toHaveTextContent('Receive only')
  })

  it('names every main when the backup serves several, and which of them it is on air for', () => {
    const second = { ...backupOf(), serviceId: 'other', name: 'Other', active: true }
    const lines = pathAsText(jackpotOwnPath(), { services: new Map(), relations: [backupOf(), second] }).flatMap((h) => h.lines)
    expect(lines).toContain('Used as backup input for FIESTA (standby), Other (ON AIR)')
  })
})

describe('a service without relations, and a backup with the same programme name', () => {
  const plain: ServicePath = fiestaUnresolvedNoRelation()
  const without = (shared?: SharedContext) => {
    const model = buildModel(plain, true, { ...(shared && { shared }) })
    return { model, flow: buildFlow(plain, true, { ...(shared && { shared }) }) }
  }

  it('builds the same model with an empty context as without one', () => {
    const none = without()
    const empty = without({ services: new Map() })
    expect(empty.model.hops.map((h) => [h.key, h.height, h.note, h.ribbons, h.backupShared])).toEqual(none.model.hops.map((h) => [h.key, h.height, h.note, h.ribbons, h.backupShared]))
    expect(none.model.hops.every((h) => h.ribbons.length === 0 && !h.backupShared)).toBe(true)
    expect(none.model.hops.flatMap((h) => h.rows).every((r) => r.backups === undefined)).toBe(true)
    expect(none.flow.hops.flatMap((h) => h.nodes).every((n) => n.backups.length === 0)).toBe(true)
    expect(none.model.stubs.every((s) => s.backup === undefined)).toBe(true)
  })

  it('does not look at a relation of the same-name kind: nothing but backed_up_by and backup_of makes a box or a note', () => {
    const model = buildModel(plain, true, { shared: { services: new Map(), relations: [] } })
    expect(model.stubs.map((s) => s.backup)).toEqual([undefined])
  })
})
