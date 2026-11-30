import type { TimelineInterval } from '@/api/alarmTimeline'
import { severityRank } from '@/domain/severity'

/*
 * Pure model of the alarm timeline graphs: intervals -> bars -> lanes, groups, the default selection, the
 * layout of bars on a time axis, and the counts and alarm-seconds of a set of alarms. The unit of every count
 * is one alarm row of the server (one interval, raise to clear, drawn as one bar); a PID is an attribute of
 * that alarm, never a series or a multiplier. Nothing here touches the DOM, so the behaviour is tested
 * without rendering.
 */

/** An interval with its times in unix seconds. `end` is null while the alarm is not cleared. */
export interface Bar {
  alarm: TimelineInterval
  start: number
  end: number | null
}

export const toBar = (alarm: TimelineInterval): Bar => ({
  alarm,
  start: Date.parse(alarm.start) / 1000,
  end: alarm.end === null ? null : Date.parse(alarm.end) / 1000,
})

/** One row of the graph: the occurrences of one alarm on one block, or of one group of alarms. */
export interface Lane {
  key: string
  /** Alarm name, or the group's label in group lanes. */
  label: string
  /** `vDCM name · entity label`; in group lanes the number of alarms (bars) of the lane, e.g. "3 alarms". */
  detail: string
  /** A lane of a whole group or alarm type (all its bars overlaid), not of one alarm identity. */
  grouped?: boolean
  /** The alarm type's id, for its colour and marker when the lane has no bar (a required alarm that did not occur). */
  typeId?: number
  bars: Bar[]
  /** Worst severity of the lane's bars. */
  severity: string
  /** The ETR 290 priority (p1..p3) of the alarm; absent in group lanes and for other alarms. */
  priority?: string
  category: string
  vdcmId: string
  vdcmName: string
  name: string
  /** Some bar has no end. */
  open: boolean
  flapping: boolean
  /** Latest end of any bar, or +Infinity while open: orders the default view. */
  lastActive: number
}

export const laneKeyOf = (a: TimelineInterval): string => `${a.vdcmId}|${a.identity}`

export type GroupBy = 'category' | 'severity' | 'vdcm' | 'name'
export const GROUP_BYS: readonly { id: GroupBy; label: string }[] = [
  { id: 'category', label: 'Category' },
  { id: 'severity', label: 'Severity' },
  { id: 'vdcm', label: 'Device' },
  { id: 'name', label: 'Alarm name' },
]

export interface GroupRef {
  key: string
  label: string
}

const CATEGORY_LABEL: Record<string, string> = {
  etr290_p1: 'ETR 290 P1',
  etr290_p2: 'ETR 290 P2',
  etr290_p3: 'ETR 290 P3',
  av: 'Audio and video',
  ca: 'Conditional access',
}

export function categoryTitle(category: string): string {
  const known = CATEGORY_LABEL[category]
  if (known) return known
  const words = category.replaceAll('_', ' ')
  return words.charAt(0).toUpperCase() + words.slice(1)
}

const SEVERITY_LABEL: Record<string, string> = { critical: 'Critical', major: 'Major', minor: 'Minor', warning: 'Warning', info: 'Info' }

/** The group an alarm belongs to under a grouping. */
export function groupOf(lane: Pick<Lane, 'category' | 'severity' | 'vdcmId' | 'vdcmName' | 'name'>, by: GroupBy): GroupRef {
  switch (by) {
    case 'category':
      return { key: lane.category, label: categoryTitle(lane.category) }
    case 'severity':
      return { key: lane.severity, label: SEVERITY_LABEL[lane.severity] ?? lane.severity }
    case 'vdcm':
      return { key: lane.vdcmId, label: lane.vdcmName }
    case 'name':
      return { key: lane.name, label: lane.name }
  }
}

const sourceDetail = (a: TimelineInterval) => (a.entityLabel === '' ? a.vdcmName : `${a.vdcmName} · ${a.entityLabel}`)

