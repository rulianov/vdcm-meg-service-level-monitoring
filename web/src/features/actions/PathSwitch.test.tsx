import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RedundancyAction } from '@/api/actions'
import type { Role } from '@/domain/roles'
import { actionFixture, type FakeActionsOptions } from '@/test/fakeActionsApi'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { preferPathView } from '@/test/pathView'

/*
 * "Make active" on the path diagram. The golden `pair` path has, on the device v-x (CX vDCM-xCoder-03), input A
 * (main, standby, ALARM) and input B (alternate, carrying), which is the case the lab has: the standby leg is the one
 * to switch to.
 */

beforeEach(() => {
  preferPathView('table')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

const B = { role: 'alternate' as const, label: 'IN 233.31.2.11:50000', entityId: 'x-srcB' }
const A = { role: 'main' as const, label: 'IN 233.31.1.11:50000', entityId: 'x-srcA' }
const owner = { entityId: 'x-srcA', kind: 'source', label: 'IN 233.31.1.11:50000' }

function toA(patch: Partial<RedundancyAction> = {}): RedundancyAction {
  return actionFixture({
    id: 'act_a',
    title: 'Use input 233.31.1.11:50000 on CX vDCM-xCoder-03',
    vdcmId: 'v-x',
    vdcmName: 'CX vDCM-xCoder-03',
    entity: owner,
    from: B,
    to: A,
    ...patch,
  })
}

function toB(patch: Partial<RedundancyAction> = {}): RedundancyAction {
  return actionFixture({
    id: 'act_b',
    title: 'Use input 233.31.2.11:50000 on CX vDCM-xCoder-03',
    vdcmId: 'v-x',
    vdcmName: 'CX vDCM-xCoder-03',
    entity: owner,
    from: B,
    to: B,
    currentlyActive: true,
    available: false,
    reasonCode: 'already_active',
    reason: 'This input already carries the service.',
    ...patch,
  })
}

/** The path with input A healthy, so that the unhealthy-target caution does not appear unless a test wants it. */
function healthyPath() {
  const path = goldenPath('pair', 's1')
  for (const st of path.stages) for (const h of st.hops) for (const n of h.inputs) n.health = 'OK'
  return path
}

function backendWith(actions: FakeActionsOptions, role: Role = 'engineer', path = healthyPath()) {
  return createFakeBackend({ ...labFleet(), role, path: { paths: { s1: path } }, actions })
}

async function openPath(actions: FakeActionsOptions, role: Role = 'engineer', path = healthyPath()) {
  const backend = backendWith(actions, role, path)
  renderApp('/services/s1?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-row-id="x-srcA"]')).not.toBeNull() }, { timeout: 5000 })
  return backend
}

const switchButtons = () => [...document.querySelectorAll<HTMLButtonElement>('[data-switch-row]')]
const makeActive = () => screen.findByRole('button', { name: /Make input A active/ })

/** Opens the popover of input A and waits for the device check. */
async function openPopover(actions: FakeActionsOptions) {
  const backend = await openPath(actions)
  await userEvent.click(await makeActive())
  const dialog = await screen.findByRole('dialog')
  return { backend, dialog }
}

const lab = (patch: Partial<FakeActionsOptions> = {}): FakeActionsOptions => ({ actions: { s1: [toA(), toB()] }, ...patch })

