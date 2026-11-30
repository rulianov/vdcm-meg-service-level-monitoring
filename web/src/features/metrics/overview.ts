import type { TimelineInterval } from '@/api/alarmTimeline'
import type { Hop, MetricPoint, MetricsSeries } from '@/api/metrics'
import type { PathHop, PathRole, PathStage, ServicePath } from '@/api/path'
import { SHAPES } from '@/features/alarmTimeline/alarmColour'
import { hopVar } from './chartTheme'
import { labelFor, seriesStats, type ChartSeries, type HopTag, type LineStyle } from './series'

/*
 * The overview of a service's Metrics tab: the same metric of every block on one chart, so that the TS bitrate
 * going into the first vDCM can be read against the one coming out of the last. The server already answers a
 * service-wide query with every block's series (each carries its `entity`); this file regroups them.
 *
 * Only metrics that mean the same thing in every block are overlaid, and a chart never mixes a unit or a kind
 * (gauge, rate, events). What differs by design stays in the per-device sections: processing, packager, de-jitter,
 * status and scrambling flags and buffer levels. The bitrate of the service itself (one programme inside a transport
 * stream) is overlaid too, as a family of its own next to the TS bitrate.
 */

/** One metric of a family and the word that names it in a legend ("In", "Before FEC", "SRT"). */
export interface FamilyPart {
  key: string
  label: string
}

export interface OverviewFamily {
  id: string
  title: string
  /** What the y axis counts or measures: one unit per chart. */
  unit: string
  /** `events`: counts of things that happened per step, drawn as dots. */
  mode: 'line' | 'events'
  /**
   * `sum`: the series of one block and metric are added into one line (counters of occurrences: the sum over PIDs or
   * connections is the number that matters). `none`: each series stays a line of its own (a gauge per connection).
   */
  merge: 'sum' | 'none'
  parts: readonly FamilyPart[]
  /**
   * Transports a block must have for the family to mean anything (`udp` for the RTP/FEC counters, `abr2ts` for the ABR2TS
   * ones; the vocabulary of the server's `requires`, internal/metrics/relevance.go). Absent: every block. A monitor that
   * does not tell the transports of its blocks leaves every family on.
   */
  needs?: readonly string[]
  /**
   * Lines a chart needs to be drawn. Default 2: the point of the overview is to read one block against another. A family
   * that is about the service's own input (the ABR2TS download errors) is worth a chart for a single block.
   */
  minLines?: number
}

/** Does a block of this transport belong on the chart of the family? */
export function blockFits(family: OverviewFamily, block: { transport?: string | undefined; transportKnown: boolean }): boolean {
  if (!family.needs || !block.transportKnown) return true
  return block.transport !== undefined && family.needs.includes(block.transport)
}

