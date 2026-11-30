import type { PathHop, ServicePath } from '@/api/path'
import { alternates, goldPlaza, goldPlazaContext, goldPlazaRelations, inputUrl, inputUrlWithTs, manyBackups, megGridcastIdle, mergeGroup, mux02Idle, mux02StandbyDevice, muxOutputAlternate, sameNameBackup } from '@/test/groupFixtures'
import { buildGroups, fallbackPos, groupHeight, groupLines, legFact, legFactLabel, legPillsOf, noteOf, pathIsSplicing, type GroupView } from './groups'
import { pathAsText } from './model'

/*
 * The model of the redundancy groups of a hop (path schema v3): what a group box says, what each leg says, the owner rules
 * (Floating and NonRevertive are OK with an INFO note, Revertive warns, Mixed warns only on its fallback, a mode the device does
 * not report is no judgement, an alternate is switching and never a warning, a missing state is neutral and never OK).
 */

const hopOf = (p: ServicePath): PathHop => {
  const hop = p.stages[p.stages.length - 1]?.hops[0]
  if (!hop) throw new Error('no hop')
  return hop
}
const groupsOf = (p: ServicePath, relations = goldPlazaRelations(), splicing = false): GroupView[] => buildGroups(hopOf(p), { relations, splicing })
const only = (gs: GroupView[]): GroupView => {
  const g = gs[0]
  if (!g) throw new Error('no group')
  return g
}
const legOf = (g: GroupView, pos: number) => {
  const l = g.legs[pos]
  if (!l) throw new Error(`no leg ${String(pos)}`)
  return l
}

describe('The Gold Plaza after the fix: three group boxes in one lane', () => {
  const gs = groupsOf(goldPlaza())

  it('has the input TS group, the service alternate group and the output alternate group, in that order, all boxed and OK', () => {
    expect(gs.map((g) => g.level)).toEqual(['input_ts', 'svc_alternate', 'out_alternate'])
    expect(gs.map((g) => g.levelLabel)).toEqual(['Input TS backup', 'Service alternate', 'Output alternate'])
    expect(gs.every((g) => g.boxed && !g.compact && !g.simple)).toBe(true)
    expect(gs.map((g) => g.stateText)).toEqual(['OK', 'OK', 'OK'])
    expect(gs.every((g) => g.stateTone === 'ok')).toBe(true)
  })

  it('says the mode the device is configured with, and keeps the delays for the tooltip', () => {
    const ts = gs[0] as GroupView
    expect(ts.modeText).toBe('Floating · Always')
    expect(ts.modeTitle).toContain('Mode Floating')
    expect(ts.modeTitle).toContain('main to backup 0 s, backup to main 10 s')
    // A path stored before the output service's own serviceBackup was read has no policy on the output alternate: nothing is
    // said, nothing is judged (the scene then says PROGRAM SWITCH, the honest fallback).
    expect(gs[2]?.modeText).toBe('')
  })

  it('draws leg A carrying and leg B standby with the chip "Backup service: Nova Tournament"', () => {
    const ts = gs[0] as GroupView
    expect(legOf(ts, 0)).toMatchObject({ roleLabel: 'MAIN', letter: 'A', label: 'IN SRT caller :25011', carrying: true, nodeId: 'x-a' })
    expect(legOf(ts, 0).status).toMatchObject({ text: 'CARRYING', tone: 'ok' })
    expect(legOf(ts, 1)).toMatchObject({ roleLabel: 'BACKUP', letter: 'B', carrying: false, external: true, nodeId: 'x-b' })
    expect(legOf(ts, 1).status.text).toBe('STANDBY')
    expect(legOf(ts, 1).chip).toMatchObject({ text: 'Backup service: Nova Tournament', serviceId: 'nova' })
  })

  it('has Jackpot and Soccer as the standby of the other two groups, each with its chip', () => {
    expect(legOf(gs[1] as GroupView, 1).chip).toMatchObject({ text: 'Backup service: Jackpot', serviceId: 'jeo' })
    expect(legOf(gs[1] as GroupView, 1)).toMatchObject({ letter: 'C', nodeId: 'x-c' })
    const out = gs[2] as GroupView
    expect(legOf(out, 1).chip).toMatchObject({ text: 'Backup service: Soccer', serviceId: 'soccer' })
    // The output is not an input of the hop: its legs are rows of the box only.
    expect(legOf(out, 0).nodeId).toBeUndefined()
    expect(legOf(out, 0).label).toBe('The Gold Plaza (processed)')
  })

  it('names the lane when the hop has one (only shown when there are several)', () => {
    expect(gs.every((g) => g.laneLabel === undefined)).toBe(true)
  })

  it('shows what is known of the sender when no relation names the other service, and never claims the redundancy is lost for it', () => {
    const none = groupsOf(goldPlaza(), [])
    expect(legOf(none[0] as GroupView, 1).chip?.text).toBe('From Source OUT SRT :26010')
    expect(none.map((g) => g.stateText)).toEqual(['OK', 'OK', 'OK'])
    const p = goldPlaza()
    const leg = hopOf(p).groups?.[0]?.legs[1]
    if (leg) delete leg.candidates
    expect(legOf(groupsOf(p, [])[0] as GroupView, 1).chip?.text).toBe('Sender not found')
  })

  it('names an alternate programme for a leg whose relation says so', () => {
    const rels = goldPlazaRelations().map((r) => (r.serviceId === 'jeo' ? { ...r, legRole: 'alternate' } : r))
    expect(legOf(groupsOf(goldPlaza(), rels)[1] as GroupView, 1).chip?.text).toBe('Alternate programme: Jackpot')
  })

  it('matches a relation to the group of its level, so one source that is a leg of two groups gets its own service', () => {
    const rels = goldPlazaRelations().map((r) => (r.serviceId === 'jeo' ? { ...r, level: 'out_alternate' } : r))
    // Jackpot's relation is now an output-alternate one: the service alternate group does not claim it.
    expect(legOf(groupsOf(goldPlaza(), rels)[1] as GroupView, 1).chip?.text).toBe('From Source OUT UDP 233.30.1.4:50000')
  })

  it('has the same sentence for a screen reader on the box and on each leg', () => {
    const ts = gs[0] as GroupView
    expect(ts.sentence).toBe('Input TS backup, Floating · Always, state ok')
    expect(legOf(ts, 1).sentence).toBe('input B IN SRT caller :55012, backup, standby, Backup service: Nova Tournament')
  })
})

