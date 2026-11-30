import { AlertTriangle, CircleCheck, Download, Info } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import './metrics.css'
import type { Annotation, MetricsRange } from '@/api/metrics'
import { Skeleton } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'
import { shapePath, type Shape } from '@/features/alarmTimeline/alarmColour'
import { mixHex, readChartTheme, resolveColour, seriesVar, useThemeVersion, withAlpha, SERIES_SLOTS } from './chartTheme'
import { ChartContext } from './ChartContext'
import { ExpandButton, useChartFocus } from './chartFocus/context'
import { tickLabel } from '@/lib/timeAxis'
import { FocusableChart } from './chartFocus/FocusableChart'
import type { FocusSubject } from './chartFocus/ids'
import { peerText } from './connections'
import { contextText, deriveContext, isEmptyContext, middleTruncate, type ChartContextInfo } from './context'
import { chartCsv, csvFileName, downloadCsv } from './csv'
import { LegendSwatch } from './LegendSwatch'
import { publishCursor, subscribeCursor } from './sharedCursor'
import { incidentAt, incidentMarks, STRIP_PX, TINT_ALPHA } from './incidents'
import { MARKER_LABEL, markerInside, type AlarmMarker } from './marker'
import { ShareChart } from './ShareChart'
import { StateBar, type StateBarKind } from './StateBar'
import { StateTimeline } from './StateTimeline'
import type { StateMap } from './states'
import {
  alignSeries,
  defaultVisible,
  eventIndices,
  eventsSummary,
  hasNoData,
  isolatedIndices,
  seriesStats,
  stackAligned,
  type AlignedData,
  type ChartSeries,
  type HopTag,
} from './series'
import { kindText, lineDash, sourceText, summariseSources, VDCM_SWATCH_STYLES, type SourceSummary } from './source'
import { eventsUnit, formatCount, formatEvents, formatStepLength, formatTick, formatValue, pickStep } from './units'

export const CHART_HEIGHT = 180
/** Wide enough for the names of the lines at their ends, and with few enough lines for them not to collide. */
export const END_LABEL_MIN_WIDTH = 560
export const END_LABEL_MAX_LINES = 6
/** Room kept at the right of the plot for the names, in CSS px. */
const END_LABEL_PAD = 108
/** Longest name drawn at the end of a line. */
const END_LABEL_CHARS = 18
/** Samples of a styled line that carry its marker shape. */
const MARKERS = 5

/** Diameter of the dot for `count` events in a lane of `laneHeight` px: grows with the square root, and never overflows its lane. */
export function laneDotSize(count: number, laneHeight: number): number {
  return Math.min(5 + 3 * Math.sqrt(Math.max(count, 1)), Math.max(laneHeight * 0.9, 6), 26)
}

/**
 * line: a measurement over time, drawn as lines. events: a count of things that happened in each step (the
 * catalogue kind `events`), drawn as one dot per step that had any, with whole-number counts on the y axis.
 * lanes: the same counts of several sources at once: one lane per source, a dot in the source's shape and colour
 * whose size grows with the count, so the dots of different sources never overlap and none hides another.
 */
export type ChartMode = 'line' | 'events' | 'lanes'

/**
 * How the explorer presents a metric (docs/UI_DESIGN.md §4.3), the Grafana panel types:
 * line: a measurement over time. events: points at the steps that had events. state: a timeline of states (Main/Backup).
 * bar: the newest value of each line as a bar (Up Time, Connection Up). share: each line's share of the events over the range.
 */
export type ChartView = 'line' | 'events' | 'state' | 'bar' | 'share'

export interface MetricChartProps {
  title: string
  /** Catalogue unit: bit/s, %, bytes, errors/s, s, ... For `events`: what is counted ("CC errors"). */
  unit: string
  mode?: ChartMode
  series: readonly ChartSeries[]
  /** Seconds between samples (the step the server answered with). */
  step: number
  /** The x axis spans this window (unix seconds), even where the newest samples are not there yet. */
  window: { from: number; to: number }
  /** loading: first load. error: the query failed. ready: show `series`, or the empty state if they hold no value. */
  status: 'loading' | 'ready' | 'error'
  /** A refetch is under way: the chart keeps its frame at reduced opacity. */
  stale?: boolean
  annotations?: readonly Annotation[]
  /** Charts with the same key share their cursor. */
  syncKey?: string
  zone: TimeZoneMode
  /** Called with the window the user dragged over; omit to turn drag-zoom off. */
  onZoom?: (from: number, to: number) => void
  /** Why there is no history, shown with the "History unavailable" title. */
  problem?: string
  /** Draw the lines as steps (a count that changes at points in time) instead of straight segments. */
  stepped?: boolean
  /** The values are whole numbers (a count): the y axis ticks on integers. */
  integer?: boolean
  /** Plot height in px (default CHART_HEIGHT). */
  height?: number
  /**
   * Lines (by id) to point out for a moment, e.g. after a click on the signal-chain strip: drawn thicker, their legend
   * entries and the chart outlined. The caller removes it again; a new `token` is a new request.
   */
  emphasis?: { token: number; ids: readonly string[] }
  /**
   * What the chart is, for its header, tooltip and CSV: `[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001`.
   * Without it a chart of connection lines (SRT, RIST, Zixi) derives it from its lines; other charts keep the plain
   * "Source" line, and the tooltip and CSV carry whatever can be derived.
   */
  context?: ChartContextInfo
  /** Presentation: overrides `mode` for `line` and `events`, and picks the other chart types. Default: `mode`. */
  view?: ChartView
  /** A fixed lower end of the y axis (Grafana "min"); the axis still reaches lower if the data does. */
  yMin?: number
  /**
   * A click on a legend entry (or on a ranked entry of a share chart, a bar, a timeline row) asks the owner to focus on that line,
   * e.g. filter the section to its connection. Shift-click still hides the line. Without it a click hides or shows the line.
   */
  onFocusSeries?: (id: string) => void
  /** The line (by id) the owner has focused: its legend entry reads as pressed. */
  focusedId?: string | null
  /** `view: 'state'`: value to state; default Main/Backup. */
  states?: StateMap
  /** `view: 'bar'`: the newest value is a state (1/0) or a duration whose time unit is `unit`. */
  barKind?: StateBarKind
  /** Write the name of a line at its end when the chart is wide and has few lines. Default on. */
  endLabels?: boolean
  /**
   * Line charts only. `points`: every sample is a dot and there is no line (Grafana drawStyle "points"; descriptor `draw`).
   * Default `line`.
   */
  draw?: 'line' | 'points'
  /** A fixed upper end of the y axis (descriptor `max`); the axis still reaches higher if the data does. */
  yMax?: number
  /** Marks on the y axis (descriptor `thresholds`), drawn as a quiet band and line behind the data. */
  thresholds?: readonly ChartThreshold[]
  /** What the quantity means (descriptor `description`): the chart's help text, behind an info button in the header. */
  description?: string
  /** Title of the left y axis (descriptor `axisLabel`). */
  axisLabel?: string
  /** Lines drawn on a second axis in another unit (descriptor `overlays`). */
  overlays?: readonly ChartOverlay[]
  /**
   * Catalogue keys whose lines are stacked areas, the first line on top (descriptor `stack`): CPU cores in use by mode. The legend,
   * the tooltip and the table keep each line's own value; the axis reaches the top of the stack. Line charts only.
   */
  stack?: readonly string[]
  /** "Jump to this alarm's time": a dashed vertical line labelled "alarm" at the instant (line and dot charts). */
  marker?: AlarmMarker | undefined
  /**
   * A click on an incident mark (the strip along the top edge) or on the "incident periods marked" note: the owner opens
   * what it offers for that incident. `from` / `to` are the incident's own span (unix seconds, an open incident ends at
   * the window's end); `at` is where to anchor a popover, in client pixels.
   */
  onIncidentClick?: IncidentClickHandler
  /**
   * Gives the chart the focus view: an Expand button in its header, and an overlay with only this chart, large (docs/DESIGN_CHART_FOCUS_2026-11-17.md).
   * `id` names the chart in the address (see chartFocus/ids.ts), `subject` whose it is (for "Open in new tab"), `range` the window the link
   * carries when the chart's page does not keep it in the address. Without it the chart is drawn as it always was.
   */
  focus?: ChartFocus
  /** False leaves the Expand button out of this chart's header (the second row of a split overview has the first row's). Default true. */
  expand?: boolean
}