export const OVERVIEW_FAMILIES: readonly OverviewFamily[] = [
  {
    id: 'ts-bitrate',
    title: 'TS bitrate, in and out',
    unit: 'bit/s',
    mode: 'line',
    merge: 'none',
    parts: [
      { key: 'input.ts_bitrate', label: 'In' },
      { key: 'output.ts_bitrate', label: 'Out' },
    ],
  },
  {
    id: 'svc-bitrate',
    title: 'Service bitrate, in and out',
    unit: 'bit/s',
    mode: 'line',
    merge: 'none',
    parts: [
      { key: 'input.svc_bitrate', label: 'In' },
      { key: 'output.svc_bitrate', label: 'Out' },
    ],
  },
  {
    id: 'cc-errors',
    title: 'Continuity counter errors',
    unit: 'CC errors',
    mode: 'events',
    merge: 'sum',
    parts: [{ key: 'input.cc_errors', label: 'In' }],
  },
  {
    id: 'abr2ts-download',
    title: 'ABR2TS download errors',
    unit: 'download errors',
    mode: 'events',
    merge: 'sum',
    parts: [{ key: 'abr2ts.download_errors', label: 'In' }],
    needs: ['abr2ts'],
    minLines: 1,
  },
  {
    id: 'abr2ts-rtt',
    title: 'ABR2TS origin round-trip time',
    unit: 'us',
    mode: 'line',
    merge: 'none',
    parts: [{ key: 'abr2ts.rtt_avg', label: 'In' }],
    needs: ['abr2ts'],
    minLines: 1,
  },
  {
    id: 'fec-missing',
    title: 'Packets missing before and after FEC',
    unit: 'packets/s',
    mode: 'line',
    merge: 'sum',
    needs: ['udp'],
    parts: [
      { key: 'fec.missing_pre', label: 'Before FEC' },
      { key: 'fec.missing_post', label: 'After FEC' },
    ],
  },
  {
    id: 'link-rtt',
    title: 'Link round-trip time',
    unit: 'ms',
    mode: 'line',
    merge: 'none',
    parts: [
      { key: 'srt.rtt', label: 'SRT' },
      { key: 'rist.rtt', label: 'RIST' },
      { key: 'zixi.rtt', label: 'Zixi' },
    ],
  },
  {
    id: 'link-loss',
    title: 'Link lost packets',
    unit: 'packets/s',
    mode: 'line',
    merge: 'sum',
    parts: [
      { key: 'srt.lost', label: 'SRT' },
      { key: 'zixi.lost', label: 'Zixi' },
    ],
  },
  {
    id: 'out-dropped',
    title: 'Dropped packets',
    unit: 'packets/s',
    mode: 'line',
    merge: 'sum',
    parts: [{ key: 'output.dropped_packets', label: 'Out' }],
  },
]

/** More candidate lines than this on one chart: every hop folds to its strongest line until its "expand" chip is used. */
export const MAX_CANDIDATES = 12
/** The highest line maximum is more than this many times the lowest: a flat line at the bottom cannot be read, offer small multiples. */
export const SPLIT_RATIO = 20
/** Alarm states that count as "open" for the standby chip and for opening a block's section. */
export const ACTIVE_ALARM_STATES: ReadonlySet<string> = new Set(['open', 'flapping', 'clearing'])

/** Every metric key the overview asks for, once. */
export function overviewKeys(families: readonly OverviewFamily[] = OVERVIEW_FAMILIES): string[] {
  return [...new Set(families.flatMap((f) => f.parts.map((p) => p.key)))]
}

/**
 * Families that the catalogue says at least `minPairs` (block, metric) pairs offer data for. A chart needs two lines to
 * compare anything, so the charts are drawn for 2; the signal-chain strip also wants the numbers of a family that only
 * one block has (the only SRT link of the chain), so the one overview request asks for the families with 1.
 * (A block with several connections can give more lines than this predicts; then the chart simply is not drawn,
 * and the block's own section shows them.)
 */
export function plannedFamilies(hops: readonly Hop[], minPairs = 2): OverviewFamily[] {
  return OVERVIEW_FAMILIES.filter((family) => {
    let pairs = 0
    for (const hop of hops) {
      if (!blockFits(family, hopTransport(hop))) continue
      for (const part of family.parts) if (hop.metrics.some((m) => m.key === part.key && m.available !== false)) pairs++
    }
    return pairs >= Math.min(minPairs, family.minLines ?? minPairs)
  })
}

/** What the overview needs to know of a block's transport. */
export function hopTransport(hop: Pick<Hop, 'transport' | 'relevantPanelIds'>): { transport: string | undefined; transportKnown: boolean } {
  return { transport: hop.transport, transportKnown: hop.relevantPanelIds !== undefined }
}

/** The overview keys that at least one block of the service offers data for; these are the ones worth a query. */
export function offeredKeys(hops: readonly Hop[]): string[] {
  const out = new Set<string>()
  for (const hop of hops) {
    const t = hopTransport(hop)
    // A key counts for a block only through a family that fits the block (no FEC counters of an ABR2TS input).
    const wanted = new Set(OVERVIEW_FAMILIES.filter((f) => blockFits(f, t)).flatMap((f) => f.parts.map((p) => p.key)))
    for (const m of hop.metrics) if (wanted.has(m.key) && m.available !== false) out.add(m.key)
  }
  return [...out]
}

