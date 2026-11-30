import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react'
import { Crosshair } from 'lucide-react'
import { SeverityIcon } from '@/components/icons'
import { SEVERITY_META, asSeverity } from '@/domain/severity'
import { cn } from '@/lib/cn'
import { formatClock, formatDateTime, type TimeZoneMode } from '@/lib/format'
import { useChartFocus } from '@/features/metrics/chartFocus/context'
import { useTypeScale } from '@/features/metrics/chartTheme'
import { markerInside, type AlarmMarker } from '@/features/metrics/marker'
import { MarkerLine } from '@/features/metrics/MarkerLine'
import { ALARM_SLOTS, alarmColour, alarmShape } from './alarmColour'
import { AlarmSwatch } from './AlarmSwatch'
import { publishCursor, subscribeCursor } from '@/features/metrics/sharedCursor'
import {
  CLUSTER_PX,
  clippedSeconds,
  clusterSummary,
  countAlarms,
  describeCounts,
  ROW_PX,
  formatExactDuration,
  isBrief,
  isFlapped,
  placeLanes,
  visibleSlice,
  type Bar,
  type BarRect,
  type GroupBy,
  type Lane,
  type Placed,
} from './model'
import { axisTicks, tickTarget } from './ticks'

export const LABEL_WIDTH = 'min(13rem, 38%)'
const ARROW_PX = 6
const DEFAULT_WIDTH = 800
const AXIS_H = 22
/** How much taller a lane is in the focus view. */
const FOCUS_ROW_SCALE = 1.5

export type ColourBy = 'severity' | 'priority' | 'alarm'

/**
 * The token colour of a bar. Severity bars use the severity tokens; `priority` colours by P1/P2/P3 group; the
 * P1/P2/P3 graphs use `alarm`: the colour of the alarm type, the same as its chip and its band in the chart.
 */
export function barColour(alarm: Bar['alarm'], by: ColourBy): string {
  if (by === 'alarm') return alarmColour(alarm.typeId, alarm.name)
  if (by === 'priority') {
    return alarm.priority === 'p1' || alarm.priority === 'p2' || alarm.priority === 'p3' ? `var(--etr-${alarm.priority})` : 'var(--text-secondary)'
  }
  return `var(--sev-${asSeverity(alarm.severity)})`
}

/** Fill ids of the hatched (flapping) variants, one per colour token. */
const HATCH_TOKENS = [
  'var(--sev-critical)',
  'var(--sev-major)',
  'var(--sev-minor)',
  'var(--sev-warning)',
  'var(--sev-info)',
  'var(--etr-p1)',
  'var(--etr-p2)',
  'var(--etr-p3)',
  'var(--text-secondary)',
  ...Array.from({ length: ALARM_SLOTS }, (_, i) => `var(--alarm-${String(i + 1)})`),
]

/** "PID Error · PID 481": the alarm's name and, when it is PID specific, its PIDs. */
export function alarmTitle(a: Pick<Bar['alarm'], 'name' | 'pids'>): string {
  return a.pids && a.pids.length > 0 ? `${a.name} · PID ${a.pids.join(', ')}` : a.name
}

/** The PID text for inside a bar: "PID 481", or "PID 1000 +3" for several; empty when the alarm has none. */
export function pidLabel(pids: readonly string[] | undefined): string {
  const first = pids?.[0]
  if (first === undefined) return ''
  return pids && pids.length > 1 ? `PID ${first} +${String(pids.length - 1)}` : `PID ${first}`
}

const sourceOf = (a: Bar['alarm']) => (a.entityLabel === '' ? a.vdcmName : `${a.vdcmName} · ${a.entityLabel}`)

/** How long an alarm lasted, raise to (last) clear, in words that stay exact for a blip. */
const lastedText = (bar: Bar, now: number) => formatExactDuration((bar.end ?? now) - bar.start)

