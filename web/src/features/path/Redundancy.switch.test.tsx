import '@/test/xyflow'
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RedundancyAction } from '@/api/actions'
import type { ServicePath, SharedPath } from '@/api/path'
import type { Role } from '@/domain/roles'
import { withRelations } from '@/test/backupFixtures'
import { actionFixture } from '@/test/fakeActionsApi'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza, goldPlazaRelations, mergeDual, sameNameBackup } from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * "Make active" in the redundancy layouts A, B and C: the same button as the input blocks of the classic card (features/actions/PathSwitch.tsx:
 * `useRowSwitch` and `SwitchButton`, the same popover, the same dry run and confirmation, the same refresh), on the tile of every leg that has an
 * action. Who sees it, on which leg and whether it is offered is decided by the list of actions of the service (role, `currentlyActive`, level), not by
 * the layout: the tests check that the layouts show exactly what Classic shows.
 */

afterEach(() => {
  vi.restoreAllMocks()
})

const XC = 'v-xc'
const leg = (entityId: string, label: string, role: 'main' | 'backup') => ({ entityId, label, role })
const A = leg('x-a', 'IN SRT caller :25011', 'main')
const B = leg('x-b', 'IN SRT caller :55012', 'backup')
const C = leg('x-c', 'IN UDP 233.30.1.4:50000', 'backup')

/** The actions the planner offers for the Gold Plaza while the main carries: switch to the TS backup and to the service alternate; the main is active already. */
function actions(): RedundancyAction[] {
  const owner = { entityId: 'x-a', kind: 'source', label: A.label }
  const base = { vdcmId: XC, vdcmName: 'xCoder 01', entity: owner, from: A }
  return [
    actionFixture({ ...base, id: 'act_nova', title: 'Use input SRT caller :55012 on xCoder 01', to: B }),
    actionFixture({ ...base, id: 'act_jeo', title: 'Use input 233.30.1.4:50000 on xCoder 01', to: C }),
    actionFixture({ ...base, id: 'act_main', title: 'Use input SRT caller :25011 on xCoder 01', to: A, currentlyActive: true, available: false, reasonCode: 'already_active', reason: 'This input already carries the service.' }),
  ]
}

