import type { ActionLeg, RedundancyAction } from '@/api/actions'
import type { ServicePath } from '@/api/path'

/*
 * The switch on the path diagram, as pure functions (docs/UI_DESIGN.md, "Switching from the path").
 *
 * The diagram draws the switch of a leg on the input row of that leg: every leg the planner offers (internal/actions,
 * plan.go) is a source entity, and the inputs of a hop are source entities. A row is found by the device and the
 * entity (`vdcmId` + `to.entityId`); on a merged service the owning member (`serviceId`) is part of the action's
 * identity, because the action is run on that member. Actions with no input row (the whole-device hand-over, a hop
 * that is not drawn) stay in the Redundancy actions panel.
 */

/** Key of an input row: the device and the entity. */
export const rowKey = (vdcmId: string, entityId: string) => `${vdcmId}|${entityId}`

/** Identity of an action on a merged service: the owning member and the action id. */
export const actionKey = (a: Pick<RedundancyAction, 'id' | 'serviceId'>, fallbackService = '') => `${a.serviceId ?? fallbackService}|${a.id}`

const LEG_LEVELS = new Set(['input', 'output', 'processing'])

/**
 * The actions of a list by the input row they switch to. Only actions that are not carrying already (`currentlyActive`
 * false) and are drawn at all (a leg level, with a target entity). Several actions can share a row (the backup input
 * of a device may feed an output service and a processing service); each appears once.
 */
export function indexSwitches(items: readonly RedundancyAction[]): ReadonlyMap<string, readonly RedundancyAction[]> {
  const out = new Map<string, RedundancyAction[]>()
  const seen = new Set<string>()
  for (const a of items) {
    const target = a.to.entityId
    if (!LEG_LEVELS.has(a.level) || target === undefined || target === '' || a.currentlyActive || a.reasonCode === 'already_active') continue
    const id = actionKey(a)
    if (seen.has(id)) continue
    seen.add(id)
    const key = rowKey(a.vdcmId, target)
    const list = out.get(key)
    if (list) list.push(a)
    else out.set(key, [a])
  }
  return out
}

/** What the path knows about an input row that the popover says: its letter (A, B) and health. */
export interface InputInfo {
  letter?: string
  health: string
  label: string
}

/** Letters, health and labels of the input rows of a path, by `rowKey`. A hop with one input has no letter. */
export function inputInfos(path: ServicePath): ReadonlyMap<string, InputInfo> {
  const out = new Map<string, InputInfo>()
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      hop.inputs.forEach((n, i) => {
        out.set(rowKey(hop.vdcm.id, n.entity.entityId), {
          ...(hop.inputs.length > 1 && { letter: String.fromCharCode(65 + i) }),
          health: n.health,
          label: n.entity.label,
        })
      })
    }
  }
  return out
}

/** "IN 233.32.1.8:50000" to "233.32.1.8:50000". */
export function endpoint(label: string): string {
  return label.replace(/^(IN|OUT) /, '')
}

/** "B (233.33.1.2:50000)", or the address alone when the hop has one input. */
export function legName(label: string, letter?: string): string {
  const e = endpoint(label)
  return letter ? `${letter} (${e})` : e
}

/** What the action switches, in words: "input", "output 235.10.1.1:50000", "processing Transcode HD". */
export function ownerNoun(a: RedundancyAction): string {
  switch (a.level) {
    case 'output':
      return `output ${endpoint(a.entity.label)}`
    case 'processing':
      return `processing ${a.entity.label}`
    default:
      return 'input'
  }
}

/** Title of the popover: "Switch input to B (233.33.1.2:50000)". */
export function switchTitle(a: RedundancyAction, letter?: string): string {
  return `Switch ${ownerNoun(a)} to ${legName(a.to.label, letter)}`
}

/** The leg that is not carrying a service named after its role, when the hop has no letters. */
export function sameLeg(a: ActionLeg | undefined, b: ActionLeg | undefined): boolean {
  if (!a || !b || a.label === '' || b.label === '') return false
  if (a.entityId !== undefined && b.entityId !== undefined && a.entityId !== '' && b.entityId !== '') return a.entityId === b.entityId
  return a.label === b.label && a.role === b.role
}

/**
 * The action that undoes `done`: the one on the same owner whose target is the leg that carried the service before.
 * It may still be listed as "already active" (the list is read before the diagram follows); the server lets that run.
 */
export function reverseOf(items: readonly RedundancyAction[], done: RedundancyAction): RedundancyAction | undefined {
  return items.find(
    (x) =>
      x.id !== done.id &&
      x.vdcmId === done.vdcmId &&
      x.level === done.level &&
      x.entity.entityId === done.entity.entityId &&
      (x.serviceId ?? '') === (done.serviceId ?? '') &&
      sameLeg(x.to, done.from),
  )
}

/** Whether an action can run: the list says so. */
export const isRunnable = (a: RedundancyAction): boolean => a.available

/**
 * What a device's place in the path says: "main leg, carrying the service", "backup leg, standby". Both devices of an
 * Active / Active pair carry the service all the time, so one that does not is down, not a standby.
 */
export function legState(a: Pick<RedundancyAction, 'hopLeg' | 'hopActive' | 'haMode'>, noun = 'leg'): string {
  if (a.haMode === 'active_active') return `${a.hopLeg} ${noun}, Active / Active, ${a.hopActive ? 'carrying the service' : 'not carrying the service'}`
  return `${a.hopLeg} ${noun}, ${a.hopActive ? 'carrying the service' : 'standby'}`
}
