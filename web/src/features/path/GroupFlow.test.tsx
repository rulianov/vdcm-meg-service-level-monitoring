import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import type { ServicePath, SharedPath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { mainBackupInput } from '@/test/flowFixtures'
import { createFakeBackend, serviceFixture } from '@/test/fakeVdcmApi'
import {
  alternates,
  goldPlaza,
  goldPlazaRelations,
  manyBackups,
  megGridcastIdle,
  mergeGroup,
  mux02Idle,
  sameNameBackup,
  splicing,
} from '@/test/groupFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { withRelations } from '@/test/backupFixtures'

/*
 * The flow view of a path of schema v3: group boxes in the card of the device, legs with role chips, the idle tag, the Mixed
 * fallback marker, the notes of the rules, the chip "Backup service: <name>" and the dashed box of its chain, splice pills; and
 * the same-name case that stays simple, and a path without groups that is drawn as before. jsdom has no layout: the tests read
 * the DOM (names, attributes, order).
 */

// The classic card is what a hop with groups gets in a narrow container (and when the lanes cannot draw it): these tests are about its boxes.
beforeEach(() => { vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(450) })

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const gp = (path: ServicePath, relations: ServiceRelation[] = []) => {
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

async function open(path: ServicePath, relations: ServiceRelation[] = []) {
  preferPathView('flow')
  const backend = gp(path, relations)
  const view = renderApp('/services/gp?tab=path', backend)
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
  return { backend, ...view }
}

const box = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-group="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no group ${id}`)
  return el
}
const boxes = () => [...document.querySelectorAll<HTMLElement>('[data-group]')].map((b) => b.dataset.group ?? '')
const node = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)
  if (!el) throw new Error(`no block ${id}`)
  return el
}
const pillTexts = (el: HTMLElement) => [...el.querySelectorAll<HTMLElement>('[data-pill]')].map((p) => p.textContent.replace(/\s+/g, ' ').trim())
const leg = (g: HTMLElement, pos: number) => {
  const el = g.querySelector<HTMLElement>(`[data-leg="${String(pos)}"]`)
  if (!el) throw new Error(`no leg ${String(pos)}`)
  return el
}

