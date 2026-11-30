import type { MetricPoint, MetricsSeries } from '@/api/metrics'
import type { Shape } from '@/features/alarmTimeline/alarmColour'
import { connectionLabel, connectionOf, peerOf, type ConnectionName } from './connections'
import { readDirection } from './context'
import type { SeriesSource } from './source'
import { flagLabel, scramblingLabel } from './states'

/**
 * How one line is drawn when the caller decides, not the per-vDCM scheme of a single-block chart: the overview
 * charts say "colour is the hop, line style is the role" and set all of it here.
 */
export interface LineStyle {
  /** uPlot dash pattern; absent or empty is a solid line. */
  dash?: readonly number[]
  /** Stroke width in CSS px (default 2). */
  width?: number
  /** 0..1, the line's own opacity (never the only cue: standby is dashed too). */
  opacity?: number
  /** Lightness step of the base colour: positive mixes towards white, negative towards black, -1..1. */
  mix?: number
}

/** The hop (a position in the signal chain) a line belongs to; charts that carry it group legend, tooltip and table by it. */
export interface HopTag {
  key: string
  /** Text of the legend group: the vDCMs of the hop. */
  label: string
  /** Position in path order, 0 first. */
  order: number
}

/** A line of a chart: a stable id, the text of its legend entry, where it comes from and its points. */
export interface ChartSeries {
  id: string
  label: string
  points: readonly MetricPoint[]
  /** The vDCM and block the line was measured on. Absent only for lines the server did not attribute. */
  source?: SeriesSource
  /** CSS colour (a `var(--token)`) that replaces the categorical slot colour; the P1/P2/P3 graph uses its group colours. */
  colour?: string
  style?: LineStyle
  hop?: HopTag
  /** Marker shape: on the legend swatch, and for event lanes the shape of the dots, so colour is never the only cue. */
  shape?: Shape
  /** The line is on a standby leg. */
  standby?: boolean
  /** A short remark per step (unix seconds), shown in the tooltip: the PID that had most of the errors. */
  notes?: ReadonlyMap<number, string>
  /** Catalogue key of the metric (`srt.lost`), when the line comes from one: it tells the chart which protocol it shows. */
  metric?: string
  /** The connection (SRT caller, RIST client...) the line measures; its key is the same in every metric of the connection. */
  connection?: ConnectionName
  /** The labels the server named for the line (`type`, `direction`...): the state timeline reads which status flag a row is from them. */
  labels?: Readonly<Record<string, string>>
}

/** uPlot data: shared x values, then one y array per series; null is a gap. */
export type AlignedData = [number[], ...(number | null)[][]]

/**
 * Puts the series on one regular time grid. The store omits samples it does not have, so two points that
 * are far apart on the grid have nothing between them: the cells between hold `null` and the chart breaks
 * the line there. A line is never drawn across a gap, and a gap is never filled with a made-up value.
 *
 * The grid starts at `from` rounded down to `step` (the backend aligns the same way) and runs to `to`
 * (rounded down), so the newest 30 s the store has not served yet are empty cells, not an error.
 */
export function alignSeries(series: readonly ChartSeries[], step: number, from: number, to: number): AlignedData {
  const origin = Math.floor(from / step) * step
  const last = Math.max(Math.floor(to / step) * step, origin)
  const count = Math.round((last - origin) / step) + 1
  const xs = Array.from({ length: count }, (_, i) => origin + i * step)
  const ys = series.map((s) => {
    const column: (number | null)[] = new Array<number | null>(count).fill(null)
    for (const [t, v] of s.points) {
      const i = Math.round((t - origin) / step)
      if (i >= 0 && i < count && v !== null && Number.isFinite(v)) column[i] = v
    }
    return column
  })
  return [xs, ...ys]
}

/**
 * The data a stacked chart draws: the stacked columns replaced by running sums, the others and the x values as they are.
 * `stacked` marks the columns (by series) that take part, `shown` the series that are visible; a hidden series adds nothing,
 * so the others close up. The first stacked series is the top of the stack (its column is the sum of all of them): uPlot
 * paints a filled series over the ones before it, so the tallest area has to come first. A gap in a column stays a gap.
 * Only the drawing reads this; the legend, the tooltip and the table keep each series' own values.
 */
export function stackAligned(data: AlignedData, stacked: readonly boolean[], shown: readonly boolean[]): AlignedData {
  const members = stacked.flatMap((on, i) => (on ? [i] : []))
  if (members.length === 0) return data
  const n = data[0].length
  const sums = members.map(() => new Array<number | null>(n).fill(null))
  for (let t = 0; t < n; t++) {
    let run = 0
    for (let k = members.length - 1; k >= 0; k--) {
      const si = members[k] ?? 0
      const v = data[si + 1]?.[t]
      const own = v === null || v === undefined || !Number.isFinite(v) ? null : v
      if (own !== null && shown[si] !== false) run += own
      const column = sums[k]
      if (column) column[t] = own === null ? null : run
    }
  }
  const out = [...data] as AlignedData
  members.forEach((si, k) => {
    out[si + 1] = sums[k] ?? []
  })
  return out
}

