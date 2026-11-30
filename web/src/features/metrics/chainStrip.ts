import type { TimelineInterval } from '@/api/alarmTimeline'
import type { MetricPoint } from '@/api/metrics'
import { asSeverity, severityRank, SEVERITY_META, type Severity } from '@/domain/severity'
import { ENTITY_KIND_LABEL } from './source'
import { hopVar } from './chartTheme'
import { ACTIVE_ALARM_STATES, lineWidth, sumPoints, type OverviewLine, type SignalChain } from './overview'
import { seriesStats, type HopTag, type LineStyle } from './series'
import type { Shape } from '@/features/alarmTimeline/alarmColour'
import { formatCount, formatEvents, formatNumber, formatValue } from './units'

/*
 * The signal-chain strip at the top of a service's Metrics tab: one row for each block of the path, in path order,
 * with the numbers that say whether the block is healthy (bit rate, CC errors, packets missing after FEC, link
 * quality, worst open alarm). Everything is computed from what the page already holds: the lines of the overview
 * query and the intervals of the alarm timeline. No request is made for the strip.
 *
 * What counts as bad is in one place, `BADNESS`; the thresholds are the named constants below.
 */

/** Ordered as the columns are. */
export type CellKind = 'bitrate' | 'cc' | 'fec' | 'link' | 'status'
export const CELL_KINDS: readonly CellKind[] = ['bitrate', 'cc', 'fec', 'link', 'status']

export const CELL_TITLE: Record<CellKind, string> = {
  bitrate: 'TS bitrate',
  cc: 'CC errors',
  fec: 'Missing after FEC',
  link: 'Link',
  status: 'Status',
}

/** The overview chart each cell leads to; the status cell has none (alarms are not on a metric chart). */
export const CELL_FAMILY: Partial<Record<CellKind, string>> = { bitrate: 'ts-bitrate', cc: 'cc-errors', fec: 'fec-missing', link: 'link-rtt' }

/* ---- thresholds ---- */

/**
 * The newest sample of a leg that carries the service is older than this many steps (and at least STALE_MIN_S): the
 * store has stopped hearing from the block. The store hides the newest ~30 s, so the floor keeps a fine step from
 * flagging a block that is merely a little behind.
 */
export const STALE_STEPS = 3
export const STALE_MIN_S = 180
/**
 * Round-trip time above which a contribution link is called bad. Links between sites on one continent run at tens of
 * milliseconds and intercontinental ones at 150 to 250; beyond that, retransmissions no longer arrive in time for the
 * usual latency settings. A starting value, not a standard: change it here.
 */
export const LINK_RTT_BAD_MS = 250
/** Mean lost packets per second over the range above which a link is called bad (ARQ repairs the odd loss; a steady one is a fault). */
export const LINK_LOSS_BAD_PPS = 1

/* ---- badness: one table ---- */

export interface BitrateFacts {
  /** The leg carries the service now. A standby leg idling at zero is normal and is never bad. */
  carrying: boolean
  latest: number
  stale: boolean
}
export interface CcFacts {
  total: number
}
export interface FecFacts {
  /** Estimated packets that stayed missing after FEC over the range. */
  missing: number
}
export interface LinkFacts {
  rttMs: number | null
  lossPps: number | null
}
export interface StatusFacts {
  open: readonly { severity: Severity; name: string }[]
}

/**
 * For each kind of cell: why its value is bad, or undefined when it is fine. A cell is tinted only when this says
 * something, and the text it returns is shown as the cell's reason (words as well as colour).
 */
export const BADNESS = {
  bitrate: ({ carrying, latest, stale }: BitrateFacts): string | undefined => {
    if (!carrying) return undefined
    if (latest <= 0) return 'no bit rate on a leg that carries the service'
    if (stale) return 'no recent sample'
    return undefined
  },
  cc: ({ total }: CcFacts): string | undefined => (total > 0 ? `${formatEvents('CC errors', total)} in range` : undefined),
  fec: ({ missing }: FecFacts): string | undefined => (missing > 0 ? 'packets still missing after FEC' : undefined),
  link: ({ rttMs, lossPps }: LinkFacts): string | undefined => {
    const reasons: string[] = []
    if (rttMs !== null && rttMs > LINK_RTT_BAD_MS) reasons.push(`round-trip time over ${String(LINK_RTT_BAD_MS)} ms`)
    if (lossPps !== null && lossPps >= LINK_LOSS_BAD_PPS) reasons.push(`loss of ${String(LINK_LOSS_BAD_PPS)} packet/s or more`)
    return reasons.length > 0 ? reasons.join(', ') : undefined
  },
  status: ({ open }: StatusFacts): string | undefined => (open.length > 0 ? `${String(open.length)} open ${open.length === 1 ? 'alarm' : 'alarms'}` : undefined),
} as const

/* ---- cells and rows ---- */

export interface StripCell {
  kind: CellKind
  title: string
  /** The value, as the cell shows it. */
  text: string
  /** A second line: the PID with most errors, the loss of a link, the name of the worst alarm. */
  extra?: string
  bad: boolean
  /** Why the value is bad, in words; empty when it is not. */
  reason: string
  severity?: Severity
  /** Sparkline of the bit rate over the chosen range. */
  spark?: readonly MetricPoint[]
  /** Everything the cell says, for screen readers and the tooltip. */
  summary: string
}