/** One lane per alarm identity (same alarm, same block, same vDCM), bars in time order. */
export function buildLanes(intervals: readonly TimelineInterval[]): Lane[] {
  const byKey = new Map<string, Bar[]>()
  for (const a of intervals) {
    const bar = toBar(a)
    const list = byKey.get(laneKeyOf(a))
    if (list) list.push(bar)
    else byKey.set(laneKeyOf(a), [bar])
  }
  const lanes: Lane[] = []
  for (const [key, bars] of byKey) {
    bars.sort((a, b) => a.start - b.start || a.alarm.alarmId.localeCompare(b.alarm.alarmId))
    const newest = bars[bars.length - 1]
    if (!newest) continue
    const a = newest.alarm
    const worst = bars.reduce((w, b) => (severityRank(b.alarm.severity) < severityRank(w) ? b.alarm.severity : w), a.severity)
    const open = bars.some((b) => b.end === null)
    lanes.push({
      key,
      label: a.name,
      detail: sourceDetail(a),
      ...(a.typeId !== undefined && { typeId: a.typeId }),
      bars,
      severity: worst,
      ...(a.priority && { priority: a.priority }),
      category: a.category,
      vdcmId: a.vdcmId,
      vdcmName: a.vdcmName,
      name: a.name,
      open,
      flapping: bars.some((b) => b.alarm.state === 'flapping' || b.alarm.flapCount > 0),
      lastActive: open ? Infinity : Math.max(...bars.map((b) => b.end ?? 0)),
    })
  }
  return lanes.sort(compareLanes)
}

/** Open first, then worst severity, then the most recently active, then by name. */
export function compareLanes(a: Lane, b: Lane): number {
  if (a.open !== b.open) return a.open ? -1 : 1
  return (
    severityRank(a.severity) - severityRank(b.severity) ||
    b.lastActive - a.lastActive ||
    a.label.localeCompare(b.label) ||
    a.detail.localeCompare(b.detail)
  )
}

/** Lanes under their group, groups in a stable order (severity by rank, the rest by label). */
export function groupLanes(lanes: readonly Lane[], by: GroupBy): { group: GroupRef; lanes: Lane[] }[] {
  const groups = new Map<string, { group: GroupRef; lanes: Lane[] }>()
  for (const lane of lanes) {
    const g = groupOf(lane, by)
    const entry = groups.get(g.key)
    if (entry) entry.lanes.push(lane)
    else groups.set(g.key, { group: g, lanes: [lane] })
  }
  const out = [...groups.values()]
  out.sort((a, b) => (by === 'severity' ? severityRank(a.group.key) - severityRank(b.group.key) : a.group.label.localeCompare(b.group.label, undefined, { numeric: true })))
  return out
}

/** One lane that overlays the bars of `members` (packed in rows when they overlap); its count is the number of bars. */
export function overlayLanes(key: string, label: string, members: readonly Lane[], extra: Partial<Pick<Lane, 'priority' | 'typeId'>> = {}): Lane {
  const bars = members.flatMap((l) => l.bars).sort((a, b) => a.start - b.start)
  const first = members[0]
  const open = members.some((l) => l.open)
  return {
    key,
    label,
    detail: `${String(bars.length)} ${bars.length === 1 ? 'alarm' : 'alarms'}`,
    grouped: true,
    bars,
    severity: members.reduce((w, l) => (severityRank(l.severity) < severityRank(w) ? l.severity : w), first?.severity ?? 'info'),
    ...extra,
    category: first?.category ?? '',
    vdcmId: first?.vdcmId ?? '',
    vdcmName: first?.vdcmName ?? '',
    name: label,
    open,
    flapping: members.some((l) => l.flapping),
    lastActive: open ? Infinity : Math.max(-Infinity, ...members.map((l) => l.lastActive)),
  }
}