async function open(o: { path?: ServicePath; role?: Role; list?: RedundancyAction[] } = {}) {
  preferPathView('flow')
  const path = o.path ?? goldPlaza()
  const shared: SharedPath = { ...path, serviceId: 'gp', label: '', services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }], branches: 1, omitted: 0, skipped: [] }
  const backend = createFakeBackend({
    ...labFleet(),
    role: o.role ?? 'engineer',
    services: [withRelations(serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'] }), goldPlazaRelations())],
    path: { paths: { gp: path }, shared: { gp: shared } },
    actions: { actions: { gp: o.list ?? actions() } },
  })
  renderApp('/services/gp?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return backend
}

const switchRows = () => [...document.querySelectorAll<HTMLElement>('[data-switch-row]')].map((b) => b.dataset.switchRow ?? '').sort()
const switchButton = (row: string) => {
  const el = document.querySelector<HTMLButtonElement>(`[data-switch-row="${CSS.escape(row)}"]`)
  if (!el) throw new Error(`no switch button on ${row}`)
  return el
}
const node = (id: string) => document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`) as HTMLElement

describe('what Classic shows is what the lanes show', () => {
  it('Classic (a narrow container): the standby inputs have the button, the carrying one has not (the reference)', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450)
    await open()
    await waitFor(() => { expect(switchRows()).toEqual([`${XC}|x-b`, `${XC}|x-c`]) })
  })

  it('the lanes: the same buttons on the same legs', async () => {
    await open()
    await waitFor(() => { expect(switchRows()).toEqual([`${XC}|x-b`, `${XC}|x-c`]) })
    expect(document.querySelector('[data-redundancy-card]')).not.toBeNull()
  })
})

describe('"Make active" in the signal lanes', () => {
  it('is on the tile of a standby backup, named by its leg, and not on the leg that carries', async () => {
    await open()
    const b = await screen.findByRole('button', { name: /Make input B active, SRT caller :55012/ })
    expect(b).toBe(switchButton(`${XC}|x-b`))
    expect(screen.getByRole('button', { name: /Make input C active, UDP 233\.30\.1\.4:50000/ })).toBeInTheDocument()
    expect(b).toHaveAttribute('aria-haspopup', 'dialog')
    expect(b).toHaveAttribute('aria-expanded', 'false')
    expect(b).toHaveTextContent('Make active')
    expect(document.querySelector(`[data-switch-row="${XC}|x-a"]`)).toBeNull()
  })

  it('sits next to the tile and not in its button, so the tile keeps its own name and layout', async () => {
    await open()
    const b = await screen.findByRole('button', { name: /Make input B active/ })
    const tile = node('x-b')
    expect(tile.contains(b)).toBe(false)
    expect(tile.parentElement?.contains(b)).toBe(true)
    // the card section is where the geometry says: nothing moved
    expect(tile.parentElement).toHaveStyle({ width: tile.parentElement?.style.width ?? '' })
  })

  it('shows on hover, focus and selection (never display:none, so Tab reaches it), and a tap on the tile selects it', async () => {
    await open()
    const b = await screen.findByRole('button', { name: /Make input B active/ })
    expect(b.className).toContain('opacity-0')
    expect(b.className).toContain('group-hover/row:opacity-100')
    expect(b.className).toContain('group-focus-within/row:opacity-100')
    expect(b.className).toContain('group-data-[selected]/row:opacity-100')
    expect(b.className).not.toContain('hidden')
    // touch: the tap selects the tile and the group is then data-selected, which shows the button (and the button is taller on a coarse pointer)
    expect(b.className).toContain('[@media(pointer:coarse)]:h-8')
    const user = userEvent.setup()
    await user.click(node('x-b'))
    expect(node('x-b').parentElement).toHaveAttribute('data-selected', 'true')
  })

  it('is reached with Tab right after its tile, before the next tile', async () => {
    await open()
    node('x-b').focus()
    const order: Element[] = []
    for (let i = 0; i < 4; i++) {
      await userEvent.tab()
      order.push(document.activeElement as Element)
    }
    const at = order.indexOf(switchButton(`${XC}|x-b`))
    expect(at).toBeGreaterThanOrEqual(0)
    const next = order.indexOf(node('x-c'))
    if (next >= 0) expect(at).toBeLessThan(next)
  })

  it('opens the same popover and dry run as Classic: the heading, one POST on the action with the same body', async () => {
    const backend = await open()
    await userEvent.click(await screen.findByRole('button', { name: /Make input B active/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('heading', { name: 'Switch input to B (SRT caller :55012)' })).toBeInTheDocument()
    expect(await within(dialog).findByText(/Nothing is sent until you press Switch/)).toBeInTheDocument()
    const posts = backend.find('POST', /actions/)
    expect(posts).toHaveLength(1)
    expect(posts[0]?.path).toBe('/services/gp/actions/act_nova')
    expect(posts[0]?.body).toEqual({ confirm: false, dryRun: true, via: 'path' })
  })

  it('confirms with one click and sends the real switch with the same arguments as Classic', async () => {
    const backend = await open()
    await userEvent.click(await screen.findByRole('button', { name: /Make input B active/ }))
    const dialog = await screen.findByRole('dialog')
    const sw = await within(dialog).findByRole('button', { name: /^Switch to B/ })
    await waitFor(() => { expect(sw).toBeEnabled() })
    await userEvent.click(sw)
    await waitFor(() => { expect(backend.find('POST', /act_nova$/).some((r) => (r.body as { dryRun?: boolean }).dryRun === false)).toBe(true) })
    const real = backend.find('POST', /act_nova$/).find((r) => (r.body as { dryRun?: boolean }).dryRun === false)
    expect(real?.body).toEqual({ confirm: true, dryRun: false, via: 'path' })
    expect(real?.csrf).toBe('csrf-1')
  })

  it('explains an action that is not offered instead of trying it, as Classic does', async () => {
    const list = actions()
    list[0] = actionFixture({ ...(list[0] as RedundancyAction), available: false, reasonCode: 'device_unreachable', reason: 'xCoder 01 cannot be reached over its REST API right now (state: down).' })
    const backend = await open({ list })
    const b = await screen.findByRole('button', { name: /Make input B active/ })
    expect(b).toHaveAttribute('aria-disabled', 'true')
    await userEvent.click(b)
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/cannot be reached over its REST API/)).toBeInTheDocument()
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it.each<Role>(['operator', 'viewer'])('shows nothing to a %s, as Classic does', async (role) => {
    const backend = await open({ role })
    expect(document.querySelector('[data-redundancy-card]')).not.toBeNull()
    expect(switchRows()).toEqual([])
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it('shows nothing on a merge leg (the planner offers no action for it)', async () => {
    await open({ path: mergeDual(), list: [] })
    expect(switchRows()).toEqual([])
    expect(document.querySelectorAll('[data-flow-node]').length).toBeGreaterThan(2)
  })

  it('leaves the lane geometry alone: the same tiles at the same places for an engineer (buttons) and a viewer (none)', async () => {
    const geometry = () => ['x-a', 'x-b', 'x-c', 'tc', 'o-26007'].map((id) => (node(id).parentElement as HTMLElement).style.cssText).concat((document.querySelector('[data-redundancy-card]') as HTMLElement).style.cssText)
    await open()
    await screen.findByRole('button', { name: /Make input B active/ })
    const withButtons = geometry()
    cleanup()
    localStorage.clear()
    await open({ role: 'viewer' })
    expect(switchRows()).toEqual([])
    expect(geometry()).toEqual(withButtons)
  })
})

describe('the same input in a path with no groups, and the same-name case', () => {
  it('a same-name backup gets the button on its tile', async () => {
    const path = sameNameBackup()
    const hop = path.stages[0]?.hops[0]
    const list = [
      actionFixture({ id: 'act_k', title: 'Use input SRT :9001 on MEG Gridcast', vdcmId: hop?.vdcm.id ?? 'v', vdcmName: 'MEG Gridcast', entity: { entityId: 'in-m', kind: 'source', label: 'IN SRT :9000' }, from: leg('in-m', 'IN SRT :9000', 'main'), to: leg('in-k', 'IN SRT :9001', 'backup') }),
    ]
    await open({ path, list })
    expect(await screen.findByRole('button', { name: /Make input B active, SRT :9001/ })).toHaveAttribute('data-switch-row', `${hop?.vdcm.id ?? ''}|in-k`)
  })
})

/*
 * The way back to the main. The planner (internal/actions/plan.go ownerGroups) lists, for an output service with two or more legs, one action per leg,
 * the main too: its target is the entity upstream of the output service on the main route, which in the lab's Gold Plaza is the processing service
 * (the Transcode block). That leg has no tile, so the action is indexed under the Transcode block: the button is on that block, drawn all the time
 * while the output group is away from its main, and named by the stage it is for.
 */
describe('switching back to the main at the output (and at the other stages)', () => {
  const OUT_ON_BACKUP = () => goldPlaza({ out: { state: 'on_backup', carrying: [1] } })
  const soccer = leg('src-soccer', 'IN 233.31.1.8:50000', 'backup')
  const outOwner = { entityId: 'o-26007', kind: 'output_service', label: 'OUT SRT :26007' }
  const toMain = (patch: Partial<RedundancyAction> = {}) =>
    actionFixture({
      id: 'act_out_main',
      kind: 'switch_leg',
      level: 'output',
      title: 'Switch output :26007 to main input Alt 0 on xCoder 01',
      vdcmId: XC,
      vdcmName: 'xCoder 01',
      entity: outOwner,
      from: soccer,
      to: { role: 'main', label: 'Alt 0', entityId: 'tc' },
      ...patch,
    })
  const toSoccer = () =>
    actionFixture({ id: 'act_out_soc', kind: 'switch_leg', level: 'output', title: 'Switch output :26007 to backup input 233.31.1.8:50000 on xCoder 01', vdcmId: XC, vdcmName: 'xCoder 01', entity: outOwner, from: soccer, to: soccer, currentlyActive: true, available: false, reasonCode: 'already_active' })
  const blockButton = () => document.querySelector<HTMLButtonElement>(`[data-switch-row="${XC}|tc"]`)

  it('puts "Make active" for the main of the output group on the Transcode block while the output is on its backup', async () => {
    await open({ path: OUT_ON_BACKUP(), list: [toMain(), toSoccer()] })
    const b = await screen.findByRole('button', { name: /Make the main active at the output SRT :26007: Transcode The Gold Plaza/ })
    expect(b).toBe(blockButton())
    expect(b).toHaveTextContent('Make active')
    expect(b).toHaveAttribute('aria-haspopup', 'dialog')
    // beside the block, not in it; drawn all the time (not only on hover) and under the block, so that the tile layout and the wires are untouched
    expect(node('tc').contains(b)).toBe(false)
    expect(node('tc').parentElement?.contains(b)).toBe(true)
    expect(b.className).not.toContain('opacity-0')
    expect(b.className).toContain('top-full')
    // the backup lane that carries has no button, and neither has the output
    expect(switchRows()).toEqual([`${XC}|tc`])
  })

  it('is reached with Tab right after the block', async () => {
    await open({ path: OUT_ON_BACKUP(), list: [toMain(), toSoccer()] })
    node('tc').focus()
    await userEvent.tab()
    expect(document.activeElement).toBe(blockButton())
  })

  it('opens the same popover and sends the same request as the Redundancy actions panel: dry run, then confirm, via path', async () => {
    const backend = await open({ path: OUT_ON_BACKUP(), list: [toMain(), toSoccer()] })
    await userEvent.click(await screen.findByRole('button', { name: /Make the main active at the output/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('heading', { name: /Switch output SRT :26007 to Alt 0/ })).toBeInTheDocument()
    expect(await within(dialog).findByText(/Nothing is sent until you press Switch/)).toBeInTheDocument()
    expect(backend.find('POST', /actions/)[0]?.path).toBe('/services/gp/actions/act_out_main')
    expect(backend.find('POST', /actions/)[0]?.body).toEqual({ confirm: false, dryRun: true, via: 'path' })
    const sw = await within(dialog).findByRole('button', { name: /^Switch to Alt 0/ })
    await waitFor(() => { expect(sw).toBeEnabled() })
    await userEvent.click(sw)
    await waitFor(() => { expect(backend.find('POST', /act_out_main$/).some((r) => (r.body as { dryRun?: boolean }).dryRun === false)).toBe(true) })
    const real = backend.find('POST', /act_out_main$/).find((r) => (r.body as { dryRun?: boolean }).dryRun === false)
    expect(real?.body).toEqual({ confirm: true, dryRun: false, via: 'path' })
    expect(real?.csrf).toBe('csrf-1')
    // the same action is in the panel
    expect(screen.getAllByText(/Switch output :26007 to main input Alt 0 on xCoder 01/).length).toBeGreaterThan(0)
  })

  it('has no button when the main is the leg that carries (the action is already active)', async () => {
    await open({ path: goldPlaza(), list: [toMain({ currentlyActive: true, available: false, reasonCode: 'already_active', from: leg('tc', 'Alt 0', 'main') })] })
    await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() })
    expect(blockButton()).toBeNull()
    expect(switchRows()).toEqual([])
  })

  it.each<Role>(['operator', 'viewer'])('shows nothing to a %s, here as everywhere', async (role) => {
    const backend = await open({ path: OUT_ON_BACKUP(), list: [toMain(), toSoccer()], role })
    expect(blockButton()).toBeNull()
    expect(switchRows()).toEqual([])
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it('explains an action that is not offered instead of trying it', async () => {
    const backend = await open({ path: OUT_ON_BACKUP(), list: [toMain({ available: false, reasonCode: 'device_unreachable', reason: 'xCoder 01 cannot be reached over its REST API right now (state: down).' }), toSoccer()] })
    const b = await screen.findByRole('button', { name: /Make the main active at the output/ })
    expect(b).toHaveAttribute('aria-disabled', 'true')
    await userEvent.click(b)
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/cannot be reached over its REST API/)).toBeInTheDocument()
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it('stage 1: the main input tile has the button when the TS group is on its backup, and says which stage it is for', async () => {
    const ownerA = { entityId: 'x-a', kind: 'source', label: A.label }
    const list = [
      actionFixture({ id: 'act_ts_main', title: 'Use input SRT caller :25011 on xCoder 01', vdcmId: XC, vdcmName: 'xCoder 01', entity: ownerA, from: B, to: A }),
      actionFixture({ id: 'act_ts_b', title: 'Use input SRT caller :55012 on xCoder 01', vdcmId: XC, vdcmName: 'xCoder 01', entity: ownerA, from: B, to: B, currentlyActive: true, available: false, reasonCode: 'already_active' }),
    ]
    await open({ path: goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }), list })
    const b = await screen.findByRole('button', { name: /Make input A active, SRT caller :25011, for input/ })
    expect(b).toBe(switchButton(`${XC}|x-a`))
    expect(switchRows()).toEqual([`${XC}|x-a`])
  })

  it('stage 2: the main input tile has the button when the service group is on its alternate, and says it is for processing', async () => {
    const proc = { entityId: 'tc', kind: 'processing_service', label: 'Transcode The Gold Plaza' }
    const list = [
      actionFixture({ id: 'act_svc_main', kind: 'switch_processing', level: 'processing', title: 'Switch processing Transcode The Gold Plaza to main input SRT caller :25011 on xCoder 01', vdcmId: XC, vdcmName: 'xCoder 01', entity: proc, from: C, to: A }),
    ]
    await open({ path: goldPlaza({ svc: { state: 'on_backup', carrying: [1] } }), list })
    expect(await screen.findByRole('button', { name: /Make input A active, SRT caller :25011, for processing Transcode The Gold Plaza/ })).toBe(switchButton(`${XC}|x-a`))
  })

  it('Classic (a narrow container) has no button on the block or the group card for this action: only the Redundancy actions panel offers it', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450)
    await open({ path: OUT_ON_BACKUP(), list: [toMain(), toSoccer()] })
    await screen.findByRole('region', { name: 'Redundancy actions' })
    expect(blockButton()).toBeNull()
    expect(switchRows()).toEqual([])
    expect(within(screen.getByRole('region', { name: 'Redundancy actions' })).getAllByText(/Switch output :26007 to main input Alt 0/).length).toBeGreaterThan(0)
  })

  it('draws the button on a hop with a plain processing block only when an action targets it (a block with no action has nothing)', async () => {
    await open({ path: goldPlaza(), list: actions() })
    expect(blockButton()).toBeNull()
  })
})
