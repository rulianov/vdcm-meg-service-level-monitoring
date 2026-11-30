import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ServicePath, SharedPath } from '@/api/path'
import { withRelations } from '@/test/backupFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza, goldPlazaRelations } from '@/test/groupFixtures'
import { failure, ok, ownerBitrates, ownerStructure } from '@/test/pidFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * Where the PID list icon is (docs/DESIGN_PID_LIST.md section 5.2): the tiles of the Path lanes view, the Selected block panel (which
 * also serves the classic Flow and the Table view) and a PIDs column in the Members table. The same backend as the other tests of
 * these pages, with the PID routes added in front of it.
 */

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

/** The fake monitor API with the PID routes answered in front of it; `calls` records what the PID routes were asked. */
function withPids(base: ReturnType<typeof createFakeBackend>, answers: { structure?: () => Response; bitrates?: () => Response } = {}) {
  const calls: string[] = []
  return {
    calls,
    fetch: vi.fn<typeof fetch>((input, init) => {
      const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://monitor.test')
      const path = url.pathname.replace(/^\/api\/v1/, '')
      if (path.startsWith('/entities/')) {
        calls.push(`${path}${url.search}`)
        return Promise.resolve(path.endsWith('/bitrates') ? (answers.bitrates ?? (() => ok(ownerBitrates())))() : (answers.structure ?? (() => ok(ownerStructure())))())
      }
      return base.fetch(input, init)
    }),
  }
}