/** A lane per group: all the bars of the group overlaid (packed in rows when they overlap). */
export function groupAsLanes(lanes: readonly Lane[], by: GroupBy): Lane[] {
  return groupLanes(lanes, by).map(({ group, lanes: members }) => {
    const first = members[0]
    return overlayLanes(`group:${by}:${group.key}`, group.label, members, {
      ...(by === 'category' && first?.priority && { priority: first.priority }),
      ...(by === 'name' && first?.typeId !== undefined && { typeId: first.typeId }),
    })
  })
}

// ---- selection --------------------------------------------------------------------------------

export interface PickedAlarm {
  key: string
  label: string
}
export interface PickedGroup {
  by: GroupBy
  key: string
  label: string
}

/** What the user chose to see. Nothing chosen (`custom: false`) means the default view. */
export interface Selection {
  custom: boolean
  alarms: PickedAlarm[]
  groups: PickedGroup[]
}

export const DEFAULT_SELECTION: Selection = { custom: false, alarms: [], groups: [] }

/** How long after it ended an alarm still counts as "recently active" in the default view. */
export function recentSeconds(windowSeconds: number): number {
  return Math.max(3600, Math.round(windowSeconds / 4))
}

/** Lanes the default view shows: open now, or active in the last quarter of the range (at least an hour). */
export function defaultLanes(lanes: readonly Lane[], win: { from: number; to: number }): Lane[] {
  const recent = win.to - recentSeconds(win.to - win.from)
  return lanes.filter((l) => l.open || l.lastActive >= recent)
}

const groupToken = (by: GroupBy, key: string) => `${by}\u0000${key}`

/** Lanes of a custom choice: picked alarms (an empty lane if it was quiet in this range) and every alarm of a picked group. */
export function selectedLanes(lanes: readonly Lane[], selection: Selection): Lane[] {
  const alarmKeys = new Set(selection.alarms.map((a) => a.key))
  const groupTokens = new Set(selection.groups.map((g) => groupToken(g.by, g.key)))
  const out = lanes.filter(
    (l) => alarmKeys.has(l.key) || [...groupTokens].some((t) => GROUP_BYS.some(({ id }) => groupToken(id, groupOf(l, id).key) === t)),
  )
  const present = new Set(out.map((l) => l.key))
  for (const a of selection.alarms) {
    if (present.has(a.key) || lanes.some((l) => l.key === a.key)) continue
    const [vdcmId = '', ...rest] = a.key.split('|')
    out.push({
      key: a.key, label: a.label, detail: 'no activity in this range', bars: [], severity: 'info', category: '', vdcmId, vdcmName: '',
      name: rest.join('|'), open: false, flapping: false, lastActive: -Infinity,
    })
  }
  return out.sort(compareLanes)
}

const toPick = (l: Lane): PickedAlarm => ({ key: l.key, label: l.label })

const coversLane = (g: PickedGroup, l: Lane) => groupOf(l, g.by).key === g.key

/**
 * Turns lanes on or off in the choice. The first change leaves the default view and starts from the lanes
 * on screen. Switching on a whole group also remembers the group, so alarms that join it later show up.
 * Switching one alarm off inside a picked group drops the group pick and keeps its other alarms one by one.
 */
export function toggleLanes(
  selection: Selection,
  current: readonly Lane[],
  all: readonly Lane[],
  target: readonly Lane[],
  on: boolean,
  group?: PickedGroup,
): Selection {
  let alarms = selection.custom ? selection.alarms : current.map(toPick)
  let groups = selection.custom ? selection.groups : []
  const keys = new Set(target.map((l) => l.key))
  const add = (lanes: readonly Lane[]) => {
    const have = new Set(alarms.map((a) => a.key))
    alarms = [...alarms, ...lanes.filter((l) => !have.has(l.key)).map(toPick)]
  }
  if (on) {
    add(target)
    if (group && !groups.some((g) => g.by === group.by && g.key === group.key)) groups = [...groups, group]
  } else {
    for (const g of groups.filter((x) => all.some((l) => keys.has(l.key) && coversLane(x, l)))) {
      groups = groups.filter((x) => x !== g)
      add(all.filter((l) => coversLane(g, l) && !keys.has(l.key)))
    }
    alarms = alarms.filter((a) => !keys.has(a.key))
  }
  return { custom: true, alarms, groups }
}