/* ---- the signal chain: which block sits in which hop, and whether it carries the service now ---- */

export interface BlockInfo {
  entityId: string
  vdcmId: string
  vdcmName: string
  label: string
  kind: string
  hop: HopTag
  /** The leg carries the service now. Without a path every block counts as carrying: nothing says otherwise. */
  carrying: boolean
  role?: PathRole
  /** Position in the catalogue (path display order). */
  order: number
  /** What the block is on the wire (`srt`, `udp`, `abr2ts` ...), when the monitor says. */
  transport?: string
  /** The monitor tells the transports of its blocks (then a family that `needs` one leaves the others out). */
  transportKnown: boolean
}

export interface SignalChain {
  blocks: ReadonlyMap<string, BlockInfo>
  /** In path order. */
  hops: readonly HopTag[]
  /** The path was available and told us about at least one block. */
  hasPath: boolean
}

interface Place {
  stage: PathStage
  hop: PathHop
  carrying: boolean
  role?: PathRole
}

/**
 * Hops and roles of the blocks in the catalogue. A hop of the overview is a stage of the path: the main and the
 * backup leg of a pair sit in one stage and so share a hue (the line style tells the active leg from the standby
 * one). A block the path does not name falls back to the stage of its vDCM; without a path at all, a hop is a vDCM
 * and the catalogue order (which is the display order of the path) gives the sequence.
 */
export function describeChain(hops: readonly Hop[], path: ServicePath | undefined): SignalChain {
  const byEntity = new Map<string, Place>()
  const byVdcm = new Map<string, Place>()
  for (const stage of path?.stages ?? []) {
    for (const hop of stage.hops) {
      const note = (id: string, carrying: boolean, role?: PathRole) => {
        if (!byEntity.has(id)) byEntity.set(id, { stage, hop, carrying, ...(role && { role }) })
      }
      for (const n of [...hop.inputs, ...hop.outputs]) note(n.entity.entityId, n.active, n.role)
      for (const b of hop.blocks) note(b.id, hop.active)
      const known = byVdcm.get(hop.vdcm.id)
      if (!known || (!known.hop.active && hop.active)) byVdcm.set(hop.vdcm.id, { stage, hop, carrying: hop.active })
    }
  }

  const draft = hops.map((h, order) => {
    const e = h.entity
    const place = byEntity.get(e.entityId) ?? byVdcm.get(e.vdcmId)
    const key = place ? `stage:${String(place.stage.index)}` : `vdcm:${e.vdcmId}`
    return { e, order, place, key, hop: h }
  })

  const groups = new Map<string, { key: string; stage: number | undefined; first: number; names: string[] }>()
  for (const d of draft) {
    let g = groups.get(d.key)
    if (!g) {
      g = { key: d.key, stage: d.place?.stage.index, first: d.order, names: [] }
      groups.set(d.key, g)
    }
    if (!g.names.includes(d.e.vdcmName)) g.names.push(d.e.vdcmName)
  }
  const sorted = [...groups.values()].sort((a, b) => (a.stage ?? Infinity) - (b.stage ?? Infinity) || a.first - b.first)
  const tags = new Map<string, HopTag>(sorted.map((g, order) => [g.key, { key: g.key, label: g.names.join(' / '), order }]))

  const blocks = new Map<string, BlockInfo>()
  for (const d of draft) {
    const hop = tags.get(d.key)
    if (!hop) continue
    blocks.set(d.e.entityId, {
      entityId: d.e.entityId,
      vdcmId: d.e.vdcmId,
      vdcmName: d.e.vdcmName,
      label: d.e.label,
      kind: d.e.kind,
      hop,
      carrying: d.place?.carrying ?? true,
      ...(d.place?.role && { role: d.place.role }),
      order: d.order,
      ...(d.hop.transport !== undefined && { transport: d.hop.transport }),
      transportKnown: d.hop.relevantPanelIds !== undefined,
    })
  }
  return { blocks, hops: [...tags.values()], hasPath: byEntity.size > 0 || byVdcm.size > 0 }
}