/** One sentence for a bar, for its accessible name and the tooltip's first line. */
export function describeBar(bar: Bar, zone: TimeZoneMode, now: number): string {
  const a = bar.alarm
  const from = formatDateTime(new Date(bar.start * 1000), zone)
  const until = bar.end === null ? 'still active' : `until ${formatDateTime(new Date(bar.end * 1000), zone)}`
  const marks = [isBrief(a) && 'brief', isFlapped(a) && (a.flapCount > 0 ? `flapped ${String(a.flapCount)}x` : 'flapping')].filter(Boolean)
  return `${alarmTitle(a)}, ${sourceOf(a)}, ${SEVERITY_META[asSeverity(a.severity)].label}, ${a.state}${marks.length > 0 ? `, ${marks.join(', ')}` : ''}, from ${from} ${until} (${lastedText(bar, now)})`
}

/** "14 alarms 15:03:20 to 15:03:26, longest 2 s": what a cluster mark stands for (the date once, when the span crosses days). */
export function describeCluster(bars: readonly Bar[], zone: TimeZoneMode, now: number): string {
  const c = clusterSummary(bars, now)
  const a = new Date(c.from * 1000)
  const b = new Date(c.to * 1000)
  const sameDay = formatDateTime(a, zone).slice(0, 10) === formatDateTime(b, zone).slice(0, 10)
  const span = sameDay ? `${formatClock(a, zone)} to ${formatClock(b, zone)}` : `${formatDateTime(a, zone)} to ${formatDateTime(b, zone)}`
  return `${String(c.count)} alarms ${span}${sameDay && zone === 'utc' ? ' UTC' : ''}, longest ${formatExactDuration(c.longest)}`
}

/** The window a click on a cluster zooms to: the cluster's span with a margin, never narrower than a minute. */
export function clusterZoom(bars: readonly Bar[], now: number): [number, number] {
  const c = clusterSummary(bars, now)
  const span = c.to - c.from
  const pad = span < 60 ? (60 - span) / 2 : span * 0.15
  return [c.from - pad, c.to + pad]
}

interface BarShapeProps {
  rect: BarRect
  y: number
  barHeight: number
  /** Font size of the PID text inside a bar. */
  fontPx: number
  colour: string
  hatchId: string | undefined
  label: string
  /** The alarm the reader jumped here from: outlined, and said so in its name. */
  marked?: boolean
  onOpen: ((alarmId: string) => void) | undefined
  onHover: (rect: BarRect | null, event?: ReactMouseEvent) => void
}

/** Rough width of `text` set in `fontPx` digits and capitals, to decide whether it fits inside a bar. */
const textWidth = (text: string, fontPx: number) => text.length * fontPx * 0.62

/**
 * One alarm: a solid bar from raise to clear. Brief alarms (ended inside the raise soak) are hollow ticks,
 * alarms that flapped are hatched, soaking ones pale and dashed, one that is not cleared ends in an arrow.
 * The PID is written inside the bar when it fits; the tooltip always has it.
 */