/** How a `MetricChart` takes part in the focus view. */
export interface ChartFocus {
  id: string
  subject?: FocusSubject | undefined
  range?: MetricsRange | undefined
}

export interface IncidentClick {
  title: string
  severity: string
  x: number
  y: number
}
export type IncidentClickHandler = (incidentId: string, from: number, to: number, at: IncidentClick) => void

/** A marked value on the y axis (descriptor `thresholds`): a quiet band from `value` upwards in `colour`. */
export interface ChartThreshold {
  value: number
  colour: 'red' | 'amber' | 'green'
}

/**
 * Lines of one catalogue metric drawn on a second axis on the right in a unit of their own (descriptor `overlays`;
 * Grafana's override of the "ltdelay" series: a line in seconds, axis "Delay", automatic bounds centred on zero).
 * The lines are found by `ChartSeries.metric === metric`. All overlays of a chart share the axis (the first one's unit and label).
 */
export interface ChartOverlay {
  /** Catalogue key of the overlaid metric (`processing.lt_delay`). */
  metric: string
  draw: 'line' | 'points'
  /** Catalogue unit of the metric: it differs from the chart's. */
  unit: string
  /** Title of the right-hand axis. */
  axisLabel: string
}

/** The right-hand axis of the overlay lines: its own title and unit step, no grid (the left axis owns it). */
function secondAxis(label: string, step: { factor: number; label: string }, base: uPlot.Axis, font: string): uPlot.Axis {
  return {
    ...base,
    scale: 'y2',
    // 1 is Axis.Side.Right; the const enum cannot be imported under isolatedModules.
    // eslint-disable-next-line @typescript-eslint/no-unsafe-enum-assignment
    side: 1,
    size: 56,
    ticks: { show: false },
    grid: { show: false },
    values: (_u, splits) => splits.map((v) => formatTick(v, step)),
    label: `${label} (${step.label})`,
    labelSize: 16,
    labelFont: font,
  }
}

/** How much wider (CSS px) an emphasised line is drawn. */
export const EMPHASIS_EXTRA_WIDTH = 2.5

interface Latest {
  title: string
  mode: ChartMode
  aligned: AlignedData
  series: readonly ChartSeries[]
  unit: string
  zone: TimeZoneMode
  window: { from: number; to: number }
  annotations: readonly Annotation[]
  marker: AlarmMarker | undefined
  visible: ReadonlySet<string>
  nonNegative: boolean
  onZoom: ((from: number, to: number) => void) | undefined
  summary: SourceSummary
  yMin: number | undefined
  /** The unit of a line's values: the chart's, or the overlay's for a line on the second axis. */
  unitOf: (line: ChartSeries) => string
  /** The context line for the tooltip; '' when the chart does not show one. */
  contextLine: string
}

/** `3 CC errors, PID 256`: the count, then which series it belongs to when the series has a name of its own. */
export function eventText(unit: string, value: number, label: string, title: string): string {
  const count = formatEvents(unit, value)
  return label === title ? count : `${count}, ${label}`
}

/** The name written at the end of a line: the far end of a connection (the device and block are in the context line), else the label. */
function endLabelText(line: ChartSeries): string {
  const peer = line.connection ? peerText(line.connection) : ''
  return peer !== '' ? peer : line.label
}

/**
 * The text of a legend entry. A connection's name is `device › block · far end`; when the legend is grouped under the
 * device's name the entry drops that prefix (the whole name stays in the button's label and title).
 */
function legendText(line: ChartSeries, grouped: boolean): string {
  const prefix = line.connection ? `${line.connection.device} › ` : ''
  return grouped && prefix !== '' && line.label.startsWith(prefix) ? line.label.slice(prefix.length) : line.label
}

/** Rows of the tooltip; the rest of the visible lines are counted in a "+N more" row. */
export const TIP_ROWS = 16

/**
 * Fills the hover tooltip with the time and the value of each visible line, each with the vDCM and block it comes
 * from. Lines that carry a hop are grouped under the hop's name, in the order they come in (path order).
 */
function drawTip(tip: HTMLDivElement | null, host: HTMLElement | null, index: number | null, left: number | undefined, now: Latest) {
  if (!tip) return
  if (index === null || left === undefined || left < 0) {
    tip.hidden = true
    return
  }
  const x = now.aligned[0][index]
  const head = document.createElement('div')
  head.className = 'num text-fg-2'
  head.textContent = x === undefined ? '' : formatDateTime(new Date(x * 1000), now.zone)
  const where = document.createElement('div')
  where.className = 'text-fg-2'
  where.dataset.tipContext = ''
  where.textContent = middleTruncate(now.contextLine, 64)
  where.hidden = now.contextLine === ''
  const rows: HTMLElement[] = []
  let total = 0
  let hop: string | undefined
  now.series.forEach((line, k) => {
    const value = now.aligned[k + 1]?.[index]
    if (!now.visible.has(line.id) || value === null || value === undefined) return
    if (now.mode !== 'line' && !(value > 0)) return // a step without events says nothing
    total++
    if (total > TIP_ROWS) return
    if (line.hop && line.hop.key !== hop) {
      hop = line.hop.key
      const group = document.createElement('div')
      group.className = 'section-label'
      group.textContent = line.hop.label
      rows.push(group)
    }
    const row = document.createElement('div')
    row.className = 'flex flex-col'
    const main = document.createElement('span')
    main.textContent = now.mode !== 'line' ? eventText(now.unit, value, line.label, now.title) : `${line.label}: ${formatValue(now.unitOf(line), value)}`
    row.append(main)
    const note = x === undefined ? undefined : line.notes?.get(x)
    if (note) {
      const extra = document.createElement('span')
      extra.textContent = `Most on ${note}`
      row.append(extra)
    }
    if (line.source) {
      const from = document.createElement('span')
      from.className = 'text-fg-2'
      from.textContent = sourceText(line.source)
      row.append(from)
    }
    rows.push(row)
  })
  if (rows.length === 0) {
    tip.hidden = true
    return
  }
  if (total > TIP_ROWS) {
    const more = document.createElement('div')
    more.className = 'text-fg-2'
    more.textContent = `+${String(total - TIP_ROWS)} more`
    rows.push(more)
  }
  tip.replaceChildren(head, where, ...rows)
  tip.hidden = false
  const over = host?.querySelector<HTMLElement>('.u-over')
  const px = (over?.offsetLeft ?? 0) + left
  const flip = px > (host?.clientWidth ?? 0) / 2
  tip.style.left = `${String(px)}px`
  tip.style.transform = flip ? 'translateX(calc(-100% - 12px))' : 'translateX(12px)'
}

/**
 * One metric as a chart. `view` picks the presentation (docs/UI_DESIGN.md §4.3): lines and event dots are drawn on
 * a uPlot canvas (`PlotChart`), the share donut, the state bars and the state timeline are components of their own
 * that carry the same header, context line and states.
 */
export function MetricChart(props: MetricChartProps) {
  if (!props.focus) return <MetricChartBody {...props} />
  const { id, subject, range } = props.focus
  return (
    <FocusableChart id={id} title={props.title} subject={subject} range={range}>
      <MetricChartBody {...props} />
    </FocusableChart>
  )
}

function MetricChartBody(props: MetricChartProps) {
  const { view, title, unit, series, status, context, stale, problem, onFocusSeries, focusedId } = props
  const common = { title, series, status, ...(context && { context }), ...(stale !== undefined && { stale }), ...(problem !== undefined && { problem }), ...(onFocusSeries && { onFocusSeries }), ...(focusedId !== undefined && { focusedId }) }
  if (view === 'share') return <ShareChart {...common} unit={eventsUnit(unit)} />
  if (view === 'bar') return <StateBar {...common} unit={unit} {...(props.barKind && { kind: props.barKind })} />
  if (view === 'state') return <StateTimeline {...common} step={props.step} window={props.window} zone={props.zone} {...(props.states && { states: props.states })} {...(props.description && { description: props.description })} />
  return <PlotChart {...props} />
}

/**
 * A uPlot chart for one metric. Gaps in the data stay gaps: samples are put on a regular grid and
 * a missing one is null, so a line never crosses it. The legend is a row of toggle buttons that also
 * read out the values under the shared cursor; a hidden table gives the same facts as text.
 */