/* ---- lines ---- */

/** A line of an overview chart, with what the selection needs to know about it. */
export interface OverviewLine extends ChartSeries {
  entityId: string
  vdcmId: string
  carrying: boolean
  /** Highest finite value; -1 when there is none. */
  peak: number
  hop: HopTag
}

const finite = (v: number | null): v is number => v !== null && Number.isFinite(v)

/** Adds point lists on a common time axis. A step is null only where every list is null there. */
export function sumPoints(lists: readonly (readonly MetricPoint[])[]): MetricPoint[] {
  const at = new Map<number, number | null>()
  for (const list of lists) {
    for (const [t, v] of list) {
      const prev = at.get(t)
      if (!finite(v)) {
        if (prev === undefined) at.set(t, null)
      } else at.set(t, (prev ?? 0) + v)
    }
  }
  return [...at.entries()].sort(([a], [b]) => a - b)
}

/**
 * For a counter of occurrences split by PID: per step, the PID with most of them ("PID 481") and how many other
 * PIDs also had some. The overview sums the PIDs of a block into one line, and this is what keeps the PID findable.
 */
export function topPidNotes(group: readonly MetricsSeries[]): Map<number, string> {
  const best = new Map<number, { pid: string; v: number; others: number }>()
  for (const s of group) {
    const pid = s.labels.pid
    for (const [t, v] of s.points) {
      if (!finite(v) || v <= 0) continue
      const prev = best.get(t)
      if (!prev) best.set(t, { pid: pid ?? '', v, others: 0 })
      else if (v > prev.v) best.set(t, { pid: pid ?? '', v, others: prev.others + 1 })
      else best.set(t, { ...prev, others: prev.others + 1 })
    }
  }
  const notes = new Map<number, string>()
  for (const [t, b] of best) {
    const name = b.pid === '' ? '' : b.pid === 'other' ? 'other PIDs' : b.pid === 'unattributed' ? 'no PID given' : `PID ${b.pid}`
    if (name === '') continue
    notes.set(t, b.others > 0 ? `${name} and ${String(b.others)} more` : name)
  }
  return notes
}

/** Lines of one family from the service-wide answer, in path order (hop, block, part). Styles are added by `styleLines`. */
export function buildLines(family: OverviewFamily, series: readonly MetricsSeries[], chain: SignalChain): OverviewLine[] {
  const partOf = new Map(family.parts.map((p, i) => [p.key, { ...p, index: i }]))
  const groups = new Map<string, MetricsSeries[]>()
  for (const s of series) {
    const part = partOf.get(s.metric)
    const entityId = s.entity?.entityId
    const block = entityId ? chain.blocks.get(entityId) : undefined
    if (!part || !entityId || !block || !blockFits(family, block)) continue
    const key = family.merge === 'sum' ? `${s.metric}|${entityId}` : `${s.metric}|${entityId}|${labelFor(s.labels, '')}`
    const list = groups.get(key)
    if (list) list.push(s)
    else groups.set(key, [s])
  }

  const built: { line: OverviewLine; partIndex: number }[] = []
  for (const [key, group] of groups) {
    const first = group[0]
    const entityId = first?.entity?.entityId
    const block = entityId ? chain.blocks.get(entityId) : undefined
    const part = first ? partOf.get(first.metric) : undefined
    if (!first || !block || !part) continue
    const points = group.length === 1 ? first.points : sumPoints(group.map((g) => g.points))
    const stats = seriesStats(points)
    if (stats.count === 0) continue
    const suffix = family.merge === 'none' ? labelFor(first.labels, '') : ''
    built.push({
      partIndex: part.index,
      line: {
        id: `ov|${family.id}|${key}`,
        label: `${part.label}: ${block.label}${suffix !== '' ? ` (${suffix})` : ''}`,
        points,
        source: { vdcmId: block.vdcmId, vdcmName: block.vdcmName, entityLabel: block.label, entityKind: block.kind },
        hop: block.hop,
        standby: !block.carrying,
        ...(family.mode === 'events' && group.some((g) => g.labels.pid !== undefined) && { notes: topPidNotes(group) }),
        entityId: block.entityId,
        vdcmId: block.vdcmId,
        carrying: block.carrying,
        peak: stats.max,
      },
    })
  }
  const order = (l: OverviewLine) => chain.blocks.get(l.entityId)?.order ?? 0
  built.sort(
    (a, b) =>
      a.line.hop.order - b.line.hop.order ||
      order(a.line) - order(b.line) ||
      a.partIndex - b.partIndex ||
      a.line.label.localeCompare(b.line.label, undefined, { numeric: true }),
  )
  return built.map((b) => b.line)
}