/** Indices of an events series that get a dot: the steps in which something happened. Zero and null get none. */
export function eventIndices(values: ArrayLike<number | null | undefined>): number[] {
  const out: number[] = []
  for (let i = 0; i < values.length; i++) {
    const v = values[i]
    if (v != null && Number.isFinite(v) && v > 0) out.push(i)
  }
  return out
}

/** Indices of values that have no neighbour on either side: a line cannot show them, so they get a dot. */
export function isolatedIndices(values: ArrayLike<number | null | undefined>): number[] {
  const out: number[] = []
  for (let i = 0; i < values.length; i++) {
    if (values[i] != null && values[i - 1] == null && values[i + 1] == null) out.push(i)
  }
  return out
}

export interface SeriesStats {
  count: number
  min: number
  max: number
  mean: number
  /** Newest finite value and its time. */
  latest: { t: number; v: number } | null
}

export function seriesStats(points: readonly MetricPoint[]): SeriesStats {
  let count = 0
  let min = Infinity
  let max = -Infinity
  let sum = 0
  let latest: SeriesStats['latest'] = null
  for (const [t, v] of points) {
    if (v === null || !Number.isFinite(v)) continue
    count++
    sum += v
    if (v < min) min = v
    if (v > max) max = v
    if (latest === null || t > latest.t) latest = { t, v }
  }
  return { count, min: count ? min : NaN, max: count ? max : NaN, mean: count ? sum / count : NaN, latest }
}

export interface EventsSummary {
  /** Events in the whole range. */
  total: number
  /** Steps in which at least one event happened. */
  steps: number
  /** The most events in one step. */
  peak: number
  /** Time (unix seconds) of the newest step with events. */
  lastAt: number | null
}

/** What an events series says in a sentence: how many, in how many steps, the worst step, the last one. */
export function eventsSummary(points: readonly MetricPoint[]): EventsSummary {
  let total = 0
  let steps = 0
  let peak = 0
  let lastAt: number | null = null
  for (const [t, v] of points) {
    if (v === null || !Number.isFinite(v) || v <= 0) continue
    total += v
    steps++
    if (v > peak) peak = v
    if (lastAt === null || t > lastAt) lastAt = t
  }
  return { total, steps, peak, lastAt }
}

/** Total of all events series in the range: zero means data was there and nothing happened. */
export function totalEvents(series: readonly ChartSeries[]): number {
  return series.reduce((sum, s) => sum + eventsSummary(s.points).total, 0)
}

/** True if no series holds a finite value. */
export function hasNoData(series: readonly ChartSeries[]): boolean {
  return series.every((s) => seriesStats(s.points).count === 0)
}

const LABEL_NAMES: Record<string, string> = {
  pid: 'PID',
  profile_id: 'Profile',
  client_id: 'Client',
  srt_config: 'SRT config',
  rist_config: 'RIST config',
  process_name: 'Process',
  pooltype: 'Pool',
  remote_ip: 'Source',
  master: 'Bond',
}

/**
 * Labels that never name a line: `channel_id` is the literal `content_name` in the lab (and a service name elsewhere,
 * which the context line gives anyway), `host_id` and `TS_filter` are device bookkeeping.
 */
const UNNAMED_LABELS = new Set(['channel_id', 'host_id', 'TS_filter'])

/**
 * Text for a series' legend entry from its labels; `fallback` (the metric title) when it has none. The direction
 * reads "In"/"Out" and the far end (`client_name`, `client_ip`) follows an arrow; the full `device › block · peer`
 * name of a connection is made by `toChartSeries`, which knows the entity too.
 */
export function labelFor(labels: Record<string, string>, fallback: string): string {
  const flag = flagLabel(labels) // a status flag is named by what it says, not by its raw `type`
  if (flag) return flag
  const scrambling = scramblingLabel(labels) // the algorithm and mode of a scrambled output, by name
  if (scrambling) return scrambling
  // The server's two non-PID buckets of an events answer (internal/metrics/events.go).
  if (labels.pid === 'other') return 'Other PIDs'
  if (labels.pid === 'unattributed') return 'No PID given'
  const direction = readDirection(labels.direction)
  const peer = peerOf(labels)
  const entries = Object.entries(labels)
    .filter(([k, v]) => v !== '' && !UNNAMED_LABELS.has(k) && k !== 'direction' && k !== 'client_ip' && k !== 'client_name')
    .sort(([a], [b]) => a.localeCompare(b))
  const single = entries.length === 1 && !direction && !peer ? entries[0] : undefined
  if (single) {
    const [key, value] = single
    const name = LABEL_NAMES[key]
    return name ? `${name} ${value}` : value
  }
  const parts = entries.map(([k, v]) => `${LABEL_NAMES[k] ?? k} ${v}`)
  if (direction) parts.unshift(direction === 'in' ? 'In' : 'Out')
  if (peer) parts.push(`${direction === 'in' ? '← ' : direction === 'out' ? '→ ' : ''}${peer}`)
  return parts.length === 0 ? fallback : parts.join(', ')
}