export interface StripRow {
  entityId: string
  vdcmName: string
  label: string
  kindLabel: string
  hop: HopTag
  carrying: boolean
  /** The look of the block's line on the overview charts: hop colour, dash and width of its role. */
  colour: string
  style: LineStyle
  shape: Shape
  cells: Partial<Record<CellKind, StripCell>>
}

export interface StripInput {
  chain: SignalChain
  /** Styled lines of each overview family (`OverviewModel.lineSets`): family id to lines. */
  lineSets: ReadonlyMap<string, readonly OverviewLine[]>
  /** Step of the overview answer and the end of its window (unix seconds), for staleness. */
  step: number
  windowTo: number
  /** Intervals of the alarm timeline; undefined while they are not known, then no status cell is made. */
  intervals: readonly TimelineInterval[] | undefined
}

/** The metric key a line came from (`ov|family|metric|...`). */
function metricOf(line: OverviewLine): string {
  return line.id.split('|')[2] ?? ''
}

const finite = (v: number | null): v is number => v !== null && Number.isFinite(v)

function linesOf(sets: StripInput['lineSets'], family: string, entityId: string, metric?: string): OverviewLine[] {
  return (sets.get(family) ?? []).filter((l) => l.entityId === entityId && (metric === undefined || metricOf(l) === metric))
}

function combine(lines: readonly OverviewLine[]): readonly MetricPoint[] {
  const only = lines[0]
  return lines.length === 1 && only ? only.points : sumPoints(lines.map((l) => l.points))
}

function make(kind: CellKind, text: string, reason: string | undefined, rest: Partial<StripCell> & { summary: string }): StripCell {
  return { kind, title: CELL_TITLE[kind], text, bad: reason !== undefined, reason: reason ?? '', ...rest }
}

function bitrateCell(lines: readonly OverviewLine[], carrying: boolean, step: number, windowTo: number): StripCell | undefined {
  if (lines.length === 0) return undefined
  const points = combine(lines)
  const latest = seriesStats(points).latest
  if (!latest) return undefined
  const stale = windowTo - latest.t > Math.max(STALE_STEPS * step, STALE_MIN_S)
  const reason = BADNESS.bitrate({ carrying, latest: latest.v, stale })
  const text = formatValue('bit/s', latest.v)
  return make('bitrate', text, reason, { spark: points, summary: `TS bitrate ${text}${stale ? ', last sample is old' : ''}${reason ? `, ${reason}` : ''}` })
}

/** The peak step of an events line and the remark the overview kept for it (the PID with most errors). */
function worstNote(lines: readonly OverviewLine[]): string | undefined {
  let best: { v: number; note: string | undefined } | undefined
  for (const line of lines) {
    for (const [t, v] of line.points) {
      if (!finite(v) || v <= 0) continue
      if (!best || v > best.v) best = { v, note: line.notes?.get(t) }
    }
  }
  return best?.note
}

function ccCell(lines: readonly OverviewLine[]): StripCell | undefined {
  if (lines.length === 0) return undefined
  const total = combine(lines).reduce((sum, [, v]) => (finite(v) && v > 0 ? sum + v : sum), 0)
  const reason = BADNESS.cc({ total })
  const note = total > 0 ? worstNote(lines) : undefined
  return make('cc', formatCount(total), reason, { ...(note && { extra: note }), summary: `CC errors ${formatEvents('CC errors', total)} in range${note ? `, most at ${note}` : ''}` })
}

function fecCell(lines: readonly OverviewLine[], step: number): StripCell | undefined {
  if (lines.length === 0) return undefined
  const points = combine(lines)
  if (seriesStats(points).count === 0) return undefined
  // The series is a per-second rate averaged over each step: rate times step is the packets of that step.
  const missing = points.reduce((sum, [, v]) => (finite(v) && v > 0 ? sum + v * step : sum), 0)
  const reason = BADNESS.fec({ missing })
  const text = missing > 0 ? `≈ ${formatCount(Math.max(missing, 1))}` : '0'
  return make('fec', text, reason, { summary: `Packets missing after FEC ${missing > 0 ? `about ${formatCount(Math.max(missing, 1))}` : 'none'} in range` })
}

const protocolOf = (line: OverviewLine): string => line.label.split(':')[0] ?? ''

function linkCell(rtt: readonly OverviewLine[], loss: readonly OverviewLine[]): StripCell | undefined {
  if (rtt.length === 0 && loss.length === 0) return undefined
  const rtts = rtt.map((l) => seriesStats(l.points).latest?.v).filter((v): v is number => v !== undefined)
  const rttMs = rtts.length > 0 ? Math.max(...rtts) : null
  const lossStats = loss.length > 0 ? seriesStats(combine(loss)) : undefined
  const lossPps = lossStats && lossStats.count > 0 ? lossStats.mean : null
  if (rttMs === null && lossPps === null) return undefined
  const reason = BADNESS.link({ rttMs, lossPps })
  const protocols = [...new Set([...rtt, ...loss].map(protocolOf).filter((p) => p !== ''))]
  const title = `${protocols.join('/') || 'Link'} link`
  const text = rttMs === null ? `loss ${formatValue('packets/s', lossPps)}` : `RTT ${formatValue('ms', rttMs)}`
  const extra = rttMs !== null && lossPps !== null ? `loss ${formatNumber(lossPps)} packets/s` : undefined
  return {
    ...make('link', text, reason, { ...(extra && { extra }), summary: `${title}: ${text}${extra ? `, ${extra}` : ''}` }),
    title,
  }
}

