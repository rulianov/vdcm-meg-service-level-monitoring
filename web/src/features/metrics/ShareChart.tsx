import { AlertTriangle, CircleCheck } from 'lucide-react'
import { useMemo, useState } from 'react'
import { Skeleton } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { seriesVar } from './chartTheme'
import { ChartContext } from './ChartContext'
import { ExpandButton, useChartFocus } from './chartFocus/context'
import { deriveContext, isEmptyContext, type ChartContextInfo } from './context'
import { buildShares, donutArcs, formatPercent, type Slice } from './share'
import { hasNoData, type ChartSeries } from './series'
import { formatCount, formatEvents } from './units'

export interface ShareChartProps {
  /** "Lost / TS". */
  title: string
  /** What is counted: "packets", "CC errors". */
  unit: string
  /** Events series (one per connection, TS, PID...): the share of each is its total over the series' range. */
  series: readonly ChartSeries[]
  status: 'loading' | 'ready' | 'error'
  context?: ChartContextInfo
  stale?: boolean
  problem?: string
  /** Slices before the rest is folded into "Other (n)". Default 8. */
  maxSlices?: number
  /** Click on a ranked entry (a slice other than "Other"): the shell filters the section to that line. */
  onFocusSeries?: (id: string) => void
  /** Line (by id) the shell has filtered to; its entry reads as pressed. */
  focusedId?: string | null
}

const OUTER = 50
const INNER = 31

/** The colour of a slice: the line's own colour, else its slot. "Other" is neutral. */
const sliceColour = (slice: Slice, index: number, series: readonly ChartSeries[]) =>
  slice.folded ? 'var(--text-muted)' : (series.find((s) => s.id === slice.id)?.colour ?? seriesVar(index))

/**
 * The "Lost / TS" pie of the Grafana dashboards as a donut with a ranked list: each line's share of the events of
 * the whole range. The list carries every number (count, percent, rank), so the ring is never the only way to read it.
 */
export function ShareChart({ title, unit, series, status, context, stale = false, problem, maxSlices = 8, onFocusSeries, focusedId }: ShareChartProps) {
  const shares = useMemo(() => buildShares(series, maxSlices), [series, maxSlices])
  const arcs = useMemo(() => donutArcs(shares.slices.map((s) => s.fraction), OUTER, INNER), [shares])
  const [hover, setHover] = useState<string | null>(null)
  // In the focus view the ring grows with the window; in the page it is 150 px.
  const focus = useChartFocus()
  const size = focus?.focused ? Math.min(Math.max(Math.round(focus.height * 0.8), 260), 520) : 150
  const info = context ?? deriveContext(series)
  const noData = hasNoData(series)
  const quiet = status === 'ready' && !noData && shares.total === 0
  const ready = status === 'ready' && !noData && !quiet

  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-1.5 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="font-medium">{title}</h4>
        <span className="num text-fg-2">{unit} over the range</span>
        <ExpandButton push />
      </header>
      {!isEmptyContext(info) && <ChartContext info={info} />}
      <div className={cn('transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')} aria-busy={stale || status === 'loading'}>
        {status === 'loading' ? (
          <div role="status" className="flex items-center" style={{ height: size }}>
            <span className="sr-only">Loading {title}…</span>
            <Skeleton className="h-full w-full" />
          </div>
        ) : quiet ? (
          <div role="status" className="flex flex-col items-center justify-center gap-1 py-6 text-center">
            <CircleCheck className="size-6 text-fg-2" aria-hidden="true" strokeWidth={1.5} />
            <p className="font-medium">No {unit} in this range</p>
            <p className="max-w-prose text-data text-fg-2">The store has samples for this metric, and its counter did not increase.</p>
          </div>
        ) : !ready ? (
          <div role="status" className="flex flex-col items-center justify-center gap-1 py-6 text-center">
            <AlertTriangle className="size-6 text-fg-2" aria-hidden="true" strokeWidth={1.5} />
            <p className="font-medium">History unavailable</p>
            <p className="max-w-prose text-data text-fg-2">
              {problem ?? (status === 'error' ? 'The metrics store did not answer. Live states and alarms are not affected.' : 'The store holds no samples for this metric in the chosen range.')}
            </p>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
            <svg role="img" aria-label={`${title}: ${formatEvents(unit, shares.total)} in the range, shared by ${String(shares.active)} of ${String(shares.lines)} lines`} viewBox="-50 -50 100 100" width={size} height={size} className="shrink-0">
              {arcs.map((d, i) => {
                const slice = shares.slices[i]
                if (!slice) return null
                const dimmed = hover !== null && hover !== slice.id
                return <path key={slice.id} d={d} data-slice={slice.id} style={{ fill: sliceColour(slice, i, series), stroke: 'var(--bg-surface)', strokeWidth: 1, opacity: dimmed ? 0.35 : 1 }} />
              })}
              <text textAnchor="middle" y={-1} className="num" style={{ fill: 'var(--text-primary)', fontSize: 13, fontWeight: 600 }}>
                {formatCount(shares.total)}
              </text>
              <text textAnchor="middle" y={11} style={{ fill: 'var(--text-secondary)', fontSize: 7 }}>
                {unit}
              </text>
            </svg>
            <ol aria-label={`${title}, ranked`} className="flex min-w-0 flex-1 basis-60 flex-col gap-0.5">
              {shares.slices.map((slice, i) => {
                const pressed = focusedId === slice.id
                const body = (
                  <>
                    <span className="num w-4 shrink-0 text-right text-fg-2">{slice.rank}</span>
                    <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: sliceColour(slice, i, series) }} />
                    <span className="min-w-0 flex-1 truncate" title={slice.label}>
                      {slice.label}
                    </span>
                    <span className="num shrink-0 font-medium">{formatCount(slice.value)}</span>
                    <span className="num w-12 shrink-0 text-right text-fg-2">{formatPercent(slice.fraction)}</span>
                  </>
                )
                const className = cn('flex w-full items-center gap-2 rounded-chip px-1 py-0.5 text-left text-data', onFocusSeries && !slice.folded && 'hover:bg-raised', pressed && 'bg-raised outline-2 outline-accent')
                return (
                  <li
                    key={slice.id}
                    onMouseEnter={() => {
                      setHover(slice.id)
                    }}
                    onMouseLeave={() => {
                      setHover(null)
                    }}
                  >
                    {onFocusSeries && !slice.folded ? (
                      <button
                        type="button"
                        className={className}
                        aria-pressed={pressed}
                        aria-label={`${String(slice.rank)}. ${slice.label}: ${formatEvents(unit, slice.value)}, ${formatPercent(slice.fraction)}. Show this line only`}
                        onFocus={() => {
                          setHover(slice.id)
                        }}
                        onBlur={() => {
                          setHover(null)
                        }}
                        onClick={() => {
                          onFocusSeries(slice.id)
                        }}
                      >
                        {body}
                      </button>
                    ) : (
                      <div className={className} aria-label={`${String(slice.rank)}. ${slice.label}: ${formatEvents(unit, slice.value)}, ${formatPercent(slice.fraction)}`} role="group">
                        {body}
                      </div>
                    )}
                  </li>
                )
              })}
            </ol>
          </div>
        )}
      </div>
    </section>
  )
}