describe('The Gold Plaza after the fix', () => {
  it('draws the three group boxes of the lane, in the card of xCoder 01 and not in Source', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    expect(boxes()).toEqual(['x-a:input_ts', 'tc:svc_alternate', 'o-26007:out_alternate'])
    const card = screen.getByRole('group', { name: 'xCoder 01' })
    for (const id of boxes()) expect(card).toContainElement(box(id))
    expect(screen.getByRole('group', { name: 'Source' }).querySelector('[data-group]')).toBeNull()
    expect(screen.getByRole('group', { name: 'Source' })).not.toHaveTextContent('Unresolved')
  })

  it('says level, mode and state of the input TS group, and the note field is empty while everything is OK', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    const ts = box('x-a:input_ts')
    expect(ts).toHaveAccessibleName('Input TS backup, Floating · Always, state ok')
    expect(ts).toHaveTextContent('Input TS backup')
    expect(ts.querySelector('[data-group-state]')).toHaveTextContent('OK')
    expect(ts.querySelector('[data-group-state]')).toHaveAttribute('data-group-state', 'ok')
    expect(ts.querySelector('[data-group-mode]')).toHaveTextContent('Floating · Always')
    expect(ts.querySelector('[data-group-mode]')).toHaveAttribute('title', expect.stringContaining('main to backup 0 s, backup to main 10 s'))
    expect(ts.querySelector('[data-group-note]')).toBeNull()
    expect(boxes().map((b) => box(b).querySelector('[data-group-state]')?.textContent)).toEqual(['OK', 'OK', 'OK'])
  })

  it('draws leg A carrying and leg B standby with the chip "Backup service: Nova Tournament" that opens that service', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    const ts = box('x-a:input_ts')
    expect(leg(ts, 0)).toHaveTextContent('IN SRT caller :25011')
    expect(leg(ts, 0)).toHaveAttribute('data-leg-carrying', 'true')
    expect(leg(ts, 0)).toHaveTextContent('CARRYING')
    expect(leg(ts, 1)).not.toHaveAttribute('data-leg-carrying')
    expect(leg(ts, 1)).toHaveTextContent('STANDBY')
    expect(within(leg(ts, 1)).getByRole('link', { name: 'Backup service: Nova Tournament' })).toHaveAttribute('href', '/services/nova')
    expect(within(box('tc:svc_alternate')).getByRole('link', { name: 'Backup service: Jackpot' })).toHaveAttribute('href', '/services/jeo')
    expect(within(box('o-26007:out_alternate')).getByRole('link', { name: 'Backup service: Soccer' })).toHaveAttribute('href', '/services/soccer')
  })

  it('puts the letter and the role pills on the inputs, once, and the chip on the standby inputs', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    expect(pillTexts(node('x-a'))).toEqual(['A', 'MAIN · ACTIVE'])
    expect(pillTexts(node('x-b'))).toEqual(['B', 'BACKUP · STANDBY', 'Backup service: Nova Tournament'])
    expect(pillTexts(node('x-c'))).toEqual(['C', 'BACKUP · STANDBY', 'Backup service: Jackpot'])
    // The pills are the leg's: no second STANDBY and no stored "B · BACKUP".
    expect(node('x-b')).not.toHaveTextContent('B · BACKUP')
    expect(node('x-b')).toHaveAccessibleName(/backup leg of input ts backup: standby, Backup service: Nova Tournament/)
  })

  it('draws the dashed chain of each backup service from the relations: the box on the input it feeds', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    expect(document.querySelector('[data-backup-box="nova"]')).toHaveTextContent('BACKUP SERVICE · Nova Tournament')
    expect(document.querySelector('[data-backup-box="jeo"]')).toHaveTextContent('BACKUP SERVICE · Jackpot')
    // Soccer's leg is an output: no input to hang a box on, the chip in the group is all there is.
    expect(document.querySelector('[data-backup-box="soccer"]')).toBeNull()
    expect(document.querySelector('[data-stub]:not([data-backup-box])')).toBeNull()
  })

  it('gives the box and its rows the room the layout counted', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    const ts = box('x-a:input_ts')
    const h = Number.parseFloat(ts.style.height)
    expect(h).toBeGreaterThan(54 + 2 * 52)
    expect(Number.parseFloat(leg(ts, 0).style.height)).toBe(52)
    const card = screen.getByRole('group', { name: 'xCoder 01' })
    const total = boxes().reduce((t, id) => t + Number.parseFloat(box(id).style.height), 0)
    expect(Number.parseFloat(card.style.height)).toBeGreaterThan(total)
  })

  it('lists the groups and their legs in "Path as text"', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    screen.getByRole('button', { name: 'Path as text' }).click()
    expect(await screen.findByText('Redundancy: Input TS backup, Floating · Always, state ok')).toBeInTheDocument()
    expect(screen.getByText('Leg: input B IN SRT caller :55012, backup, standby, Backup service: Nova Tournament')).toBeInTheDocument()
  })

  it('names the group states in the legend when the path has groups', async () => {
    await open(goldPlaza(), goldPlazaRelations())
    screen.getByText('Legend').click()
    expect(await screen.findByText('OK, ON BACKUP, REDUNDANCY LOST, BOTH LOST')).toBeInTheDocument()
    expect(screen.getByText('ALTERNATE ON AIR')).toBeInTheDocument()
  })
})

describe('the same-name main and backup stays simple', () => {
  it('draws no box: the input letter and the pills MAIN · ACTIVE and BACKUP · STANDBY, nothing else', async () => {
    await open(sameNameBackup())
    expect(boxes()).toEqual([])
    expect(pillTexts(node('in-m'))).toEqual(['A', 'MAIN · ACTIVE'])
    expect(pillTexts(node('in-k'))).toEqual(['B', 'BACKUP · STANDBY'])
    expect(node('in-k')).toHaveAttribute('data-standby', 'true')
  })

  it('shows a lost standby on the standby input only, and the main is not coloured', async () => {
    await open(sameNameBackup({ state: 'redundancy_lost', legs: { 1: { health: 'lost' } } }))
    expect(pillTexts(node('in-k'))).toEqual(['B', 'BACKUP · STANDBY', 'LOST'])
    expect(pillTexts(node('in-m'))).toEqual(['A', 'MAIN · ACTIVE'])
    expect(node('in-m')).toHaveAttribute('data-health', 'OK')
    // The state is a compact box (no rows): the legs are the inputs.
    const g = box('in-m:input_ts')
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('REDUNDANCY LOST')
    expect(g.querySelector('[data-leg]')).toBeNull()
  })
})