function statusCell(open: readonly TimelineInterval[]): StripCell {
  const alarms = open
    .map((i) => ({ severity: asSeverity(i.severity), name: i.name }))
    .sort((a, b) => severityRank(a.severity) - severityRank(b.severity) || a.name.localeCompare(b.name))
  const reason = BADNESS.status({ open: alarms })
  const worst = alarms[0]
  if (!worst) return make('status', 'OK', undefined, { summary: 'Status OK, no open alarm' })
  const more = alarms.length - 1
  const extra = more > 0 ? `${worst.name} and ${String(more)} more` : worst.name
  return make('status', SEVERITY_META[worst.severity].label, reason, {
    severity: worst.severity,
    extra,
    summary: `Status ${SEVERITY_META[worst.severity].label}: ${extra}`,
  })
}

/**
 * The rows of the strip, in path order. A block gets a row when it has at least one number to show, or an open alarm
 * (a processing or packager block has no overview metric, but a failure there belongs in the chain). Cells a block
 * has no data for are left out, not zero.
 */
export function buildStrip(input: StripInput): StripRow[] {
  const { chain, lineSets, step, windowTo, intervals } = input
  const openBy = new Map<string, TimelineInterval[]>()
  for (const i of intervals ?? []) {
    if (i.entityId === undefined || !ACTIVE_ALARM_STATES.has(i.state)) continue
    openBy.set(i.entityId, [...(openBy.get(i.entityId) ?? []), i])
  }
  const blocks = [...chain.blocks.values()].sort((a, b) => a.hop.order - b.hop.order || a.order - b.order)
  const rows: StripRow[] = []
  for (const block of blocks) {
    const id = block.entityId
    const cells: Partial<Record<CellKind, StripCell>> = {}
    const put = (cell: StripCell | undefined) => {
      if (cell) cells[cell.kind] = cell
    }
    put(bitrateCell(linesOf(lineSets, 'ts-bitrate', id), block.carrying, step, windowTo))
    put(ccCell(linesOf(lineSets, 'cc-errors', id)))
    put(fecCell(linesOf(lineSets, 'fec-missing', id, 'fec.missing_post'), step))
    put(linkCell(linesOf(lineSets, 'link-rtt', id), linesOf(lineSets, 'link-loss', id)))
    const open = openBy.get(id) ?? []
    if (intervals !== undefined && (Object.keys(cells).length > 0 || open.length > 0)) put(statusCell(open))
    if (Object.keys(cells).length === 0) continue

    // The row's swatch is the block's own line on the overview, so the row ties to it; a block without one gets the same look by rule.
    const own = [...lineSets.values()].flat().find((l) => l.entityId === id)
    const standby = !block.carrying
    rows.push({
      entityId: id,
      vdcmName: block.vdcmName,
      label: block.label,
      kindLabel: ENTITY_KIND_LABEL[block.kind] ?? block.kind.replaceAll('_', ' '),
      hop: block.hop,
      carrying: block.carrying,
      colour: own?.colour ?? hopVar(block.hop.order),
      style: own?.style ?? { width: lineWidth(block.hop.order, chain.hops.length, standby), ...(standby && { dash: [6, 4], opacity: 0.85 }) },
      shape: own?.shape ?? 'circle',
      cells,
    })
  }
  return rows
}

/* ---- where a click goes ---- */

export type StripTarget = { kind: 'chart'; family: string } | { kind: 'section' }

/**
 * A cell leads to the overview chart of its metric when that chart is drawn and shows the block's line; otherwise to
 * the block's own section (status has no chart; a standby leg's lines are not drawn until "Show standby" is on, and a
 * family that only one block has no overview chart).
 */
export function resolveTarget(kind: CellKind, entityId: string, drawn: (family: string, entityId: string) => boolean): StripTarget {
  const family = CELL_FAMILY[kind]
  if (family !== undefined && drawn(family, entityId)) return { kind: 'chart', family }
  return { kind: 'section' }
}

/** The label that screen readers get for a cell: the block, the value, and what a click does. */
export function cellLabel(row: Pick<StripRow, 'vdcmName' | 'kindLabel' | 'label' | 'carrying'>, cell: StripCell, target: StripTarget): string {
  const block = `${row.vdcmName} ${row.kindLabel.toLowerCase()} ${row.label}${row.carrying ? '' : ' (standby)'}`
  const action = target.kind === 'chart' ? 'click to show on chart' : 'click to open the block section'
  return `${block}, ${cell.summary}${cell.bad ? ` (${cell.reason})` : ''}, ${action}`
}