describe('the same-name main and backup stays simple', () => {
  it('draws no box in a normal state: only the input letter and the pills MAIN · ACTIVE and BACKUP · STANDBY', () => {
    const g = only(groupsOf(sameNameBackup()))
    expect(g).toMatchObject({ simple: true, boxed: false, compact: false })
    expect(legPillsOf(g, legOf(g, 0)).map((p) => p.text)).toEqual(['MAIN · ACTIVE'])
    expect(legPillsOf(g, legOf(g, 1)).map((p) => p.text)).toEqual(['BACKUP · STANDBY'])
    expect(legOf(g, 0).letter).toBe('A')
    expect(legOf(g, 1).letter).toBe('B')
    expect(groupHeight(g, 300)).toBe(0)
  })

  it('draws no box without a state either (neutral, but nothing to tell)', () => {
    const g = only(groupsOf(sameNameBackup(null)))
    expect(g.boxed).toBe(false)
    expect(g.stateKind).toBe('none')
  })

  it('is a compact box (the state and the note, no rows) once it is not normal', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'redundancy_lost', legs: { 1: { health: 'lost' } } })))
    expect(g).toMatchObject({ simple: true, boxed: true, compact: true, stateText: 'REDUNDANCY LOST', stateTone: 'warning' })
    expect(legPillsOf(g, legOf(g, 1)).map((p) => p.text)).toEqual(['BACKUP · STANDBY', 'LOST'])
  })

  it('shows the lost standby on the standby leg and leaves the main as it is', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'redundancy_lost', legs: { 1: { health: 'lost' } } })))
    expect(legOf(g, 0).status).toMatchObject({ text: 'CARRYING', tone: 'ok' })
    expect(legOf(g, 1).status).toMatchObject({ text: 'STANDBY · LOST', tone: 'warning' })
    expect(legPillsOf(g, legOf(g, 0)).map((p) => p.text)).toEqual(['MAIN · ACTIVE'])
  })
})

