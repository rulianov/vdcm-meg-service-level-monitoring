import type { RedundancyAction } from '@/api/actions'
import type { ServicePath } from '@/api/path'
import { buildGroups, stateKnown, type GroupView } from '@/features/path/groups'
import { actionKey } from './switchModel'

/*
 * The list of actions is computed from the stored path and the facts of the devices, and it lags a switch by up to minutes; the path is served with
 * the live state of its groups, which does not. This is the live side of the comparison: which leg carries, by the path, for the leg an action
 * switches to. Pure; a leg the path cannot tell about (no group state, no group that holds the leg) is `undefined`, never a guess.
 */

/** The level of group each kind of action switches in. */
const GROUP_LEVEL: Record<string, readonly GroupView['level'][]> = {
  input: ['input_ts', 'input_merge'],
  processing: ['svc_alternate'],
  output: ['out_alternate', 'out_merge'],
}

/** Whether the leg an action switches TO carries, by the live state of the path; `undefined` when the path does not say. */
export function liveCarrying(path: ServicePath | undefined, a: RedundancyAction): boolean | undefined {
  const levels = GROUP_LEVEL[a.level]
  if (!path || !levels) return undefined
  const hop = path.stages.flatMap((s) => s.hops).find((h) => h.vdcm.id === a.vdcmId && (h.groups?.length ?? 0) > 0)
  if (!hop) return undefined
  const groups = buildGroups(hop, { relations: [], splicing: false }).filter((g) => !g.passive && levels.includes(g.level) && stateKnown(g))
  // the group the action is about (its owner is the entity the action names), else any group of that level that holds the target
  const mine = groups.filter((g) => g.owner === a.entity.entityId)
  const to = a.to.entityId
  for (const g of mine.length > 0 ? mine : groups) {
    const leg = g.legs.find((l) => to !== undefined && to !== '' && (l.entity === to || l.nodeId === to))
    if (leg) return leg.carrying
  }
  // the way back to the main of an output or service group: its main leg has no tile of its own (the processing chain), the target is a block
  if (a.to.role === 'main') {
    for (const g of mine) {
      const main = g.legs.find((l) => l.role === 'main')
      if (main) return main.carrying
    }
  }
  return undefined
}

/** Where an action switches: the same device, level and owner is the same switch, whichever leg it goes to. */
export const switchOwner = (a: Pick<RedundancyAction, 'vdcmId' | 'level' | 'entity' | 'serviceId'>, fallbackService = ''): string =>
  `${a.serviceId ?? fallbackService}|${a.vdcmId}|${a.level}|${a.entity.entityId}`

/**
 * The actions whose answer cannot be trusted yet, by `actionKey`: the list says one thing about the leg and the live path says another. A switch
 * is one thing with two sides (the leg that was carrying and the one that carries now), so when one side disagrees every action of that switch
 * (same device, level and owner) is held, not only the one that was caught.
 */
export function staleActions(path: ServicePath | undefined, items: readonly RedundancyAction[], fallbackService = '', listLiveAt?: string): ReadonlySet<string> {
  // An answer the server took from the live state, from a moment after the live state of the path we hold, is the newer of the two: the path is
  // the one that has not followed yet (it is read again as well), so nothing is held for it.
  const listNewer = listLiveAt !== undefined && path?.liveAt !== undefined && Date.parse(listLiveAt) > Date.parse(path.liveAt)
  const owners = new Set<string>()
  for (const a of items) {
    if (listNewer && (a.activeBasis === 'rest' || a.activeBasis === 'gauge')) continue
    const live = liveCarrying(path, a)
    if (live !== undefined && live !== a.currentlyActive) owners.add(switchOwner(a, fallbackService))
  }
  return new Set(items.filter((a) => owners.has(switchOwner(a, fallbackService))).map((a) => actionKey(a, fallbackService)))
}