describe('the rules of the owner', () => {
  it('Floating on a backup: ON BACKUP with the INFO note of the rules, not a warning', async () => {
    const note = 'Floating: running on backup #1; that is how this mode works.'
    await open(sameNameBackup({ state: 'on_backup', carrying: [1], note }, { mode: 'Floating', activation: 'Always' }))
    const g = box('in-m:input_ts')
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('ON BACKUP')
    expect(g.querySelector('[data-group-state]')).toHaveAttribute('data-tone', 'info')
    expect(g.querySelector('[data-group-note]')).toHaveTextContent(note)
    expect(g.querySelector('[data-group-note]')).toHaveAttribute('data-tone', 'info')
    expect(g.querySelector('[data-group-state] svg')).toHaveAttribute('data-icon', 'info')
    expect(pillTexts(node('in-k'))).toEqual(['B', 'BACKUP · ACTIVE'])
    expect(pillTexts(node('in-m'))).toEqual(['A', 'MAIN · STANDBY'])
  })

  it('NonRevertive: the note says a manual revert is needed', async () => {
    await open(sameNameBackup({ state: 'on_backup', carrying: [1] }, { mode: 'NonRevertive' }))
    expect(box('in-m:input_ts').querySelector('[data-group-note]')).toHaveTextContent("it returns to the main only by a manual 'Revert to Main'")
  })

  it('Revertive on a backup is a WARNING, in words and with the warning shape', async () => {
    await open(sameNameBackup({ state: 'on_backup', carrying: [1], health: 'WARNING' }, { mode: 'Revertive' }))
    const g = box('in-m:input_ts')
    expect(g.querySelector('[data-group-state]')).toHaveAttribute('data-tone', 'warning')
    expect(g.querySelector('[data-group-state] svg')).toHaveAttribute('data-icon', 'triangle-alert')
    expect(g).toHaveAttribute('data-group-tone', 'warning')
  })

  it('BOTH LOST: the state and both legs say so, with the alarm shape', async () => {
    await open(manyBackups(1, { state: 'both_lost', legs: { 0: { health: 'lost' }, 1: { health: 'lost' } } }))
    const g = box('in-m:input_ts')
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('BOTH LOST')
    expect(g.querySelector('[data-group-state] svg')).toHaveAttribute('data-icon', 'octagon-x')
    expect(g).toHaveAttribute('data-group-tone', 'alarm')
    expect(pillTexts(node('in-b1'))).toContain('LOST')
    expect(pillTexts(node('in-m'))).toContain('LOST')
  })

  it('a state conflict is flagged (INFO) and the box is drawn so the flag is seen', async () => {
    await open(sameNameBackup({ conflict: true }))
    const g = box('in-m:input_ts')
    expect(g.querySelector('[data-group-flag="conflict"]')).toHaveTextContent('STATE CONFLICT')
    expect(g.querySelector('[data-group-flag="conflict"]')).toHaveAttribute('title', expect.stringContaining('disagree'))
  })

  it('a group with no state is neutral and never OK', async () => {
    // A leg in another service makes the group a box, so that it can say it has no state.
    await open(goldPlaza({ ts: null }), goldPlazaRelations())
    const g = box('x-a:input_ts')
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('NO STATE')
    expect(g.querySelector('[data-group-state]')).toHaveAttribute('data-tone', 'neutral')
    expect(g.querySelector('[data-group-state] svg')).toHaveAttribute('data-icon', 'circle-help')
    expect(g).toHaveAttribute('data-group-tone', 'neutral')
    expect(g.querySelector('[data-group-state]')?.textContent).not.toBe('OK')
    expect(leg(g, 0)).toHaveTextContent('ACTIVE')
    expect(leg(g, 0).querySelector('[data-tone]')).toHaveAttribute('data-tone', 'neutral')
  })

  it('a plain group with no state draws nothing but the pills on its inputs', async () => {
    await open(sameNameBackup(null))
    expect(boxes()).toEqual([])
    expect(pillTexts(node('in-m'))).toEqual(['A', 'MAIN · ACTIVE'])
  })

  it('N=3 backups: every leg is a pill on its input, BACKUP #n, the carrying one marked', async () => {
    await open(manyBackups(3, { state: 'on_backup', carrying: [2], note: 'Floating: running on backup #2; that is how this mode works.' }))
    expect(pillTexts(node('in-b1'))).toEqual(['B', 'BACKUP #1 · STANDBY'])
    expect(pillTexts(node('in-b2'))).toEqual(['C', 'BACKUP #2 · ACTIVE'])
    expect(pillTexts(node('in-b3'))).toEqual(['D', 'BACKUP #3 · STANDBY'])
  })

  it('a Mixed fallback leg carries the marker, and warns only when it carries', async () => {
    await open(manyBackups(3, { state: 'on_backup', carrying: [3], health: 'WARNING', fallback: true }, { mode: 'Mixed', activation: 'Always' }))
    expect(pillTexts(node('in-b3'))).toEqual(['D', 'BACKUP #3 · ACTIVE', 'FALLBACK'])
    expect(pillTexts(node('in-b2'))).toEqual(['C', 'BACKUP #2 · STANDBY'])
    expect(box('in-m:input_ts').querySelector('[data-group-flag="fallback"]')).toHaveTextContent('ON FALLBACK')
  })
})

