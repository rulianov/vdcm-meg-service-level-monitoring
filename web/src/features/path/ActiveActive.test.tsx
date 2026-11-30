import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import type { PathView } from '@/preferences/preferences'
import { buildModel, isActiveActive, pathAsText } from './model'

/*
 * An HA pair that runs Active / Active (internal/path/testdata/active_active*.golden.json, written by the Go builder):
 * both devices carry the service all the time, so both cards are solid, MAIN and BACKUP are role names with an A/A
 * marker, and nothing says standby. The same pair as Active / Standby (the `pair` golden) is covered by PathPanel.test.tsx.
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
  return backend
}

describe('model of an Active / Active pair', () => {
  it('knows the stage, keeps both hops visible whatever the standby filter says, and says A/A in the text', () => {
    const path = goldenPath('active_active_down', 's1')
    const stage = path.stages[0]
    expect(stage && isActiveActive(stage)).toBe(true)
    // The backup device is down (not active), and still drawn with the filter on: it is not a standby.
    const model = buildModel(path, false)
    expect(model.hops.map((h) => h.vdcmName)).toEqual(['DGW 01', 'DGW 02'])
    expect(model.hops.every((h) => h.activeActive)).toBe(true)
    const text = pathAsText(path)
    expect(text[0]?.heading).toBe('Stage 1 · DGW 01 · MAIN · A/A · active · OK')
    expect(text[1]?.heading).toMatch(/^Stage 1 · DGW 02 · BACKUP · A\/A · not carrying · unreachable/)
    expect(text.map((t) => t.heading).join(' ')).not.toMatch(/standby/)
    // The Active / Standby pair keeps its words.
    const plain = pathAsText(goldenPath('pair', 's1'))
    expect(plain[0]?.heading).toContain('standby')
    expect(plain.some((t) => t.heading.includes('A/A'))).toBe(false)
    expect(buildModel(goldenPath('pair', 's1'), true).hops.some((h) => h.activeActive)).toBe(false)
  })
})

describe('a service that one device of an Active / Active pair carries alone', () => {
  // an internal note that is not part of this repository (ESPORT 1080 SDR N on the pair oci): the server keeps the mode on the stage
  // (so the device is not "on backup"), but a stage of one device is no pair: no A/A marker, the leg keeps its word.
  it('is not drawn as a pair', () => {
    const pair = goldenPath('active_active', 's1')
    const stage = pair.stages[0]
    if (!stage) throw new Error('no stage')
    const alone = { ...pair, stages: [{ ...stage, redundancy: 'none' as const, hops: stage.hops.filter((h) => h.leg === 'backup') }] }
    const only = alone.stages[0]
    expect(only?.haGroup?.mode).toBe('active_active')
    expect(only && isActiveActive(only)).toBe(false)
    expect(buildModel(alone, true).hops.map((h) => [h.vdcmName, h.activeActive])).toEqual([['DGW 02', false]])
    expect(pathAsText(alone).some((t) => t.heading.includes('A/A'))).toBe(false)
  })
})

describe.each<PathView>(['table', 'flow'])('Path tab, %s view, of an Active / Active pair', (view) => {
  it('draws both legs as active: solid cards, the A/A marker, no standby tag, and a disabled standby toggle', async () => {
    await open('active_active', view)
    const main = screen.getByRole('group', { name: 'DGW 01 MAIN' })
    const backup = screen.getByRole('group', { name: 'DGW 02 BACKUP' })
    for (const card of [main, backup]) {
      expect(card).toHaveAttribute('data-active', 'true')
      expect(within(card).getByLabelText('Active / Active')).toHaveTextContent('A/A')
    }
    expect(within(main).getByText('MAIN')).toBeInTheDocument()
    expect(within(backup).getByText('BACKUP')).toBeInTheDocument()
    expect(screen.queryByText('standby')).not.toBeInTheDocument()
    expect(screen.queryByText('STANDBY')).not.toBeInTheDocument()
    expect(document.querySelectorAll('[data-standby]')).toHaveLength(0)
    // Nothing is a standby, so there is nothing for the filter to hide.
    expect(screen.getByRole('checkbox', { name: 'Show standby' })).toBeDisabled()
  })

  it('marks a device of the pair that is down as not carrying, never as standby, and keeps it on screen', async () => {
    await open('active_active_down', view)
    const main = screen.getByRole('group', { name: 'DGW 01 MAIN' })
    const backup = screen.getByRole('group', { name: 'DGW 02 BACKUP' })
    expect(main).toHaveAttribute('data-active', 'true')
    expect(backup).toHaveAttribute('data-active', 'false')
    expect(within(backup).getByText('not carrying')).toBeInTheDocument()
    expect(within(backup).getByText('unreachable')).toBeInTheDocument()
    expect(within(backup).queryByText('standby')).not.toBeInTheDocument()
    expect(within(main).queryByText('not carrying')).not.toBeInTheDocument()
    // The filter does not apply to a pair that is Active / Active.
    expect(screen.getByRole('checkbox', { name: 'Show standby' })).toBeDisabled()
  })
})

describe('Path tab, table view, wires of an Active / Active pair', () => {
  it('keeps the connections into both legs active, where the same pair as Active / Standby dims one', async () => {
    // An Active / Active pair feeding a transcoder that takes both streams.
    await open('active_active_chain', 'table')
    expect(document.querySelector('[data-edge="x:m-ts>x-srcA"]')).toHaveAttribute('data-active', 'true')
    expect(document.querySelector('[data-edge="x:k-ts>x-srcB"]')).toHaveAttribute('data-active', 'true')
    expect(screen.queryByText('standby')).not.toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Show standby' })).toBeDisabled()
    expect(screen.getByRole('group', { name: 'DGW 01 MAIN' })).toHaveAttribute('data-active', 'true')
    expect(screen.getByRole('group', { name: 'DGW 02 BACKUP' })).toHaveAttribute('data-active', 'true')
  })
})

describe('Path tab, flow view, wires of an Active / Active pair', () => {
  it('draws the links out of both legs solid, none of them standby', async () => {
    await open('active_active_chain', 'flow')
    const links = [...document.querySelectorAll<HTMLElement>('[data-wire]')]
    expect(links.length).toBeGreaterThanOrEqual(2)
    expect(links.every((l) => l.getAttribute('data-active') === 'true')).toBe(true)
    const states = [...document.querySelectorAll<SVGElement>('g[data-edge]')].map((g) => g.getAttribute('data-state'))
    expect(states.length).toBeGreaterThan(0)
    expect(states).not.toContain('standby')
    expect(screen.queryByText('STANDBY')).not.toBeInTheDocument()
  })
})