describe('the rules of the owner, in words', () => {
  it('Floating on a backup is OK with the INFO note of the rules', () => {
    const note = "Floating: running on backup #1; that is how this mode works."
    const g = only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [1], note }, { mode: 'Floating', activation: 'Always' })))
    expect(g).toMatchObject({ stateText: 'ON BACKUP', stateTone: 'info', note, noteTone: 'info' })
    expect(g.stateTitle).toContain('that is how this mode works')
    expect(legOf(g, 1).status).toMatchObject({ text: 'CARRYING', tone: 'ok' })
    expect(legOf(g, 0).status.text).toBe('STANDBY')
  })

  it('works the note out from the mode when the server leaves it out of an OK group on a backup', () => {
    const on = (policy: { mode: string }) => only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [1] }, policy)))
    expect(on({ mode: 'Floating' }).note).toBe('Floating: running on backup #1; that is how this mode works.')
    expect(on({ mode: 'NonRevertive' }).note).toBe(
      "NonRevertive: running on backup #1; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark).",
    )
    expect(on({ mode: 'Mixed' }).note).toBe('Mixed: running on regular backup #1.')
    // A mode the device did not report is no judgement, and is said so.
    expect(on({ mode: '' }).note).toBe('Redundancy mode not reported by the device: running on backup #1.')
    expect(on({ mode: 'NonRevertive' }).noteTone).toBe('info')
  })

  it('does not make up a note for Revertive: it is the WARNING that says it', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [1], health: 'WARNING' }, { mode: 'Revertive' })))
    expect(g).toMatchObject({ stateText: 'ON BACKUP', stateTone: 'warning' })
    expect(g.note).toBeUndefined()
    expect(g.stateTitle).toContain('should return to the main')
  })

  it('uses the note the server sends as it is, over the one worked out here', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [1], note: 'server text' }, { mode: 'Floating' })))
    expect(g.note).toBe('server text')
  })

  it('says what a lost carrying leg means in the words of the rules', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'carrying_lost', legs: { 0: { health: 'lost' } } })))
    expect(g).toMatchObject({ stateText: 'CARRYING LEG LOST', stateTone: 'warning' })
    expect(g.note).toBe('The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup.')
    expect(legOf(g, 0).status).toMatchObject({ text: 'CARRYING · LOST', tone: 'warning' })
  })

  it('marks the fallback leg of a Mixed group and warns only there', () => {
    const regular = only(groupsOf(manyBackups(3, { state: 'on_backup', carrying: [2], note: 'Mixed: running on regular backup #2.' }, { mode: 'Mixed' })))
    expect(regular.legs.map((l) => l.fallback)).toEqual([false, false, false, true])
    expect(regular).toMatchObject({ stateTone: 'info', note: 'Mixed: running on regular backup #2.' })
    expect(regular.flags).toEqual([])
    const fallback = only(groupsOf(manyBackups(3, { state: 'on_backup', carrying: [3], health: 'WARNING', fallback: true }, { mode: 'Mixed' })))
    expect(fallback.stateTone).toBe('warning')
    expect(fallback.flags.map((f) => f.id)).toEqual(['fallback'])
    expect(legOf(fallback, 3)).toMatchObject({ fallback: true, carrying: true })
    expect(legPillsOf(fallback, legOf(fallback, 3)).map((p) => [p.text, p.tone])).toContainEqual(['FALLBACK', 'warning'])
  })

  it('has no fallback in a Mixed group with fewer than two backups, or in another mode', () => {
    expect(fallbackPos({ policy: { mode: 'Mixed' }, legs: hopOf(manyBackups(1)).groups?.[0]?.legs ?? [] })).toBe(-1)
    expect(fallbackPos({ policy: { mode: 'Floating' }, legs: hopOf(manyBackups(3)).groups?.[0]?.legs ?? [] })).toBe(-1)
    expect(fallbackPos({ policy: { mode: 'mixed' }, legs: hopOf(manyBackups(3)).groups?.[0]?.legs ?? [] })).toBe(3)
  })

  it('a missing state is neutral and never OK', () => {
    const g = only(groupsOf(manyBackups(2, null)))
    expect(g).toMatchObject({ stateKind: 'none', stateText: 'NO STATE', stateTone: 'neutral', tone: 'neutral' })
    expect(g.stateText).not.toMatch(/OK/)
    expect(g.legs.map((l) => l.status.tone)).toEqual(['neutral', 'neutral', 'neutral'])
    expect(g.sentence).toContain('state no state')
  })

  it('an unknown state is neutral, not OK, and says the monitor cannot tell', () => {
    const g = only(groupsOf(manyBackups(1, { state: 'unknown', health: 'UNKNOWN', legs: { 0: { health: 'unknown' }, 1: { health: 'unknown' } } })))
    expect(g).toMatchObject({ stateText: 'UNKNOWN', stateTone: 'neutral' })
    expect(g.stateTitle).toContain('cannot tell')
  })
})

