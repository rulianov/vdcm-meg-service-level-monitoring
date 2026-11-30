import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import type { PathView } from '@/preferences/preferences'
import { buildModel, hopActiveActive, pathAsText } from './model'

/*
 * The owner's case (docs/DESIGN_PATH_PAIR_ROBUST.md): two devices of one HA pair that only a channel ID joined used to be drawn as a
 * chain, one device feeding the other, with WARNING and ON BACKUP. The Go builder now draws one pair stage, both devices side by
 * side, no link between them, and says in "Path check" what it left out. The paths are the goldens written by the Go builder
 * (internal/path/check_test.go).
 */

afterEach(() => {
  vi.unstubAllGlobals()
})

async function open(name: string, view: PathView) {
  preferPathView(view)
  const backend = createFakeBackend({ ...labFleet(), path: { paths: { s1: goldenPath(name, 's1') } } })
  renderApp('/services/s1?tab=path', backend)
  await screen.findByRole('group', { name: view === 'flow' ? 'Service path flow' : 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
}

describe('model of a pair that a label once chained', () => {
  it('has one stage with both devices and no link between them', () => {
    const path = goldenPath('checked_label_pair_active_active', 's1')
    expect(path.stages).toHaveLength(1)
    expect(path.stages[0]?.hops.map((h) => h.vdcm.name)).toEqual(['DGW east', 'DGW west'])
    expect(path.edges.filter((e) => e.id.startsWith('x:'))).toHaveLength(0)
    const model = buildModel(path, false)
    expect(model.hops.map((h) => h.vdcmName)).toEqual(['DGW east', 'DGW west'])
    expect(model.hops.every((h) => h.activeActive)).toBe(true)
    expect(pathAsText(path).map((t) => t.heading).join(' ')).not.toMatch(/backup leg|on backup/i)
  })

  it('keeps the chain of a relay that a wire proves', () => {
    const path = goldenPath('checked_relay_pair', 's1')
    expect(path.stages).toHaveLength(2)
    expect(path.edges.filter((e) => e.id.startsWith('x:'))).toHaveLength(1)
    expect(path.diagnostics ?? []).toHaveLength(0)
  })
})

describe.each<PathView>(['table', 'flow'])('Path tab, %s view, of the pair', (view) => {
  it('draws both devices side by side as active, with no Links section and no warning about a backup', async () => {
    await open('checked_label_pair_active_active', view)
    const east = screen.getByRole('group', { name: 'DGW east MAIN' })
    const west = screen.getByRole('group', { name: 'DGW west BACKUP' })
    for (const card of [east, west]) {
      expect(card).toHaveAttribute('data-active', 'true')
      expect(within(card).getByLabelText('Active / Active')).toHaveTextContent('A/A')
    }
    expect(screen.queryByRole('button', { name: /^Links \(\d+\)$/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: /^Links \(\d+\)$/ })).not.toBeInTheDocument()
    expect(document.querySelectorAll('[data-link-row]')).toHaveLength(0)
    expect(screen.queryByText(/is the backup leg and it is active/)).not.toBeInTheDocument()
    expect(screen.queryByText(/running on backup|ON BACKUP/i)).not.toBeInTheDocument()
    expect(document.querySelectorAll('[data-standby]')).toHaveLength(0)
  })

  it('says in the path check what it left out of the drawing', async () => {
    await open('checked_label_pair_active_active', view)
    const note = await screen.findByTestId('path-check')
    expect(within(note).getByText('Path check')).toBeInTheDocument()
    expect(within(note).getByText(/only a channel ID joins them/)).toBeInTheDocument()
    expect(note.querySelector('[data-diagnostic="link_same_group_label"]')).not.toBeNull()
  })

  it('shows no path check on a clean path', async () => {
    await open('checked_relay_pair', view)
    expect(screen.queryByTestId('path-check')).not.toBeInTheDocument()
  })
})

describe('a pair stage that also holds a device that is not in the pair (the sibling fed by the same output)', () => {
  it('gives the pair mode to the members only', () => {
    const path = goldenPath('checked_pair_with_sibling', 's1')
    const stage = path.stages[1]
    expect(stage?.hops.map((h) => h.vdcm.name).sort()).toEqual(['DGW east', 'DGW west', 'xCoder'])
    expect(stage?.haGroup?.devices).toEqual(['v-1', 'v-2'])
    const flags = Object.fromEntries((stage?.hops ?? []).map((h) => [h.vdcm.name, stage ? hopActiveActive(stage, h) : false]))
    expect(flags).toEqual({ 'DGW east': true, 'DGW west': true, xCoder: false })
    const model = buildModel(path, true)
    expect(Object.fromEntries(model.hops.map((h) => [h.vdcmName, h.activeActive]))).toMatchObject({ 'DGW east': true, 'DGW west': true, xCoder: false })
    const text = pathAsText(path).filter((t) => t.heading.includes('xCoder'))
    expect(text[0]?.heading).not.toMatch(/A\/A/)
  })

  it.each<PathView>(['table', 'flow'])('draws the sibling without the A/A marker in the %s view', async (view) => {
    await open('checked_pair_with_sibling', view)
    const sibling = screen.getByRole('group', { name: /xCoder/ })
    expect(within(sibling).queryByLabelText('Active / Active')).not.toBeInTheDocument()
    const east = screen.getByRole('group', { name: 'DGW east MAIN' })
    expect(within(east).getByLabelText('Active / Active')).toHaveTextContent('A/A')
  })
})