export function chosenLanes(lanes: readonly Lane[], selection: Selection, win: { from: number; to: number }): Lane[] {
  return selection.custom ? selectedLanes(lanes, selection) : defaultLanes(lanes, win)
}

// ---- layout -----------------------------------------------------------------------------------

export const MIN_BAR_PX = 3
export const MAX_ROWS = 6
/** Marks whose left edges are within this many px of the first mark of a cluster are drawn as one cluster mark. */
export const CLUSTER_PX = 3
/** Only bars narrower than this can join a cluster: a bar wider than a pixel is always drawn on its own. */
export const SOLO_BAR_PX = 1
/** Width of one digit of a cluster's count badge, and the room it needs around the number. */
const BADGE_DIGIT_PX = 6
const BADGE_PAD_PX = 4

export interface BarRect {
  /** The alarm of this mark; for a cluster the earliest of its alarms. */
  bar: Bar
  x: number
  w: number
  row: number
  /** The alarm began before the window / is still going (or ends after it): the bar is cut there. */
  clippedLeft: boolean
  clippedRight: boolean
  /** Not cleared: drawn with an arrow at its right end. */
  ongoing: boolean
  /** Two or more alarms closer than CLUSTER_PX at this width, drawn as one mark: all of them, in time order. */
  cluster?: Bar[]
  /** The count printed beside a cluster mark, present only when there is room before the next mark of its row. */
  badge?: string
}

export interface LaneLayout {
  rects: BarRect[]
  rows: number
}

/**
 * Places a lane's bars on an axis `width` px wide that spans `win`. Bars are clipped to the window, no bar is
 * narrower than MIN_BAR_PX (an alarm that lasted a second is still a mark), and bars that would overlap go to
 * the next row. Bars outside the window are left out. This is the only aggregation of the graph: bars narrower
 * than SOLO_BAR_PX whose marks start within CLUSTER_PX of the first mark of their cluster become one cluster
 * mark (`cluster` lists the alarms); a bar wider than a pixel, and an alarm that is still going, always stay
 * individual, so a sustained outage is never hidden. An alarm that is not cleared runs to `now` when given,
 * otherwise to the end of the window.
 */
export function layoutLane(lane: Pick<Lane, 'bars'>, win: { from: number; to: number }, width: number, now?: number): LaneLayout {
  const span = win.to - win.from
  if (!(span > 0) || !(width > 0)) return { rects: [], rows: 1 }
  const px = width / span
  const rects: BarRect[] = []
  const small: BarRect[] = []
  for (const bar of lane.bars) {
    const end = bar.end ?? (now === undefined ? Infinity : Math.max(now, bar.start))
    if (bar.start >= win.to || end <= win.from) continue
    const from = Math.max(bar.start, win.from)
    const to = Math.min(end, win.to)
    const x = (from - win.from) * px
    const seconds = Math.max(0, to - from)
    const rect: BarRect = {
      bar,
      x: Math.min(x, Math.max(0, width - MIN_BAR_PX)),
      w: Math.max(MIN_BAR_PX, seconds * px),
      row: 0,
      clippedLeft: bar.start < win.from,
      clippedRight: end > win.to,
      ongoing: bar.end === null,
    }
    if (seconds * px < SOLO_BAR_PX && !rect.ongoing) small.push(rect)
    else rects.push(rect)
  }
  small.sort((a, b) => a.x - b.x)
  let group: BarRect[] = []
  const flush = () => {
    const first = group[0]
    if (first) rects.push(group.length === 1 ? first : clusterRect(group))
    group = []
  }
  for (const r of small) {
    const anchor = group[0]
    if (anchor && r.x - anchor.x > CLUSTER_PX) flush()
    group.push(r)
  }
  flush()
  rects.sort((a, b) => a.x - b.x)
  const rowEnds: number[] = []
  for (const r of rects) {
    let row = rowEnds.findIndex((e) => e + 1 <= r.x)
    if (row === -1) row = rowEnds.length < MAX_ROWS ? rowEnds.length : MAX_ROWS - 1
    rowEnds[row] = Math.max(rowEnds[row] ?? 0, r.x + r.w)
    r.row = row
  }
  // The count of a cluster is printed beside it when the next mark of its row is far enough away.
  const lastOfRow = new Map<number, BarRect>()
  for (let i = rects.length - 1; i >= 0; i--) {
    const r = rects[i]
    if (!r) continue
    const next = lastOfRow.get(r.row)
    if (r.cluster) {
      const text = String(r.cluster.length)
      const need = text.length * BADGE_DIGIT_PX + BADGE_PAD_PX
      const free = (next ? next.x : width) - (r.x + r.w)
      if (free >= need) r.badge = text
    }
    lastOfRow.set(r.row, r)
  }
  return { rects, rows: Math.max(1, rowEnds.length) }
}