describe('several backups', () => {
  it('numbers up to seven backups and shows which one carries', () => {
    const p = manyBackups(7, { state: 'on_backup', carrying: [3], note: 'Floating: running on backup #3; that is how this mode works.' })
    const g = only(groupsOf(p))
    expect(g.legs.map((l) => l.roleLabel)).toEqual(['MAIN', ...Array.from({ length: 7 }, (_, i) => `BACKUP #${String(i + 1)}`)])
    expect(g.legs.filter((l) => l.carrying).map((l) => l.roleLabel)).toEqual(['BACKUP #3'])
    expect(g.legs.map((l) => l.letter)).toEqual(['A', 'B', 'C', 'D', 'E', 'F', 'G', 'H'])
    expect(g.legs.filter((l) => !l.carrying).every((l) => l.status.text === 'STANDBY')).toBe(true)
  })

  it('does not number the only backup', () => {
    expect(only(groupsOf(manyBackups(1))).legs.map((l) => l.roleLabel)).toEqual(['MAIN', 'BACKUP'])
  })

  it('lists every leg: a group box is as tall as its rows', () => {
    // A group with a leg in another service is not plain: its rows are drawn.
    const external = (n: number) => {
      const p = manyBackups(n)
      const l = hopOf(p).groups?.[0]?.legs[1]
      if (l) l.upstream = 'external'
      return only(groupsOf(p))
    }
    const three = external(3)
    const seven = external(7)
    expect(groupHeight(seven, 300) - groupHeight(three, 300)).toBe(4 * 52)
  })
})

describe('lost legs', () => {
  it('BOTH LOST: both legs red, the state is the alarm', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'both_lost', carrying: [0], legs: { 0: { health: 'lost' }, 1: { health: 'lost' } } })))
    expect(g).toMatchObject({ stateText: 'BOTH LOST', stateTone: 'alarm', tone: 'alarm' })
    expect(g.legs.map((l) => [l.status.text, l.status.tone])).toEqual([
      ['CARRYING · LOST', 'alarm'],
      ['STANDBY · LOST', 'alarm'],
    ])
  })

  it('says ALL LOST when the group has more than two legs', () => {
    const g = only(groupsOf(manyBackups(2, { state: 'both_lost', legs: { 0: { health: 'lost' }, 1: { health: 'lost' }, 2: { health: 'lost' } } })))
    expect(g.stateText).toBe('ALL LOST')
  })

  it('a lost standby is amber on the standby leg only', () => {
    const g = only(groupsOf(manyBackups(2, { state: 'redundancy_lost', legs: { 2: { health: 'lost' } } })))
    expect(g.legs.map((l) => l.status.tone)).toEqual(['ok', 'neutral', 'warning'])
  })
})

describe('state conflict and unknown legs', () => {
  it('flags a conflict between the device selection and the gauge (INFO)', () => {
    const g = only(groupsOf(sameNameBackup({ conflict: true })))
    expect(g.flags).toEqual([expect.objectContaining({ id: 'conflict', text: 'STATE CONFLICT', tone: 'info' })])
    // A group with a flag is no longer plain: it is drawn, so the flag is seen.
    expect(g.boxed).toBe(true)
  })

  it('says the main is only assumed when the device gave no signal', () => {
    const g = only(groupsOf(sameNameBackup({ activeKnown: false, basis: 'inferred' })))
    expect(g.flags.map((f) => f.id)).toEqual(['inferred'])
    expect(g.legs.map((l) => l.carrying)).toEqual([true, false])
  })

  it('says the group is on a backup but the leg is not known', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [], onBackup: true, activeKnown: false, basis: 'gauge', health: 'OK' })))
    expect(g.stateText).toBe('ON BACKUP')
    expect(g.flags.map((f) => f.id)).toEqual(['leg-unknown'])
    expect(g.legs.every((l) => !l.carrying && l.status.text === 'UNKNOWN')).toBe(true)
    expect(legPillsOf(g, legOf(g, 0)).map((p) => p.text)).toEqual(['MAIN'])
  })

  it('treats a Go nil slice (null) as no active leg and no leg states', () => {
    const p = sameNameBackup({ noActive: true })
    const s = hopOf(p).groups?.[0]?.state
    if (s) s.legs = null
    const g = only(groupsOf(p))
    expect(g.legs.map((l) => l.carrying)).toEqual([false, false])
  })
})

describe('alternates are program switching, never a warning', () => {
  it('an alternate on air is ALTERNATE ON AIR (INFO); the main is not in use; the virtual alternate is grey', () => {
    const g = only(
      groupsOf(
        alternates({
          state: 'switched',
          carrying: [1],
          switched: true,
          note: 'program switched to alternate #1; a deliberate switch',
          onBackup: false,
          legs: { 0: { health: 'n/a' }, 2: { health: 'n/a' } },
        }),
      ),
    )
    expect(g).toMatchObject({ stateText: 'ALTERNATE ON AIR', stateTone: 'info', note: 'program switched to alternate #1; a deliberate switch' })
    expect(g.legs.map((l) => [l.roleLabel, l.status.text, l.status.tone])).toEqual([
      ['MAIN', 'NOT IN USE', 'neutral'],
      ['ALTERNATE #1', 'ON AIR', 'info'],
      ['VIRTUAL ALTERNATE', 'NOT IN USE', 'neutral'],
    ])
    expect(legOf(g, 2)).toMatchObject({ virtual: true, notInUse: true, label: 'virtual alternate' })
    expect(g.flags).toEqual([])
  })

  it('an alternate that is not on air is not in use, never lost', () => {
    const g = only(groupsOf(alternates({ legs: { 1: { health: 'n/a' }, 2: { health: 'n/a' } } })))
    expect(g.stateText).toBe('OK')
    expect(g.legs.map((l) => l.status.text)).toEqual(['CARRYING', 'NOT IN USE', 'NOT IN USE'])
    expect(g.legs.some((l) => l.status.tone === 'warning' || l.status.tone === 'alarm')).toBe(false)
  })

  it('does not draw an alternate group as simple, even when its legs are in the service', () => {
    expect(only(groupsOf(alternates())).simple).toBe(false)
  })
})