function BarShape({ rect, y, barHeight, fontPx, colour, hatchId, label, marked = false, onOpen, onHover }: BarShapeProps) {
  const { bar } = rect
  const flapped = isFlapped(bar.alarm)
  const brief = isBrief(bar.alarm)
  const soaking = bar.alarm.state === 'soaking'
  const hatched = flapped && hatchId !== undefined
  const hollow = brief && !flapped
  const body = rect.ongoing ? Math.max(2, rect.w - ARROW_PX) : rect.w
  const pid = pidLabel(bar.alarm.pids)
  const showPid = pid !== '' && !hatched && !soaking && body >= textWidth(pid, fontPx) + 8
  const open = () => {
    onOpen?.(bar.alarm.alarmId)
  }
  const fill = hatched ? `url(#${hatchId})` : hollow ? 'var(--bg-surface)' : colour
  return (
    <g
      role="button"
      tabIndex={0}
      aria-label={marked ? `${label}, the alarm you jumped here from` : label}
      data-alarm-id={bar.alarm.alarmId}
      data-marked={marked || undefined}
      data-state={bar.alarm.state}
      data-brief={brief || undefined}
      data-flapped={flapped || undefined}
      data-ongoing={rect.ongoing || undefined}
      data-clipped-left={rect.clippedLeft || undefined}
      data-clipped-right={rect.clippedRight || undefined}
      className="cursor-pointer outline-none [&:focus-visible>rect:first-child]:stroke-[var(--accent)] [&:focus-visible>rect:first-child]:stroke-2"
      onClick={open}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          open()
        }
      }}
      onMouseEnter={(e) => {
        onHover(rect, e)
      }}
      onMouseMove={(e) => {
        onHover(rect, e)
      }}
      onMouseLeave={() => {
        onHover(null)
      }}
      onFocus={() => {
        onHover(rect)
      }}
      onBlur={() => {
        onHover(null)
      }}
    >
      <rect
        x={rect.x}
        y={y}
        width={body}
        height={barHeight}
        rx={2}
        style={{ fill, stroke: soaking || hollow ? colour : 'none', strokeDasharray: soaking ? '3 2' : undefined, strokeWidth: hollow ? 1.5 : 1 }}
        opacity={soaking ? 0.4 : 1}
      />
      {flapped && <rect x={rect.x} y={y} width={body} height={barHeight} rx={2} fill="none" style={{ stroke: colour }} strokeWidth={1} />}
      {marked && <rect x={rect.x - 2.5} y={y - 2.5} width={body + (rect.ongoing ? ARROW_PX : 0) + 5} height={barHeight + 5} rx={3.5} fill="none" data-marked-outline style={{ stroke: 'var(--text-primary)' }} strokeWidth={2} />}
      {rect.ongoing && (
        <polygon
          points={`${String(rect.x + body)},${String(y)} ${String(rect.x + body + ARROW_PX)},${String(y + barHeight / 2)} ${String(rect.x + body)},${String(y + barHeight)}`}
          style={{ fill: colour }}
        />
      )}
      {rect.clippedLeft && <rect x={rect.x} y={y} width={2} height={barHeight} style={{ fill: 'var(--bg-surface)' }} opacity={0.7} />}
      {showPid && (
        <text x={rect.x + 4} y={y + barHeight / 2} dominantBaseline="central" fontSize={fontPx} data-pid-text className="num pointer-events-none select-none" style={{ fill: hollow ? 'var(--text-primary)' : 'var(--bg-surface)' }}>
          {pid}
        </text>
      )}
    </g>
  )
}

interface ClusterShapeProps {
  rect: BarRect
  y: number
  barHeight: number
  fontPx: number
  colour: string
  label: string
  zoomable: boolean
  marked?: boolean
  onZoomTo: (bars: readonly Bar[]) => void
  onHover: (rect: BarRect | null, event?: ReactMouseEvent) => void
}

/** Several sub-pixel alarms as one mark with the count beside it (when there is room); a click zooms to their span. */
function ClusterShape({ rect, y, barHeight, fontPx, colour, label, zoomable, marked = false, onZoomTo, onHover }: ClusterShapeProps) {
  const bars = rect.cluster ?? []
  const zoom = () => {
    onZoomTo(bars)
  }
  return (
    <g
      {...(zoomable && { role: 'button', tabIndex: 0 })}
      {...(!zoomable && { role: 'img' })}
      aria-label={marked ? `${label}, holds the alarm you jumped here from` : label}
      data-cluster={bars.length}
      data-marked={marked || undefined}
      className={cn('outline-none [&:focus-visible>rect:first-child]:stroke-[var(--accent)] [&:focus-visible>rect:first-child]:stroke-2', zoomable && 'cursor-zoom-in')}
      onClick={zoomable ? zoom : undefined}
      onKeyDown={
        zoomable
          ? (e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                zoom()
              }
            }
          : undefined
      }
      onMouseEnter={(e) => {
        onHover(rect, e)
      }}
      onMouseMove={(e) => {
        onHover(rect, e)
      }}
      onMouseLeave={() => {
        onHover(null)
      }}
      onFocus={() => {
        onHover(rect)
      }}
      onBlur={() => {
        onHover(null)
      }}
    >
      <rect x={rect.x} y={y} width={rect.w} height={barHeight} rx={2} style={{ fill: colour, stroke: 'var(--text-primary)' }} strokeWidth={1.5} />
      {marked && <rect x={rect.x - 2.5} y={y - 2.5} width={rect.w + 5} height={barHeight + 5} rx={3.5} fill="none" data-marked-outline style={{ stroke: 'var(--text-primary)' }} strokeWidth={2} />}
      {rect.badge && (
        <text x={rect.x + rect.w + 3} y={y + barHeight / 2} dominantBaseline="central" fontSize={fontPx} fontWeight={600} data-cluster-badge className="num pointer-events-none select-none" style={{ fill: 'var(--text-primary)' }}>
          {rect.badge}
        </text>
      )}
    </g>
  )
}