describe('the switch on the path diagram: who sees it and where', () => {
  it('puts "Make active" on the standby input only, for an engineer', async () => {
    await openPath(lab())
    const button = await makeActive()
    expect(switchButtons()).toHaveLength(1)
    expect(button).toHaveAttribute('data-switch-row', 'v-x|x-srcA')
    expect(button).toHaveAttribute('aria-haspopup', 'dialog')
    expect(button).toHaveAttribute('aria-expanded', 'false')
    expect(button).toHaveAccessibleName('Make input A active, 233.31.1.11:50000')
    // It sits next to the row, not inside it (a button in a button is not valid), and the row keeps its own name.
    const row = document.querySelector<HTMLElement>('[data-row-id="x-srcA"]')
    expect(row?.contains(button)).toBe(false)
    expect(row?.parentElement?.contains(button)).toBe(true)
    // Not drawn until the row is pointed at, focused or selected; never display:none, so Tab reaches it.
    expect(button.className).toContain('opacity-0')
    expect(button.className).toContain('group-focus-within/row:opacity-100')
    expect(button.className).toContain('group-data-[selected]/row:opacity-100')
    expect(button.className).not.toContain('hidden')
  })

  it('is reached by Tab without a pointer, right after its row', async () => {
    await openPath(lab())
    const row = document.querySelector<HTMLElement>('[data-row-id="x-srcA"]')
    row?.focus()
    await userEvent.tab()
    expect(await makeActive()).toHaveFocus()
  })

  it('shows nothing to an operator, and nothing to a viewer, who also asks for no list', async () => {
    const op = await openPath(lab(), 'operator')
    await screen.findByRole('region', { name: 'Redundancy actions' })
    expect(switchButtons()).toHaveLength(0)
    expect(op.find('POST', /actions/)).toHaveLength(0)
  })

  it('shows nothing to a viewer and sends no request for the actions', async () => {
    const backend = backendWith(lab(), 'viewer')
    renderApp('/services/s1?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-row-id="x-srcA"]')).not.toBeNull() }, { timeout: 5000 })
    expect(switchButtons()).toHaveLength(0)
    expect(backend.find('GET', /\/actions$/)).toHaveLength(0)
  })

  it('does not draw a button for the whole-device hand-over, which has no input row', async () => {
    const device = actionFixture({ id: 'act_dev', title: 'Switch output to backup (MUX 02)', level: 'device', vdcmId: 'v-x', available: false, reasonCode: 'not_supported', reason: 'not offered', to: { role: 'backup', label: 'MUX 02', entityId: 'v-x' } })
    await openPath({ actions: { s1: [device] } })
    await screen.findByRole('region', { name: 'Redundancy actions' })
    expect(switchButtons()).toHaveLength(0)
  })

  it('also offers the button in the selection panel, at any zoom', async () => {
    await openPath(lab())
    await userEvent.click(document.querySelector<HTMLElement>('[data-row-id="x-srcA"]') as HTMLElement)
    const aside = await screen.findByRole('complementary', { name: 'Selected block' })
    await userEvent.click(within(aside).getByRole('button', { name: /Make input A active/ }))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
  })
})