describe('idle standbys and inactive nodes', () => {
  it('MEG Gridcast: the idle SRT backup is OK, tagged IDLE, and is not a loss', () => {
    const g = only(groupsOf(megGridcastIdle()))
    expect(g.stateText).toBe('OK')
    expect(legOf(g, 1)).toMatchObject({ idle: true, status: { text: 'STANDBY · IDLE', tone: 'neutral' } })
    expect(legPillsOf(g, legOf(g, 1)).map((p) => p.text)).toEqual(['BACKUP · STANDBY', 'IDLE'])
    expect(legOf(g, 1).reasons).toEqual(['standby idle (activation Auto)'])
    expect(g.modeText).toBe('Floating · Auto')
  })

  it('MUX 02, an inactive HA node: its sources are not in use, and say nothing is lost', () => {
    const g = only(groupsOf(mux02Idle()))
    expect(g.legs.every((l) => l.notInUse && l.status.text === 'NOT IN USE')).toBe(true)
    expect(g.legs.every((l) => l.health === 'n/a')).toBe(true)
    expect(g.flags.map((f) => f.id)).toEqual(['inferred'])
    expect(legPillsOf(g, legOf(g, 0)).map((p) => p.text)).toEqual(['MAIN · NOT IN USE'])
  })

  it('MUX 02 of HD MPEG4 02 (lab 2026-11-22): the standby device uses its main, says so, and still judges nothing', () => {
    const g = only(groupsOf(mux02StandbyDevice(), []))
    expect(g.stateText).toBe('OK')
    expect(g.legs.map((l) => [l.roleLabel, l.carrying, l.notInUse, l.standbyDevice, l.selected, l.status.text, l.status.tone])).toEqual([
      ['MAIN', false, true, true, true, 'IN USE (STANDBY DEVICE)', 'neutral'],
      ['BACKUP', false, true, true, false, 'STANDBY (STANDBY DEVICE)', 'neutral'],
    ])
    expect(legOf(g, 0).status.title).toMatch(/inactive node of an HA pair/)
    expect(legOf(g, 0).status.title).toMatch(/nothing from this device is on air/)
    expect(legPillsOf(g, legOf(g, 0)).map((p) => p.text)).toEqual(['MAIN · IN USE (STANDBY DEVICE)'])
    expect(legPillsOf(g, legOf(g, 1)).map((p) => p.text)).toEqual(['BACKUP · STANDBY (STANDBY DEVICE)'])
    expect(legPillsOf(g, legOf(g, 0))[0]?.tone).toBe('standby')
    expect(g.legs.some((l) => l.health === 'lost' || l.status.tone === 'warning' || l.status.tone === 'alarm')).toBe(false)
  })

  it('a standby device whose selector is on its backup, and one that says nothing', () => {
    const onBackup = only(groupsOf(mux02StandbyDevice(1), []))
    expect(onBackup.legs.map((l) => l.status.text)).toEqual(['STANDBY (STANDBY DEVICE)', 'IN USE (STANDBY DEVICE)'])
    const silent = only(groupsOf(mux02StandbyDevice(-1), []))
    expect(silent.legs.map((l) => l.status.text)).toEqual(['STANDBY (STANDBY DEVICE)', 'STANDBY (STANDBY DEVICE)'])
  })

  it('the active device of the pair (MUX 01) and a device with no pair keep their words', () => {
    const mux01 = only(groupsOf(muxOutputAlternate({ backupIssue: 'degraded', health: 'WARNING', legs: { 1: { health: 'degraded' } } }), []))
    expect(mux01.legs.map((l) => [l.status.text, l.standbyDevice, l.selected])).toEqual([
      ['CARRYING', false, false],
      ['STANDBY · DEGRADED', false, false],
    ])
    const revertiveOnBackup = only(groupsOf(muxOutputAlternate({ state: 'on_backup', carrying: [1] }), []))
    expect(revertiveOnBackup.legs.map((l) => l.status.text)).toEqual(['STANDBY', 'CARRYING'])
  })
})