/**
 * Lightness steps for the lines of one hop (the first keeps the hue as it is). Three steps: a fourth lighter or darker
 * one would fall below the contrast a line needs on one of the two themes (hopPalette.test.ts); further lines of a
 * hop repeat the steps and are told apart by marker shape and the legend text.
 */
export const MIX_STEPS = [0, 0.3, -0.3] as const

/** Line widths: the first hop is the thickest and is drawn first (underneath), so lines that coincide stay visible. */
export function lineWidth(hopOrder: number, hopCount: number, standby: boolean): number {
  const extra = Math.min(Math.max(hopCount - 1 - hopOrder, 0) * 0.6, 1.8)
  return standby ? 1.25 + extra / 2 : 2 + extra
}

/**
 * Colour is the hop, line style is the role: hop hue, active solid and standby dashed and thinner, a lightness step
 * for each further line in the hop, a marker shape per line. Done on the whole set of a chart, before any line is
 * hidden, so that hiding the standby legs does not recolour the rest.
 */
export function styleLines(lines: readonly OverviewLine[], hopCount: number): OverviewLine[] {
  const seen = new Map<string, number>()
  return lines.map((line, index) => {
    const n = seen.get(line.hop.key) ?? 0
    seen.set(line.hop.key, n + 1)
    const style: LineStyle = {
      width: lineWidth(line.hop.order, hopCount, line.standby === true),
      mix: MIX_STEPS[n % MIX_STEPS.length] ?? 0,
      ...(line.standby && { dash: [6, 4], opacity: 0.85 }),
    }
    return { ...line, colour: hopVar(line.hop.order), style, shape: SHAPES[index % SHAPES.length] ?? 'circle' }
  })
}

/* ---- what is shown by default ---- */

export interface Selection {
  shown: OverviewLine[]
  /** Hops folded to their strongest line; the chart offers an "expand" chip for each. */
  collapsed: { hop: HopTag; hidden: number }[]
  /** Lines left out because they are on a standby leg. */
  standbyHidden: number
}

/**
 * The lines a chart starts with: the carrying path (active inputs and the outputs of active hops), plus the standby
 * legs when asked. More than MAX_CANDIDATES candidates fold every hop that is not expanded to its line with the
 * highest peak; if the hops alone are still too many, the strongest MAX_CANDIDATES remain (not once a hop has been
 * expanded: the operator asked for those lines).
 */