describe('idle standby, inactive node, alternates, merge', () => {
  it('MEG Gridcast: the idle SRT backup is tagged IDLE and the group is OK', async () => {
    await open(megGridcastIdle())
    expect(pillTexts(node('in-k'))).toEqual(['B', 'BACKUP · STANDBY', 'IDLE'])
    expect(boxes()).toEqual([])
    expect(node('in-k')).toHaveAccessibleName(/standby, idle/i)
  })

  it('MUX 02, an inactive node: its sources are NOT IN USE, not lost', async () => {
    await open(mux02Idle())
    expect(pillTexts(node('in-m'))).toEqual(['A', 'MAIN · NOT IN USE'])
    expect(pillTexts(node('in-k'))).toEqual(['B', 'BACKUP · NOT IN USE'])
    expect(document.querySelector('[data-pill^="lost"]')).toBeNull()
  })

  it('a switched alternate is ALTERNATE ON AIR, an INFO pill, with the virtual alternate grey and "not in use"', async () => {
    await open(
      alternates({
        state: 'switched',
        carrying: [1],
        switched: true,
        note: 'program switched to alternate #1; a deliberate switch',
        onBackup: false,
        legs: { 0: { health: 'n/a' }, 2: { health: 'n/a' } },
      }),
    )
    const g = box('tc:svc_alternate')
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('ALTERNATE ON AIR')
    expect(g.querySelector('[data-group-state]')).toHaveAttribute('data-tone', 'info')
    expect(g).toHaveAttribute('data-group-tone', 'info')
    expect(leg(g, 1)).toHaveTextContent('ON AIR')
    expect(leg(g, 0)).toHaveTextContent('NOT IN USE')
    expect(leg(g, 2)).toHaveTextContent('virtual alternate')
    expect(leg(g, 2)).toHaveTextContent('VIRTUAL ALTERNATE')
    expect(leg(g, 2)).toHaveTextContent('NOT IN USE')
    expect(g.querySelector('[data-group-note]')).toHaveTextContent('a deliberate switch')
    // Never a warning anywhere in the group.
    expect(g.querySelector('[data-tone="warning"], [data-tone="alarm"]')).toBeNull()
    expect(pillTexts(node('in-alt'))).toEqual(['B', 'ALTERNATE #1 · ACTIVE'])
  })

  it('a merge group: every leg carries, nothing is "on backup"', async () => {
    await open(mergeGroup())
    const g = box('in-m:input_merge')
    expect(g.querySelector('[data-group-mode]')).toHaveTextContent('all legs carry (merge)')
    expect(g.querySelectorAll('[data-leg-carrying]')).toHaveLength(2)
    expect(g.querySelector('[data-group-state]')).toHaveTextContent('OK')
  })
})

describe('splice is not a failover', () => {
  it('draws the splice state as a pill on the output, INFO while it inserts, and never as a health', async () => {
    await open(splicing({}))
    const out = node('o-1')
    expect(pillTexts(out)).toContain('SPLICE: insertion')
    expect(out.querySelector('[data-pill^="splice:"]')).toHaveAttribute('title', expect.stringContaining('Insertion active'))
    expect(out).toHaveAttribute('data-health', 'OK')
    expect(out).toHaveAccessibleName(/splice Ad break A: insertion active/)
  })

  it('flags a group that is away from its main while a splice is in insertion', async () => {
    await open(splicing({}))
    expect(box('in-m:input_ts').querySelector('[data-group-flag="splice"]')).toHaveTextContent('MAY INTERRUPT SPLICE')
  })

  it('has no flag when the splice is on its primary, a grey pill, and a red mark for the last error', async () => {
    await open(splicing({ state: 'primary', lastError: 7 }))
    expect(pillTexts(node('o-1'))).toEqual(expect.arrayContaining(['SPLICE: primary', 'SPLICE ERROR 7']))
    expect(box('in-m:input_ts').querySelector('[data-group-flag="splice"]')).toBeNull()
  })

  it('an unknown splice state is a dashed pill that only says SPLICE', async () => {
    await open(splicing({ state: '' }))
    expect(pillTexts(node('o-1'))).toContain('SPLICE')
  })
})

describe('a path without groups is drawn as it always was', () => {
  it('keeps the stored role pill A · MAIN and the STANDBY pill, and draws no group', async () => {
    await open(mainBackupInput())
    expect(boxes()).toEqual([])
    expect(pillTexts(node('in-m'))).toEqual(['A · MAIN'])
    expect(pillTexts(node('in-k'))).toEqual(['B · BACKUP', 'STANDBY'])
    expect(document.querySelector('[data-pill^="splice"]')).toBeNull()
  })
})