describe('merge groups', () => {
  it('draws every leg as carrying', () => {
    const g = only(groupsOf(mergeGroup()))
    expect(g).toMatchObject({ boxed: true, simple: false, modeText: 'all legs carry (merge)' })
    expect(g.legs.map((l) => [l.roleLabel, l.carrying, l.status.text])).toEqual([
      ['MAIN', true, 'CARRYING'],
      ['MERGED', true, 'CARRYING'],
    ])
  })

  it('one stream lost is a redundancy warning on that leg', () => {
    const g = only(groupsOf(mergeGroup({ state: 'redundancy_lost', carrying: [0, 1], legs: { 1: { health: 'lost' } } })))
    expect(g.stateText).toBe('REDUNDANCY LOST')
    expect(legOf(g, 1).status).toMatchObject({ text: 'CARRYING · LOST' })
  })
})

describe('splice is not a failover', () => {
  it('flags a group that is away from its main while a splice is in insertion, and only then', () => {
    const away = { state: 'on_backup' as const, carrying: [1], note: 'Floating: running on backup #1; that is how this mode works.' }
    expect(only(groupsOf(sameNameBackup(away), [], true)).flags.map((f) => f.id)).toEqual(['splice'])
    expect(only(groupsOf(sameNameBackup(away), [], false)).flags).toEqual([])
    expect(only(groupsOf(sameNameBackup(), [], true)).flags).toEqual([])
  })

  it('reads the splice state of the outputs of the path', () => {
    const p = sameNameBackup()
    expect(pathIsSplicing(p)).toBe(false)
    const out = hopOf(p).outputs[0]
    if (!out) throw new Error('fixture')
    out.splice = [{ serviceEntityId: 's', name: 'Ad', mode: 'AdInsertion', state: 'primary', observedAt: '' }]
    expect(pathIsSplicing(p)).toBe(false)
    out.splice[0] = { ...out.splice[0], state: 'insertion' } as NonNullable<typeof out.splice>[number]
    expect(pathIsSplicing(p)).toBe(true)
  })
})

describe('"Path as text" and the heights', () => {
  it('lists a group and its legs, and adds nothing to a path without groups', () => {
    const lines = pathAsText(goldPlaza(), goldPlazaContext()).flatMap((h) => h.lines)
    expect(lines).toContain('Redundancy: Input TS backup, Floating · Always, state ok')
    expect(lines).toContain('Leg: input B IN SRT caller :55012, backup, standby, Backup service: Nova Tournament')
    expect(lines).toContain('Redundancy: Output alternate, state ok')
    const plain = sameNameBackup()
    for (const h of plain.stages) for (const hop of h.hops) delete hop.groups
    expect(pathAsText(plain).flatMap((h) => h.lines).some((l) => l.startsWith('Redundancy:') || l.startsWith('Leg:'))).toBe(false)
    expect(groupLines([])).toEqual([])
  })

  it('counts the room a note takes from the text and the width', () => {
    const g = only(groupsOf(sameNameBackup({ state: 'on_backup', carrying: [1] }, { mode: 'NonRevertive' })))
    const wide = groupHeight(g, 800)
    const narrow = groupHeight(g, 240)
    expect(narrow).toBeGreaterThan(wide)
    expect(noteOf({ ...(hopOf(sameNameBackup()).groups?.[0] as NonNullable<PathHop['groups']>[number]) }, new Set([1]))).toBeUndefined()
  })

  it('has no groups for a hop that has none', () => {
    const p = sameNameBackup()
    delete hopOf(p).groups
    expect(groupsOf(p)).toEqual([])
  })
})