describe('the popover', () => {
  it('rehearses once when it opens, says what changes and does not focus the confirm button', async () => {
    const { backend, dialog } = await openPopover(lab())
    expect(within(dialog).getByRole('heading', { name: 'Switch input to A (233.31.1.11:50000)' })).toBeInTheDocument()
    expect(within(dialog).getByText('CX vDCM-xCoder-03')).toBeInTheDocument()
    expect(within(dialog).getByText('B (233.31.2.11:50000)')).toBeInTheDocument()
    expect(within(dialog).getByText('A (233.31.1.11:50000)')).toBeInTheDocument()
    expect(await within(dialog).findByText(/Nothing is sent until you press Switch/)).toBeInTheDocument()

    const posts = backend.find('POST', /actions/)
    expect(posts).toHaveLength(1)
    expect(posts[0]?.path).toBe('/services/s1/actions/act_a')
    expect(posts[0]?.body).toEqual({ confirm: false, dryRun: true, via: 'path' }) // no reason is asked or sent
    const sw = within(dialog).getByRole('button', { name: 'Switch to A (233.31.1.11:50000)' })
    expect(sw).toBeEnabled()
    expect(sw).not.toHaveFocus()
    expect(dialog).toHaveFocus()
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
  })

  it('keeps Switch disabled until the device has been read', async () => {
    const backend = await openPath(lab())
    const real = backend.fetch.getMockImplementation()
    let release: () => void = () => undefined
    const gate = new Promise<void>((r) => { release = r })
    backend.fetch.mockImplementation((input, init) => (init?.method === 'POST' ? gate.then(() => real?.(input, init) as Promise<Response>) : (real?.(input, init) as Promise<Response>)))
    await userEvent.click(await makeActive())
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Checking the device…')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: /^Switch to A/ })).toBeDisabled()
    release()
    await waitFor(() => { expect(within(dialog).getByRole('button', { name: /^Switch to A/ })).toBeEnabled() })
  })

  it('warns when the target leg is not healthy', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'engineer', path: { paths: { s1: goldenPath('pair', 's1') } }, actions: lab() })
    renderApp('/services/s1?tab=path', backend)
    await userEvent.click(await screen.findByRole('button', { name: /Make input A active/ }, { timeout: 5000 }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('233.31.1.11:50000 reports ALARM: switching to it may take the service off air.')).toBeInTheDocument()
  })

  it('shows the cautions of the action', async () => {
    const { dialog } = await openPopover({ actions: { s1: [toA({ warnings: ['The TS backup mode is Revertive: the device may switch back by itself.'] }), toB()] } })
    expect(within(dialog).getByText(/TS backup mode is Revertive/)).toBeInTheDocument()
  })

  it('closes with Escape or Cancel and gives the focus back to the button, sending nothing more', async () => {
    const { backend, dialog } = await openPopover(lab())
    await within(dialog).findByText(/Nothing is sent/)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(await makeActive()).toHaveFocus()
    expect(backend.find('POST', /actions/).filter((r) => (r.body as { dryRun?: boolean }).dryRun !== true)).toHaveLength(0)

    await userEvent.click(await makeActive())
    await userEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('explains an unavailable switch instead of trying it', async () => {
    const backend = await openPath({ actions: { s1: [toA({ available: false, reasonCode: 'device_unreachable', reason: 'CX vDCM-xCoder-03 cannot be reached over its REST API right now (state: down).' }), toB()] } })
    const button = await makeActive()
    expect(button).toHaveAttribute('aria-disabled', 'true')
    await userEvent.click(button)
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/cannot be reached over its REST API/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Switch to/ })).not.toBeInTheDocument()
    expect(backend.find('POST', /actions/)).toHaveLength(0)
  })

  it('says so when the device already shows the target, and offers no switch', async () => {
    const { dialog } = await openPopover({ ...lab(), deviceHasTarget: ['act_a'] })
    expect(await within(dialog).findByText(/is already active on the device/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Switch to/ })).not.toBeInTheDocument()
  })

  it('says so when the diagram was out of date', async () => {
    const backend = await openPath(lab())
    const real = backend.fetch.getMockImplementation()
    // The diagram thinks the carrying leg is B; the device reports some other input.
    backend.fetch.mockImplementation(async (input, init) => {
      const res = (await real?.(input, init)) as Response
      if (init?.method !== 'POST') return res
      const out = (await res.json()) as { before: { active: unknown } }
      out.before.active = { role: 'backup', label: 'IN 233.31.9.9:50000' }
      return Response.json(out)
    })
    await userEvent.click(await makeActive())
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(/The diagram was out of date: the device shows 233\.31\.9\.9:50000 active/)).toBeInTheDocument()
  })

  it('shows a refused check in words and lets the engineer check again', async () => {
    const { dialog } = await openPopover({ ...lab(), dryFails: ['act_a'] })
    expect(await within(dialog).findByText(/no longer lists the leg/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /^Switch to/ })).not.toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Check again' })).toBeInTheDocument()
  })

  it('shows a 404 of the check as "no longer offered"', async () => {
    const backend = await openPath(lab())
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      init?.method === 'POST'
        ? Promise.resolve(new Response(JSON.stringify({ title: '404', status: 404, detail: 'no such action on the current path of the service' }), { status: 404, headers: { 'Content-Type': 'application/problem+json' } }))
        : (real?.(input, init) as Promise<Response>),
    )
    await userEvent.click(await makeActive())
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(/no longer offered for the service/)
  })

  it('lets the engineer pick when one input feeds several things', async () => {
    const out = toA({
      id: 'act_out',
      kind: 'switch_leg',
      level: 'output',
      entity: { entityId: 'e-os', kind: 'output_service', label: 'OUT 235.10.1.1:50000' },
    })
    const proc = toA({
      id: 'act_proc',
      kind: 'switch_processing',
      level: 'processing',
      entity: { entityId: 'x-proc', kind: 'processing_service', label: 'Transcode HD' },
    })
    const backend = await openPath({ actions: { s1: [out, proc, toB()] } })
    await userEvent.click(await makeActive())
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByRole('heading', { name: 'Make A (233.31.1.11:50000) active for' })).toBeInTheDocument()
    expect(backend.find('POST', /actions/)).toHaveLength(0) // nothing is read until one is picked
    await userEvent.click(within(dialog).getByRole('button', { name: /processing Transcode HD/ }))
    expect(await within(dialog).findByRole('heading', { name: 'Switch processing Transcode HD to A (233.31.1.11:50000)' })).toBeInTheDocument()
    await waitFor(() => { expect(backend.find('POST', /act_proc/)).toHaveLength(1) })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Back' }))
    expect(within(dialog).getByRole('heading', { name: 'Make A (233.31.1.11:50000) active for' })).toBeInTheDocument()
  })
})