const pathBackend = (path: ServicePath = goldPlaza(), answers?: Parameters<typeof withPids>[1]) => {
  const shared: SharedPath = {
    ...path,
    serviceId: 'gp',
    label: '',
    services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }],
    branches: 1,
    omitted: 0,
    skipped: [],
  }
  return withPids(
    createFakeBackend({
      ...labFleet(),
      services: [withRelations(serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'] }), goldPlazaRelations())],
      path: { paths: { gp: path }, shared: { gp: shared } },
    }),
    answers,
  )
}

async function openLanes(path?: ServicePath, answers?: Parameters<typeof withPids>[1]) {
  preferPathView('flow')
  const backend = pathBackend(path, answers)
  renderApp('/services/gp?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return backend
}

const tile = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no tile ${id}`)
  return el
}
/** The icons beside a tile: they are in the tile's wrapper, next to its button and not inside it. */
const icons = (id: string) => [...(tile(id).parentElement as HTMLElement).querySelectorAll<HTMLElement>('[data-pid-button]')]

describe('the tiles of the Path lanes view', () => {
  it('puts the icon on input and output tiles, outside the tile button, and none on a processing block', async () => {
    await openLanes()
    for (const [id, name] of [
      ['x-a', 'PID list of input IN SRT caller :25011'],
      ['x-b', 'PID list of input IN SRT caller :55012'],
      ['x-c', 'PID list of input IN UDP 233.30.1.4:50000'],
      ['o-26007', 'PID list of output OUT SRT :26007'],
    ] as const) {
      const [icon] = icons(id)
      expect(icon).toHaveAccessibleName(name)
      expect(tile(id)).not.toContainElement(icon as HTMLElement)
    }
    expect(icons('tc')).toHaveLength(0)
  })

  it('does not select the tile when the icon is used, opens the window, and brings the focus back', async () => {
    const backend = await openLanes()
    const [icon] = icons('x-a')
    expect(tile('x-a')).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(icon as HTMLElement)
    expect(await screen.findByRole('dialog', { name: 'PIDs of this input' })).toBeInTheDocument()
    await screen.findByRole('table')
    expect(tile('x-a')).toHaveAttribute('aria-pressed', 'false')
    expect(backend.calls.sort()).toEqual(['/entities/x-a/pids/bitrates', '/entities/x-a/pids?serviceId=gp'])
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(icon).toHaveFocus() })
  })

  it('is next to its tile in the tab order', async () => {
    await openLanes()
    const [icon] = icons('x-a')
    tile('x-a').focus()
    await userEvent.tab()
    expect(icon).toHaveFocus()
  })

  it('has none on a loop-through output', async () => {
    const path = goldPlaza()
    for (const hop of path.stages.flatMap((st) => st.hops)) for (const o of hop.outputs) if (o.entity.entityId === 'o-26007') o.entity.kind = 'output_ltts'
    await openLanes(path)
    expect(icons('o-26007')).toHaveLength(0)
    expect(icons('x-a')).toHaveLength(1)
  })
})

describe('the Selected block panel', () => {
  it('has a PID list button for an input, with the summary of the last read once there is one', async () => {
    await openLanes()
    await userEvent.click(tile('x-a'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    const button = within(panel).getByRole('button', { name: 'PID list of input IN SRT caller :25011' })
    expect(button).toHaveTextContent('PID list')
    expect(within(panel).queryByText('PIDs')).not.toBeInTheDocument()
    await userEvent.click(button)
    await screen.findByRole('table')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(within(panel).getByText('PIDs')).toBeInTheDocument()
    expect(panel).toHaveTextContent('1 programme (SID 1), 4 PIDs, none scrambled')
    expect(panel).toHaveTextContent(/from the last read, \d\d:\d\d/)
  })

  it('has the button for an output and none for a processing block', async () => {
    await openLanes()
    await userEvent.click(tile('o-26007'))
    expect(within(await screen.findByRole('complementary', { name: 'Selected block' })).getByRole('button', { name: 'PID list of output OUT SRT :26007' })).toBeInTheDocument()
    await userEvent.click(tile('tc'))
    await waitFor(() => { expect(within(screen.getByRole('complementary', { name: 'Selected block' })).getByRole('heading', { level: 3 })).toHaveTextContent('Transcode') })
    expect(within(screen.getByRole('complementary', { name: 'Selected block' })).queryByRole('button', { name: /PID list/ })).not.toBeInTheDocument()
  })

  it('is the way to the list from the classic Flow view too: the panel is the same', async () => {
    preferPathView('flow')
    const backend = pathBackend(goldPlaza(), { structure: () => failure(404, 'not_supported', 'no list') })
    renderApp('/services/gp?tab=path', backend)
    await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
    await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
    await userEvent.click(tile('x-a'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    await userEvent.click(within(panel).getByRole('button', { name: 'PID list of input IN SRT caller :25011' }))
    await screen.findByText('No PID list for this input')
    await userEvent.keyboard('{Escape}')
    // the memory is by entity: the panel button and the tile icon are both disabled with the reason
    expect(await within(panel).findByRole('button', { name: 'PID list of input IN SRT caller :25011 (not available)' })).toHaveAttribute('aria-disabled', 'true')
    expect(icons('x-a')[0]).toHaveAttribute('aria-disabled', 'true')
    expect(icons('x-b')[0]).not.toHaveAttribute('aria-disabled')
  })
})

describe('the Members table of a service', () => {
  it('has a PIDs column with the icon for an input and an output service, and a dash for what has no list', async () => {
    const fleet = labFleet()
    const base = createFakeBackend({
      ...fleet,
      members: {
        s1: [
          ...(fleet.members?.['s1'] ?? []),
          { entityId: 'e3', vdcmId: 'a', vdcmName: 'Alpha', kind: 'processing_service', label: 'ULTRA proc', role: 'processor' },
          { entityId: 'e4', vdcmId: 'a', vdcmName: 'Alpha', kind: 'output_ltts', label: 'OUT loop :27001', protocol: 'UDP', role: 'output_ts' },
        ],
      },
    })
    renderApp('/services/s1?tab=members', withPids(base))
    const table = await screen.findByRole('table')
    expect(within(table).getByRole('columnheader', { name: 'PIDs' })).toBeInTheDocument()
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(4)
    expect(within(rows[0] as HTMLElement).getByRole('button', { name: 'PID list of input Source 233.1.1.1:50000' })).toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByRole('button', { name: 'PID list of output Skiff Action HD' })).toBeInTheDocument()
    for (const i of [2, 3]) {
      expect(within(rows[i] as HTMLElement).queryByRole('button')).not.toBeInTheDocument()
      expect(rows[i]).toHaveTextContent('No PID list')
    }
  })

  it('opens the window for the member', async () => {
    const backend = withPids(createFakeBackend(labFleet()))
    renderApp('/services/s1?tab=members', backend)
    await userEvent.click(await screen.findByRole('button', { name: 'PID list of input Source 233.1.1.1:50000' }))
    expect(await screen.findByRole('dialog', { name: 'PIDs of this input' })).toBeInTheDocument()
    await screen.findByRole('table', { name: 'PIDs by programme' })
    expect(backend.calls).toContain('/entities/e1/pids?serviceId=s1') // the page passes the service it is about
  })
})