/** One mark for several sub-pixel alarms: it spans from the first mark's left edge to the last mark's right edge. */
function clusterRect(members: BarRect[]): BarRect {
  const bars = members.map((m) => m.bar).sort((a, b) => a.start - b.start)
  const x = Math.min(...members.map((m) => m.x))
  const right = Math.max(...members.map((m) => m.x + m.w))
  return {
    bar: bars[0] as Bar,
    x,
    w: right - x,
    row: 0,
    clippedLeft: members.some((m) => m.clippedLeft),
    clippedRight: members.some((m) => m.clippedRight),
    ongoing: false,
    cluster: bars,
  }
}

/** What a cluster mark stands for: how many alarms, over what span, and the longest of them. */
export function clusterSummary(bars: readonly Bar[], now: number): { count: number; from: number; to: number; longest: number } {
  let from = Infinity
  let to = -Infinity
  let longest = 0
  for (const b of bars) {
    const end = b.end ?? now
    from = Math.min(from, b.start)
    to = Math.max(to, end)
    longest = Math.max(longest, end - b.start)
  }
  return { count: bars.length, from, to: Math.max(to, from), longest: Math.max(0, longest) }
}

export interface Placed {
  lane: Lane
  /** Top of the lane's block, which starts with its group heading when it has one. */
  top: number
  /** Height of the whole block: heading, if any, plus the lane. */
  height: number
  /** Present on the first lane of a group when lanes are shown under group headings. */
  heading?: GroupRef
  headingHeight: number
  /** Height of one row of bars in px (ROW_PX times the density scale). */
  row: number
  pad: number
  layout: LaneLayout
}

export const ROW_PX = 16
export const LANE_PAD_PX = 8
export const HEADING_PX = 22

/**
 * Stacks lanes top to bottom; returns them with their offsets and the total height. With `by`, a heading row
 * is put before the first lane of each run of lanes that share a group (the caller orders lanes by group).
 * `scale` is the density's type scale (1, or 1.5 on a wall display): lane heights follow the text.
 */
export function placeLanes(
  lanes: readonly Lane[],
  win: { from: number; to: number },
  width: number,
  by?: GroupBy,
  scale = 1,
  now?: number,
): { placed: Placed[]; height: number } {
  let top = 0
  let previous: string | undefined
  const row = ROW_PX * scale
  const pad = LANE_PAD_PX * scale
  const placed = lanes.map((lane) => {
    const layout = layoutLane(lane, win, width, now)
    const group = by ? groupOf(lane, by) : undefined
    const showHeading = group !== undefined && group.key !== previous
    previous = group?.key
    const headingHeight = showHeading ? HEADING_PX * scale : 0
    const height = headingHeight + layout.rows * row + pad * 2
    const p: Placed = { lane, top, height, headingHeight, row, pad, layout, ...(showHeading && { heading: group }) }
    top += height
    return p
  })
  return { placed, height: top }
}

