import type { RedundancyAction } from '@/api/actions'
import { actionFixture } from '@/test/fakeActionsApi'
import { goldPlaza, twoChains } from '@/test/groupFixtures'
import { liveCarrying, staleActions } from './liveActions'

const owner = { entityId: 'x-m', kind: 'source', label: 'IN UDP 233.30.1.3:50000' }
const MAIN = { role: 'main' as const, label: 'IN UDP 233.30.1.3:50000', entityId: 'x-m' }
const BACKUP = { role: 'backup' as const, label: 'IN UDP 233.30.1.4:50000', entityId: 'x-b' }
const act = (id: string, to: RedundancyAction['to'], patch: Partial<RedundancyAction> = {}) =>
  actionFixture({ id, title: id, vdcmId: 'v-xc', vdcmName: 'xCoder 01', entity: owner, from: to === MAIN ? BACKUP : MAIN, to, ...patch })

describe('liveCarrying: the leg an action goes to, by the live path', () => {
  const backup = twoChains({ state: 'on_backup', carrying: [1] })
  it('says which of the two inputs carries', () => {
    expect(liveCarrying(backup, act('m', MAIN))).toBe(false)
    expect(liveCarrying(backup, act('b', BACKUP))).toBe(true)
    expect(liveCarrying(twoChains(), act('m', MAIN))).toBe(true)
  })

  it('does not guess: no path, no group state, a device or a leg the path does not have', () => {
    expect(liveCarrying(undefined, act('m', MAIN))).toBeUndefined()
    expect(liveCarrying(twoChains(null), act('m', MAIN))).toBeUndefined()
    expect(liveCarrying(twoChains({ state: 'unknown', activeKnown: false, noActive: true, carrying: [] }), act('m', MAIN))).toBeUndefined()
    expect(liveCarrying(backup, act('m', MAIN, { vdcmId: 'v-other' }))).toBeUndefined()
    expect(liveCarrying(backup, act('m', { role: 'backup', label: 'IN x', entityId: 'nowhere' }))).toBeUndefined()
  })

  it('reads the group of the level the action switches in', () => {
    const gp = goldPlaza({ svc: { state: 'on_backup', carrying: [1] } })
    const svc = (to: RedundancyAction['to']) => act('s', to, { level: 'processing', entity: { entityId: 'tc', kind: 'block', label: 'Transcode' } })
    expect(liveCarrying(gp, svc({ role: 'alternate', label: 'IN UDP 233.30.1.4:50000', entityId: 'x-c' }))).toBe(true)
    expect(liveCarrying(gp, svc({ role: 'main', label: 'IN SRT caller :25011', entityId: 'x-a' }))).toBe(false)
    // the input TS group of the same hop is on its main
    expect(liveCarrying(gp, act('t', { role: 'main', label: 'IN SRT caller :25011', entityId: 'x-a' }, { entity: { entityId: 'x-a', kind: 'source', label: 'IN SRT caller :25011' } }))).toBe(true)
  })

  it('finds the main of an output group by its role when the target is the processing block', () => {
    const gp = goldPlaza({ out: { state: 'on_backup', carrying: [1] } })
    const back = act('o', { role: 'main', label: 'Alt 0', entityId: 'tc' }, { level: 'output', entity: { entityId: 'o-26007', kind: 'output_service', label: 'OUT SRT :26007' } })
    expect(liveCarrying(gp, back)).toBe(false)
  })
})

describe('staleActions: the list against the live path', () => {
  const carries = { currentlyActive: true, available: false, reasonCode: 'already_active' }
  const backup = twoChains({ state: 'on_backup', carrying: [1] })

  it('holds both actions of a switch when the list lags it', () => {
    const lagging = [act('m', MAIN, carries), act('b', BACKUP)]
    expect([...staleActions(backup, lagging)].sort()).toEqual(['|b', '|m'])
  })

  it('holds nothing when they agree, and nothing when the path does not say', () => {
    expect(staleActions(backup, [act('m', MAIN), act('b', BACKUP, carries)]).size).toBe(0)
    expect(staleActions(undefined, [act('m', MAIN, carries), act('b', BACKUP)]).size).toBe(0)
    expect(staleActions(twoChains(null), [act('m', MAIN, carries), act('b', BACKUP)]).size).toBe(0)
  })

  it('holds only the switch that disagrees, not the other levels of the device', () => {
    const gp = goldPlaza({ svc: { state: 'on_backup', carrying: [1] } })
    const input = act('in', { role: 'main', label: 'IN SRT caller :25011', entityId: 'x-a' }, { entity: { entityId: 'x-a', kind: 'source', label: 'IN SRT caller :25011' }, currentlyActive: true })
    const proc = act('pr', { role: 'main', label: 'IN SRT caller :25011', entityId: 'x-a' }, { level: 'processing', entity: { entityId: 'tc', kind: 'block', label: 'Transcode' }, currentlyActive: true })
    expect([...staleActions(gp, [input, proc])]).toEqual(['|pr'])
  })
})
