import { AlertTriangle, CircleCheck, CircleX } from 'lucide-react'
import { useMemo } from 'react'
import { Skeleton } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { seriesVar } from './chartTheme'
import { ChartContext } from './ChartContext'
import { ExpandButton, useChartFocus } from './chartFocus/context'
import { deriveContext, isEmptyContext, type ChartContextInfo } from './context'
import { hasNoData, seriesStats, type ChartSeries } from './series'
import { formatDuration, toSeconds } from './states'

/**
 * `state`: the newest value is 1 (connected, up) or 0 (down): the bar of "Connection Up (Current state)".
 * `duration`: the newest value is a time (connection up time): a bar as long as the longest, with the time written.
 */
export type StateBarKind = 'state' | 'duration'

export interface StateBarProps {
  title: string
  series: readonly ChartSeries[]
  status: 'loading' | 'ready' | 'error'
  kind?: StateBarKind
  /** Unit of the values of a `duration` bar: ms, s, min, h (the lab's SRT `uptime` is probably ms). Default s. */
  unit?: string
  context?: ChartContextInfo
  stale?: boolean
  problem?: string
  onFocusSeries?: (id: string) => void
  focusedId?: string | null
}

interface Entry {
  line: ChartSeries
  index: number
  value: number | null
}

/**
 * The bars of the SRT dashboards, "Up Time" and "Connection Up (Current state)": one row per connection with the newest
 * value of its series. A down connection is a hatched stub with the word "Down" and an icon; an up one a full bar with
 * "Up": state is written, never colour alone.
 */
export function StateBar({ title, series, status, kind = 'state', unit = 's', context, stale = false, problem, onFocusSeries, focusedId }: StateBarProps) {
  const entries = useMemo<Entry[]>(() => series.map((line, index) => ({ line, index, value: seriesStats(line.points).latest?.v ?? null })), [series])
  const seconds = (v: number) => toSeconds(v, unit)
  const longest = Math.max(1, ...entries.map((e) => (e.value === null ? 0 : seconds(e.value))))
  const info = context ?? deriveContext(series)
  const noData = hasNoData(series)
  const ready = status === 'ready' && !noData
  // In the focus view the bars are taller and the rows roomier.
  const big = useChartFocus()?.focused === true
  const down = entries.filter((e) => kind === 'state' && e.value !== null && e.value < 0.5).length

  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-1.5 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="font-medium">{title}</h4>
        {ready && <span className="num text-fg-2">{kind === 'state' ? (down > 0 ? `${String(down)} of ${String(entries.length)} down` : 'current state') : 'now'}</span>}
        <ExpandButton push />
      </header>
      {!isEmptyContext(info) && <ChartContext info={info} />}
      <div className={cn('transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')} aria-busy={stale || status === 'loading'}>
        {status === 'loading' ? (
          <div role="status" className="flex items-center" style={{ height: 80 }}>
            <span className="sr-only">Loading {title}…</span>
            <Skeleton className="h-full w-full" />
          </div>
        ) : !ready ? (
          <div role="status" className="flex flex-col items-center justify-center gap-1 py-4 text-center">
            <AlertTriangle className="size-6 text-fg-2" aria-hidden="true" strokeWidth={1.5} />
            <p className="font-medium">History unavailable</p>
            <p className="max-w-prose text-data text-fg-2">
              {problem ?? (status === 'error' ? 'The metrics store did not answer. Live states and alarms are not affected.' : 'The store holds no samples for this metric in the chosen range.')}
            </p>
          </div>
        ) : (
          <ul aria-label={`${title}, one bar for each line`} className="flex flex-col gap-1">
            {entries.map(({ line, index, value }) => {
              const isUp = value !== null && value >= 0.5
              const text = value === null ? 'no value' : kind === 'state' ? (isUp ? 'Up' : 'Down') : formatDuration(seconds(value))
              const share = value === null ? 0 : kind === 'state' ? 1 : seconds(value) / longest
              const pressed = focusedId === line.id
              const bad = kind === 'state' && value !== null && !isUp
              const Icon = value === null ? AlertTriangle : bad ? CircleX : CircleCheck
              const body = (
                <>
                  <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: line.colour ?? seriesVar(index) }} />
                  <span className="w-44 max-w-[45%] shrink-0 truncate" title={line.label}>
                    {line.label}
                  </span>
                  <span aria-hidden="true" className={cn('relative min-w-8 flex-1 overflow-hidden rounded-chip bg-raised', big ? 'h-6' : 'h-3.5')}>
                    <span
                      data-bar={bad ? 'down' : 'up'}
                      className={cn('absolute inset-y-0 left-0 rounded-chip', bad && 'state-hatch bg-state-alarm')}
                      style={{ width: bad ? '6%' : `${String(Math.max(share * 100, value === null ? 0 : 2))}%`, background: bad ? undefined : (line.colour ?? seriesVar(index)) }}
                    />
                  </span>
                  <span className={cn('num inline-flex w-24 shrink-0 items-center justify-end gap-1 font-medium', bad && 'text-state-alarm')}>
                    <Icon aria-hidden="true" className="size-3.5 shrink-0" strokeWidth={2} />
                    {text}
                  </span>
                </>
              )
              const className = cn('flex w-full items-center gap-2 rounded-chip px-1 text-left text-data', big ? 'py-1.5' : 'py-0.5', onFocusSeries && 'hover:bg-raised', pressed && 'bg-raised outline-2 outline-accent')
              return (
                <li key={line.id}>
                  {onFocusSeries ? (
                    <button type="button" className={className} aria-pressed={pressed} aria-label={`${line.label}: ${text}. Show this line only`} onClick={() => { onFocusSeries(line.id) }}>
                      {body}
                    </button>
                  ) : (
                    <div role="group" className={className} aria-label={`${line.label}: ${text}`}>
                      {body}
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </section>
  )
}