interface LaneBarsProps {
  placed: Placed
  colourBy: ColourBy
  hatchIds: Map<string, string>
  zone: TimeZoneMode
  now: number
  zoomable: boolean
  /** The alarm to outline (see `AlarmTimelineProps.marker`). */
  markedId?: string | undefined
  onOpen: ((alarmId: string) => void) | undefined
  onZoomTo: (bars: readonly Bar[]) => void
  onHover: (rect: BarRect | null, event?: ReactMouseEvent) => void
}

/** The bars of one lane; memoised so that hovering a bar does not redraw hundreds of lanes. */
const LaneBars = memo(function LaneBars({ placed, colourBy, hatchIds, zone, now, zoomable, markedId, onOpen, onZoomTo, onHover }: LaneBarsProps) {
  const barHeight = placed.row - 4 * (placed.row / ROW_PX)
  const fontPx = Math.round(9 * (placed.row / ROW_PX) * 10) / 10
  const base = placed.top + placed.headingHeight + placed.pad + (placed.row - barHeight) / 2
  return (
    <g data-lane={placed.lane.key}>
      {placed.layout.rects.map((rect) => {
        const colour = barColour(rect.bar.alarm, colourBy)
        const y = base + rect.row * placed.row
        if (rect.cluster) {
          return (
            <ClusterShape
              key={`cluster-${rect.bar.alarm.alarmId}`}
              rect={rect}
              y={y}
              barHeight={barHeight}
              fontPx={fontPx}
              colour={colour}
              label={`${describeCluster(rect.cluster, zone, now)}${zoomable ? ', click to zoom to them' : ''}`}
              zoomable={zoomable}
              marked={markedId !== undefined && rect.cluster.some((b) => b.alarm.alarmId === markedId)}
              onZoomTo={onZoomTo}
              onHover={onHover}
            />
          )
        }
        return (
          <BarShape
            key={rect.bar.alarm.alarmId}
            rect={rect}
            y={y}
            barHeight={barHeight}
            fontPx={fontPx}
            colour={colour}
            hatchId={hatchIds.get(colour)}
            label={describeBar(rect.bar, zone, now)}
            marked={markedId !== undefined && rect.bar.alarm.alarmId === markedId}
            onOpen={onOpen}
            onHover={onHover}
          />
        )
      })}
    </g>
  )
})

/** A vertical line at the shared cursor; it has its own state so that moving the pointer redraws nothing else. */
function CursorLine({ syncKey, win, zone }: { syncKey: string; win: { from: number; to: number }; zone: TimeZoneMode }) {
  const [time, setTime] = useState<number | null>(null)
  useEffect(() => subscribeCursor(syncKey, (t) => { setTime(t) }), [syncKey])
  if (time === null || time < win.from || time > win.to) return null
  const left = ((time - win.from) / (win.to - win.from)) * 100
  return (
    <div aria-hidden="true" data-testid="timeline-cursor" className="pointer-events-none absolute inset-y-0 z-10 w-px bg-fg-2" style={{ left: `${String(left)}%` }}>
      <span className="num absolute top-0 left-1 rounded-chip bg-raised px-1 whitespace-nowrap text-data text-fg-2">
        {formatDateTime(new Date(time * 1000), zone)}
      </span>
    </div>
  )
}

