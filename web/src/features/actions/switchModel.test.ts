import { actionFixture } from '@/test/fakeActionsApi'
import { goldenPath } from '@/test/pathFixtures'
import { indexSwitches, inputInfos, legName, legState, reverseOf, rowKey, sameLeg, switchTitle } from './switchModel'

const leg = (role: 'main' | 'backup' | 'alternate', label: string, entityId?: string) => ({ role, label, ...(entityId !== undefined && { entityId }) })

describe('indexSwitches', () => {
  it('keys the actions that are not carrying by device and target entity, once each', () => {
    const a = actionFixture({ id: 'a1', title: 'A', vdcmId: 'v1', to: leg('backup', 'IN 1.1.1.1:1', 'e1') })
    const out = actionFixture({ id: 'a2', title: 'B', vdcmId: 'v1', level: 'output', kind: 'switch_leg', to: leg('backup', 'IN 1.1.1.1:1', 'e1') })
    const other = actionFixture({ id: 'a3', title: 'C', vdcmId: 'v2', to: leg('backup', 'IN 1.1.1.1:1', 'e1') })
    const index = indexSwitches([a, out, other, a])
    expect(index.get(rowKey('v1', 'e1'))?.map((x) => x.id)).toEqual(['a1', 'a2'])
    expect(index.get(rowKey('v2', 'e1'))?.map((x) => x.id)).toEqual(['a3'])
  })

  it('leaves out what is carrying already, the device hand-over and an action with no target entity', () => {
    const carrying = actionFixture({ id: 'c', title: 'c', currentlyActive: true, to: leg('main', 'IN x', 'e1') })
    const already = actionFixture({ id: 'd', title: 'd', reasonCode: 'already_active', available: false, to: leg('main', 'IN x', 'e1') })
    const device = actionFixture({ id: 'e', title: 'e', level: 'device', to: leg('backup', 'MUX 02', 'v2') })
    const noTarget = actionFixture({ id: 'f', title: 'f', to: leg('backup', 'IN x') })
    expect(indexSwitches([carrying, already, device, noTarget]).size).toBe(0)
  })

  it('keeps an unavailable action, so that the button can say why', () => {
    const a = actionFixture({ id: 'u', title: 'u', available: false, reasonCode: 'device_unreachable', reason: 'MUX 02 cannot be reached', to: leg('backup', 'IN x', 'e9') })
    expect(indexSwitches([a]).get(rowKey('mux1', 'e9'))).toHaveLength(1)
  })

  it('treats the same action id of two member services as two actions', () => {
    const a = actionFixture({ id: 'same', title: 's', serviceId: 'm1', to: leg('backup', 'IN x', 'e1') })
    const b = actionFixture({ id: 'same', title: 's', serviceId: 'm2', to: leg('backup', 'IN x', 'e1') })
    expect(indexSwitches([a, b]).get(rowKey('mux1', 'e1'))).toHaveLength(2)
  })
})

describe('inputInfos', () => {
  it('gives A and B to a hop with two inputs and nothing to a hop with one', () => {
    const infos = inputInfos(goldenPath('pair', 's1'))
    expect(infos.get(rowKey('v-x', 'x-srcA'))).toMatchObject({ letter: 'A', health: 'ALARM' })
    expect(infos.get(rowKey('v-x', 'x-srcB'))).toMatchObject({ letter: 'B', health: 'OK' })
    expect(infos.get(rowKey('v-k', 'k-src'))?.letter).toBeUndefined()
  })
})

describe('words', () => {
  it('composes the title for each level', () => {
    const input = actionFixture({ id: 'i', title: 'i', to: leg('backup', 'IN 233.33.1.2:50000', 'e') })
    expect(switchTitle(input, 'B')).toBe('Switch input to B (233.33.1.2:50000)')
    expect(switchTitle(input)).toBe('Switch input to 233.33.1.2:50000')
    const out = actionFixture({ id: 'o', title: 'o', level: 'output', entity: { entityId: 'x', kind: 'output_service', label: 'OUT 235.10.1.1:50000' }, to: leg('backup', 'IN 233.33.1.2:50000', 'e') })
    expect(switchTitle(out, 'B')).toBe('Switch output 235.10.1.1:50000 to B (233.33.1.2:50000)')
    const proc = actionFixture({ id: 'p', title: 'p', level: 'processing', entity: { entityId: 'x', kind: 'processing_service', label: 'Transcode HD' }, to: leg('backup', 'IN 233.33.1.2:50000', 'e') })
    expect(switchTitle(proc, 'A')).toBe('Switch processing Transcode HD to A (233.33.1.2:50000)')
    expect(legName('IN 1.2.3.4:5', 'A')).toBe('A (1.2.3.4:5)')
  })

  it('compares legs by entity when both have one, else by label and role', () => {
    expect(sameLeg(leg('main', 'IN x', 'e1'), leg('backup', 'IN y', 'e1'))).toBe(true)
    expect(sameLeg(leg('main', 'IN x', 'e1'), leg('main', 'IN x', 'e2'))).toBe(false)
    expect(sameLeg(leg('main', 'IN x'), leg('main', 'IN x'))).toBe(true)
    expect(sameLeg(leg('main', ''), leg('main', ''))).toBe(false)
    expect(sameLeg(undefined, leg('main', 'IN x'))).toBe(false)
  })
})

describe('reverseOf', () => {
  it('finds the action that goes back to the leg that carried the service, even when the list calls it already active', () => {
    const entity = { entityId: 'owner', kind: 'source', label: 'IN x' }
    const done = actionFixture({ id: 'go', title: 'go', entity, from: leg('main', 'IN a', 'ea'), to: leg('backup', 'IN b', 'eb') })
    const back = actionFixture({ id: 'back', title: 'back', entity, from: leg('main', 'IN a', 'ea'), to: leg('main', 'IN a', 'ea'), currentlyActive: true, available: false, reasonCode: 'already_active' })
    expect(reverseOf([done, back], done)?.id).toBe('back')
  })

  it('does not cross owners or member services', () => {
    const entity = { entityId: 'owner', kind: 'source', label: 'IN x' }
    const done = actionFixture({ id: 'go', title: 'go', serviceId: 'm1', entity, from: leg('main', 'IN a', 'ea'), to: leg('backup', 'IN b', 'eb') })
    const other = actionFixture({ id: 'back', title: 'back', serviceId: 'm2', entity, to: leg('main', 'IN a', 'ea') })
    expect(reverseOf([done, other], done)).toBeUndefined()
  })
})

describe('legState', () => {
  it('names a standby device a standby, and a device of an Active / Active pair that is down not carrying', () => {
    expect(legState({ hopLeg: 'backup', hopActive: false })).toBe('backup leg, standby')
    expect(legState({ hopLeg: 'main', hopActive: true })).toBe('main leg, carrying the service')
    expect(legState({ hopLeg: 'backup', hopActive: true, haMode: 'active_active' })).toBe('backup leg, Active / Active, carrying the service')
    expect(legState({ hopLeg: 'backup', hopActive: false, haMode: 'active_active' }, 'device')).toBe('backup device, Active / Active, not carrying the service')
  })
})