describe('A backup that is lost or degraded (state.backupIssue, the feed of the leg)', () => {
  const ts = (p: ServicePath) => groupsOf(p)[0] as GroupView

  it('says BACKUP DEGRADED, a warning, when the Nova transcode is in WARNING; the main is untouched', () => {
    const g = ts(goldPlaza({ nova: 'WARNING' }))
    expect(g).toMatchObject({ stateText: 'BACKUP DEGRADED', stateTone: 'warning', tone: 'warning', backupIssue: 'degraded', issueText: 'Transcode WARNING' })
    expect(g.stateTitle).toContain('Transcode WARNING')
    expect(legOf(g, 0).status).toMatchObject({ text: 'CARRYING', tone: 'ok' })
    expect(legOf(g, 1).status).toMatchObject({ text: 'STANDBY · DEGRADED', tone: 'warning' })
    expect(legOf(g, 1).feedProblem).toEqual({ label: 'Transcode', health: 'WARNING' })
    expect(g.sentence).toContain('state backup degraded')
    expect(g.sentence).toContain('Transcode WARNING')
    expect(legOf(g, 1).sentence).toContain('Transcode WARNING')
    expect(g.boxed).toBe(true)
  })

  it('says BACKUP LOST, still only a warning, when the transcode is in ALARM', () => {
    const g = ts(goldPlaza({ nova: 'ALARM' }))
    expect(g).toMatchObject({ stateText: 'BACKUP LOST', stateTone: 'warning', tone: 'warning', backupIssue: 'lost', stateKind: 'redundancy_lost', issueText: 'Transcode ALARM' })
    expect(legOf(g, 1).status.text).toBe('STANDBY · LOST')
    expect(legOf(g, 0).status.tone).toBe('ok')
  })

  it('leaves the other groups of The Gold Plaza alone, and says nothing without the issue', () => {
    const gs = groupsOf(goldPlaza({ nova: 'WARNING' }))
    expect(gs.slice(1).map((g) => g.stateText)).toEqual(['OK', 'OK'])
    const plain = ts(goldPlaza())
    expect(plain.backupIssue).toBeUndefined()
    expect(plain.issueText).toBeUndefined()
    expect(plain.stateText).toBe('OK')
  })

  it('carries the feed of the leg, and nothing for an older server that sends none', () => {
    const g = ts(goldPlaza())
    expect(legOf(g, 1).feed?.nodes.map((n) => n.label)).toEqual(['IN SDI 2', 'Transcode', 'OUT SRT :26010'])
    expect(legOf(g, 1).sender).toEqual({ device: 'Source', output: 'OUT SRT :26010' })
    expect(legOf(g, 1).programme).toBe('Nova Tournament')
    expect(legOf(g, 0).feed).toBeUndefined()
    const old = ts(goldPlaza({ noFeed: true }))
    expect(legOf(old, 1).feed).toBeUndefined()
    expect(legOf(old, 1).sender).toEqual({ device: 'Source', output: 'OUT SRT :26010' })
  })

  it('keeps ON BACKUP (info) and adds a warning flag when another standby is not healthy', () => {
    const p = goldPlaza({ ts: { state: 'on_backup', carrying: [1], backupIssue: 'degraded' } })
    const g = ts(p)
    expect(g.stateText).toBe('ON BACKUP')
    expect(g.flags.map((f) => f.text)).toContain('BACKUP DEGRADED')
    expect(g.flags.find((f) => f.id === 'backup-issue')?.tone).toBe('warning')
  })

  it('draws a pill DEGRADED on the input of a degraded standby', () => {
    const g = ts(goldPlaza({ nova: 'WARNING' }))
    expect(legPillsOf(g, legOf(g, 1)).map((p) => p.text)).toContain('DEGRADED')
  })
})