/** The label of a row: the type or alarm name with the number of alarms in it ("CC Error · 3"), and its source. */
function LaneLabel({ placed: p, colourBy, marked = false }: { placed: Placed; colourBy: ColourBy; marked?: boolean }) {
  const lane = p.lane
  const first = lane.bars[0]
  const n = lane.bars.length
  const typeId = first?.alarm.typeId ?? lane.typeId
  const name = first?.alarm.name ?? lane.name
  const showCount = lane.grouped ? n > 0 : n > 1
  // A group or type row is described by its count, so only an empty one has a second line ("none in range").
  const detail = lane.grouped && n > 0 ? '' : lane.detail
  const severity = SEVERITY_META[asSeverity(lane.severity)]
  return (
    <div className={cn('flex items-center gap-1.5 px-1', marked && 'border-l-[3px] border-accent bg-raised')} data-marked={marked || undefined} style={{ height: p.height - p.headingHeight }} title={`${lane.label}${showCount ? ` · ${String(n)}` : ''}${detail === '' ? '' : ` · ${detail}`}`}>
      {marked && (
        <>
          <Crosshair className="size-3.5 shrink-0 text-accent" aria-hidden="true" />
          <span className="sr-only">Holds the alarm you jumped here from. </span>
        </>
      )}
      {colourBy === 'alarm' && <AlarmSwatch colour={alarmColour(typeId, name)} shape={alarmShape(typeId, name)} size={12} />}
      {n > 0 && (
        <span className={cn('inline-flex shrink-0', severity.tone)}>
          <SeverityIcon name={severity.icon} className="tone-fg size-3.5" />
        </span>
      )}
      <span className="flex min-w-0 flex-col">
        <span data-lane-name className="flex min-w-0 text-[0.75rem] leading-[0.875rem] font-medium whitespace-pre">
          <span className="truncate">{lane.label}</span>
          {showCount && <span data-lane-count className="num shrink-0 font-normal text-fg-2">{` · ${String(n)}`}</span>}
        </span>
        {detail !== '' && (
          <span data-lane-detail className="truncate text-[0.6875rem] leading-[0.8125rem] text-fg-2">
            {detail}
          </span>
        )}
      </span>
    </div>
  )
}

/** The tooltip of one alarm: type, PIDs, where, and the whole story of its time (raised, cleared, how long, brief or flapping). */
function AlarmTip({ bar, zone, now }: { bar: Bar; zone: TimeZoneMode; now: number }) {
  const a = bar.alarm
  const flapped = isFlapped(a)
  const pids = a.pids ?? []
  return (
    <>
      <span className="font-medium">{a.name}</span>
      {pids.length > 0 && <span data-tip-pids>{`${pids.length === 1 ? 'PID' : 'PIDs'} ${pids.join(', ')}`}</span>}
      <span className="text-fg-2">{sourceOf(a)}</span>
      <span>
        {SEVERITY_META[asSeverity(a.severity)].label}, {a.state}
      </span>
      <span className="num text-fg-2">Raised {formatDateTime(new Date(bar.start * 1000), zone)}</span>
      <span className="num text-fg-2">Cleared {bar.end === null ? 'not yet (still active)' : formatDateTime(new Date(bar.end * 1000), zone)}</span>
      <span className="num">
        Duration {lastedText(bar, now)}
        {bar.end === null && ' so far'}
        {flapped && bar.end !== null && ' from first raise to last clear'}
      </span>
      {isBrief(a) && <span data-tip-brief>Brief: cleared before it was confirmed</span>}
      {flapped && <span data-tip-flap>{a.flapCount > 0 ? `Flapped ${String(a.flapCount)}x` : 'Flapping'}</span>}
    </>
  )
}

export interface AlarmTimelineProps {
  title: string
  /** The lanes to draw, already chosen and ordered. */
  lanes: readonly Lane[]
  window: { from: number; to: number }
  /** Unix seconds "now" (open alarms are counted up to it). */
  now: number
  zone: TimeZoneMode
  /** Graphs with the same key share their cursor (the uPlot charts of the page and this one). */
  syncKey?: string
  /** Called with the window the user dragged over; omit to turn drag-zoom off. */
  onZoom?: (from: number, to: number) => void
  onOpenAlarm?: (alarmId: string) => void
  colourBy?: ColourBy
  /** Put a heading over each run of lanes of one group (the caller orders the lanes by group). */
  headings?: GroupBy
  /** Height of the lane area in px before it scrolls. */
  maxHeight?: number
  /** Shown instead of the lanes when there are none. */
  empty?: string
  /** True while a refetch keeps the frame on screen. */
  stale?: boolean
  /**
   * "Jump to this alarm's time": a dashed line labelled "alarm" at the instant, and the bar of that alarm (its lane too)
   * outlined. Both are text or shape as well as colour, and ignore the pointer.
   */
  marker?: AlarmMarker
  className?: string
}