export function selectLines(lines: readonly OverviewLine[], opts: { showStandby: boolean; expanded: ReadonlySet<string> }): Selection {
  const candidates = opts.showStandby ? [...lines] : lines.filter((l) => l.carrying)
  const standbyHidden = lines.length - candidates.length
  let shown = candidates
  const collapsed: Selection['collapsed'] = []
  if (candidates.length > MAX_CANDIDATES) {
    const byHop = new Map<string, OverviewLine[]>()
    for (const l of candidates) byHop.set(l.hop.key, [...(byHop.get(l.hop.key) ?? []), l])
    const keep = new Set<string>()
    for (const [key, group] of byHop) {
      if (opts.expanded.has(key) || group.length === 1) {
        for (const l of group) keep.add(l.id)
        continue
      }
      const top = group.reduce((a, b) => (b.peak > a.peak ? b : a))
      keep.add(top.id)
      const tag = group[0]?.hop
      if (tag) collapsed.push({ hop: tag, hidden: group.length - 1 })
    }
    shown = candidates.filter((l) => keep.has(l.id))
    // The strongest-lines cut is for the folded form only: a hop the operator expanded is shown whole.
    if (opts.expanded.size === 0 && shown.length > MAX_CANDIDATES) {
      const strongest = new Set([...shown].sort((a, b) => b.peak - a.peak).slice(0, MAX_CANDIDATES).map((l) => l.id))
      shown = shown.filter((l) => strongest.has(l.id))
    }
  }
  return { shown, collapsed, standbyHidden }
}

/** True when the line maxima differ by more than SPLIT_RATIO: on one axis the small ones are a flat line at the bottom. Zero maxima do not count. */
export function needsSplit(lines: readonly { peak: number }[]): boolean {
  const peaks = lines.map((l) => l.peak).filter((p) => p > 0)
  if (peaks.length < 2) return false
  return Math.max(...peaks) / Math.min(...peaks) > SPLIT_RATIO
}

/** Lines in rows of comparable size, largest first; a row holds lines within SPLIT_RATIO of its largest. Flat zero lines go in the last row. */
export function splitRows<T extends { peak: number }>(lines: readonly T[]): T[][] {
  const positive = lines.filter((l) => l.peak > 0).sort((a, b) => b.peak - a.peak)
  const rows: T[][] = []
  for (const l of positive) {
    const row = rows.at(-1)
    const head = row?.[0]
    if (row && head && head.peak / l.peak <= SPLIT_RATIO) row.push(l)
    else rows.push([l])
  }
  const zero = lines.filter((l) => !(l.peak > 0))
  if (zero.length > 0) {
    if (rows.length === 0) rows.push(zero)
    else rows.at(-1)?.push(...zero)
  }
  // Inside a row keep the order the lines came in (path order), not the order of size.
  return rows.map((row) => lines.filter((l) => row.includes(l)))
}

/* ---- alarms on legs and blocks ---- */

/** Ids of blocks that have an open (open, flapping or clearing) alarm. */
export function blocksWithOpenAlarm(intervals: readonly TimelineInterval[]): Set<string> {
  const out = new Set<string>()
  for (const i of intervals) if (i.entityId !== undefined && ACTIVE_ALARM_STATES.has(i.state)) out.add(i.entityId)
  return out
}

/**
 * A standby leg has an open or flapping alarm: the operator is looking at a service that has lost its protection,
 * and the lines of the leg that is failing are the ones to see. An alarm on a vDCM as a whole (no block) counts for
 * a vDCM that has only standby blocks.
 */
export function standbyHasOpenAlarm(chain: SignalChain, intervals: readonly TimelineInterval[]): boolean {
  const standby = new Set<string>()
  const carryingVdcms = new Set<string>()
  const standbyVdcms = new Set<string>()
  for (const b of chain.blocks.values()) {
    if (b.carrying) carryingVdcms.add(b.vdcmId)
    else {
      standby.add(b.entityId)
      standbyVdcms.add(b.vdcmId)
    }
  }
  return intervals.some((i) => {
    if (!ACTIVE_ALARM_STATES.has(i.state)) return false
    if (i.entityId !== undefined) return standby.has(i.entityId)
    return standbyVdcms.has(i.vdcmId) && !carryingVdcms.has(i.vdcmId)
  })
}
