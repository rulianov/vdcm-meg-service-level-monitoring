import type { LegFeed, LegFeedNode, PathGroup, PathGroupLeg, PathGroupLevel, PathGroupPolicy, PathGroupRole, PathGroupStateKind, PathHop, PathLegHealth, PathLegState, ServicePath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { asHealth } from '@/domain/health'
import { netText, type NetEndpoint } from '@/domain/netEndpoint'

/*
 * The redundancy groups of a hop (path schema v3, docs/REDUNDANCY_REBUILD.md A.8, REDUNDANCY_DELTAS.md 2.2 and 6.3), as the
 * flow draws them. Pure functions of the stored hop, its live `state` and the service relations; no DOM.
 *
 * The owner rules the words follow (docs/REDUNDANCY_DESIGN.md section 6, DELTAS 2.2):
 *  - the monitor reads the configuration and never judges it: Floating or NonRevertive on a backup is OK with an INFO note,
 *    Revertive on a backup is a WARNING (the server says which, in `state.health`), Mixed is normal on a regular leg and
 *    only the fallback leg warns, a mode the device did not report is no judgement;
 *  - an alternate is program switching, not redundancy: `switched` is INFO ("ALTERNATE ON AIR"), never a warning; a virtual
 *    alternate and a leg that is not evaluated (`n/a`) are grey "not in use";
 *  - a standby problem is drawn on the standby leg and never colours the main;
 *  - a missing `state` is neutral, never OK;
 *  - the same-name main/backup case stays simple: a group of plain input legs in the service, in a normal state, draws no box;
 *    the input only gets its letter and the pills MAIN · ACTIVE and BACKUP · STANDBY;
 *  - the `input_url` group of an ABR2TS HTTP source (main URL, backup URL, secondary main and secondary backup URL: the last two are
 *    backup CDNs) is PASSIVE. The device never says which URL is in use, so it has no selector, lanes, on-air words, state or switch:
 *    its legs are only listed, one row per URL (the masked URL as the server sends it), and the source gets one neutral pill "4 URLs".
 */

export type GroupTone = 'ok' | 'info' | 'warning' | 'alarm' | 'neutral'

export const LEVEL_LABEL: Record<PathGroupLevel, string> = {
  input_ts: 'Input TS backup',
  input_merge: 'Input hitless merge',
  input_url: 'Input URLs',
  svc_alternate: 'Service alternate',
  out_alternate: 'Output alternate',
  out_merge: 'Output merge',
  device: 'Device HA',
}

const LEVEL_ORDER: PathGroupLevel[] = ['input_ts', 'input_url', 'input_merge', 'svc_alternate', 'out_alternate', 'out_merge', 'device']

const ROLE_WORD: Record<PathGroupRole, string> = {
  main: 'MAIN',
  backup: 'BACKUP',
  alternate: 'ALTERNATE',
  merged: 'MERGED',
  virtual: 'VIRTUAL ALTERNATE',
}

/** The chip a leg whose sender is in another service carries: who it is, and the service to open. */
export interface LegChip {
  text: string
  title: string
  /** The service the chip links to; absent when the other service is not known. */
  serviceId?: string
  /** Name of that service, for the link's name. */
  name?: string
}

export interface LegStatus {
  text: string
  tone: GroupTone
  title: string
}

/** The block of a backup's feed chain that is not OK, for the words "Transcode WARNING". */
export interface FeedProblem {
  label: string
  health: string
}

export interface GroupLegView {
  pos: number
  /** The entity the stored leg is drawn on (empty for a virtual alternate): how a leg is found to own a nested group. */
  entity: string
  role: PathGroupRole
  /** `MAIN`, `BACKUP`, `BACKUP #2` (a chain of several backups), `ALTERNATE`, `MERGED`, `VIRTUAL ALTERNATE`. */
  roleLabel: string
  index: number
  /** `A`, `B`... when the leg is one of several inputs of the hop. */
  letter?: string
  /** What the leg is called: the input's label, else the stored name. */
  label: string
  /** The network endpoint of the input this leg is (SRT, RIST), beside the label's internal port. */
  endpoint?: NetEndpoint
  /** The input of the hop this leg is, so that the pills go on it; absent when the leg is not an input drawn in this hop. */
  nodeId?: string
  carrying: boolean
  /** Health as the rules see it; absent while the group has no state. */
  health: PathLegHealth | undefined
  idle: boolean
  /** Mixed: this is the fallback leg (the last-priority backup). */
  fallback: boolean
  notInUse: boolean
  /** The leg's device is the inactive (standby) node of an HA pair (server `nodeStandby`): not judged, nothing from it is on air. */
  standbyDevice: boolean
  /** Only on a standby device: its own selector uses this leg (server `selected`), what it would put on air if it became active. */
  selected: boolean
  virtual: boolean
  /** The sender is in another service. */
  external: boolean
  /** The programme this leg carries when the stored leg names it (a backup that is another programme). */
  programme?: string
  /** A leg of a passive URL group: `Main URL`, `Backup URL`, `Secondary main URL (backup CDN)`, `Secondary backup URL (backup CDN)`. */
  urlLabel?: string
  /** The URL as the server sends it (userinfo removed, query values masked); only for a leg of a passive URL group. */
  url?: string
  /** The sender of an external leg (the first candidate): device and output. */
  sender?: { device: string; output: string }
  /** The chain behind the sender (path contract: `state.legs[].feed`); absent for an older server or a leg whose chain is unknown. */
  feed?: LegFeed
  /** The first block of the feed that is not OK. */
  feedProblem?: FeedProblem
  status: LegStatus
  chip?: LegChip
  reasons: string[]
  /** The sentence a screen reader hears for the leg. */
  sentence: string
}

export type GroupFlagId = 'conflict' | 'inferred' | 'leg-unknown' | 'splice' | 'fallback' | 'backup-issue'

/** A small marker in the header of a group: what the server's state says besides the state itself. */
export interface GroupFlag {
  id: GroupFlagId
  text: string
  title: string
  tone: GroupTone
}

export interface GroupView {
  id: string
  /** The policy the device reports (delays and mode), for the failover rule lines. */
  policy: PathGroupPolicy
  level: PathGroupLevel
  levelLabel: string
  selection: PathGroup['selection']
  owner: string
  lane?: string
  laneLabel?: string
  /** `Floating · Always`, `merge`, `mode not reported`: empty when there is nothing to say. */
  modeText: string
  modeTitle: string
  /** `none`: the path carries no state for the group. */
  stateKind: PathGroupStateKind | 'none'
  stateText: string
  stateTone: GroupTone
  stateTitle: string
  /** A standby leg is not healthy (`state.backupIssue`): `lost` or `degraded`. The state words say so; the tone is a warning at most. */
  backupIssue?: 'lost' | 'degraded'
  /** What the issue is, from the feed of the leg: "Transcode WARNING"; empty when the server gave no feed. */
  issueText?: string
  note?: string
  /** The INFO note of an OK group on a backup, or the WARNING that the state is. */
  noteTone: GroupTone
  flags: GroupFlag[]
  legs: GroupLegView[]
  /** A group of plain input legs in the service, in a normal state: no box, only pills on the inputs. */
  simple: boolean
  /** Drawn as a box. */
  boxed: boolean
  /** A box without the rows of its legs: a simple group that is not in a normal state (the pills on the inputs carry the legs). */
  compact: boolean
  /** Worst tone of the state and of the legs, for the box outline. */
  tone: GroupTone
  /** The sentence a screen reader hears for the box. */
  sentence: string
  /** A group that only lists (the `input_url` group): no box, no selector, no state, no on-air words. Every drawing skips it. */
  passive: boolean
  /** How many of the 4 possible URLs a passive URL group has; absent for any other group. */
  urls?: UrlCount
}

/** The URLs of a source: `configured` of the `of` (4) possible ones. */
export interface UrlCount {
  configured: number
  of: number
}

const MAX_URLS = 4

/** Role of each URL leg, by the `sub` the server sends. The last two are the backup CDNs of the main and of the backup source. */
const URL_LABEL: Record<string, string> = {
  'url:main': 'Main URL',
  'url:backup': 'Backup URL',
  'url:secondary_main': 'Secondary main URL (backup CDN)',
  'url:secondary_backup': 'Secondary backup URL (backup CDN)',
}

function urlLabelOf(leg: PathGroupLeg): string {
  return (leg.sub !== undefined ? URL_LABEL[leg.sub] : undefined) ?? (leg.role === 'main' ? 'Main URL' : 'Backup URL')
}

/** The words of the count: `4 URLs` when all are set, else `URLs 2/4`. */
export const urlsText = (u: UrlCount): string => (u.configured >= u.of ? `${String(u.of)} URLs` : `URLs ${String(u.configured)}/${String(u.of)}`)

const urlsTitle = (u: UrlCount): string =>
  u.configured >= u.of
    ? 'ABR2TS source with all 4 URLs: main, backup, secondary main (backup CDN) and secondary backup (backup CDN)'
    : `${String(u.configured)} of the ${String(u.of)} possible URLs are configured: main, backup, secondary main (backup CDN), secondary backup (backup CDN)`

/** The path carries a state for the group and it is not `unknown`: only then is anything said to be on air in it (nothing animates otherwise). */
export const stateKnown = (g: Pick<GroupView, 'stateKind'>): boolean => g.stateKind !== 'none' && g.stateKind !== 'unknown'

/** Some output of the path has a splice channel in insertion now. */
export function pathIsSplicing(path: ServicePath): boolean {
  return path.stages.some((st) => st.hops.some((h) => h.outputs.some((n) => n.splice?.some((s) => s.state === 'insertion') === true)))
}

/** What a hop's groups need besides the groups themselves. */
export interface GroupContext {
  relations: readonly ServiceRelation[]
  /** A splice channel of this path is in insertion now. */
  splicing: boolean
}

/** Position of the root a leg backs up (itself for a root). */
function rootOf(legs: readonly PathGroupLeg[], pos: number): number {
  let at = pos
  for (let i = 0; i < legs.length; i++) {
    const parent = legs[at]?.parent
    if (parent === undefined || parent === at || legs[parent] === undefined) return at
    at = parent
  }
  return at
}

/**
 * The fallback leg of a Mixed group: the backup of the main chain with the highest index (the lowest priority), when the
 * chain has at least two. -1 otherwise. The same rule as redgroup.FallbackPos.
 */
export function fallbackPos(g: Pick<PathGroup, 'policy' | 'legs'>): number {
  if (g.policy.mode?.toLowerCase() !== 'mixed') return -1
  const main = g.legs.findIndex((l) => l.role === 'main')
  if (main < 0) return -1
  const backups = g.legs.map((l, i) => ({ l, i })).filter(({ l, i }) => l.role === 'backup' && rootOf(g.legs, i) === main)
  if (backups.length < 2) return -1
  return backups.reduce((a, b) => (b.l.index > a.l.index ? b : a)).i
}

/** The words of a state, its tone and what it means. */
function stateOf(g: PathGroup, legCount: number): { kind: GroupView['stateKind']; text: string; tone: GroupTone; title: string } {
  const s = g.state
  if (!s) return { kind: 'none', text: 'NO STATE', tone: 'neutral', title: 'The path carries no live state for this group: nothing is judged' }
  const health = s.health.toUpperCase()
  // A standby that is lost or degraded, while the carrying leg is healthy: said as it is, a warning and never an alarm on its own.
  if (s.backupIssue !== undefined && (s.state === 'ok' || s.state === 'redundancy_lost')) {
    const lost = s.backupIssue === 'lost'
    return {
      kind: s.state,
      text: lost ? 'BACKUP LOST' : 'BACKUP DEGRADED',
      tone: 'warning',
      title: lost
        ? 'A standby leg is lost: no signal, or the chain that feeds it is in ALARM. The leg that carries is not affected'
        : 'A standby leg is degraded: the chain that feeds it is in WARNING. It still receives, and the leg that carries is not affected',
    }
  }
  const worse = (base: GroupTone): GroupTone => (health === 'ALARM' ? 'alarm' : health === 'WARNING' && base !== 'alarm' ? 'warning' : base)
  switch (s.state) {
    case 'ok':
      return { kind: 'ok', text: 'OK', tone: worse('ok'), title: 'The main carries and a healthy standby exists' }
    case 'on_backup':
      return {
        kind: 'on_backup',
        text: 'ON BACKUP',
        tone: worse('info'),
        title: health === 'WARNING' ? 'A backup carries the service, and by its configuration it should return to the main' : 'A backup carries the service; that is how this mode works',
      }
    case 'redundancy_lost':
      return { kind: 'redundancy_lost', text: 'REDUNDANCY LOST', tone: health === 'ALARM' ? 'alarm' : 'warning', title: 'The carrying leg is healthy but no healthy standby is left' }
    case 'carrying_lost':
      return { kind: 'carrying_lost', text: 'CARRYING LEG LOST', tone: health === 'ALARM' ? 'alarm' : 'warning', title: 'The carrying leg is lost and a healthy standby exists: a switch is due' }
    case 'both_lost':
      return { kind: 'both_lost', text: legCount > 2 ? 'ALL LOST' : 'BOTH LOST', tone: 'alarm', title: 'No leg of the group is healthy' }
    case 'switched':
      return { kind: 'switched', text: 'ALTERNATE ON AIR', tone: 'info', title: 'Program switching: an alternate is on air. A deliberate switch, never a warning' }
    default:
      return { kind: 'unknown', text: 'UNKNOWN', tone: 'neutral', title: 'The monitor cannot tell the state of this group (the device does not report it)' }
  }
}

const CAUSE_TEXT: Record<string, string> = {
  failure: 'Switched after a loss on the previous leg.',
  other: 'Switched with no loss seen on the previous leg (a manual, scheduled or priority switch).',
  unknown: 'The reason of the switch is not known.',
}

/** The carrying backup's index, for the texts of the rules. */
function carryingIndex(g: PathGroup, carrying: ReadonlySet<number>): number | undefined {
  for (const pos of carrying) {
    const l = g.legs[pos]
    if (l && l.role === 'backup') return l.index
  }
  return undefined
}

/**
 * The note of a group. The server's `state.note` is the text of the rules and is used as it is; when an older server leaves it
 * out for an OK group on a backup, the same texts (DELTAS 2.2) are worked out here from the mode: never a judgement, only what
 * the configuration says. Revertive has no text of its own: it is a WARNING and the state says it.
 */
export function noteOf(g: PathGroup, carrying: ReadonlySet<number>): string | undefined {
  const s = g.state
  if (!s) return undefined
  if (s.note) return s.note
  const mode = g.policy.mode ?? ''
  const i = carryingIndex(g, carrying)
  switch (s.state) {
    case 'on_backup': {
      if (s.health.toUpperCase() === 'WARNING' || i === undefined) return undefined
      const m = mode.toLowerCase()
      if (m === 'floating') return `Floating: running on backup #${String(i)}; that is how this mode works.`
      if (m === 'nonrevertive') {
        return `NonRevertive: running on backup #${String(i)}; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark).`
      }
      if (m === 'mixed') return `Mixed: running on regular backup #${String(i)}.`
      if (m === '') return `Redundancy mode not reported by the device: running on backup #${String(i)}.`
      return undefined
    }
    case 'carrying_lost':
      return 'The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup.'
    default:
      return undefined
  }
}

const delayWord = (v: number | undefined) => (v === undefined ? 'not reported' : `${String(v)} s`)

function modeOf(g: PathGroup): { text: string; title: string } {
  const p = g.policy
  if (g.selection === 'merge') {
    return { text: 'all legs carry (merge)', title: 'Hitless merge or dual streaming: every leg carries the stream at the same time' }
  }
  const bits = [p.mode, p.activation].filter((x): x is string => x !== undefined && x !== '')
  const alt = g.level === 'svc_alternate' || g.level === 'out_alternate'
  // A mode the device did not report is said once for the levels that have one. An alternate group has a failover mode when it has
  // a backup service (the service backup of the processing service for svc_alternate, of the output service for out_alternate);
  // without one, or from a device that does not report it, it has none: the scene then says PROGRAM SWITCH.
  const text = bits.length > 0 ? bits.join(' · ') : alt ? '' : 'mode not reported'
  const title = [
    p.mode
      ? `Mode ${p.mode}`
      : alt
        ? 'The device reports no failover mode for this group (alternates alone are program switching): nothing is judged'
        : 'The device did not report the mode: nothing is judged',
    p.activation ? `activation ${p.activation}` : '',
    p.delayMainToBackupS !== undefined || p.delayBackupToMainS !== undefined
      ? `switch delays: main to backup ${delayWord(p.delayMainToBackupS)}, backup to main ${delayWord(p.delayBackupToMainS)}`
      : '',
  ]
    .filter(Boolean)
    .join('; ')
  return { text, title }
}

/** The chip of a leg whose sender is in another service: the relation names it. */
function chipOf(g: PathGroup, leg: PathGroupLeg, relations: readonly ServiceRelation[]): LegChip | undefined {
  if (leg.upstream !== 'external') return undefined
  const rel = relations
    .filter((r) => r.kind === 'backed_up_by' && (r.via.entityId === leg.entity || (leg.via !== undefined && r.via.entityId === leg.via)))
    .filter((r) => r.level === undefined || r.level === g.level || (r.level === 'ts_backup' && g.level === 'input_ts'))
    .sort((a, b) => a.index - b.index)[0]
  if (rel) {
    const alternate = (rel.legRole ?? leg.role) === 'alternate'
    const text = alternate ? `Alternate programme: ${rel.name}` : `Backup service: ${rel.name}`
    return { text, title: `${text} (${rel.active ? 'on air' : 'standby'}, ${asHealth(rel.health)})`, serviceId: rel.serviceId, name: rel.name }
  }
  const c = leg.candidates?.[0]
  if (c) {
    return { text: `From ${c.vdcmName} ${c.label}`, title: `The sender is ${c.vdcmName} ${c.label}, in a service that is not known as a backup of this one` }
  }
  return { text: 'Sender not found', title: 'No link feeds this input, so its sender is not known. Redundancy is not claimed lost on that basis' }
}

/**
 * The word of a leg on the standby device of an HA pair (MUX 02 of HD MPEG4 02, an internal note that is not part of this repository): the device's own
 * selector uses the leg (`IN USE`) or not (`STANDBY`), and the device is the standby one, so nothing from it is on air and nothing is judged.
 */
export function standbyDeviceWord(selected: boolean): string {
  return selected ? 'IN USE (STANDBY DEVICE)' : 'STANDBY (STANDBY DEVICE)'
}

export function standbyDeviceTitle(selected: boolean): string {
  return `${selected ? 'The selector of this device uses this leg, as the device reports it' : 'The selector of this device does not use this leg'}. This device is the inactive node of an HA pair: nothing from this device is on air until the pair switches to it, so its legs are not judged (never lost)`
}

function statusOf(g: PathGroup, leg: PathGroupLeg, ls: PathLegState | undefined, carrying: boolean, anyCarrying: boolean, notInUse: boolean): LegStatus {
  const stateKnown = g.state !== undefined
  const lostTone: GroupTone = g.state?.state === 'both_lost' ? 'alarm' : 'warning'
  if (notInUse && ls?.nodeStandby === true && leg.role !== 'virtual') {
    return { text: standbyDeviceWord(ls.selected === true), tone: 'neutral', title: standbyDeviceTitle(ls.selected === true) }
  }
  if (notInUse) {
    return {
      text: 'NOT IN USE',
      tone: 'neutral',
      title: leg.role === 'virtual' ? 'A virtual alternate has no input; it is only ever on air or not' : 'Not evaluated: an alternate that is not on air, or a device that is an inactive HA node',
    }
  }
  if (!stateKnown) return { text: carrying ? 'ACTIVE' : 'STANDBY', tone: 'neutral', title: 'No live state: nothing is judged' }
  if (carrying) {
    const switchedOn = g.state?.switched === true && (leg.role === 'alternate' || leg.role === 'virtual')
    if (switchedOn) return { text: 'ON AIR', tone: 'info', title: 'Program switching: this alternate is on air' }
    if (ls?.health === 'lost') return { text: 'CARRYING · LOST', tone: lostTone, title: 'The leg that carries the service is lost' }
    return { text: 'CARRYING', tone: ls?.health === 'unknown' ? 'neutral' : 'ok', title: 'This leg carries the service' }
  }
  if (!anyCarrying) return { text: 'UNKNOWN', tone: 'neutral', title: 'The device does not say which leg carries' }
  if (ls?.health === 'lost') return { text: 'STANDBY · LOST', tone: lostTone, title: 'A standby leg is lost. The leg that carries is not affected' }
  if (ls?.health === 'degraded') return { text: 'STANDBY · DEGRADED', tone: 'warning', title: 'A standby leg is degraded: the chain that feeds it has a problem. The leg that carries is not affected' }
  if (ls?.idle === true) {
    return { text: 'STANDBY · IDLE', tone: 'neutral', title: 'Idle standby: its receive state is Inactive until it is needed (activation Auto). Normal, not a loss' }
  }
  if (ls?.health === 'unknown') return { text: 'STANDBY · UNKNOWN', tone: 'neutral', title: 'The monitor cannot tell whether this standby leg receives' }
  return { text: 'STANDBY', tone: 'neutral', title: 'Not carrying the service' }
}

/** The groups of a hop in drawing order: by lane, then by level. */
export function buildGroups(hop: PathHop, ctx: GroupContext): GroupView[] {
  const stored = hop.groups ?? []
  if (stored.length === 0) return []
  const inputs = new Map(hop.inputs.map((n, i) => [n.entity.entityId, { label: n.entity.label, letter: hop.inputs.length > 1 ? String.fromCharCode(65 + i) : undefined, endpoint: n.entity.endpoint }]))
  const lanes = hop.lanes ?? []
  const laneLabel = new Map(lanes.map((l) => [l.id, l.label]))
  const laneAt = (id: string | undefined) => (id === undefined ? lanes.length : lanes.findIndex((l) => l.id === id) < 0 ? lanes.length : lanes.findIndex((l) => l.id === id))
  const ordered = stored
    .map((g, i) => ({ g, i }))
    .sort((a, b) => laneAt(a.g.lane) - laneAt(b.g.lane) || LEVEL_ORDER.indexOf(a.g.level) - LEVEL_ORDER.indexOf(b.g.level) || a.i - b.i)
    .map(({ g }) => g)
  return ordered.map((g) => viewOf(g, inputs, laneLabel, ctx, lanes.length > 1))
}

function viewOf(
  g: PathGroup,
  inputs: ReadonlyMap<string, { label: string; letter: string | undefined; endpoint: NetEndpoint | undefined }>,
  laneLabel: ReadonlyMap<string, string>,
  ctx: GroupContext,
  showLane: boolean,
): GroupView {
  // A passive group (input_url) is read as if the server had sent no state and no leg carried: whatever it sends, nothing is on air in it.
  const passive = g.level === 'input_url'
  const s = passive ? undefined : g.state
  const legStates = new Map((s?.legs ?? []).map((l) => [l.pos, l]))
  const activeSet = new Set(s?.active ?? [])
  const carryingOf = (pos: number, leg: PathGroupLeg) => (passive ? false : s ? (legStates.get(pos)?.carrying ?? activeSet.has(pos)) : leg.active)
  const carryingPos = new Set(g.legs.flatMap((l, i) => (carryingOf(i, l) ? [i] : [])))
  const anyCarrying = carryingPos.size > 0
  const fallback = fallbackPos(g)
  const backupsInMain = g.legs.filter((l, i) => l.role === 'backup' && rootOf(g.legs, i) === Math.max(0, g.legs.findIndex((x) => x.role === 'main'))).length
  const urls: UrlCount | undefined = passive ? { configured: g.legs.length, of: Math.max(MAX_URLS, g.legs.length) } : undefined
  // A passive group has no state to judge, whatever the server sends: its words say only what it lists.
  const state = passive
    ? { kind: 'none' as const, text: 'URLS', tone: 'neutral' as const, title: 'The URLs of the source. The group has no state: nothing is judged' }
    : stateOf(g, g.legs.filter((l) => l.role !== 'virtual').length)

  const legs: GroupLegView[] = g.legs.map((leg, pos) => {
    const ls = legStates.get(pos)
    const input = inputs.get(leg.entity) ?? (leg.via !== undefined ? inputs.get(leg.via) : undefined)
    const carrying = carryingOf(pos, leg)
    const notInUse = s !== undefined && ls?.health === 'n/a' && !carrying
    const virtual = leg.role === 'virtual'
    const standbyDevice = notInUse && !virtual && ls.nodeStandby === true
    const label = input?.label ?? leg.name ?? (virtual ? 'virtual alternate' : leg.entity)
    const roleLabel =
      leg.role === 'backup' && backupsInMain > 1 && leg.index > 0
        ? `BACKUP #${String(leg.index)}`
        : leg.role === 'alternate' && leg.index > 0
          ? `ALTERNATE #${String(leg.index)}`
          : ROLE_WORD[leg.role]
    const status: LegStatus = passive
      ? { text: 'URL', tone: 'neutral', title: 'One of the URLs of this source' }
      : statusOf(g, leg, ls, carrying, anyCarrying, notInUse)
    const chip = passive ? undefined : chipOf(g, leg, ctx.relations)
    const isFallback = pos === fallback || (s?.fallback === true && carrying && leg.role === 'backup' && fallback < 0 && g.policy.mode?.toLowerCase() === 'mixed')
    const reasons = ls?.reasons ?? []
    const cand = leg.upstream === 'external' ? leg.candidates?.[0] : undefined
    const feed = leg.upstream === 'external' ? ls?.feed : undefined
    const bad = feed?.nodes.find((n) => n.health.toUpperCase() !== 'OK')
    const view: GroupLegView = {
      pos,
      entity: leg.entity,
      role: leg.role,
      roleLabel,
      index: leg.index,
      ...(input?.letter !== undefined && { letter: input.letter }),
      label,
      ...(input?.endpoint && { endpoint: input.endpoint }),
      ...(input !== undefined && { nodeId: inputs.has(leg.entity) ? leg.entity : leg.via }),
      carrying,
      health: s ? ls?.health : undefined,
      idle: ls?.idle === true,
      fallback: isFallback,
      notInUse,
      standbyDevice,
      selected: standbyDevice && ls.selected === true,
      virtual,
      external: leg.upstream === 'external',
      ...(leg.name !== undefined && leg.name !== '' && !passive && { programme: leg.name }),
      ...(passive && { urlLabel: urlLabelOf(leg), ...(leg.name !== undefined && leg.name !== '' && { url: leg.name }) }),
      ...(cand && { sender: { device: cand.vdcmName, output: cand.label } }),
      ...(feed && feed.nodes.length > 0 && { feed }),
      ...(bad && { feedProblem: feedProblemOf(bad) }),
      status,
      ...(chip && { chip }),
      reasons,
      sentence: '',
    }
    view.sentence = legSentence(view)
    return view
  })

  const backupIssue = s?.backupIssue
  const issueLeg = backupIssue !== undefined ? legs.find((l) => !l.carrying && l.feedProblem !== undefined) : undefined
  const issueText = issueLeg?.feedProblem ? `${issueLeg.feedProblem.label} ${issueLeg.feedProblem.health}` : undefined

  const note = noteOf(g, carryingPos)
  const noteTone: GroupTone = s?.health.toUpperCase() === 'ALARM' ? 'alarm' : s?.health.toUpperCase() === 'WARNING' ? 'warning' : 'info'

  const flags: GroupFlag[] = []
  if (s?.conflict === true) {
    flags.push({
      id: 'conflict',
      text: 'STATE CONFLICT',
      title: 'The device’s selection and its gauge disagree about the active leg for now. The fresher signal is shown; a conflict that lasts raises an INFO alarm',
      tone: 'info',
    })
  }
  if (s && !s.activeKnown && s.basis === 'inferred' && !s.onBackup) {
    flags.push({ id: 'inferred', text: 'INFERRED', title: 'The device gave no signal about the active leg: the main is assumed to carry', tone: 'neutral' })
  }
  if (s && !s.activeKnown && s.onBackup && !anyCarrying) {
    flags.push({ id: 'leg-unknown', text: 'LEG UNKNOWN', title: 'The group is on a backup, but the device does not say which one', tone: 'neutral' })
  }
  if (s && (s.fallback === true || legs.some((l) => l.fallback && l.carrying))) {
    flags.push({ id: 'fallback', text: 'ON FALLBACK', title: 'Mixed mode: the fallback leg, the last-priority backup, carries. Only this leg warns', tone: 'warning' })
  }
  // The state words of an OK or redundancy-lost group already say BACKUP LOST / DEGRADED; on any other state it is a flag, so it is not lost.
  if (backupIssue !== undefined && s !== undefined && s.state !== 'ok' && s.state !== 'redundancy_lost') {
    flags.push({
      id: 'backup-issue',
      text: backupIssue === 'lost' ? 'BACKUP LOST' : 'BACKUP DEGRADED',
      title: 'A standby leg is not healthy while the group is not on its main. A warning at most on its own',
      tone: 'warning',
    })
  }
  const away = s !== undefined && (s.onBackup || s.switched === true || s.state === 'carrying_lost' || s.state === 'switched')
  if (ctx.splicing && away) {
    flags.push({
      id: 'splice',
      text: 'MAY INTERRUPT SPLICE',
      title: 'A splice is in insertion while this group is not on its main. A backup transition during a splice can interrupt the splice. A splice is not a failover',
      tone: 'info',
    })
  }

  const simple =
    g.level === 'input_ts' &&
    g.selection === 'select' &&
    g.legs.length > 0 &&
    g.legs.every((l) => (l.role === 'main' || l.role === 'backup') && l.upstream !== 'external')
  const normal = s === undefined || (s.state === 'ok' && flags.length === 0 && backupIssue === undefined)
  const boxed = !passive && !(simple && normal)
  const compact = boxed && simple
  const mode = passive ? { text: '', title: '' } : modeOf(g)
  const lane = g.lane
  const worstLeg = legs.some((l) => l.status.tone === 'alarm') ? 'alarm' : legs.some((l) => l.status.tone === 'warning') ? 'warning' : 'neutral'
  const tone: GroupTone = state.tone === 'alarm' || worstLeg === 'alarm' ? 'alarm' : state.tone === 'warning' || worstLeg === 'warning' ? 'warning' : state.tone

  const view: GroupView = {
    id: g.id,
    policy: g.policy,
    level: g.level,
    levelLabel: (LEVEL_LABEL as Partial<Record<string, string>>)[g.level] ?? g.level,
    selection: g.selection,
    owner: g.owner,
    ...(lane !== undefined && { lane }),
    ...(lane !== undefined && showLane && laneLabel.has(lane) && { laneLabel: laneLabel.get(lane) }),
    modeText: mode.text,
    modeTitle: mode.title,
    stateKind: state.kind,
    stateText: state.text,
    stateTone: state.tone,
    ...(backupIssue !== undefined && { backupIssue }),
    ...(issueText !== undefined && { issueText }),
    stateTitle: [state.title, issueText !== undefined && (s?.state === 'ok' || s?.state === 'redundancy_lost') ? issueText : '', s?.cause !== undefined && (s.onBackup || s.switched === true) ? CAUSE_TEXT[s.cause] : ''].filter(Boolean).join('. '),
    ...(note !== undefined && { note }),
    noteTone,
    flags,
    legs,
    simple,
    boxed,
    compact,
    tone,
    sentence: '',
    passive,
    ...(urls && { urls }),
  }
  view.sentence = groupSentence(view)
  return view
}

function feedProblemOf(n: LegFeedNode): FeedProblem {
  return { label: n.label, health: n.health.toUpperCase() }
}

function legSentence(l: GroupLegView): string {
  if (l.urlLabel !== undefined) return l.url !== undefined ? `${l.urlLabel}: ${l.url}` : l.urlLabel
  return [
    l.letter ? `input ${l.letter} ${l.label}` : l.label,
    ...(l.endpoint ? [netText(l.endpoint)] : []),
    l.roleLabel.toLowerCase(),
    l.status.text.toLowerCase().replace(' · ', ', '),
    ...(l.fallback ? ['fallback leg'] : []),
    ...(l.chip ? [l.chip.text] : []),
    ...(l.feedProblem ? [`${l.feedProblem.label} ${l.feedProblem.health}`] : []),
    ...l.reasons,
  ].join(', ')
}

function groupSentence(g: GroupView): string {
  if (g.urls) return `${g.levelLabel}: ${urlsText(g.urls)}`
  return [
    `${g.levelLabel}${g.laneLabel ? ` in ${g.laneLabel}` : ''}`,
    ...(g.modeText ? [g.modeText] : []),
    `state ${g.stateText.toLowerCase()}`,
    ...(g.issueText ? [g.issueText] : []),
    ...g.flags.map((f) => f.text.toLowerCase()),
    ...(g.note ? [g.note] : []),
  ].join(', ')
}

/** The pills a group puts on the input it has a leg on: `A`, `MAIN · ACTIVE`, `BACKUP #2 · STANDBY`, and what is worth a pill. */
export interface LegPill {
  id: string
  text: string
  title: string
  tone: 'role' | 'standby' | 'info' | 'warning' | 'alarm' | 'neutral'
}

export function legPillsOf(g: GroupView, leg: GroupLegView): LegPill[] {
  // One neutral pill for the whole URL group, on the first leg: no role, no on-air or standby word.
  if (g.urls) return g.legs[0]?.pos === leg.pos ? [{ id: `urls:${g.id}`, text: urlsText(g.urls), title: urlsTitle(g.urls), tone: 'neutral' }] : []
  const where = `${g.levelLabel} group`
  const pills: LegPill[] = []
  const word = leg.standbyDevice ? standbyDeviceWord(leg.selected) : leg.notInUse ? 'NOT IN USE' : leg.carrying ? (g.legs.some((l) => l.carrying) ? 'ACTIVE' : '') : g.legs.some((l) => l.carrying) || g.stateKind === 'none' ? 'STANDBY' : ''
  pills.push({
    id: `leg:${g.id}:${String(leg.pos)}`,
    text: word ? `${leg.roleLabel} · ${word}` : leg.roleLabel,
    title: `${leg.roleLabel} leg of the ${where}. ${leg.status.title}`,
    tone: leg.carrying && !leg.notInUse ? 'role' : 'standby',
  })
  if (leg.idle && !leg.carrying) {
    pills.push({ id: `idle:${g.id}:${String(leg.pos)}`, text: 'IDLE', title: leg.status.title, tone: 'neutral' })
  }
  if (leg.health === 'lost') {
    pills.push({ id: `lost:${g.id}:${String(leg.pos)}`, text: 'LOST', title: leg.status.title, tone: leg.status.tone === 'alarm' ? 'alarm' : 'warning' })
  }
  if (leg.health === 'degraded') {
    pills.push({ id: `degraded:${g.id}:${String(leg.pos)}`, text: 'DEGRADED', title: leg.status.title, tone: 'warning' })
  }
  if (leg.fallback) {
    pills.push({
      id: `fallback:${g.id}:${String(leg.pos)}`,
      text: 'FALLBACK',
      title: 'Mixed mode: the last-priority backup. It is the only leg of this group that warns while it carries',
      tone: leg.carrying ? 'warning' : 'neutral',
    })
  }
  if (leg.chip) pills.push({ id: `chip:${g.id}:${String(leg.pos)}`, text: leg.chip.text, title: leg.chip.title, tone: 'standby' })
  return pills
}

/** The lines "Path as text" adds for the groups of a hop. */
export function groupLines(groups: readonly GroupView[]): string[] {
  const lines: string[] = []
  for (const g of groups) {
    if (g.passive) {
      lines.push(`${g.levelLabel}: ${g.urls ? urlsText(g.urls) : ''}`)
      for (const l of g.legs) lines.push(l.sentence)
      continue
    }
    lines.push(`Redundancy: ${g.sentence}`)
    for (const l of g.legs) lines.push(`Leg: ${l.sentence}`)
  }
  return lines
}

/** The label of the fact about a node in the "Selected block" panel: `Redundancy`, or the role of the URL for a leg of a URL group. */
export function legFactLabel(g: GroupView, leg: GroupLegView): string {
  return g.passive ? (leg.urlLabel ?? 'URL') : 'Redundancy'
}

/** The words of the fact about a node in the "Selected block" panel; for a URL leg, the URL as sent (no state words). */
export function legFact(g: GroupView, leg: GroupLegView): string {
  if (g.passive) return leg.url ?? ''
  return `${leg.roleLabel.toLowerCase()} leg of the ${g.levelLabel.toLowerCase()} group (${[g.modeText, g.stateText.toLowerCase()].filter(Boolean).join(', ')}): ${leg.status.text.toLowerCase()}${leg.chip ? `, ${leg.chip.text}` : ''}`
}

// ---- height of a box in the card (fixed, so the blocks are where the layout says) ----

export const GROUP_BOX = { border: 2, head: 54, line: 16, notePad: 8, flagLine: 24, flagGap: 4, legRow: 52, charW: 6.8, inset: 16 } as const

/** Width in px of the text of a box inside a card of this inner width (the card's padding and the box's own are taken off). */
export function boxTextWidth(cardInnerWidth: number): number {
  return Math.max(120, cardInnerWidth - 24 - GROUP_BOX.inset - 2 * GROUP_BOX.border)
}

function noteLines(text: string, w: number): number {
  const perLine = Math.max(8, Math.floor(w / GROUP_BOX.charW))
  return Math.max(1, Math.ceil(text.length / perLine))
}

function flagLines(flags: readonly GroupFlag[], w: number): number {
  if (flags.length === 0) return 0
  let lines = 1
  let used = 0
  for (const f of flags) {
    const width = f.text.length * GROUP_BOX.charW + 22
    if (used > 0 && used + width + GROUP_BOX.flagGap > w) {
      lines++
      used = 0
    }
    used += width + GROUP_BOX.flagGap
  }
  return lines
}

/** Height in px of the box of a group for a text width; 0 when it is not drawn. */
export function groupHeight(g: GroupView, textW: number): number {
  if (!g.boxed) return 0
  const flags = flagLines(g.flags, textW)
  return (
    2 * GROUP_BOX.border +
    GROUP_BOX.head +
    (flags > 0 ? flags * GROUP_BOX.flagLine + (flags - 1) * GROUP_BOX.flagGap + 4 : 0) +
    (g.note ? noteLines(g.note, textW) * GROUP_BOX.line + GROUP_BOX.notePad : 0) +
    (g.compact ? 0 : g.legs.length * GROUP_BOX.legRow)
  )
}

/** Height of the note of a box and of its flag rows, so that the view gives each the room the height counted. */
export function groupParts(g: GroupView, textW: number): { note: number; flags: number } {
  const flags = flagLines(g.flags, textW)
  return {
    note: g.note ? noteLines(g.note, textW) * GROUP_BOX.line + GROUP_BOX.notePad : 0,
    flags: flags > 0 ? flags * GROUP_BOX.flagLine + (flags - 1) * GROUP_BOX.flagGap + 4 : 0,
  }
}