describe('the output alternate group shows the failover mode of its output service, like the other levels', () => {
  const outOf = (o: Parameters<typeof goldPlaza>[0]) => groupsOf(goldPlaza(o))[2] as GroupView

  it('says the mode and keeps the delays for the tooltip (NonRevertive 0 s / 10 s, the defaults of the device)', () => {
    const out = outOf({ outPolicy: { mode: 'NonRevertive', delayMainToBackupS: 0, delayBackupToMainS: 10 } })
    expect(out).toMatchObject({ level: 'out_alternate', modeText: 'NonRevertive', stateText: 'OK', stateTone: 'ok' })
    expect(out.modeTitle).toBe('Mode NonRevertive; switch delays: main to backup 0 s, backup to main 10 s')
  })

  it.each(['Floating', 'Revertive', 'Mixed'])('says %s as the mode of the output group, with no judgement of its own while the main is on air', (mode) => {
    const out = outOf({ outPolicy: { mode, delayMainToBackupS: 3, delayBackupToMainS: 45 } })
    expect(out.modeText).toBe(mode)
    expect(out.modeTitle).toContain(`Mode ${mode}`)
    expect(out.modeTitle).toContain('main to backup 3 s, backup to main 45 s')
    expect(out).toMatchObject({ stateText: 'OK', stateTone: 'ok', tone: 'ok' })
    expect(out.note).toBeUndefined()
  })

  it('does not say a delay the device did not report as 0', () => {
    const out = outOf({ outPolicy: { mode: 'Floating' } })
    expect(out.modeText).toBe('Floating')
    expect(out.modeTitle).toBe('Mode Floating')
  })

  it('the same owner rules as the other levels when the group runs on the Soccer backup', () => {
    const onBackup = (mode: string | undefined, extra: object = {}) =>
      outOf({ outPolicy: mode === undefined ? {} : { mode }, out: { state: 'on_backup', carrying: [1], ...extra } })
    // Floating and NonRevertive are OK with the INFO note of the mode; the server's note is used as it is, else the same text is worked out here.
    expect(onBackup('Floating')).toMatchObject({ stateTone: 'info', note: 'Floating: running on backup #1; that is how this mode works.' })
    expect(onBackup('NonRevertive').note).toMatch(/^NonRevertive: running on backup #1; it returns to the main only by a manual 'Revert to Main'/)
    // Revertive on a backup is a WARNING: the server says so in the health, the box follows it.
    expect(onBackup('Revertive', { health: 'WARNING' })).toMatchObject({ stateTone: 'warning', tone: 'warning' })
    // A device that reports no mode: no judgement, said once in the note.
    expect(onBackup(undefined).note).toBe('Redundancy mode not reported by the device: running on backup #1.')
  })

  it('has no failover mode without a policy: an older stored path is drawn as before', () => {
    const out = outOf({})
    expect(out).toMatchObject({ modeText: '', stateText: 'OK' })
    expect(out.modeTitle).toContain('alternates alone are program switching')
  })
})

describe('the URLs of an ABR2TS source are a passive group', () => {
  const g4 = only(groupsOf(inputUrl(4)))

  it('lists the URLs and judges nothing: no box, no state words, no mode, no role, no on-air or standby word', () => {
    expect(g4).toMatchObject({ level: 'input_url', passive: true, boxed: false, compact: false, simple: false, stateKind: 'none', modeText: '', urls: { configured: 4, of: 4 } })
    expect(g4.flags).toEqual([])
    expect(groupHeight(g4, 300)).toBe(0)
    expect(g4.legs.map((l) => l.urlLabel)).toEqual(['Main URL', 'Backup URL', 'Secondary main URL (backup CDN)', 'Secondary backup URL (backup CDN)'])
    expect(g4.legs.every((l) => !l.carrying && !l.notInUse && l.health === undefined && l.chip === undefined)).toBe(true)
    expect(g4.legs.map((l) => l.url)).toEqual(g4.legs.map((_, i) => expect.stringContaining(`https://cdn${String(i + 1)}.example.com/`) as string))
    expect(g4.legs[0]?.url).toContain('token=***')
  })

  it('ignores a state and an active leg the server should not send', () => {
    const p = inputUrl(4)
    const grp = hopOf(p).groups?.[0]
    if (!grp) throw new Error('no group')
    grp.state = { groupId: grp.id, state: 'on_backup', active: [1], activeKnown: true, basis: 'rest', onBackup: true, redundancyLost: false, protected: false, health: 'WARNING', legs: null, program: 0 }
    const g = only(groupsOf(p))
    expect(g.stateKind).toBe('none')
    expect(g.legs.every((l) => !l.carrying)).toBe(true)
    expect(g.sentence).toBe('Input URLs: 4 URLs')
  })

  it('puts one neutral pill on the source: 4 URLs, or URLs 2/4 when fewer are set', () => {
    expect(g4.legs.flatMap((l) => legPillsOf(g4, l)).map((x) => [x.text, x.tone])).toEqual([['4 URLs', 'neutral']])
    const g2 = only(groupsOf(inputUrl(2)))
    expect(g2.urls).toEqual({ configured: 2, of: 4 })
    expect(g2.legs.flatMap((l) => legPillsOf(g2, l)).map((x) => x.text)).toEqual(['URLs 2/4'])
    expect(g2.legs.flatMap((l) => legPillsOf(g2, l))[0]?.title).toBe('2 of the 4 possible URLs are configured: main, backup, secondary main (backup CDN), secondary backup (backup CDN)')
  })

  it('has a row per URL for the details panel, labelled by role and valued by the URL as sent', () => {
    expect(g4.legs.map((l) => [legFactLabel(g4, l), legFact(g4, l)])).toEqual(g4.legs.map((l) => [l.urlLabel, l.url]))
    expect(g4.legs.map((l) => l.sentence).join(' ')).not.toMatch(/carrying|standby|active|inferred|on air/i)
  })

  it('says the URLs in the text of the path, without leg states', () => {
    const lines = groupLines([g4])
    expect(lines[0]).toBe('Input URLs: 4 URLs')
    expect(lines.slice(1)).toHaveLength(4)
    expect(lines.join('\n')).not.toMatch(/state|mode|carrying|standby|switch/i)
    expect(pathAsText(inputUrl(4)).flatMap((h) => h.lines).some((l) => l.startsWith('Main URL: https://cdn1.example.com/'))).toBe(true)
  })

  it('keeps a TS group beside it a normal group: the URLs list, the TS group switches', () => {
    const gs = groupsOf(inputUrlWithTs(4))
    expect(gs.map((g) => [g.level, g.passive, g.boxed])).toEqual([['input_ts', false, false], ['input_url', true, false]])
  })
})