/** Where a series came from: the block (service metrics) or, for host and application metrics, the vDCM and `scopeLabel`. */
export function sourceOf(s: MetricsSeries, scopeLabel?: string): SeriesSource | undefined {
  if (s.entity) {
    return { vdcmId: s.entity.vdcmId, vdcmName: s.entity.vdcmName, entityLabel: s.entity.label, entityKind: s.entity.kind }
  }
  if (s.vdcm) return { vdcmId: s.vdcm.vdcmId, vdcmName: s.vdcm.vdcmName, ...(scopeLabel !== undefined && { entityLabel: scopeLabel }) }
  return undefined
}

/**
 * Series of one metric as chart lines, in a stable order (by label) so a series keeps its colour between refreshes.
 * `scopeLabel` names the part of a vDCM that host and application metrics describe (Host, Processes...).
 */
export function toChartSeries(series: readonly MetricsSeries[], title: string, scopeLabel?: string, options: ToChartSeriesOptions = {}): ChartSeries[] {
  const seen = new Map<string, number>()
  const lines = series.map((s): ChartSeries => {
    const key = Object.entries(s.labels)
      .filter(([, v]) => v !== '')
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([k, v]) => `${k}=${v}`)
      .join('&')
    const base = `${s.metric}|${s.entity?.entityId ?? s.vdcm?.vdcmId ?? ''}|${key}`
    const n = seen.get(base) ?? 0
    seen.set(base, n + 1)
    const source = sourceOf(s, scopeLabel)
    const connection = options.connectionNames === false ? undefined : connectionOf(s)
    const part = options.partLabels?.[s.metric]
    const name = connection ? connectionLabel(connection) : labelFor(s.labels, title)
    const colour = connection ? options.colours?.get(connection.key) : undefined
    return {
      id: n === 0 ? base : `${base}#${String(n)}`,
      label: part ? `${part} · ${name}` : name,
      points: s.points,
      metric: s.metric,
      ...(source && { source }),
      ...(connection && { connection }),
      ...(colour && { colour }),
      ...(Object.keys(s.labels).length > 0 && { labels: s.labels }),
    }
  })
  // Two lines with one name (clients of one listener that the vDCM only tells apart by its own counter): add the counter.
  const names = new Map<string, number>()
  for (const l of lines) names.set(l.label, (names.get(l.label) ?? 0) + 1)
  for (const l of lines) {
    if ((names.get(l.label) ?? 0) > 1 && l.connection?.clientId) l.label = `${l.label} (client ${l.connection.clientId})`
  }
  // vDCM first, so a chart that mixes sources keeps each vDCM's lines together and in the same colours on every refresh.
  return lines.sort(
    (a, b) =>
      (a.source?.vdcmId ?? '').localeCompare(b.source?.vdcmId ?? '') ||
      (a.source?.entityLabel ?? '').localeCompare(b.source?.entityLabel ?? '', undefined, { numeric: true }) ||
      a.label.localeCompare(b.label, undefined, { numeric: true }) ||
      a.id.localeCompare(b.id),
  )
}

export interface ToChartSeriesOptions {
  /** Colour per connection key (`connectionColours` of the whole section): a connection has one colour in every chart. */
  colours?: ReadonlyMap<string, string>
  /** Title of the metric part for charts that carry several metrics (`srt.lost` -> "Lost"): it leads the name of the line. */
  partLabels?: Readonly<Record<string, string>>
  /** false: name every line from its labels alone, as before the connection names. */
  connectionNames?: boolean
}

/** At most this many lines start visible; the rest are one click away in the legend. */
export const MAX_VISIBLE_SERIES = 8

/** Ids of the lines shown at first: all of them up to the limit, else the ones with the highest peak. */
export function defaultVisible(series: readonly ChartSeries[]): Set<string> {
  if (series.length <= MAX_VISIBLE_SERIES) return new Set(series.map((s) => s.id))
  const ranked = series
    .map((s) => ({ id: s.id, max: seriesStats(s.points).max }))
    .sort((a, b) => (Number.isNaN(b.max) ? -Infinity : b.max) - (Number.isNaN(a.max) ? -Infinity : a.max))
  return new Set(ranked.slice(0, MAX_VISIBLE_SERIES).map((r) => r.id))
}