function PlotChart({
  title,
  unit: unitProp,
  series,
  step,
  window: win,
  status,
  stale = false,
  annotations = [],
  syncKey,
  zone,
  onZoom,
  problem,
  stepped = false,
  integer = false,
  height: heightProp = CHART_HEIGHT,
  mode: modeProp = 'line',
  emphasis,
  context,
  view,
  yMin,
  onFocusSeries,
  focusedId,
  endLabels = true,
  draw = 'line',
  yMax,
  thresholds,
  description,
  axisLabel,
  overlays,
  stack,
  marker,
  onIncidentClick: incidentClickProp,
  expand = true,
}: MetricChartProps) {
  // In the focus view the plot takes the height of the window; the legend choices are the page's (held by the wrapper); the incident
  // popover belongs to the page behind the overlay, so a mark there opens nothing (the strip and its note are still drawn).
  const focusView = useChartFocus()
  const height = focusView?.focused ? focusView.height : heightProp
  const onIncidentClick = focusView?.focused ? undefined : incidentClickProp
  // `view` wins over `mode` for the two plot views; `lanes` stays a way to draw events.
  const mode: ChartMode = view === 'events' ? (modeProp === 'lanes' ? 'lanes' : 'events') : view === 'line' ? 'line' : modeProp
  const themeVersion = useThemeVersion()
  const hostRef = useRef<HTMLDivElement>(null)
  const plotRef = useRef<{ plot: uPlot; data: AlignedData } | null>(null)
  const valueRefs = useRef(new Map<string, HTMLElement>())
  const timeRef = useRef<HTMLElement>(null)
  const tipRef = useRef<HTMLDivElement>(null)

  const aligned = useMemo(() => alignSeries(series, step, win.from, win.to), [series, step, win.from, win.to])
  const stats = useMemo(() => series.map((s) => seriesStats(s.points)), [series])
  const summary = useMemo(() => summariseSources(series), [series])
  const noData = hasNoData(series)
  // Lines on the second axis (line charts only): found by the catalogue key they carry.
  const overlayOf = useCallback(
    (line: ChartSeries): ChartOverlay | undefined =>
      mode === 'line' && line.metric !== undefined ? overlays?.find((o) => o.metric === line.metric) : undefined,
    [mode, overlays],
  )
  const onSecond = useMemo(() => series.map((s) => overlayOf(s) !== undefined), [series, overlayOf])
  const secondary = overlays?.find((o) => onSecond.some((on, i) => on && series[i]?.metric === o.metric))
  const secondaryMax = Math.max(0, ...series.flatMap((s, i) => (onSecond[i] ? [Math.abs(seriesStats(s.points).max), Math.abs(seriesStats(s.points).min)] : [])).filter(Number.isFinite))
  const secondStep = useMemo(() => {
    const step = pickStep(secondary?.unit ?? '', secondaryMax)
    return { factor: step.factor, label: step.label }
  }, [secondary?.unit, secondaryMax])
  const pointsDraw = draw === 'points'
  // `events` is "counts per step" (events and lanes alike); `lanes` is the several-sources form of it.
  const events = mode !== 'line'
  const lanes = mode === 'lanes'
  // Events are a count in each step: "packets", whatever per-second unit the catalogue still carries for a counter.
  const unit = events ? eventsUnit(unitProp) : unitProp
  const eventStats = useMemo(() => series.map((s) => eventsSummary(s.points)), [series])
  const eventTotal = eventStats.reduce((sum, e) => sum + e.total, 0)
  // Samples exist but the counter never moved: say so, rather than draw an empty plot or claim the history is missing.
  const quiet = events && status === 'ready' && !noData && eventTotal === 0
  const plotVisible = status === 'ready' && !noData && !quiet

  // Stacked areas: the lines of the catalogue keys in `stack` (line charts only).
  const stacked = useMemo(() => series.map((s) => mode === 'line' && stack !== undefined && s.metric !== undefined && stack.includes(s.metric)), [series, stack, mode])
  const anyStacked = stacked.some(Boolean)
  const finite = stats.filter((s, i) => s.count > 0 && !onSecond[i])
  const lo = finite.length > 0 ? Math.min(...finite.map((s) => s.min)) : 0
  // The top of a stack is the sum of all its lines: the unit step is chosen from that.
  const stackTop = useMemo(() => {
    const first = stacked.indexOf(true)
    if (first < 0) return 0
    const full = stackAligned(aligned, stacked, series.map(() => true))
    return Math.max(0, ...(full[first + 1] ?? []).filter((v): v is number => v !== null && Number.isFinite(v)))
  }, [series, aligned, stacked])
  const hi = finite.length > 0 ? Math.max(...finite.map((s) => s.max), stackTop) : 0
  const nonNegative = events || lo >= 0
  // Counts per step are whole numbers on their own unit: no k or M ladder.
  const eventStep = useMemo(() => ({ factor: 1, label: unit }), [unit])
  const picked = events ? eventStep : pickStep(unit, Math.max(Math.abs(lo), Math.abs(hi)))
  // A step with the same factor and label is the same step: the ladder of a count unit builds fresh objects on every
  // call, and a new object would rebuild the chart (and drop its cursor) on every render.
  const yStep = useMemo(() => ({ factor: picked.factor, label: picked.label }), [picked.factor, picked.label])

  const defaults = useMemo(() => defaultVisible(series), [series])
  const ownLegend = useState<Record<string, boolean>>({})
  const [overrides, setOverrides] = focusView?.legend ?? ownLegend
  const visible = useMemo(() => new Set(series.filter((s) => overrides[s.id] ?? defaults.has(s.id)).map((s) => s.id)), [series, overrides, defaults])
  const visibleKey = series.map((s) => (visible.has(s.id) ? '1' : '0')).join('')
  // What the chart draws: running sums for the stacked lines (the first line is the top of the stack, a hidden line adds
  // nothing); everything that is read out (legend, tooltip, table) keeps `aligned`.
  const plotData = useMemo(
    () => (anyStacked ? stackAligned(aligned, stacked, series.map((s) => visible.has(s.id))) : aligned),
    // `visible` is a new Set only when `visibleKey` changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [aligned, stacked, anyStacked, visibleKey],
  )

  // Names at the end of the lines instead of a look-up in the legend: only on a wide plot with few lines, where they fit.
  // The chart decides from its own width when it is built; `wideNow` only records that the width crossed the limit since.
  const fewLines = endLabels && mode === 'line' && secondary === undefined && !anyStacked && visible.size >= 1 && visible.size <= END_LABEL_MAX_LINES
  const [wideNow, setWideNow] = useState<boolean | null>(null)
  const [hoverId, setHoverId] = useState<string | null>(null)
  const [helpOpen, setHelpOpen] = useState(false)

  // What the long-lived uPlot callbacks need, always the newest. Written after render, read in events.
  const derived = useMemo(() => deriveContext(series), [series])
  const info = context ?? derived
  // A caller's context always shows. A chart of connections shows what its lines say; the others keep the "Source" line.
  const showContext = context !== undefined ? !isEmptyContext(context) : series.some((s) => s.connection) && !isEmptyContext(derived)
  const contextLine = contextText(info)
  const unitOf = useCallback((line: ChartSeries) => overlayOf(line)?.unit ?? unit, [overlayOf, unit])
  const latest = useRef<Latest>({ title, mode, aligned, series, unit, zone, window: win, annotations, marker, visible, nonNegative, onZoom, summary, yMin, unitOf, contextLine: showContext ? contextLine : '' })
  useEffect(() => {
    latest.current = { title, mode, aligned, series, unit, zone, window: win, annotations, marker, visible, nonNegative, onZoom, summary, yMin, unitOf, contextLine: showContext ? contextLine : '' }
  })

  /** Legend values and the time under the cursor; with the cursor away, the newest value of each line. */
  const readout = useCallback((index: number | null | undefined, left?: number) => {
    const { aligned: data, series: lines, zone: z, mode: m, unitOf: unitFor } = latest.current
    const xs = data[0]
    const at = index ?? null
    lines.forEach((line, k) => {
      const el = valueRefs.current.get(line.id)
      if (!el) return
      const column = data[k + 1]
      let value: number | null | undefined
      if (at !== null) value = column?.[at]
      else if (m !== 'line') value = null
      else if (column) for (let i = column.length - 1; i >= 0 && value == null; i--) value = column[i]
      if (m !== 'line') {
        // Under the cursor: the count of that step. Away from it: how many there were in the whole range.
        const total = column?.reduce<number>((sum, v) => sum + (v ?? 0), 0) ?? 0
        el.textContent = at !== null ? (value == null ? '–' : formatCount(value)) : `${formatCount(total)} in range`
      } else el.textContent = formatValue(unitFor(line), value)
    })
    const x = at === null ? undefined : xs[at]
    if (timeRef.current) timeRef.current.textContent = x === undefined ? 'Latest' : formatDateTime(new Date(x * 1000), z)
    drawTip(tipRef.current, hostRef.current, at, left, latest.current)
  }, [])

  const looks = series.map((s, i) => `${s.colour ?? ''}~${String(summary.vdcmIndex[i] ?? '')}~${JSON.stringify(s.style ?? '')}~${s.shape ?? ''}`).join('|')
  const structure = `${series.map((s) => s.id).join('|')}#${yStep.label}#${String(themeVersion)}#${zone}#${String(nonNegative)}#${String(SERIES_SLOTS)}#${looks}#${String(stepped)}#${String(integer)}#${String(height)}#${mode}#${String(yMin)}#${String(fewLines)}#${String(wideNow)}#${draw}#${String(yMax)}#${axisLabel ?? ''}#${JSON.stringify(thresholds ?? [])}#${secondary ? `${secondary.metric}|${secondary.draw}|${secondary.axisLabel}|${secondStep.label}` : ''}#${stacked.map((on) => (on ? '1' : '0')).join('')}`

  // Create the chart when the lines, scale, theme or zone change; otherwise only its data is replaced.
  useEffect(() => {
    const host = hostRef.current
    if (!plotVisible || !host) return
    const theme = readChartTheme(host)
    const endLabelsOn = fewLines && (wideNow ?? host.clientWidth >= END_LABEL_MIN_WIDTH)
    const font = '11px "JetBrains Mono Variable", ui-monospace, monospace'
    const axis = { stroke: theme.text, font, grid: { stroke: theme.grid, width: 1 }, ticks: { stroke: theme.grid, width: 1 } }
    const current = latest.current
    const paint: string[] = []
    const markerColour = resolveColour(host, 'var(--accent)') ?? theme.text
    const markerText = resolveColour(host, 'var(--text-primary)') ?? theme.text
    const options: uPlot.Options = {
      width: host.clientWidth || 600,
      height,
      padding: [8, current.mode === 'line' && endLabelsOn ? END_LABEL_PAD : 16, 0, 0],
      tzDate: (ts) => (current.zone === 'utc' ? uPlot.tzDate(new Date(ts * 1000), 'Etc/UTC') : new Date(ts * 1000)),
      legend: { show: false },
      // Near a line the others fade, so one connection can be followed through a busy chart.
      ...(current.mode === 'line' && { focus: { alpha: 0.35 } }),
      cursor: {
        ...(current.mode !== 'line' && { points: { show: false } }),
        ...(current.mode === 'line' && { focus: { prox: 24 } }),
        drag: { x: current.onZoom !== undefined, y: false, setScale: false },
        ...(syncKey !== undefined && { sync: { key: syncKey, scales: ['x', null], setSeries: false } }),
      },
      scales: {
        x: { time: true, range: () => [latest.current.window.from, latest.current.window.to] },
        y: {
          range: (_u, min, max) => {
            if (latest.current.mode === 'lanes') return [0, 1] // the position of a dot is its lane, not its count
            if (latest.current.mode === 'events') {
              // Whole counts from 0 with room above the tallest dot; at least 0..2 so a lone 1 is not on the frame.
              const top = Number.isFinite(max) ? max : 0
              return [0, Math.max(2, Math.ceil(top + Math.max(1, top * 0.12)))]
            }
            const fixed = latest.current.yMin
            if (yMax !== undefined) {
              // Both ends are fixed (Grafana min and max, e.g. 0..100 %): the axis only grows if the data leaves them.
              const low = Math.min(fixed ?? 0, Number.isFinite(min) ? min : Infinity)
              return [low, Math.max(yMax, Number.isFinite(max) ? max : -Infinity)]
            }
            if (!Number.isFinite(min) || !Number.isFinite(max)) return [fixed ?? 0, (fixed ?? 0) + 1]
            if (fixed !== undefined) {
              // A fixed lower end (Grafana "min"): the data may still reach below it, and then the axis follows.
              const low = Math.min(fixed, min)
              const high = max > low ? max : low + (Math.abs(low) || 1)
              return [low, high + (high - low) * 0.08]
            }
            const floor = latest.current.nonNegative ? 0 : min
            const top = max > floor ? max : floor + (Math.abs(floor) || 1)
            const pad = (top - floor) * 0.08
            return [latest.current.nonNegative ? 0 : floor - pad, top + pad]
          },
        },
        ...(secondary && {
          // Automatic bounds centred on zero, as the Grafana override does (a delay is a small number around zero).
          y2: {
            range: (_u: uPlot, min: number, max: number): [number, number] => {
              const m = Math.max(Math.abs(min), Math.abs(max))
              const reach = Number.isFinite(m) && m > 0 ? m * 1.1 : 1
              return [-reach, reach]
            },
          },
        }),
      },
      axes: [
        {
          ...axis,
          size: 28,
          // A 24-hour clock in the chosen zone, like the alarm graphs above: uPlot's own labels are 12-hour ("5:30pm").
          values: (u, splits, _axisIdx, _foundSpace, foundIncr) => {
            const span = (u.scales.x?.max ?? 0) - (u.scales.x?.min ?? 0)
            return splits.map((v) => tickLabel(v, current.zone, foundIncr >= 86400 || span > 36 * 3600))
          },
        },
        current.mode === 'lanes'
          ? { ...axis, size: 12, ticks: { show: false }, grid: { show: false }, splits: () => [], values: () => [] }
          : {
              ...axis,
              size: 52,
              ticks: { show: false },
              ...((integer || current.mode === 'events') && { incrs: [1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 5000, 10000] }),
              values: (_u, splits) => splits.map((v) => formatTick(v, yStep)),
              ...(axisLabel && { label: axisLabel, labelSize: 16, labelFont: font }),
            },
        ...(secondary ? [secondAxis(secondary.axisLabel, secondStep, axis, font)] : []),
      ],
      series: [
        {},
        ...current.series.map((line, i): uPlot.Series => {
          const base = (line.colour !== undefined ? resolveColour(host, line.colour) : undefined) ?? theme.series[i % SERIES_SLOTS] ?? theme.text
          const colour = line.style?.mix ? mixHex(base, line.style.mix) : base
          paint[i] = colour
          // A caller that styles the lines (the overview) owns dash, width and opacity; the others keep the per-vDCM patterns.
          const dash = line.style ? (line.style.dash && line.style.dash.length > 0 ? [...line.style.dash] : undefined) : lineDash(current.summary, i, SERIES_SLOTS, current.summary.vdcmIndex[i])
          if (current.mode === 'lanes') {
            // Drawn by the `draw` hook: a lane per source, so the y value of the data plays no part.
            return { label: line.label, stroke: colour, width: 0, paths: () => null, spanGaps: false, show: current.visible.has(line.id), points: { show: false } }
          }
          if (current.mode === 'events') {
            // Points only: one dot for each step with events. A step without any has no dot (no floor, no smeared line).
            // A line with a marker shape of its own (Lost is a circle, Belated a square) is drawn by the `draw` hook.
            const shaped = line.shape !== undefined && line.shape !== 'circle'
            return {
              label: line.label,
              stroke: colour,
              width: 0,
              paths: () => null,
              spanGaps: false,
              show: current.visible.has(line.id),
              points: { show: !shaped, size: 11, width: 1.5, fill: colour, stroke: theme.surface, filter: (u, si) => eventIndices(u.data[si] ?? []) },
            }
          }
          if (stacked[i]) {
            // A band of the stack: the data is the running sum, the area reaches down to the line below (painted over by it).
            return {
              label: line.label,
              stroke: colour,
              width: 1,
              fill: withAlpha(colour, 0.55),
              spanGaps: false,
              show: current.visible.has(line.id),
              points: { show: false },
            }
          }
          const second = overlayOf(line)
          if (second) {
            // The overlay: its own axis, thin, never over the main marks' colour slots (it takes the slot of its index).
            const dots = second.draw === 'points'
            return {
              label: line.label,
              stroke: colour,
              width: dots ? 0 : 1.5,
              scale: 'y2',
              spanGaps: false,
              ...(dots && { paths: () => null }),
              ...(!dots && dash && { dash }),
              show: current.visible.has(line.id),
              points: { show: dots, size: 5, fill: colour, stroke: colour },
            }
          }
          if (pointsDraw) {
            // Grafana drawStyle "points": a dot for every sample, no line.
            return {
              label: line.label,
              stroke: colour,
              width: 0,
              paths: () => null,
              spanGaps: false,
              show: current.visible.has(line.id),
              points: { show: true, size: 6, fill: colour, stroke: colour },
            }
          }
          return {
            label: line.label,
            stroke: colour,
            width: line.style?.width ?? 2,
            spanGaps: false,
            ...(dash && { dash }),
            ...(line.style?.opacity !== undefined && { alpha: line.style.opacity }),
            ...(stepped && { paths: uPlot.paths.stepped?.({ align: 1 }) }),
            show: current.visible.has(line.id),
            points: { show: false, size: 5, fill: colour, filter: (u, si) => isolatedIndices(u.data[si] ?? []) },
          }
        }),
      ],
      hooks: {
        setCursor: [
          (u) => {
            readout(u.cursor.idx, u.cursor.left)
            if (syncKey !== undefined) {
              const idx = u.cursor.idx
              const left = u.cursor.left
              const off = idx === null || idx === undefined || (left !== undefined && left < 0)
              publishCursor(syncKey, off ? null : (u.data[0][idx] ?? null), 'chart')
            }
          },
        ],
        draw: [
          (u) => {
            if (typeof Path2D === 'undefined') return
            const now = latest.current
            const ratio = window.devicePixelRatio || 1
            const mark = (shape: Shape, size: number, x: number, y: number, fill: string) => {
              const path = new Path2D(shapePath(shape, size * ratio))
              u.ctx.save()
              u.ctx.translate(x, y)
              u.ctx.fillStyle = fill
              u.ctx.fill(path)
              u.ctx.strokeStyle = theme.surface
              u.ctx.lineWidth = 1.5 * ratio
              u.ctx.stroke(path)
              u.ctx.restore()
            }
            const { left, top, width, height } = u.bbox
            const xs = now.aligned[0]
            if (now.mode === 'lanes') {
              const shown = now.series.flatMap((l, i) => (now.visible.has(l.id) ? [i] : []))
              if (shown.length === 0) return
              const laneHeight = height / shown.length
              u.ctx.save()
              u.ctx.beginPath()
              u.ctx.rect(left, top, width, height)
              u.ctx.clip()
              u.ctx.strokeStyle = theme.grid
              u.ctx.lineWidth = ratio
              for (let k = 1; k < shown.length; k++) {
                u.ctx.beginPath()
                u.ctx.moveTo(left, top + k * laneHeight)
                u.ctx.lineTo(left + width, top + k * laneHeight)
                u.ctx.stroke()
              }
              shown.forEach((si, lane) => {
                const line = now.series[si]
                const column = now.aligned[si + 1] ?? []
                for (const idx of eventIndices(column)) {
                  const x = xs[idx]
                  if (x === undefined) continue
                  mark(line?.shape ?? 'circle', laneDotSize(column[idx] ?? 1, laneHeight / ratio), u.valToPos(x, 'x', true), top + (lane + 0.5) * laneHeight, paint[si] ?? theme.text)
                }
              })
              u.ctx.restore()
              return
            }
            if (now.mode === 'events') {
              // The dots of lines with a shape of their own, at the height of their count.
              now.series.forEach((line, si) => {
                if (!line.shape || line.shape === 'circle' || !now.visible.has(line.id)) return
                const column = now.aligned[si + 1] ?? []
                u.ctx.save()
                u.ctx.beginPath()
                u.ctx.rect(left, top - 6 * ratio, width, height + 12 * ratio)
                u.ctx.clip()
                for (const idx of eventIndices(column)) {
                  const x = xs[idx]
                  const v = column[idx]
                  if (x === undefined || v === null || v === undefined) continue
                  mark(line.shape, 10, u.valToPos(x, 'x', true), u.valToPos(v, 'y', true), paint[si] ?? theme.text)
                }
                u.ctx.restore()
              })
              return
            }
            // Markers on the lines of a styled chart: a few evenly spaced samples carry the line's shape, as its legend swatch does.
            now.series.forEach((line, si) => {
              if (!line.shape || !line.style || !now.visible.has(line.id)) return
              const column = now.aligned[si + 1] ?? []
              const have = column.flatMap((v, i) => (v != null ? [i] : []))
              const picks = have.length <= MARKERS ? have : Array.from({ length: MARKERS }, (_, k) => have[Math.round(((k + 0.5) * have.length) / MARKERS - 0.5)] ?? 0)
              for (const idx of picks) {
                const x = xs[idx]
                const v = column[idx]
                if (x === undefined || v === null || v === undefined) continue
                mark(line.shape, 7, u.valToPos(x, 'x', true), u.valToPos(v, 'y', true), paint[si] ?? theme.text)
              }
            })
            if (!endLabelsOn || typeof u.ctx.fillText !== 'function') return
            // The name of each shown line at its newest sample, pushed apart where two ends are close.
            const room = u.bbox.left + u.bbox.width + END_LABEL_PAD * ratio - 4 * ratio
            const labels: { x: number; y: number; text: string; colour: string }[] = []
            now.series.forEach((line, si) => {
              if (!now.visible.has(line.id)) return
              const column = now.aligned[si + 1] ?? []
              let last = column.length - 1
              while (last >= 0 && column[last] == null) last--
              const v = column[last]
              const x = xs[last]
              if (last < 0 || v == null || x === undefined) return
              labels.push({ x: u.valToPos(x, 'x', true) + 6 * ratio, y: u.valToPos(v, 'y', true), text: middleTruncate(endLabelText(line), END_LABEL_CHARS), colour: paint[si] ?? theme.text })
            })
            labels.sort((a, b) => a.y - b.y)
            const gap = 13 * ratio
            labels.forEach((l, i) => {
              const prev = labels[i - 1]
              if (prev && l.y - prev.y < gap) l.y = prev.y + gap
            })
            u.ctx.save()
            u.ctx.font = `${String(11 * ratio)}px "JetBrains Mono Variable", ui-monospace, monospace`
            u.ctx.textBaseline = 'middle'
            u.ctx.textAlign = 'left'
            for (const l of labels) {
              if (l.x + u.ctx.measureText(l.text).width > room) continue // it does not fit: the legend has it
              u.ctx.fillStyle = l.colour
              u.ctx.fillText(l.text, l.x, l.y)
            }
            u.ctx.restore()
          },
          // "Jump to this alarm's time": a dashed line at the instant, with the word "alarm" under the incident strip. It
          // is its own hook because the one above returns early for the dot charts.
          (u) => {
            const { marker: m, window: w } = latest.current
            if (!markerInside(m, w)) return
            const { ctx } = u
            const ratio = window.devicePixelRatio || 1
            const { left, top, width, height } = u.bbox
            const x = u.valToPos(m.at, 'x', true)
            if (!Number.isFinite(x) || x < left || x > left + width) return
            ctx.save()
            ctx.strokeStyle = markerColour
            ctx.lineWidth = 1.5 * ratio
            ctx.setLineDash([5 * ratio, 3 * ratio])
            ctx.beginPath()
            ctx.moveTo(x, top)
            ctx.lineTo(x, top + height)
            ctx.stroke()
            ctx.setLineDash([])
            if (typeof ctx.fillText === 'function') {
              ctx.font = `${String(11 * ratio)}px "JetBrains Mono Variable", ui-monospace, monospace`
              ctx.textBaseline = 'middle'
              ctx.textAlign = 'left'
              const pad = 3 * ratio
              const boxWidth = ctx.measureText(MARKER_LABEL).width + 2 * pad
              // On the right of the line, or on its left where the plot ends first.
              const boxLeft = x + 2 * ratio + boxWidth <= left + width ? x + 2 * ratio : x - 2 * ratio - boxWidth
              const boxTop = top + (STRIP_PX + 3) * ratio
              ctx.fillStyle = theme.surface
              ctx.fillRect(boxLeft, boxTop, boxWidth, 15 * ratio)
              ctx.fillStyle = markerText
              ctx.fillText(MARKER_LABEL, boxLeft + pad, boxTop + 7.5 * ratio)
            }
            ctx.restore()
          },
        ],
        setSelect: [
          (u) => {
            if (u.select.width < 8) return
            const from = u.posToVal(u.select.left, 'x')
            const to = u.posToVal(u.select.left + u.select.width, 'x')
            u.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false)
            latest.current.onZoom?.(from, to)
          },
        ],
        // Incident periods: a strip along the top edge in the severity colour, and for critical and major
        // ones a very faint tint behind the plot. The data is never washed over (see incidents.ts).
        drawClear: [
          (u) => {
            const { ctx } = u
            const { left, top, width, height } = u.bbox
            const ratio = window.devicePixelRatio || 1
            // Threshold marks (descriptor `thresholds`): a faint band from the value up to the top of the plot and a thin
            // dashed line at the value, behind the data. The word is in the description; colour is a guide, not the only cue.
            for (const t of thresholds ?? []) {
              const y = u.valToPos(t.value, 'y', true)
              if (!Number.isFinite(y) || y < top || y > top + height) continue
              ctx.save()
              ctx.fillStyle = theme.threshold[t.colour]
              ctx.globalAlpha = 0.07
              ctx.fillRect(left, top, width, y - top)
              ctx.globalAlpha = 0.55
              ctx.strokeStyle = theme.threshold[t.colour]
              ctx.lineWidth = ratio
              ctx.setLineDash([4 * ratio, 4 * ratio])
              ctx.beginPath()
              ctx.moveTo(left, y)
              ctx.lineTo(left + width, y)
              ctx.stroke()
              ctx.restore()
            }
            const marks = incidentMarks(latest.current.annotations, latest.current.window)
            if (marks.strips.length === 0) return
            const colour = (severity: string) => theme.severity[severity] ?? theme.text
            // Device pixels, clipped to the plot; a period shorter than 2 px still shows.
            const extent = (from: number, to: number): [number, number] | null => {
              const x0 = u.valToPos(from, 'x', true)
              const x1 = u.valToPos(to, 'x', true)
              if (x1 < left || x0 > left + width) return null
              const a = Math.max(x0, left)
              const b = Math.max(Math.min(x1, left + width), a + 2 * ratio)
              return [a, Math.min(b, left + width)]
            }
            ctx.save()
            ctx.globalAlpha = TINT_ALPHA
            for (const t of marks.tint) {
              const x = extent(t.from, t.to)
              if (!x) continue
              ctx.fillStyle = colour(t.severity)
              ctx.fillRect(x[0], top, x[1] - x[0], height)
            }
            ctx.globalAlpha = 1
            for (const m of marks.strips) {
              const x = extent(m.from, m.to)
              if (!x) continue
              ctx.fillStyle = colour(m.severity)
              ctx.fillRect(x[0], top, x[1] - x[0], STRIP_PX * ratio)
            }
            ctx.restore()
          },
        ],
      },
    }
    const plot = new uPlot(options, plotData, host)
    plotRef.current = { plot, data: plotData }
    const observer = new ResizeObserver(() => {
      if (host.clientWidth <= 0) return
      plot.setSize({ width: host.clientWidth, height })
      // Crossing the limit changes the room kept for the names, which only a rebuilt chart can do.
      if (fewLines && host.clientWidth >= END_LABEL_MIN_WIDTH !== endLabelsOn) setWideNow(host.clientWidth >= END_LABEL_MIN_WIDTH)
    })
    observer.observe(host)
    return () => {
      observer.disconnect()
      plot.destroy()
      plotRef.current = null
    }
    // `structure` stands for every input that changes the shape of the chart (the descriptor's thresholds, max, overlays too).
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [plotVisible, structure, syncKey, yStep, readout, stepped, height, integer, fewLines, wideNow])

  // The alarm timeline (not a uPlot chart) moves this chart's crosshair through the shared cursor.
  useEffect(() => {
    if (syncKey === undefined || !plotVisible) return
    return subscribeCursor(syncKey, (time, origin) => {
      const plot = plotRef.current?.plot
      if (origin !== 'timeline' || !plot) return
      const w = latest.current.window
      const inside = time !== null && time >= w.from && time <= w.to
      // The third argument keeps uPlot from publishing the move to its other charts: the timeline sends it to each.
      const raw = plot as unknown as { setCursor: (o: { left: number; top: number }, fire?: boolean, pub?: boolean) => void }
      raw.setCursor({ left: inside ? plot.valToPos(time, 'x') : -10, top: inside ? 8 : -10 }, true, false)
    })
  }, [syncKey, plotVisible, structure])

  // New samples (a refetch, another window): replace the data and re-run the axis ranges.
  useEffect(() => {
    const current = plotRef.current
    if (current && current.data !== plotData) {
      current.data = plotData
      current.plot.setData(plotData, true)
    }
  }, [plotData, win.from, win.to])

  // A moved or cleared marker is drawn (or wiped) without rebuilding the chart.
  const markerKey = marker ? String(marker.at) : ''
  useEffect(() => {
    const raw = plotRef.current?.plot as unknown as { redraw?: (rebuild?: boolean, recalc?: boolean) => void } | undefined
    raw?.redraw?.(false, false)
  }, [markerKey, win.from, win.to])

  // Emphasis: the named lines are drawn wider for as long as it is asked for. Only line charts have a width to change;
  // dot charts show it on the legend entries and the outline.
  const emphasisKey = emphasis ? emphasis.ids.join('\u0001') : ''
  useEffect(() => {
    const current = plotRef.current
    if (!current || mode !== 'line') return
    const ids = new Set(emphasisKey === '' ? [] : emphasisKey.split('\u0001'))
    const raw = current.plot as unknown as { series: { width?: number }[]; redraw?: (rebuild?: boolean, recalc?: boolean) => void }
    series.forEach((line, i) => {
      const drawn = raw.series[i + 1]
      if (drawn) drawn.width = (line.style?.width ?? 2) + (ids.has(line.id) ? EMPHASIS_EXTRA_WIDTH : 0)
    })
    raw.redraw?.(false, false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [emphasisKey, structure])

  // Legend toggles.
  useEffect(() => {
    const current = plotRef.current
    if (!current) return
    series.forEach((line, i) => {
      if (current.plot.series[i + 1]?.show !== visible.has(line.id)) current.plot.setSeries(i + 1, { show: visible.has(line.id) })
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visibleKey, structure])

  useEffect(() => {
    readout(plotRef.current?.plot.cursor.idx)
  })

  const pointedOut = useMemo(() => new Set(emphasis?.ids ?? []), [emphasis])
  const emphasised = series.some((line) => pointedOut.has(line.id))

  const unitText = events ? `${unit} per ${formatStepLength(step)}` : yStep.label
  const marks = incidentMarks(annotations, win)
  const incidents = marks.periods
  const incidentNote =
    incidents === 0 ? '' : marks.whole ? 'An incident was open for the whole range' : `${String(incidents)} incident ${incidents === 1 ? 'period' : 'periods'} marked`
  const toggle = (id: string) => {
    setOverrides((prev) => ({ ...prev, [id]: !visible.has(id) }))
  }
  // Lines that carry a hop are grouped by it, in the order they come in: the legend, the tooltip and the table.
  const hopGroups = useMemo(() => {
    const groups: { hop: HopTag; members: number[] }[] = []
    series.forEach((line, i) => {
      if (!line.hop) return
      const key = line.hop.key
      const group = groups.find((g) => g.hop.key === key)
      if (group) group.members.push(i)
      else groups.push({ hop: line.hop, members: [i] })
    })
    return groups
  }, [series])
  const hopped = hopGroups.length > 0
  const toggleHop = (members: readonly number[]) => {
    const ids = members.flatMap((m) => (series[m] ? [series[m].id] : []))
    const anyShown = ids.some((id) => visible.has(id))
    setOverrides((prev) => ({ ...prev, ...Object.fromEntries(ids.map((id) => [id, !anyShown])) }))
  }

  /** Dims the other lines of the plot while a legend entry is hovered or focused (uPlot's own focus, which fades the rest). */
  const lightUp = (index: number | null, id: string | null) => {
    setHoverId(id)
    const raw = plotRef.current?.plot as unknown as { setSeries: (i: number | null, o: { focus?: boolean }, fire?: boolean) => void } | undefined
    if (mode === 'line') raw?.setSeries(index === null ? null : index + 1, { focus: true }, false)
  }

  // A render function, not a component: a component defined here would be a new type on every render and remount the buttons.
  const legendEntry = (index: number) => {
    const line = series[index]
    if (!line) return null
    const shown = visible.has(line.id)
    const dashStyle = summary.multiVdcm ? VDCM_SWATCH_STYLES[(summary.vdcmIndex[index] ?? 0) % VDCM_SWATCH_STYLES.length] : index >= SERIES_SLOTS ? 'dashed' : 'solid'
    return (
      <li key={line.id} className="min-w-0 max-w-full">
        <button
          type="button"
          aria-pressed={onFocusSeries ? focusedId === line.id : shown}
          aria-label={line.label}
          title={`${line.source ? `${sourceText(line.source)}: ${line.label}` : line.label}${onFocusSeries ? '. Click to show this line only, Shift-click to hide it' : ''}`}
          onClick={(e) => {
            // With an owner that filters (the explorer), a click focuses the line; Shift keeps the hide/show toggle.
            if (onFocusSeries && !e.shiftKey) onFocusSeries(line.id)
            else toggle(line.id)
          }}
          onMouseEnter={() => {
            lightUp(index, line.id)
          }}
          onMouseLeave={() => {
            lightUp(null, null)
          }}
          onFocus={() => {
            lightUp(index, line.id)
          }}
          onBlur={() => {
            lightUp(null, null)
          }}
          data-emphasis={pointedOut.has(line.id) ? 'on' : undefined}
          className={cn(
            'inline-flex max-w-full items-center gap-1.5 rounded-chip px-1 py-0.5 text-data hover:bg-raised',
            !shown && 'text-fg-muted line-through',
            hoverId !== null && hoverId !== line.id && 'opacity-60',
            (pointedOut.has(line.id) || (onFocusSeries && focusedId === line.id)) && 'outline-2 outline-offset-1 outline-accent',
          )}
        >
          {line.style || line.shape ? (
            <LegendSwatch colour={line.colour ?? seriesVar(index)} style={line.style} shape={line.shape} dots={events || (pointsDraw && !overlayOf(line))} />
          ) : events || (pointsDraw && !overlayOf(line)) ? (
            <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: line.colour ?? seriesVar(index) }} />
          ) : (
            <span
              aria-hidden="true"
              className="inline-block h-0 w-4 shrink-0 border-t-2"
              style={{ borderTopColor: line.colour ?? seriesVar(index), borderTopStyle: dashStyle }}
            />
          )}
          <span className="truncate">{legendText(line, summary.multiVdcm && !hopped)}</span>
          {line.source?.entityLabel && summary.multiVdcm && !hopped && !line.connection && <span className="truncate text-fg-2">· {line.source.entityLabel}</span>}
          {line.standby && <span className="shrink-0 rounded-chip border border-line px-1 text-fg-2">standby</span>}
          <span
            aria-hidden="true"
            className="num text-fg-2"
            ref={(el) => {
              if (el) valueRefs.current.set(line.id, el)
              else valueRefs.current.delete(line.id)
            }}
          />
        </button>
      </li>
    )
  }

  // Incident marks are canvas strips, so a click on one is found by position: the time under the pointer, within 4 px.
  const pressedAt = useRef<number | null>(null)
  const onStrip = (clientX: number, clientY: number): { t: number; slack: number } | null => {
    const host = hostRef.current
    const plot = plotRef.current?.plot
    if (!host || !plot) return null
    const box = host.getBoundingClientRect()
    const ratio = window.devicePixelRatio || 1
    const x = clientX - box.left - plot.bbox.left / ratio
    const y = clientY - box.top - plot.bbox.top / ratio
    const plotWidth = plot.bbox.width / ratio
    if (x < 0 || x > plotWidth || y < -2 || y > STRIP_PX + 6 || plotWidth <= 0) return null
    const slack = (4 / plotWidth) * (win.to - win.from)
    const t = plot.posToVal(x, 'x')
    return marks.strips.some((m) => m.from - slack <= t && t <= m.to + slack) ? { t, slack } : null
  }
  const openIncident = (incident: Annotation | undefined, at: { x: number; y: number }) => {
    if (!incident || !onIncidentClick) return
    const from = Date.parse(incident.from) / 1000
    const to = incident.to === null ? win.to : Date.parse(incident.to) / 1000
    onIncidentClick(incident.incidentId, from, to, { title: incident.title, severity: incident.severity, ...at })
  }
  const incidentHandlers = onIncidentClick && {
    onMouseDown: (e: React.MouseEvent) => {
      pressedAt.current = e.clientX
    },
    onMouseMove: (e: React.MouseEvent) => {
      const over = e.currentTarget.querySelector<HTMLElement>('.u-over')
      if (over) over.style.cursor = onStrip(e.clientX, e.clientY) ? 'pointer' : ''
    },
    onClick: (e: React.MouseEvent) => {
      // A drag-zoom ends in a click as well: only a press that stayed put is a click on the mark.
      if (pressedAt.current !== null && Math.abs(e.clientX - pressedAt.current) > 4) return
      const hit = onStrip(e.clientX, e.clientY)
      if (hit) openIncident(incidentAt(annotations, win, hit.t, hit.slack), { x: e.clientX, y: e.clientY })
    },
  }

  return (
    <section
      aria-label={title}
      data-emphasis={emphasised ? 'on' : undefined}
      className={cn('flex min-w-0 flex-col gap-1.5 rounded-card border border-line bg-surface p-3', emphasised && 'outline-2 outline-offset-2 outline-accent')}
    >
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="font-medium">{title}</h4>
        {description !== undefined && description !== '' && (
          <button
            type="button"
            aria-label={`About ${title}`}
            aria-expanded={helpOpen}
            title={description}
            onClick={() => {
              setHelpOpen((o) => !o)
            }}
            className="inline-flex size-5 shrink-0 items-center justify-center self-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg focus-visible:outline-2"
          >
            <Info aria-hidden="true" className="size-3.5" />
          </button>
        )}
        {unitText !== '' && (plotVisible || quiet) && <span className="num text-fg-2">{unitText}</span>}
        {plotVisible && incidentNote !== '' && onIncidentClick && (
          // The strips are canvas, so the keyboard reaches the worst incident of the range here.
          <button
            type="button"
            title="Click an incident mark on the chart, or here for the worst incident of the range"
            aria-label={`${incidentNote}. Open the worst incident of the range`}
            onClick={(e) => {
              const box = e.currentTarget.getBoundingClientRect()
              openIncident(incidentAt(annotations, win, win.to, Infinity), { x: box.left, y: box.bottom })
            }}
            className="text-data text-fg-2 underline decoration-dotted underline-offset-2 hover:text-fg focus-visible:outline-2"
          >
            {incidentNote}
          </button>
        )}
        {plotVisible && incidentNote !== '' && !onIncidentClick && <span className="text-data text-fg-2">{incidentNote}</span>}
        {plotVisible && <span ref={timeRef} className="num ml-auto text-fg-2" aria-hidden="true" />}
        {plotVisible && (
          // A download, so a link: it also keeps the chart's row of buttons to the legend entries.
          <a
            href="#csv"
            download={csvFileName(title)}
            title={`Download ${title} as CSV`}
            aria-label={`Download ${title} as CSV`}
            className="inline-flex size-6 shrink-0 items-center justify-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg focus-visible:outline-2"
            onClick={(e) => {
              e.preventDefault()
              downloadCsv(csvFileName(title), chartCsv({ title, unit: unitText, context: info, series, step, window: win }))
            }}
          >
            <Download aria-hidden="true" className="size-3.5" />
          </a>
        )}
        {expand && <ExpandButton push={!plotVisible} />}
      </header>

      {helpOpen && description !== undefined && description !== '' && (
        <p className="text-data text-fg-2" data-chart-help>
          {description}
        </p>
      )}
      {plotVisible && showContext && <ChartContext info={info} />}
      {plotVisible && !showContext && !hopped && summary.groups.length > 0 && <SourceLine summary={summary} series={series} />}
      {plotVisible && lanes && (
        <p className="text-data text-fg-2" data-lanes-note>
          One lane for each source, in path order; a bigger dot is more {unit} in that step.
        </p>
      )}

      <div
        className={cn('metric-plot relative transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')}
        style={{ minHeight: quiet ? undefined : height }}
        aria-busy={stale || status === 'loading'}
        {...incidentHandlers}
      >
        {status === 'loading' ? (
          <div role="status" className="flex items-center" style={{ height }}>
            <span className="sr-only">Loading {title}…</span>
            <Skeleton className="h-full w-full" />
          </div>
        ) : quiet ? (
          <div role="status" className="flex flex-wrap items-center gap-x-2 gap-y-0.5 py-1" data-quiet>
            <CircleCheck className="size-4 shrink-0 text-state-ok" aria-hidden="true" strokeWidth={1.75} />
            <p className="font-medium">No {unit} in this range</p>
            <p className="text-data text-fg-2">The store has samples for this metric, and its counter did not increase.</p>
          </div>
        ) : status === 'error' || noData ? (
          <div role="status" className="flex flex-col items-center justify-center gap-1 text-center" style={{ height }}>
            <AlertTriangle className="size-6 text-fg-2" aria-hidden="true" strokeWidth={1.5} />
            <p className="font-medium">History unavailable</p>
            <p className="max-w-prose text-data text-fg-2">
              {problem ??
                (status === 'error'
                  ? 'The metrics store did not answer. Live states and alarms are not affected.'
                  : 'The store holds no samples for this metric in the chosen range.')}
            </p>
          </div>
        ) : (
          <div ref={hostRef} role="img" aria-label={`${title}${unitText ? ` in ${unitText}` : ''}: ${events ? `dot chart, one dot for each step with events${lanes ? ', one lane for each source' : ''}` : 'line chart'}, details in the table below`} />
        )}
        {plotVisible && (
          <div
            ref={tipRef}
            hidden
            aria-hidden="true"
            data-testid="chart-tooltip"
            className="pointer-events-none absolute top-2 z-10 flex max-w-72 flex-col gap-1 rounded-chip border border-line bg-raised px-2 py-1 text-data shadow-raised"
          />
        )}
      </div>

      {plotVisible && (
        <ul aria-label={`${title} series`} className={cn('flex gap-x-4 gap-y-1', hopped ? 'flex-col' : 'flex-wrap')}>
          {hopped
            ? hopGroups.map((g) => {
                const first = series[g.members[0] ?? 0]
                const shown = g.members.some((m) => series[m] && visible.has(series[m].id))
                return (
                  <li key={g.hop.key} className="flex min-w-0 max-w-full flex-wrap items-center gap-x-3 gap-y-1" data-hop={g.hop.label}>
                    <button
                      type="button"
                      aria-pressed={shown}
                      aria-label={`Hop ${g.hop.label}`}
                      title={shown ? 'Hide all lines of this hop' : 'Show all lines of this hop'}
                      onClick={() => {
                        toggleHop(g.members)
                      }}
                      className={cn('inline-flex items-center gap-1.5 rounded-chip px-1 py-0.5 text-data font-semibold hover:bg-raised', !shown && 'text-fg-muted line-through')}
                    >
                      <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: first?.colour ?? 'currentColor' }} />
                      {g.hop.label}
                    </button>
                    <ul aria-label={`${g.hop.label} series`} className="flex min-w-0 max-w-full flex-wrap gap-x-4 gap-y-1">
                      {g.members.map(legendEntry)}
                    </ul>
                  </li>
                )
              })
            : summary.multiVdcm
            ? summary.groups.map((g) => (
                <li key={g.vdcmId} className="flex min-w-0 max-w-full flex-wrap items-center gap-x-3 gap-y-1" data-vdcm={g.vdcmName}>
                  <span className="section-label">{g.vdcmName}</span>
                  <ul aria-label={`${g.vdcmName} series`} className="flex min-w-0 max-w-full flex-wrap gap-x-4 gap-y-1">
                    {g.members.map(legendEntry)}
                  </ul>
                </li>
              ))
            : series.map((_, i) => legendEntry(i))}
        </ul>
      )}

      {plotVisible && (
        // The wrapper clips: a `position: absolute` table is as wide as its cells and, on its own, widens the page.
        <div className="sr-only">
          <table>
            <caption>{`${title}: summary of the chosen range${incidentNote !== '' ? `, ${incidentNote.charAt(0).toLowerCase()}${incidentNote.slice(1)}` : ''}${markerInside(marker, win) ? `, dashed line marked "${MARKER_LABEL}" at ${formatDateTime(new Date(marker.at * 1000), zone)}` : ''}`}</caption>
            <thead>
              {events ? (
                <tr>
                  {hopped && <th scope="col">Hop</th>}
                  <th scope="col">Series</th>
                  <th scope="col">Source</th>
                  <th scope="col">{`${unit} in range`}</th>
                  <th scope="col">{`Steps of ${formatStepLength(step)} with ${unit}`}</th>
                  <th scope="col">Most in one step</th>
                  <th scope="col">Latest</th>
                </tr>
              ) : (
                <tr>
                  {hopped && <th scope="col">Hop</th>}
                  <th scope="col">Series</th>
                  <th scope="col">Source</th>
                  <th scope="col">Latest</th>
                  <th scope="col">Minimum</th>
                  <th scope="col">Maximum</th>
                  <th scope="col">Samples</th>
                </tr>
              )}
            </thead>
            <tbody>
              {series.map((line, i) => {
                const s = stats[i]
                const e = eventStats[i]
                return events ? (
                  <tr key={line.id}>
                    {hopped && <td>{line.hop?.label ?? ''}</td>}
                    <th scope="row">{line.label}</th>
                    <td>{line.source ? sourceText(line.source) : ''}</td>
                    <td>{formatCount(e?.total ?? 0)}</td>
                    <td>{e?.steps ?? 0}</td>
                    <td>{formatCount(e?.peak ?? 0)}</td>
                    <td>{e?.lastAt != null ? formatDateTime(new Date(e.lastAt * 1000), zone) : 'none'}</td>
                  </tr>
                ) : (
                  <tr key={line.id}>
                    {hopped && <td>{line.hop?.label ?? ''}</td>}
                    <th scope="row">{line.label}</th>
                    <td>{line.source ? sourceText(line.source) : ''}</td>
                    <td>{formatValue(unitOf(line), s?.latest?.v)}</td>
                    <td>{formatValue(unitOf(line), s && s.count > 0 ? s.min : null)}</td>
                    <td>{formatValue(unitOf(line), s && s.count > 0 ? s.max : null)}</td>
                    <td>{s?.count ?? 0}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

/**
 * Says where the lines come from: one vDCM and block in a plain chart, and a "Mixed sources" label with one
 * entry per vDCM (and its blocks) in a chart that draws several, each with the line pattern it has in the plot.
 */
function SourceLine({ summary, series }: { summary: SourceSummary; series: readonly ChartSeries[] }) {
  const first = series.find((s) => s.source)?.source
  if (!first) return null
  if (!summary.mixed) {
    const kind = kindText(first)
    return (
      <p aria-label="Source" className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-data text-fg-2" data-source-line="single">
        <span>Source</span>
        <span className="font-medium text-fg">{sourceText(first)}</span>
        {kind !== '' && <span className="rounded-chip border border-line px-1">{kind}</span>}
      </p>
    )
  }
  return (
    <p aria-label="Sources" className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-data text-fg-2" data-source-line="mixed">
      <span className="rounded-chip border border-state-warning px-1 text-fg">Mixed sources</span>
      {summary.groups.map((g) => {
        const labels = [...new Set(g.members.map((m) => series[m]?.source?.entityLabel).filter((l): l is string => !!l))]
        return (
          <span key={g.vdcmId} className="inline-flex items-center gap-1.5">
            {summary.multiVdcm && (
              <span
                aria-hidden="true"
                className="inline-block h-0 w-4 shrink-0 border-t-2 border-fg-2"
                style={{ borderTopStyle: VDCM_SWATCH_STYLES[g.index % VDCM_SWATCH_STYLES.length] }}
              />
            )}
            <span className="font-medium text-fg">{g.vdcmName}</span>
            {labels.length > 0 && <span> · {labels.join(', ')}</span>}
          </span>
        )
      })}
    </p>
  )
}
