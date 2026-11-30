import { useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { alarmTimelineQuery } from '@/api/alarmTimeline'
import { metricsRangeQuery, type Hop, type MetricsRange, type MetricsResult } from '@/api/metrics'
import { servicePathQuery } from '@/api/path'
import { Button } from '@/components/ui/Button'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { ChevronRight } from 'lucide-react'
import { useStoredState } from '@/features/alarmTimeline/storage'
import { cn } from '@/lib/cn'
import type { TimeZoneMode } from '@/lib/format'
import { useChartFocus } from './chartFocus/context'
import { FocusableChart } from './chartFocus/FocusableChart'
import { overviewFocusId, type FocusSubject } from './chartFocus/ids'
import { ChartFrame } from './explorer/parts'
import { overviewId } from './explorer/summary'
import { scrollToElement, type FocusRequest } from './focus'
import { MetricChart, type IncidentClickHandler } from './MetricChart'
import type { AlarmMarker } from './marker'
import {
  buildLines,
  describeChain,
  needsSplit,
  offeredKeys,
  plannedFamilies,
  overviewKeys,
  selectLines,
  splitRows,
  standbyHasOpenAlarm,
  styleLines,
  type OverviewFamily,
  type OverviewLine,
  type SignalChain,
} from './overview'

/** What the Metrics tab shares with the overview: the range, the cursor group and the zoom handler. */
export interface OverviewView {
  range: MetricsRange
  syncKey: string
  zone: TimeZoneMode
  onZoom: (from: number, to: number) => void
  marker?: AlarmMarker | undefined
  onIncidentClick?: IncidentClickHandler | undefined
  /** Whose charts these are: their focus view can be opened on a page of its own. */
  subject?: FocusSubject | undefined
}

export interface OverviewChartModel {
  family: OverviewFamily
  /** Every line of the chart, styled, in path order; standby legs included. */
  lines: OverviewLine[]
}

export interface OverviewModel {
  chain: SignalChain
  /** Nothing to overlay is asked for or expected: the page is the per-block sections alone. */
  planned: boolean
  /** The overview can be judged: the path has answered (or failed) and the query is settled. */
  settled: boolean
  /** At least one chart has two lines or more. */
  shown: boolean
  charts: OverviewChartModel[]
  result: { isPending: boolean; isError: boolean; isPlaceholderData: boolean; data: MetricsResult | undefined; error: Error | null; refetch: () => Promise<unknown> }
  /** Distinct blocks on a standby leg that have a line in a shown chart. */
  standbyBlocks: number
  /**
   * Styled lines of every family some block offers data for, by family id, including families too thin for a chart
   * (one block): what the signal-chain strip reads its numbers from.
   */
  lineSets: ReadonlyMap<string, readonly OverviewLine[]>
}

/**
 * Everything the overview needs, from the catalogue of the service, its path (the query `PathPanel` uses, so it is
 * not asked twice) and one service-wide metrics query. One request carries all blocks and families.
 */
export function useOverviewModel(serviceId: string, hops: readonly Hop[], range: MetricsRange): OverviewModel {
  const path = useQuery(servicePathQuery(serviceId))
  const chain = useMemo(() => describeChain(hops, path.data), [hops, path.data])
  const families = useMemo(() => plannedFamilies(hops), [hops])
  // The request also asks for the families that only one block has: no chart is drawn for them, but the strip shows them.
  const known = useMemo(() => plannedFamilies(hops, 1), [hops])
  const keys = useMemo(() => {
    const offered = new Set(offeredKeys(hops))
    return overviewKeys(known).filter((k) => offered.has(k))
  }, [known, hops])
  // A single block has nothing to be compared with, and two blocks in one hop are still the same place.
  const planned = families.length > 0 && chain.blocks.size >= 2
  const query = useQuery({ ...metricsRangeQuery({ serviceId }, keys, range), enabled: planned && !path.isPending && keys.length > 0 })

  const data = query.data
  const lineSets = useMemo(() => {
    const sets = new Map<string, OverviewLine[]>()
    if (!data || !planned) return sets
    for (const family of known) sets.set(family.id, styleLines(buildLines(family, data.series, chain), chain.hops.length))
    return sets
  }, [data, known, chain, planned])
  const charts = useMemo(
    () => families.map((family) => ({ family, lines: lineSets.get(family.id) ?? [] })).filter((c) => c.lines.length >= (c.family.minLines ?? 2)),
    [families, lineSets],
  )

  const standbyBlocks = useMemo(() => new Set(charts.flatMap((c) => c.lines.filter((l) => !l.carrying).map((l) => l.entityId))).size, [charts])
  const settled = !planned || (!path.isPending && (query.isSuccess || query.isError))
  return {
    chain,
    planned,
    settled,
    shown: charts.length > 0,
    charts,
    result: { isPending: query.isPending, isError: query.isError, isPlaceholderData: query.isPlaceholderData, data, error: query.error, refetch: query.refetch },
    standbyBlocks,
    lineSets,
  }
}

const chip = 'inline-flex items-center gap-1 rounded-chip border border-line px-2 py-0.5 text-data hover:bg-raised focus-visible:outline-2 disabled:cursor-default disabled:opacity-80'

/**
 * The box of one overview chart. It is drawn in the page and, while the focus view is open, once more in the overlay: the page's copy
 * alone is what the strip scrolls to and what carries `data-overview`.
 */
function OverviewFrame({ rootRef, family, children }: { rootRef: RefObject<HTMLDivElement | null>; family: string; children: ReactNode }) {
  const inFocus = useChartFocus()?.focused === true
  return (
    <div ref={inFocus ? undefined : rootRef} className="flex min-w-0 scroll-mt-3 flex-col gap-1.5" data-overview={inFocus ? undefined : family}>
      {children}
    </div>
  )
}

/** One overview chart with its toolbar: fold chips, small multiples. Lines are chosen here, from the whole styled set. */
export function OverviewChart({
  model,
  result,
  showStandby,
  view,
  stale,
  focus,
  onHide,
}: {
  model: OverviewChartModel
  result: MetricsResult | undefined
  showStandby: boolean
  view: OverviewView
  stale: boolean
  focus: FocusRequest | undefined
  onHide: (() => void) | undefined
}) {
  const { family, lines } = model
  const rootRef = useRef<HTMLDivElement>(null)
  const aimed = focus?.target.kind === 'chart' && focus.target.family === family.id ? focus : undefined
  const emphasis = useMemo(() => (aimed ? { token: aimed.token, ids: lines.filter((l) => l.entityId === aimed.entityId).map((l) => l.id) } : undefined), [aimed, lines])
  const aimedToken = aimed?.token
  // A click on the strip brings this chart into view; the emphasis itself is drawn by the chart.
  useEffect(() => {
    if (aimedToken !== undefined && rootRef.current) scrollToElement(rootRef.current)
  }, [aimedToken])
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  const [split, setSplit] = useState(false)
  const selection = useMemo(() => selectLines(lines, { showStandby, expanded }), [lines, showStandby, expanded])
  const canSplit = family.mode === 'line' && needsSplit(selection.shown)
  const rows = useMemo(() => (split && canSplit ? splitRows(selection.shown) : [selection.shown]), [split, canSplit, selection.shown])
  const mode = family.mode === 'events' ? (selection.shown.length > 1 ? 'lanes' : 'events') : 'line'
  const folded = expanded.size

  if (selection.shown.length === 0) {
    return (
      <section aria-label={family.title} className="flex flex-col gap-1 rounded-card border border-line bg-surface p-3">
        <h4 className="font-medium">{family.title}</h4>
        <p className="text-fg-2">Every line of this chart is on a standby leg. Show standby to see them.</p>
      </section>
    )
  }

  return (
    <ChartFrame title={family.title} onHide={onHide}>
    <FocusableChart id={overviewFocusId(family.id)} title={family.title} subject={view.subject} range={view.range}>
    <OverviewFrame rootRef={rootRef} family={family.id}>
      {(selection.collapsed.length > 0 || folded > 0 || canSplit) && (
        <div className="flex flex-wrap items-center gap-2 text-data">
          {selection.collapsed.length > 0 && <span className="text-fg-2">More than 12 lines: each hop shows its strongest.</span>}
          {selection.collapsed.map(({ hop, hidden }) => (
            <button
              key={hop.key}
              type="button"
              className={chip}
              onClick={() => {
                setExpanded((prev) => new Set(prev).add(hop.key))
              }}
            >
              Expand {hop.label} (+{hidden})
            </button>
          ))}
          {folded > 0 && (
            <button
              type="button"
              className={chip}
              onClick={() => {
                setExpanded(new Set())
              }}
            >
              Fold hops
            </button>
          )}
          {canSplit && (
            <button
              type="button"
              aria-pressed={split}
              className={cn(chip, split && 'bg-raised')}
              title="The biggest line is more than 20 times the smallest: give each size its own row, same time axis"
              onClick={() => {
                setSplit((v) => !v)
              }}
            >
              Split rows
            </button>
          )}
        </div>
      )}
      {rows.map((row, i) => (
        <MetricChart
          key={rows.length === 1 ? 'one' : `row-${String(i)}`}
          title={rows.length === 1 ? family.title : `${family.title}, row ${String(i + 1)} of ${String(rows.length)}`}
          unit={family.unit}
          mode={mode}
          series={row}
          step={result?.step ?? 60}
          window={result?.window ?? { from: 0, to: 0 }}
          status={result ? 'ready' : 'loading'}
          stale={stale}
          annotations={result?.annotations}
          syncKey={view.syncKey}
          zone={view.zone}
          onZoom={view.onZoom}
          {...(view.marker && { marker: view.marker })}
          {...(view.onIncidentClick && { onIncidentClick: view.onIncidentClick })}
          {...(emphasis && { emphasis })}
          {...(i > 0 && { expand: false })}
        />
      ))}
    </OverviewFrame>
    </FocusableChart>
    </ChartFrame>
  )
}

const STORE_PREFIX = 'vdcm.metricsOverview.v1.'
const parseFlag = (raw: unknown): boolean => raw === true

export interface StandbyView {
  /** Standby legs are drawn: chosen with the chip, or forced by an open alarm on one of them. */
  show: boolean
  /** An open alarm on a standby leg forces them on. */
  forced: boolean
  toggle: () => void
}

/**
 * Whether the overview draws the standby legs. A hook of its own because the signal-chain strip needs the answer too
 * (a click on a standby row goes to the chart only when the chart draws the line). The alarm intervals are the
 * query the alarm graphs of the tab make, so this asks nothing new.
 */
export function useStandbyView(serviceId: string, storageUser: string, chain: SignalChain, range: MetricsRange): StandbyView {
  const [stored, setStored] = useStoredState<boolean>(`${STORE_PREFIX}${storageUser}.${serviceId}.standby`, parseFlag, false)
  const timeline = useQuery(alarmTimelineQuery({ kind: 'service', id: serviceId }, range))
  const forced = useMemo(() => standbyHasOpenAlarm(chain, timeline.data?.intervals ?? []), [chain, timeline.data])
  return {
    show: stored || forced,
    forced,
    toggle: () => {
      setStored((v) => !v)
    },
  }
}

/**
 * The top of a service's Metrics tab: the metrics that mean the same in every block, one chart each, with every
 * block's line on it. Colour is the hop of the path, line style is the role (solid carries, dashed is standby).
 * Starts with the carrying path; the standby legs are one chip away, and show themselves when one of them has an
 * open alarm.
 */
export function OverviewSection({
  model,
  view,
  standby,
  focus,
  hidden,
  onHide,
  open = true,
  onOpenChange,
}: {
  model: OverviewModel
  view: OverviewView
  standby: StandbyView
  focus: FocusRequest | undefined
  /** Ids (`overview:<family>`) of the charts the reader hid or switched off; they are not drawn. */
  hidden?: ReadonlySet<string>
  onHide?: (id: string) => void
  /** The block can be folded; the owner remembers it. */
  open?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  const alarmOnStandby = standby.forced
  const showStandby = standby.show
  const { result } = model

  let body
  if (result.isPending && !result.data) body = <SkeletonRows rows={3} label="Loading the overview" />
  else if (result.isError && !result.data) {
    body = (
      <div role="status" className="flex flex-wrap items-center gap-3 rounded-chip border border-state-warning px-2 py-1">
        <span>The overview could not be loaded{result.error ? `: ${result.error.message}` : ''}. The sections of each block below are not affected.</span>
        <Button onClick={() => void result.refetch()}>Retry</Button>
      </div>
    )
  } else {
    const warnings = [...new Set(result.data?.warnings ?? [])]
    body = (
      <>
        {warnings.length > 0 && (
          <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
            Some history may be incomplete: {warnings.slice(0, 3).join('; ')}
          </p>
        )}
        <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
          {model.charts
            .filter((c) => !hidden?.has(overviewId(c.family.id)))
            .map((c) => (
              <OverviewChart
                key={c.family.id}
                model={c}
                result={result.data}
                showStandby={showStandby}
                view={view}
                stale={result.isPlaceholderData}
                focus={focus}
                onHide={onHide ? () => { onHide(overviewId(c.family.id)) } : undefined}
              />
            ))}
        </div>
        {model.charts.length > 0 && model.charts.every((c) => hidden?.has(overviewId(c.family.id))) && (
          <p role="status" className="text-data text-fg-2">
            Every overview chart is hidden. Unhide them from the Hidden list at the end of the page.
          </p>
        )}
      </>
    )
  }

  return (
    <section aria-labelledby={`${view.syncKey}-overview`} className="flex flex-col gap-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-b border-line pb-1">
        <h2 id={`${view.syncKey}-overview`} className="font-semibold">
          {onOpenChange ? (
            <button
              type="button"
              aria-expanded={open}
              aria-controls={`${view.syncKey}-overview-body`}
              onClick={() => {
                onOpenChange(!open)
              }}
              className="inline-flex min-h-7 items-center gap-1.5 rounded-chip pr-2 hover:bg-raised focus-visible:outline-2"
            >
              <ChevronRight aria-hidden="true" className={cn('size-4 shrink-0 text-fg-2 transition-transform motion-reduce:transition-none', open && 'rotate-90')} />
              Service overview
            </button>
          ) : (
            'Service overview'
          )}
        </h2>
        <span className="text-fg-2">All blocks on one chart. Colour is the hop of the path, a dashed line is a standby leg.</span>
        {model.standbyBlocks > 0 && (
          <button
            type="button"
            aria-pressed={showStandby}
            disabled={alarmOnStandby}
            title={alarmOnStandby ? 'A standby leg has an open alarm, so its lines are shown' : 'Draw the lines of the legs that are not carrying the service'}
            className={cn(chip, 'ml-auto', showStandby && 'bg-raised')}
            onClick={standby.toggle}
          >
            Show standby ({model.standbyBlocks})
          </button>
        )}
      </header>
      <div id={`${view.syncKey}-overview-body`} hidden={!open} className="flex flex-col gap-3">
        {alarmOnStandby && (
          <p role="status" className="text-data text-fg-2">
            A standby leg has an open alarm, so its lines are drawn.
          </p>
        )}
        {body}
      </div>
    </section>
  )
}