describe('confirming', () => {
  async function confirmWith(actions: FakeActionsOptions) {
    const ctx = await openPopover(actions)
    const sw = await within(ctx.dialog).findByRole('button', { name: /^Switch to A/ })
    await waitFor(() => { expect(sw).toBeEnabled() })
    return { ...ctx, sw }
  }

  it('switches with one click, says "updating" and then "done" when the diagram follows, and can switch back', async () => {
    const list = [toA(), toB()]
    const options: FakeActionsOptions = {
      actions: { s1: list },
      // The device has switched and the inventory has been read again: the list now shows A carrying.
      onRun: (a) => {
        if (a.id !== 'act_a') return
        list[0] = toA({ currentlyActive: true, available: false, reasonCode: 'already_active', from: A })
        list[1] = toB({ currentlyActive: false, available: true, reasonCode: undefined, reason: undefined, from: A })
      },
    }
    const { backend, dialog, sw } = await confirmWith(options)
    const listReads = backend.find('GET', /^\/services\/s1\/actions$/).length
    await userEvent.click(sw)

    const posts = backend.find('POST', /act_a$/).filter((r) => (r.body as { dryRun?: boolean }).dryRun === false)
    await waitFor(() => { expect(posts.length + backend.find('POST', /act_a$/).length).toBeGreaterThan(1) })
    const real = backend.find('POST', /act_a$/).find((r) => (r.body as { dryRun?: boolean }).dryRun === false)
    expect(real?.body).toEqual({ confirm: true, dryRun: false, via: 'path' })
    expect(real?.csrf).toBe('csrf-1')

    // The lists are read again, and the popover says it is done with an undo.
    await waitFor(() => { expect(backend.find('GET', /^\/services\/s1\/actions$/).length).toBeGreaterThan(listReads) })
    expect(await within(dialog).findByText('A (233.31.1.11:50000) is now active.')).toBeInTheDocument()
    expect(screen.getAllByRole('status').some((s) => /now active/.test(s.textContent))).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Switch back to B (233.31.2.11:50000)' }))
    await waitFor(() => { expect(backend.find('POST', /act_b$/).some((r) => (r.body as { dryRun?: boolean }).dryRun === false)).toBe(true) })
  })

  it('moves the focus to the row that is active now when its button has gone', async () => {
    const list = [toA(), toB()]
    const { dialog, sw } = await confirmWith({
      actions: { s1: list },
      onRun: () => {
        list[0] = toA({ currentlyActive: true, available: false, reasonCode: 'already_active', from: A })
        list[1] = toB({ currentlyActive: false, available: true, from: A })
      },
    })
    await userEvent.click(sw)
    await within(dialog).findByText('A (233.31.1.11:50000) is now active.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(document.querySelector('[data-row-id="x-srcA"]')).toHaveFocus() })
  }, 20000)

  it('shows "Switching…" on the row and in the status line while the request runs, and cannot be walked away from', async () => {
    const { backend, dialog, sw } = await confirmWith(lab())
    const real = backend.fetch.getMockImplementation()
    let release: () => void = () => undefined
    const gate = new Promise<void>((r) => { release = r })
    backend.fetch.mockImplementation((input, init) => (init?.method === 'POST' ? gate.then(() => real?.(input, init) as Promise<Response>) : (real?.(input, init) as Promise<Response>)))
    await userEvent.click(sw)
    expect(await within(dialog).findByText(/Switching… the device is read again/)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Close' })).toBeDisabled()
    await userEvent.keyboard('{Escape}')
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getAllByRole('status').some((s) => /Switching input to A \(233\.31\.1\.11:50000\)/.test(s.textContent))).toBe(true)
    release()
    await waitFor(() => { expect(within(dialog).getByRole('button', { name: 'Close' })).toBeEnabled() })
  })

  it('keeps "Updating…" on the row, not a guessed new marker, while the diagram has not followed', async () => {
    const { dialog, sw } = await confirmWith(lab())
    await userEvent.click(sw)
    expect(await within(dialog).findByText(/Confirmed on the device: input to A/)).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    const chip = screen.getByRole('button', { name: /Updating… input A/ })
    expect(chip).toHaveTextContent('Updating…')
    // The marker is still the one of the last inventory.
    const rowB = document.querySelector('[data-row-id="x-srcB"]')
    expect(rowB).toHaveTextContent('● active')
  })

  it.each([
    ['failed', /validation_issue/, 'Switch failed'],
    ['unverified', /did not show IN 233\.31\.1\.11:50000 as active/, 'Not confirmed'],
  ] as const)('shows a %s switch in words and keeps a chip on the row', async (status, message, chip) => {
    const { dialog, sw } = await confirmWith({ actions: { s1: [toA(), toB()] }, statuses: { act_a: status } })
    await userEvent.click(sw)
    await waitFor(() => { expect(within(dialog).getByText(chip === 'Switch failed' ? /Switch failed/ : /Not confirmed/)).toBeInTheDocument() })
    if (status === 'failed') expect(within(dialog).getByText(message)).toBeInTheDocument()
    else expect(within(dialog).getByText(message)).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: 'Switch back to B (233.31.2.11:50000)' })).not.toBeInTheDocument()
    if (status === 'unverified') {
      await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
      expect(await screen.findByRole('button', { name: /Not confirmed input A/ })).toBeInTheDocument()
    }
  })

  it('shows a refusal of the confirm as "nothing was switched" and offers to try again', async () => {
    const { backend, dialog, sw } = await confirmWith(lab())
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      init?.method === 'POST' && (init.body as string).includes('"dryRun":false')
        ? Promise.resolve(new Response(JSON.stringify({ title: '409', status: 409, detail: 'another redundancy action of this service or device is already running' }), { status: 409, headers: { 'Content-Type': 'application/problem+json' } }))
        : (real?.(input, init) as Promise<Response>),
    )
    await userEvent.click(sw)
    const alert = await within(dialog).findByRole('alert')
    expect(alert).toHaveTextContent(/Switch failed/)
    expect(alert).toHaveTextContent(/Nothing was switched: another redundancy action of this service or device is already running/)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Try again' }))
    expect(await within(dialog).findByRole('button', { name: /^Switch to A/ })).toBeInTheDocument()
  })

  it('does not claim "nothing was switched" when the answer was lost', async () => {
    const { backend, dialog, sw } = await confirmWith(lab())
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) =>
      init?.method === 'POST' && (init.body as string).includes('"dryRun":false')
        ? Promise.reject(new TypeError('network'))
        : (real?.(input, init) as Promise<Response>),
    )
    await userEvent.click(sw)
    expect(await within(dialog).findByText(/may or may not have happened/)).toBeInTheDocument()
    expect(within(dialog).queryByText(/Nothing was switched/)).not.toBeInTheDocument()
  })

  it('runs an action on the member service that owns it (a merged service)', async () => {
    const mine = toA({ serviceId: 's2' })
    const { backend, dialog, sw } = await confirmWith({ actions: { s1: [mine, toB({ serviceId: 's2' })], s2: [mine, toB({ serviceId: 's2' })] } })
    await userEvent.click(sw)
    await waitFor(() => { expect(backend.find('POST', /^\/services\/s2\/actions\/act_a$/).length).toBeGreaterThan(1) })
    expect(backend.find('POST', /^\/services\/s1\/actions\//)).toHaveLength(0)
    expect(within(dialog).getByRole('heading', { name: /Switch input to A/ })).toBeInTheDocument()
  })
})