/**
 * Swim lanes of alarm intervals on the time axis of the metric charts: one lane per alarm identity (or per
 * alarm type or group), one bar per alarm from raise to clear, coloured by severity (or by alarm type),
 * ongoing alarms ending in an arrow, flapping ones hatched, brief ones hollow, soaking ones pale. The pointer
 * position is shared with the charts through the cursor key, a drag zooms, a click opens the alarm. Marks
 * closer than CLUSTER_PX are grouped into one counted mark (the only aggregation, and it is labelled under the
 * graph); a click on it zooms to its span. Only the lanes in view are drawn, so hundreds of lanes stay cheap.
 */
export function AlarmTimeline({
  title,
  lanes,
  window: win,
  now,
  zone,
  syncKey,
  onZoom,
  onOpenAlarm,
  colourBy = 'severity',
  headings,
  maxHeight: maxHeightProp = 360,
  empty = 'No alarms in this selection.',
  stale = false,
  marker,
  className,
}: AlarmTimelineProps) {
  // In the focus view the lanes are half as tall again and use the height of the window instead of scrolling inside a short box.
  const focusView = useChartFocus()
  const maxHeight = focusView?.focused ? Math.max(maxHeightProp, focusView.height) : maxHeightProp
  const ownKey = useId()
  const cursorKey = syncKey ?? ownKey
  const hatchBase = useId().replaceAll(':', '')
  const areaRef = useRef<HTMLDivElement>(null)
  const dragRef = useRef<{ x0: number; moved: number } | null>(null)
  const selectRef = useRef<HTMLDivElement>(null)
  const scale = useTypeScale() * (focusView?.focused ? FOCUS_ROW_SCALE : 1)
  const [width, setWidth] = useState(DEFAULT_WIDTH)
  const [scrollTop, setScrollTop] = useState(0)
  const [hover, setHover] = useState<{ rect: BarRect; x: number; y: number } | null>(null)

  useEffect(() => {
    const el = areaRef.current
    if (!el) return
    const measure = () => {
      if (el.clientWidth > 0) setWidth(el.clientWidth)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => {
      observer.disconnect()
    }
  }, [])

  const { placed, height } = useMemo(() => placeLanes(lanes, win, width, headings, scale, now), [lanes, win, width, headings, scale, now])
  const [first, last] = visibleSlice(placed, scrollTop, maxHeight)
  const shown = placed.slice(first, last)
  const ticks = useMemo(() => axisTicks(win.from, win.to, zone, tickTarget(width)), [win.from, win.to, zone, width])
  const hatchIds = useMemo(() => new Map(HATCH_TOKENS.map((token, i) => [token, `${hatchBase}-h${String(i)}`])), [hatchBase])
  const span = win.to - win.from

  const timeAt = (clientX: number): number | null => {
    const el = areaRef.current
    if (!el) return null
    const rect = el.getBoundingClientRect()
    const w = rect.width > 0 ? rect.width : width
    return win.from + (Math.min(Math.max(clientX - rect.left, 0), w) / w) * span
  }

  const onHover = useCallback((rect: BarRect | null, event?: ReactMouseEvent) => {
    if (!rect) {
      setHover(null)
      return
    }
    const box = areaRef.current?.getBoundingClientRect()
    setHover({ rect, x: event ? event.clientX - (box?.left ?? 0) : rect.x, y: event ? event.clientY - (box?.top ?? 0) : 0 })
  }, [])

  const totals = useMemo(() => {
    const counts = countAlarms(lanes.flatMap((l) => l.bars.map((b) => b.alarm)))
    const open = lanes.filter((l) => l.open).length
    return `${describeCounts(counts)} in ${String(lanes.length)} ${lanes.length === 1 ? 'row' : 'rows'}${open > 0 ? `, ${String(open)} active` : ''}`
  }, [lanes])

  const zoomTo = useCallback(
    (bars: readonly Bar[]) => {
      const [from, to] = clusterZoom(bars, now)
      onZoom?.(from, to)
    },
    [onZoom, now],
  )
  const hoveredCluster = hover?.rect.cluster
  const markedId = marker?.alarmId
  const isMarkedLane = (lane: Lane) => markedId !== undefined && lane.bars.some((b) => b.alarm.alarmId === markedId)

  return (
    <section aria-label={title} className={cn('flex min-w-0 flex-col gap-1.5', className)} data-testid="alarm-timeline">
      <div className="flex items-baseline gap-3">
        <span className="text-data text-fg-2">{totals}</span>
      </div>

      <div className={cn('relative flex flex-col transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')} aria-busy={stale}>
        <div className="flex" style={{ height: AXIS_H }}>
          <div className="shrink-0" style={{ width: LABEL_WIDTH }} />
          <div className="relative min-w-0 flex-1">
            <svg className="overflow-visible" height={AXIS_H} width="100%" aria-hidden="true">
              {ticks.map((t) => (
                <text key={t.time} x={`${String(((t.time - win.from) / span) * 100)}%`} y={14} textAnchor="middle" className="num fill-fg-2 text-data" style={{ fontSize: 11 }}>
                  {t.label}
                </text>
              ))}
            </svg>
            <MarkerLine marker={marker} window={win} zone={zone} part="label" />
          </div>
        </div>

        {lanes.length === 0 ? (
          <p role="status" className="px-2 py-6 text-center text-fg-2">
            {empty}
          </p>
        ) : (
          <div
            className="relative overflow-y-auto overscroll-contain"
            style={{ maxHeight }}
            onScroll={(e) => {
              setScrollTop(e.currentTarget.scrollTop)
            }}
            data-testid="timeline-scroll"
          >
            <div className="relative flex" style={{ height }}>
              <div className="relative shrink-0" style={{ width: LABEL_WIDTH }}>
                {shown.map((p) => (
                  <div key={p.lane.key} className="absolute inset-x-0" style={{ top: p.top, height: p.height }} data-lane-label={p.lane.key}>
                    {p.heading && (
                      <div className="section-label truncate px-1" style={{ height: p.headingHeight, lineHeight: `${String(p.headingHeight)}px` }}>
                        {p.heading.label}
                      </div>
                    )}
                    <LaneLabel placed={p} colourBy={colourBy} marked={isMarkedLane(p.lane)} />
                  </div>
                ))}
              </div>

              <div
                ref={areaRef}
                role="presentation"
                className="relative min-w-0 flex-1 cursor-crosshair"
                onMouseMove={(e) => {
                  const t = timeAt(e.clientX)
                  publishCursor(cursorKey, t, 'timeline')
                  const drag = dragRef.current
                  const sel = selectRef.current
                  if (drag && sel && areaRef.current) {
                    const box = areaRef.current.getBoundingClientRect()
                    const x1 = e.clientX - box.left
                    drag.moved = Math.abs(x1 - drag.x0)
                    sel.hidden = drag.moved < 3
                    sel.style.left = `${String(Math.min(drag.x0, x1))}px`
                    sel.style.width = `${String(Math.abs(x1 - drag.x0))}px`
                  }
                }}
                onMouseLeave={() => {
                  publishCursor(cursorKey, null, 'timeline')
                }}
                onMouseDown={(e) => {
                  if (!onZoom || e.button !== 0) return
                  const box = areaRef.current?.getBoundingClientRect()
                  dragRef.current = { x0: e.clientX - (box?.left ?? 0), moved: 0 }
                }}
                onMouseUp={(e) => {
                  const drag = dragRef.current
                  dragRef.current = null
                  if (selectRef.current) selectRef.current.hidden = true
                  if (!drag || drag.moved < 8 || !onZoom) return
                  const a = timeAt(e.clientX)
                  const box = areaRef.current?.getBoundingClientRect()
                  const b = timeAt((box?.left ?? 0) + drag.x0)
                  if (a !== null && b !== null) onZoom(Math.min(a, b), Math.max(a, b))
                }}
              >
                <svg width="100%" height={height} className="block" role="img" aria-label={`${title}: ${totals}, details in the table below`}>
                  <defs>
                    {HATCH_TOKENS.map((token) => (
                      <pattern key={token} id={hatchIds.get(token)} width={6} height={6} patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
                        <rect width={6} height={6} style={{ fill: token }} />
                        <rect width={2.5} height={6} style={{ fill: 'var(--bg-surface)' }} />
                      </pattern>
                    ))}
                  </defs>
                  {ticks.map((t) => (
                    <line key={t.time} x1={`${String(((t.time - win.from) / span) * 100)}%`} x2={`${String(((t.time - win.from) / span) * 100)}%`} y1={0} y2={height} style={{ stroke: 'var(--border)' }} strokeWidth={1} />
                  ))}
                  {shown.map((p) => (
                    <line key={`sep-${p.lane.key}`} x1={0} x2="100%" y1={p.top + p.height - 0.5} y2={p.top + p.height - 0.5} style={{ stroke: 'var(--border)' }} strokeWidth={1} />
                  ))}
                  {shown.map((p) =>
                    isMarkedLane(p.lane) ? <rect key={`band-${p.lane.key}`} data-marked-band x={0} width="100%" y={p.top + p.headingHeight} height={p.height - p.headingHeight} style={{ fill: 'var(--accent)' }} opacity={0.12} /> : null,
                  )}
                  {shown.map((p) => (
                    <LaneBars key={p.lane.key} placed={p} colourBy={colourBy} hatchIds={hatchIds} zone={zone} now={now} zoomable={onZoom !== undefined} markedId={markedId} onOpen={onOpenAlarm} onZoomTo={zoomTo} onHover={onHover} />
                  ))}
                </svg>
                <div ref={selectRef} hidden aria-hidden="true" className="pointer-events-none absolute inset-y-0 z-10 bg-accent/20" />
                <MarkerLine marker={marker} window={win} zone={zone} part="line" />
                <CursorLine syncKey={cursorKey} win={win} zone={zone} />
              </div>
            </div>
          </div>
        )}

        {hover && (
          <div
            role="tooltip"
            data-testid="timeline-tooltip"
            className="pointer-events-none absolute z-20 flex max-w-80 flex-col gap-0.5 rounded-chip border border-line bg-raised px-2 py-1 text-data shadow-raised"
            style={{ left: `calc(${LABEL_WIDTH} + ${String(Math.min(hover.x, Math.max(0, width - 220)))}px)`, top: AXIS_H + Math.min(hover.y, 300) + 12 }}
          >
            {hoveredCluster ? (
              <>
                <span className="font-medium">{describeCluster(hoveredCluster, zone, now)}</span>
                <span className="text-fg-2">{onZoom ? 'Click to zoom to them' : 'Marks within 3 px are grouped'}</span>
              </>
            ) : (
              <AlarmTip bar={hover.rect.bar} zone={zone} now={now} />
            )}
          </div>
        )}
      </div>

      {lanes.length > 0 && (
        <p data-testid="timeline-caption" className="text-data text-fg-2">
          {`Marks within ${String(CLUSTER_PX)} px are grouped${onZoom ? '; drag to zoom' : ''}`}
          {markerInside(marker, win) && `; the dashed line marked "alarm" is when the alarm you jumped here from was raised`}
        </p>
      )}

      {lanes.length > 0 && (
        <div className="sr-only">
          <table>
            <caption>{`${title}: alarms of the chosen range`}</caption>
            <thead>
              <tr>
                <th scope="col">Alarm</th>
                <th scope="col">Source</th>
                <th scope="col">Severity</th>
                <th scope="col">Alarms</th>
                <th scope="col">Active seconds</th>
                <th scope="col">Now</th>
              </tr>
            </thead>
            <tbody>
              {lanes.map((l) => (
                <tr key={l.key}>
                  <th scope="row">{l.label}</th>
                  <td>{l.detail}</td>
                  <td>{SEVERITY_META[asSeverity(l.severity)].label}</td>
                  <td>{describeCounts(countAlarms(l.bars.map((b) => b.alarm)))}</td>
                  <td>{l.bars.reduce((sum, b) => sum + clippedSeconds(b, win, now), 0)}</td>
                  <td>{l.open ? 'active' : 'cleared'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