/** Indices of the lanes that intersect the viewport, with `overscan` px on both sides (a long list draws only these). */
export function visibleSlice(placed: readonly Placed[], scrollTop: number, viewport: number, overscan = 120): [number, number] {
  const lo = scrollTop - overscan
  const hi = scrollTop + viewport + overscan
  let first = 0
  while (first < placed.length && (placed[first]?.top ?? 0) + (placed[first]?.height ?? 0) < lo) first++
  let last = first
  while (last < placed.length && (placed[last]?.top ?? 0) <= hi) last++
  return [first, last]
}

// ---- counts and alarm-seconds ----------------------------------------------------------------

/** Seconds of [start, end) inside the window; an alarm without an end runs to `now`. */
export function clippedSeconds(bar: Bar, win: { from: number; to: number }, now: number): number {
  const end = Math.min(bar.end ?? now, win.to)
  const start = Math.max(bar.start, win.from)
  return end > start ? Math.floor(end - start) : 0
}

/**
 * Seconds in the window during which at least one of the bars was active (overlaps counted once; an alarm
 * without an end runs to `now`). This is the "alarm time" of a group.
 */
export function unionSeconds(bars: readonly Bar[], win: { from: number; to: number }, now: number): number {
  const spans = bars
    .map((b): [number, number] => [Math.max(b.start, win.from), Math.min(b.end ?? now, win.to)])
    .filter(([a, z]) => z > a)
    .sort((x, y) => x[0] - y[0])
  let total = 0
  let cur: [number, number] | undefined
  for (const s of spans) {
    if (cur && s[0] <= cur[1]) cur[1] = Math.max(cur[1], s[1])
    else {
      if (cur) total += cur[1] - cur[0]
      cur = [s[0], s[1]]
    }
  }
  if (cur) total += cur[1] - cur[0]
  return Math.round(total)
}

/** A brief alarm ended inside its raise soak (the server's `suppressed`): a blip, still counted once. */
export const isBrief = (a: Pick<TimelineInterval, 'suppressed'>): boolean => a.suppressed === true

/** The alarm flapped (or is flapping): its bar is first raise to last clear, with gaps. */
export const isFlapped = (a: Pick<TimelineInterval, 'state' | 'flapCount'>): boolean => a.state === 'flapping' || a.flapCount > 0

export interface AlarmCounts {
  total: number
  sustained: number
  brief: number
}

/** One alarm row = one alarm. Everything that says "N alarms" on the graphs comes from this. */
export function countAlarms(alarms: Iterable<Pick<TimelineInterval, 'suppressed'>>): AlarmCounts {
  let brief = 0
  let total = 0
  for (const a of alarms) {
    total += 1
    if (isBrief(a)) brief += 1
  }
  return { total, brief, sustained: total - brief }
}

/** "3 alarms (1 sustained, 2 brief)", "1 alarm (1 sustained)", "0 alarms". */
export function describeCounts(c: AlarmCounts): string {
  const parts = [c.sustained > 0 && `${String(c.sustained)} sustained`, c.brief > 0 && `${String(c.brief)} brief`].filter(Boolean)
  return `${String(c.total)} ${c.total === 1 ? 'alarm' : 'alarms'}${parts.length > 0 ? ` (${parts.join(', ')})` : ''}`
}

/** Like formatDuration, but exact below ten seconds ("0.4 s", "1 s"): a blip that lasted a second says so. */
export function formatExactDuration(seconds: number): string {
  const s = Math.max(0, seconds)
  if (s < 10) return `${s.toFixed(1).replace(/\.0$/, '')} s`
  return formatDuration(s)
}

/** "42 s", "7 min", "2.5 h", "3 d": how long something lasted, for tooltips and summaries. */
export function formatDuration(seconds: number): string {
  const trim = (n: number) => n.toFixed(1).replace(/\.0$/, '')
  if (seconds < 60) return `${String(Math.round(seconds))} s`
  if (seconds < 3600) return `${String(Math.round(seconds / 60))} min`
  if (seconds < 86400) return `${trim(seconds / 3600)} h`
  return `${trim(seconds / 86400)} d`
}
