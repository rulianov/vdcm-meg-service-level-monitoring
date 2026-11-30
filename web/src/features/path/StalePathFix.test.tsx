import '@/test/xyflow'
import { screen, waitFor } from '@testing-library/react'
import type { ServicePath, SharedPath } from '@/api/path'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza, goldPlazaRelations } from '@/test/groupFixtures'
import { withRelations } from '@/test/backupFixtures'
import raw from '@/test/labWxyzNet50.json'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * an internal note that is not part of this repository (WP4). The path of "WXYZ NET50" on CX vDCM-xCoder-03 was drawn with an "Alt 0" lane, an
 * ALTERNATE ON AIR / PROGRAM SWITCH badge and two more lanes ("Another path through this device"), because stale processing services were
 * read as alternates. The web is not at fault and has no rule against it: it draws the groups and lanes it is given. This test pins the
 * corrected shape (one input, one transcode, one output, no groups) and, as the counter-test, that a real out_alternate group is still drawn,
 * so that nobody "fixes" the picture by removing the feature. labWxyzNet50.json holds ids and names only; no stream id.
 */

afterEach(() => {
  vi.restoreAllMocks()
})

const FORBIDDEN = ['PROGRAM SWITCH', 'ALTERNATE', 'Another path through this device']

async function open(path: ServicePath, relations = goldPlazaRelations()) {
  preferPathView('flow')
  const shared: SharedPath = {
    ...path,
    serviceId: 's1',
    label: '',
    services: [{ id: 's1', name: 'WXYZ NET50', functions: ['transcode'], health: 'OK' }],
    branches: 1,
    omitted: 0,
    skipped: [],
  }
  const backend = createFakeBackend({
    ...labFleet(),
    services: [withRelations(serviceFixture({ id: 's1', name: 'WXYZ NET50', functions: ['transcode'] }), relations)],
    path: { paths: { s1: path }, shared: { s1: shared } },
  })
  const view = renderApp('/services/s1?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return view
}

const wxyz = (): ServicePath => ({ ...(structuredClone(raw) as unknown as ServicePath), serviceId: 's1', version: 6, computedAt: '2026-11-17T20:30:00.000Z' })
const bodyText = () => document.body.textContent

describe('the corrected path of WXYZ NET50 (one input, one transcode, one output)', () => {
  it('draws exactly one transcode node, one input and one output', async () => {
    await open(wxyz(), [])
    const nodes = [...document.querySelectorAll<HTMLElement>('[data-flow-node]')]
    expect(nodes.map((n) => n.dataset.rowKind)).toEqual(['input', 'block', 'output'])
    const blocks = nodes.filter((n) => n.dataset.rowKind === 'block')
    expect(blocks).toHaveLength(1)
    expect(blocks[0]).toHaveAccessibleName(/^Transcode WXYZ NET50 .*processing block/)
    expect(nodes[0]).toHaveAccessibleName(/^IN 233\.30\.1\.5:50000 UDP, input/)
    expect(nodes[2]).toHaveAccessibleName(/^OUT SRT listener :26002 net :6700, output/)
  })

  it('has no alternate, program switch or own-path text, and no group box or selector', async () => {
    await open(wxyz(), [])
    const text = bodyText()
    for (const word of FORBIDDEN) expect(text).not.toContain(word)
    expect(text).not.toMatch(/alt 0/i)
    expect(document.querySelector('[data-redundancy-card]')).toBeNull()
    expect(document.querySelector('[data-selector]')).toBeNull()
    expect(document.querySelectorAll('[data-group-state]')).toHaveLength(0)
  })
})

describe('counter-test: a real output alternate is still drawn', () => {
  it('draws the out_alternate selector with PROGRAM SWITCH when the device reports no failover rule', async () => {
    await open(goldPlaza())
    const sel = document.querySelector<HTMLElement>('[data-selector="o-26007:out_alternate"]')
    expect(sel).not.toBeNull()
    expect(sel).toHaveAttribute('data-group-level', 'out_alternate')
    const strip = screen.getByRole('list', { name: 'Redundancy summary' })
    expect(strip.textContent).toContain('PROGRAM SWITCH')
    // the lanes of the same device are the "own path" bands: the feature is present, so the words of the wrong picture are findable
    expect(document.querySelector('[data-redundancy-card]')).not.toBeNull()
  })
})
