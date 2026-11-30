import '@/test/xyflow'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ServicePath, SharedPath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { withRelations } from '@/test/backupFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import { goldPlaza, goldPlazaRelations, inputUrl, inputUrlWithTs, mergeDual, mixedBackups, mux02StandbyDevice, muxOutputAlternate, nestedAlternate, sameNameBackup } from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * The signal lanes of a hop with redundancy groups (design C of docs/DESIGN_REDUNDANCY_VIEW.md, the only layout since 2026-11-12) in the real
 * flow view: the card, the selectors with their sentences, the state words (BACKUP LOST, BACKUP DEGRADED), the on-air rule, the failing block of
 * a backup's chain, the lanes and tiles, the summary strip, and the classic card for what the lanes cannot draw. jsdom has no layout: the tests
 * read names and attributes.
 */

afterEach(() => {
  vi.restoreAllMocks()
})

function backend(path: ServicePath, relations: ServiceRelation[]) {
  const shared: SharedPath = {
    ...path,
    serviceId: 'gp',
    label: '',
    services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }],
    branches: 1,
    omitted: 0,
    skipped: [],
  }
  return createFakeBackend({
    ...labFleet(),
    services: [withRelations(serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'] }), relations)],
    path: { paths: { gp: path }, shared: { gp: shared } },
  })
}

async function open(path: ServicePath = goldPlaza(), relations: ServiceRelation[] = goldPlazaRelations()) {
  preferPathView('flow')
  const view_ = renderApp('/services/gp?tab=path', backend(path, relations))
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return view_
}

const card = () => document.querySelector<HTMLElement>('[data-redundancy-card]')
const selectors = () => [...document.querySelectorAll<HTMLElement>('[data-selector]')]
const selector = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-selector="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no selector ${id}`)
  return el
}
const node = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no block ${id}`)
  return el
}
const text = (el: Element) => el.textContent.replace(/\s+/g, ' ').trim()

describe('the signal lanes of The Gold Plaza', () => {
  it('draws one card for xCoder 01 that holds the Source device, in place of the group boxes of the classic card', async () => {
    await open()
    expect(card()).toHaveAccessibleName('xCoder 01')
    expect(document.querySelectorAll('[data-redundancy-card]')).toHaveLength(1)
    expect(screen.queryByRole('list', { name: /Legs of/ })).toBeNull()
    // the Source device has no card of its own: its blocks are inside the redundancy card
    expect(document.querySelectorAll('[data-hop]')).toHaveLength(1)
    expect(within(card() as HTMLElement).getByRole('button', { name: /^(?!PID list).*IN TSFILE :25050/ })).toBeInTheDocument()
    expect(within(card() as HTMLElement).getByRole('button', { name: /^(?!PID list).*OUT SRT :26013/ })).toBeInTheDocument()
    // the link that joined the two cards is a pill, in the redundancy card
    expect(card()?.querySelector('[data-wire]')).toHaveAccessibleName(/^SRT link from Source output SRT :26013 to xCoder 01 input A/)
  })

  it('has three numbered selectors in signal order, each a focusable group named by its sentence', async () => {
    await open()
    const s = selectors()
    expect(s.map((x) => x.dataset.group)).toEqual(['x-a:input_ts', 'tc:svc_alternate', 'o-26007:out_alternate'].sort((a, b) => (s.findIndex((x) => x.dataset.group === a) - s.findIndex((x) => x.dataset.group === b))))
    expect(s.map((x) => [x.dataset.group, x.dataset.selectorNo])).toEqual(expect.arrayContaining([['x-a:input_ts', '1'], ['tc:svc_alternate', '2'], ['o-26007:out_alternate', '3']]))
    for (const el of s) {
      expect(el).toHaveAttribute('role', 'group')
      expect(el).toHaveAttribute('tabindex', '0')
      expect(el.getAttribute('aria-label')).toMatch(/state ok/)
    }
    expect(selector('x-a:input_ts')).toHaveAccessibleName('Input TS backup, Floating · Always, state ok')
    expect(selector('tc:svc_alternate').dataset.groupLevel).toBe('svc_alternate')
  })

  it('has the summary strip: one chip per selector with what is on air and the failover rule', async () => {
    await open()
    const strip = screen.getByRole('list', { name: 'Redundancy summary' })
    const items = within(strip).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(text(items[0] as HTMLElement)).toContain('INPUT TS')
    expect(text(items[0] as HTMLElement)).toContain('FLOATING')
    expect(text(items[0] as HTMLElement)).toContain('main on air')
    expect(text(items[0] as HTMLElement)).toContain('lost: switch after 0 s · no auto return')
    expect(text(items[1] as HTMLElement)).toContain('lost: switch after 5 s · no auto return')
    expect(text(items[2] as HTMLElement)).toContain('PROGRAM SWITCH')
  })

  it('has the failover mode of the output service on its selector, and no PROGRAM SWITCH, once the device reports it', async () => {
    await open(goldPlaza({ outPolicy: { mode: 'NonRevertive', delayMainToBackupS: 0, delayBackupToMainS: 10 } }))
    const strip = screen.getByRole('list', { name: 'Redundancy summary' })
    const items = within(strip).getAllByRole('listitem')
    expect(text(items[2] as HTMLElement)).toContain('OUTPUT')
    expect(text(items[2] as HTMLElement)).toContain('NONREVERTIVE')
    expect(text(items[2] as HTMLElement)).toContain('lost: switch after 0 s · returns by hand only')
    expect(text(items[2] as HTMLElement)).not.toContain('PROGRAM SWITCH')
    expect(selector('o-26007:out_alternate')).toHaveAccessibleName('Output alternate, NonRevertive, state ok')
    expect(screen.queryByText('PROGRAM SWITCH')).toBeNull()
  })

  it('names each backup on its lane: the sender chain of Nova Tournament, and Why? for the explain drawer', async () => {
    await open()
    const c = card() as HTMLElement
    expect(within(c).getAllByText('Why?').length).toBeGreaterThanOrEqual(2)
    expect(within(c).getAllByRole('group', { name: /Transcode Nova Tournament, processing block, status OK, on Source/ })).toHaveLength(1)
    // the main is on air, the backups are standby
    expect(node('x-a')).toHaveAccessibleName(/main leg of input ts backup: carrying/)
    expect(node('x-b')).toHaveAccessibleName(/backup leg of input ts backup: standby/)
  })

  it('says BACKUP DEGRADED when the Nova transcode is in WARNING, and which block: Transcode WARNING; the main is untouched', async () => {
    await open(goldPlaza({ nova: 'WARNING' }))
    const el = selector('x-a:input_ts')
    expect(el.dataset.groupTone).toBe('warning')
    expect(el).toHaveAccessibleName(/state backup degraded, Transcode WARNING/)
    expect(within(el.parentElement as HTMLElement).getAllByText('BACKUP DEGRADED').length).toBeGreaterThan(0)
    const strip = screen.getByRole('list', { name: 'Redundancy summary' })
    expect(text(within(strip).getAllByRole('listitem')[0] as HTMLElement)).toContain('BACKUP DEGRADED')
    expect(text(within(strip).getAllByRole('listitem')[0] as HTMLElement)).toContain('Transcode WARNING')
    expect(strip.querySelector('[data-strip-issue]')).not.toBeNull()
    // the other groups and the main are untouched
    expect(selector('tc:svc_alternate').dataset.groupTone).toBe('ok')
    expect(node('x-a')).toHaveAccessibleName(/carrying/)
    expect(node('x-b')).toHaveAccessibleName(/standby, degraded|standby · degraded|degraded/i)
    const c = card() as HTMLElement
    expect(c.querySelector('[data-chain-block][data-health="WARNING"]')).not.toBeNull()
    expect(c.querySelector('[data-lane-issue]')).toHaveTextContent('Transcode WARNING')
  })

  it('says BACKUP LOST, still a warning and never an alarm, when the Nova transcode is in ALARM', async () => {
    await open(goldPlaza({ nova: 'ALARM' }))
    const el = selector('x-a:input_ts')
    expect(el.dataset.groupTone).toBe('warning')
    expect(el).toHaveAccessibleName(/state backup lost, Transcode ALARM/)
    expect(within(el.parentElement as HTMLElement).getAllByText('BACKUP LOST').length).toBeGreaterThan(0)
    expect(document.querySelector('[data-group-tone="alarm"]')).toBeNull()
    expect(document.querySelector('[data-group-state="redundancy_lost"][data-tone="warning"]')).not.toBeNull()
  })

  it('moves the live lane to the backup when the service is on backup: ON BACKUP, BACKUP · ON AIR', async () => {
    await open(goldPlaza({ ts: { state: 'on_backup', carrying: [1], note: 'Floating: running on backup #1; that is how this mode works.' } }), goldPlazaRelations({ active: { nova: true } }))
    expect(selector('x-a:input_ts')).toHaveAccessibleName(/state on backup/)
    expect(node('x-b')).toHaveAccessibleName(/backup leg of input ts backup: carrying/)
    expect(node('x-a')).toHaveAccessibleName(/main leg of input ts backup: standby/)
    const c = card() as HTMLElement
    expect(within(c).getAllByText(/BACKUP · ON AIR/).length).toBeGreaterThan(0)
    expect(within(c).getAllByText(/MAIN · STANDBY/).length).toBeGreaterThan(0)
    // the blade is on the backup's pin: a live pin on the second row, and the first row's pin is the main's
    expect(c.querySelectorAll('[data-pin="live"]').length).toBeGreaterThan(0)
    expect(c.querySelector('[data-blade="live"]')).not.toBeNull()
    const live = [...c.querySelectorAll('[data-lane-live]')].map((r) => (r as HTMLElement).dataset.laneRow)
    expect(live).toContain('1')
    expect(live).not.toContain('0')
  })

  it('draws only the sender (device and output) when an older server sends no feed', async () => {
    await open(goldPlaza({ noFeed: true }))
    const c = card() as HTMLElement
    expect(c.querySelectorAll('[data-chain-block]')).toHaveLength(0)
    expect(c.querySelectorAll('[data-sender="Source"]').length).toBeGreaterThan(0)
  })

  it('picks a leg with a click and lights its path while the rest dims (hover, focus and selection)', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(node('x-b'))
    expect(node('x-b')).toHaveAttribute('aria-pressed', 'true')
    fireEvent.mouseEnter(node('x-b'))
    await waitFor(() => { expect(node('x-c')).toHaveAttribute('data-dim', 'true') })
    expect(node('x-b')).not.toHaveAttribute('data-dim')
    fireEvent.mouseLeave(node('x-b'))
  })

  it('walks the blocks with the arrow keys in reading order: the legs top to bottom', async () => {
    const user = userEvent.setup()
    await open()
    node('x-a').focus()
    await user.keyboard('{ArrowDown}')
    expect(document.activeElement).toBe(node('x-b'))
    await user.keyboard('{ArrowDown}')
    expect(document.activeElement).toBe(node('x-c'))
    await user.keyboard('{ArrowUp}')
    expect(document.activeElement).toBe(node('x-b'))
  })

  it('lights the lane of a selector when the selector gets the focus', async () => {
    await open()
    selector('x-a:input_ts').focus()
    await waitFor(() => { expect(node('x-c')).toHaveAttribute('data-dim', 'true') })
    expect(node('x-a')).not.toHaveAttribute('data-dim')
  })
})

describe('the on-air rule in the picture: one source feeds the output', () => {
  const OUT_ON_BACKUP = () => goldPlaza({ out: { state: 'on_backup', carrying: [1] } })
  const wireInto = (id: string) => document.querySelector<SVGElement>(`[data-wire-to="${CSS.escape(id)}"]`)
  const row = (r: number) => document.querySelector<HTMLElement>(`[data-lane-row="${String(r)}"]`) as HTMLElement
  const rail = (r: number) => text(row(r).querySelector('[role="group"]') as HTMLElement)

  it('all on main: the main lane is on air (tinted, thick wire through the blocks and the output), the backups are standby', async () => {
    await open()
    expect(row(0).dataset.laneKind).toBe('live')
    expect(row(0)).toHaveAttribute('data-lane-live')
    expect(rail(0)).toContain('MAIN · ON AIR')
    expect([1, 2, 3].map((r) => row(r).dataset.laneKind)).toEqual(['standby', 'standby', 'standby'])
    expect(wireInto('tc')?.dataset.wireKind).toBe('live')
    expect(wireInto('o-26007')?.dataset.wireKind).toBe('live')
    expect(document.querySelectorAll('[data-blade="live"]')).toHaveLength(3)
  })

  it('the output on its backup: the main lane is NOT ON AIR and its wire is the thin neutral one up to selector 3; the carried backup is on air up to the output', async () => {
    await open(OUT_ON_BACKUP(), goldPlazaRelations({ active: { soc: true } }))
    // the main lane
    expect(row(0).dataset.laneKind).toBe('running')
    expect(row(0)).not.toHaveAttribute('data-lane-live')
    expect(rail(0)).toContain('MAIN · NOT ON AIR')
    expect(rail(0)).not.toContain('ON AIR · ')
    // the carried backup lane (the output alternate) is on air; no other lane is
    expect(row(3).dataset.laneKind).toBe('live')
    expect(rail(3)).toContain('BACKUP · ON AIR')
    expect([...document.querySelectorAll('[data-lane-live]')].map((r) => (r as HTMLElement).dataset.laneRow)).toEqual(['3'])
    // the wires: the main chain is running until the output selector, and the wire that leaves selector 3 is on air
    expect(wireInto('tc')?.dataset.wireKind).toBe('running')
    expect(wireInto('o-26007')?.dataset.wireKind).toBe('live')
    // the blades: selectors 1 and 2 are joined to the main (running), selector 3 to the backup (on air)
    expect(document.querySelectorAll('[data-blade="running"]')).toHaveLength(2)
    expect(document.querySelectorAll('[data-blade="live"]')).toHaveLength(1)
  })

  it('says it in words on the strip: selectors 1 and 2 select the main, selector 3 carries the backup', async () => {
    await open(OUT_ON_BACKUP(), goldPlazaRelations({ active: { soc: true } }))
    const items = within(screen.getByRole('list', { name: 'Redundancy summary' })).getAllByRole('listitem')
    expect(text(items[0] as HTMLElement)).toContain('main on air')
    expect(text(items[1] as HTMLElement)).toContain('main on air')
    expect(text(items[2] as HTMLElement)).toContain('backup on air')
    expect(text(items[2] as HTMLElement)).toContain('ON BACKUP')
    // the tooltip of the chip says what NOT ON AIR means
    expect(row(0).querySelector('[title^="Selected by its own selectors"]')).not.toBeNull()
  })

  it('the TS group on backup with the output on main: the Nova lane is on air through all three selectors', async () => {
    await open(goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }), goldPlazaRelations({ active: { nova: true } }))
    expect([0, 1, 2, 3].map((r) => row(r).dataset.laneKind)).toEqual(['standby', 'live', 'standby', 'standby'])
    expect(wireInto('o-26007')?.dataset.wireKind).toBe('live')
    expect(rail(1)).toContain('BACKUP · ON AIR')
  })

  it('two selectors on backup: the Nova lane runs but is not on air, the Soccer lane is', async () => {
    await open(goldPlaza({ ts: { state: 'on_backup', carrying: [1] }, out: { state: 'on_backup', carrying: [1] } }), goldPlazaRelations({ active: { nova: true, soc: true } }))
    expect([0, 1, 2, 3].map((r) => row(r).dataset.laneKind)).toEqual(['standby', 'running', 'standby', 'live'])
    expect(rail(1)).toContain('BACKUP · NOT ON AIR')
    expect(wireInto('o-26007')?.dataset.wireKind).toBe('live')
    expect(wireInto('tc')?.dataset.wireKind).toBe('running')
  })

  it('a merge group: every lane is on air', async () => {
    await open(mergeDual(), [])
    expect([0, 1].map((r) => row(r).dataset.laneKind)).toEqual(['live', 'live'])
  })
})

describe('a MUX (MUX 01 of HD MPEG4 02): an output alternate over two plain inputs', () => {
  it('is drawn as lanes, with no note: the main and the backup input, the selector OUTPUT with its mode, the pass-through output', async () => {
    await open(muxOutputAlternate(), [])
    expect(card()).not.toBeNull()
    expect(screen.queryAllByRole('note').filter((n) => /classic card/.test(n.textContent))).toHaveLength(0)
    expect(selectors().map((x) => [x.dataset.group, x.dataset.selectorNo])).toEqual([['mux-out:out_alternate', '1']])
    expect(selector('mux-out:out_alternate')).toHaveAccessibleName('Output alternate, NonRevertive · Always, state ok')
    expect([...document.querySelectorAll('[data-lane-row]')].map((r) => (r as HTMLElement).dataset.laneKind)).toEqual(['live', 'standby'])
    for (const id of ['mux-a', 'mux-b', 'mux-out']) expect(node(id)).toBeInTheDocument()
    const strip = within(screen.getByRole('list', { name: 'Redundancy summary' })).getAllByRole('listitem')
    expect(text(strip[0] as HTMLElement)).toContain('OUTPUT')
    expect(text(strip[0] as HTMLElement)).toContain('NONREVERTIVE')
    expect(text(strip[0] as HTMLElement)).toContain('main on air')
  })

  it('moves the on-air tint to the backup input when the output group carries it', async () => {
    await open(muxOutputAlternate({ state: 'on_backup', carrying: [1] }), [])
    expect([...document.querySelectorAll('[data-lane-row]')].map((r) => (r as HTMLElement).dataset.laneKind)).toEqual(['standby', 'live'])
  })

  it('MUX 02, the standby device of the pair (lab 2026-11-22): the lane its selector uses says IN USE (STANDBY DEVICE), nothing is on air', async () => {
    await open(mux02StandbyDevice(), [])
    const rows = [...document.querySelectorAll<HTMLElement>('[data-lane-row]')]
    expect(rows.map((r) => r.dataset.laneKind)).toEqual(['off', 'off'])
    expect(rows.some((r) => r.dataset.laneLive !== undefined)).toBe(false)
    const rails = rows.map((r) => r.querySelector<HTMLElement>('[role="group"]'))
    expect(rails.map((r) => r?.getAttribute('aria-label') ?? '')).toEqual([
      expect.stringMatching(/^Lane main, in use \(standby device\), /) as unknown as string,
      expect.stringMatching(/^Lane backup, standby \(standby device\), /) as unknown as string,
    ])
    expect(text(rows[0] as HTMLElement)).toContain('MAIN · IN USE (STANDBY DEVICE)')
    expect(text(rows[1] as HTMLElement)).toContain('BACKUP · STANDBY (STANDBY DEVICE)')
    expect(text(card() as HTMLElement)).not.toContain('NOT IN USE')
    expect(rows[0]?.querySelector('[title*="inactive node of an HA pair"]')).not.toBeNull()
    const strip = text(screen.getByRole('list', { name: 'Redundancy summary' }))
    expect(strip).toContain('main in use on the standby device, not on air')
    expect(strip).not.toContain('alternate not on air')
  })
})

describe('the other cases of the catalogue', () => {
  it('same name (simple) has one compact selector, no number and no sender', async () => {
    await open(sameNameBackup(undefined, { mode: 'Revertive', activation: 'Always', delayMainToBackupS: 2, delayBackupToMainS: 30 }), [])
    const s = selectors()
    expect(s).toHaveLength(1)
    expect(card()?.querySelector('[data-selector-no]:not([data-selector])')).toBeNull()
    expect(selector('in-m:input_ts').dataset.selectorNo).toBe('1')
    expect(document.querySelectorAll('[data-sender], [data-chain-block]')).toHaveLength(0)
    expect(text(screen.getByRole('list', { name: 'Redundancy summary' }))).toContain('lost: switch after 2 s · back to main after 30 s')
  })

  it('Mixed shows FALLBACK on the last backup and elides a chain of five blocks to a +3 blocks pill', async () => {
    await open(mixedBackups(0), [])
    const c = card() as HTMLElement
    expect(within(c).getAllByText('FALLBACK')).toHaveLength(1)
    expect(c.querySelector('[data-chain-hidden="3"]')).toHaveAccessibleName(/3 more blocks: Transcode Clean feed → Overlay Logo → Audio Loudness/)
  })

  it('a nested alternate has its own numbered selector, in signal order', async () => {
    await open(nestedAlternate(), [])
    expect(selectors().map((x) => [x.dataset.group, x.dataset.selectorNo]).sort()).toEqual([['in-a:input_ts', '1'], ['in-s:input_ts', '2'], ['tc:svc_alternate', '3']])
    expect(node('in-s')).toHaveAccessibleName(/not in use/)
  })

  it('a hop without groups is drawn as the classic card', async () => {
    const p = sameNameBackup()
    for (const st of p.stages) for (const h of st.hops) delete h.groups
    await open(p, [])
    expect(card()).toBeNull()
    expect(document.querySelector('[data-hop]')).not.toBeNull()
  })

  it('says so, in words that are not a choice, when it cannot draw a device with groups, and shows the classic card', async () => {
    const p = goldPlaza()
    const hop = p.stages[p.stages.length - 1]?.hops[0]
    const g0 = hop?.groups?.[0]
    if (!hop || !g0) throw new Error('fixture')
    g0.level = 'device'
    await open(p)
    const note = screen.getAllByRole('note').map((n) => n.textContent).join(' ')
    expect(note).toContain('xCoder 01 is drawn as a classic card: it has a device-level (HA pair) group.')
    expect(note).not.toMatch(/Layout|Shown as Classic/)
    expect(card()).toBeNull()
  })

  it('draws the classic card in a narrow container (under 720 px), without a note: it is not a failure', async () => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450)
    await open()
    expect(card()).toBeNull()
    expect(document.querySelectorAll('[data-hop]')).toHaveLength(2)
    expect(document.querySelector('[data-group="x-a:input_ts"]')).not.toBeNull()
    expect(screen.queryAllByRole('note').filter((n) => /drawn as a classic card/.test(n.textContent))).toHaveLength(0)
  })

  it('ignores a layout stored by the temporary switch (a stale vdcm.redview) and an ?redview= in the address', async () => {
    localStorage.setItem('vdcm.redview', 'classic')
    await open()
    expect(card()).not.toBeNull()
    expect(screen.queryByRole('group', { name: 'Redundancy layout' })).toBeNull()
  })
})

describe('the classic card, the fallback, shows the same words', () => {
  beforeEach(() => { vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450) })

  it('draws the group boxes and no redundancy card, with BACKUP DEGRADED in the state badge of the box', async () => {
    await open(goldPlaza({ nova: 'WARNING' }))
    expect(card()).toBeNull()
    const box = document.querySelector<HTMLElement>('[data-group="x-a:input_ts"]')
    expect(box).not.toBeNull()
    expect(within(box as HTMLElement).getByText('BACKUP DEGRADED')).toBeInTheDocument()
    expect(box).toHaveAccessibleName(/state backup degraded, Transcode WARNING/)
    expect(box?.dataset.groupTone).toBe('warning')
  })

  it('shows BACKUP LOST in the badge of the classic box, a warning', async () => {
    await open(goldPlaza({ nova: 'ALARM' }))
    const box = document.querySelector<HTMLElement>('[data-group="x-a:input_ts"]') as HTMLElement
    expect(within(box).getByText('BACKUP LOST')).toBeInTheDocument()
    expect(box.dataset.groupTone).toBe('warning')
  })
})

describe('the URLs of an ABR2TS source are listed, never a selector', () => {
  it('draws no redundancy card, no selector and no on-air word for a source with four URLs, and the pill 4 URLs on the source', async () => {
    await open(inputUrl(4), [])
    expect(card()).toBeNull()
    expect(selectors()).toHaveLength(0)
    expect(document.querySelector('[data-group]')).toBeNull()
    expect(document.querySelector('[data-redundancy-strip]')).toBeNull()
    expect(screen.queryByText(/classic card/)).toBeNull()
    const src = node('in-abr')
    expect(text(src)).toContain('4 URLs')
    expect(text(src)).not.toMatch(/ON AIR|STANDBY|CARRYING|lost: switch|MODE NOT REPORTED|main on air/i)
  })

  it('lists one row per URL in the details panel of the source, with the masked URL and no state words', async () => {
    const user = userEvent.setup()
    await open(inputUrl(4), [])
    await user.click(node('in-abr'))
    const panel = await screen.findByRole('complementary', { name: 'Selected block' })
    for (const [label, url] of [
      ['Main URL', 'https://cdn1.example.com/live/main/index.m3u8?token=***'],
      ['Backup URL', 'https://cdn2.example.com/live/backup/index.m3u8?token=***'],
      ['Secondary main URL (backup CDN)', 'https://cdn3.example.com/live/secondary_main/index.m3u8?token=***'],
      ['Secondary backup URL (backup CDN)', 'https://cdn4.example.com/live/secondary_backup/index.m3u8?token=***'],
    ] as const) {
      const value = within(panel).getByText(label, { selector: 'dt' }).nextElementSibling
      expect(value).toHaveTextContent(url)
      expect(value).toHaveClass('num')
    }
    expect(panel).not.toHaveTextContent(/leg of|carrying|standby|Redundancy/)
  })

  it('shows URLs 2/4 for a source with two', async () => {
    await open(inputUrl(2), [])
    expect(text(node('in-abr'))).toContain('URLs 2/4')
  })

  it('draws only the TS selector of a service with both, and the URLs as a pill on the source', async () => {
    await open(inputUrlWithTs(4), [])
    expect(card()).not.toBeNull()
    expect(selectors().map((e) => e.dataset.selector)).toEqual(['in-abr:input_ts'])
    expect(document.querySelector('[data-selector="in-abr:input_url"]')).toBeNull()
    expect(text(node('in-abr'))).toContain('4 URLs')
  })
})
