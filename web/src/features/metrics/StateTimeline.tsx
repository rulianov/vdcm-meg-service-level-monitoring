import { AlertTriangle } from 'lucide-react'
import { useMemo } from 'react'
import { Skeleton } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'
import { seriesVar } from './chartTheme'
import { ChartContext } from './ChartContext'
import { ExpandButton, useChartFocus } from './chartFocus/context'
import { deriveContext, isEmptyContext, type ChartContextInfo } from './context'
import { hasNoData, type ChartSeries } from './series'
import { buildSegments, flagOf, MAIN_BACKUP, stateShares, type Segment, type StateDef, type StateMap, type Tone } from './states'
import { formatPercent } from './share'

export interface StateTimelineProps {
  title: string
  series: readonly ChartSeries[]
  step: number
  window: { from: number; to: number }
  status: 'loading' | 'ready' | 'error'
  zone: TimeZoneMode
  /** Value to state; default Main/Backup (the Zixi source selection). */
  states?: StateMap
  context?: ChartContextInfo
  /** One line under the title: what the rows say. */
  description?: string
  stale?: boolean
  problem?: string
  onFocusSeries?: (id: string) => void
  focusedId?: string | null
}

/** Fill of a state: a token colour for its tone. Bad and uncertain tones also get a pattern (`state-hatch`, `state-dots`). */
const TONE_FILL: Record<Tone, string> = {
  ok: 'var(--state-ok)',
  warning: 'var(--state-warning)',
  alarm: 'var(--state-alarm)',
  info: 'var(--accent)',
  muted: 'var(--bg-raised)',
}
const TONE_PATTERN: Partial<Record<Tone, string>> = { alarm: 'state-hatch', warning: 'state-dots' }

/** The states the rows show, once each, in the order they first appear, "No data" last. */
function legendOf(rows: readonly (readonly Segment[])[]): StateDef[] {
  const seen = new Map<string, StateDef>()
  for (const segments of rows) for (const s of segments) if (!seen.has(`${s.def.label}|${s.def.tone}`)) seen.set(`${s.def.label}|${s.def.tone}`, s.def)
  const all = [...seen.values()]
  return [...all.filter((d) => d.tone !== 'muted'), ...all.filter((d) => d.tone === 'muted')]
}

/** Segments narrower than this share of the row are drawn without their word (it is in the title and in the table). */
const MIN_LABEL_SHARE = 0.09

/**
 * The state timeline of the Grafana dashboards (Main/BU state, Up/Down over time): a row per line, a bar along the
 * window cut into segments by state. Each segment that has room carries the state's word; a bad state is also hatched,
 * a "No data" stretch is empty, so colour is never the only cue. A table for screen readers lists every segment.
 */
export function StateTimeline({ title, series, step, window, status, zone, states = MAIN_BACKUP, context, description, stale = false, problem, onFocusSeries, focusedId }: StateTimelineProps) {
  const rows = useMemo(
    () =>
      series.map((line, index) => {
        // A status flag has its own states (its 0 and 1 mean different things from one flag to the next).
        const flag = flagOf(line.labels)
        const segments = buildSegments(line.points, step, window, flag?.states ?? states)
        return { line, index, segments, shares: stateShares(segments, window), meaning: flag?.meaning }
      }),
    [series, step, window, states],
  )
  const legend = useMemo(() => legendOf(rows.map((r) => r.segments)), [rows])
  const info = context ?? deriveContext(series)
  const span = Math.max(window.to - window.from, 1)
  const ready = status === 'ready' && !hasNoData(series)
  // In the focus view the rows are twice as tall, so that the segments can be pointed at and read.
  const big = useChartFocus()?.focused === true
  const at = (t: number) => formatDateTime(new Date(t * 1000), zone)
  const segmentText = (s: Segment) => `${s.def.label}, ${at(s.from)} to ${at(s.to)}`

  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-1.5 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="font-medium">{title}</h4>
        {ready && (
          <span className="num ml-auto text-fg-2">
            {at(window.from)} – {at(window.to)}
          </span>
        )}
        <ExpandButton push={!ready} />
      </header>
      {description !== undefined && description !== '' && <p className="text-data text-fg-2">{description}</p>}
      {!isEmptyContext(info) && <ChartContext info={info} />}
      <div className={cn('transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')} aria-busy={stale || status === 'loading'}>
        {status === 'loading' ? (
          <div role="status" className="flex items-center" style={{ height: 60 }}>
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
          <ul aria-label={`${title}, one row for each line`} className="flex flex-col gap-1.5">
            {rows.map(({ line, index, segments, shares, meaning }) => {
              const pressed = focusedId === line.id
              const summary = [...shares.entries()].filter(([, f]) => f > 0).map(([label, f]) => `${label} ${formatPercent(f)}`)
              const head = (
                <>
                  <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: line.colour ?? seriesVar(index) }} />
                  <span className="min-w-0 truncate" title={meaning ? `${line.label}: ${meaning}` : line.label}>
                    {line.label}
                  </span>
                </>
              )
              const headClass = cn('flex min-w-0 items-center gap-2 rounded-chip px-1 text-left text-data', onFocusSeries && 'hover:bg-raised', pressed && 'bg-raised outline-2 outline-accent')
              return (
                <li key={line.id} className="flex min-w-0 flex-col gap-0.5">
                  {onFocusSeries ? (
                    <button type="button" className={headClass} aria-pressed={pressed} aria-label={`${line.label}. Show this line only`} onClick={() => { onFocusSeries(line.id) }}>
                      {head}
                    </button>
                  ) : (
                    <div className={headClass}>{head}</div>
                  )}
                  <div role="img" aria-label={`${line.label}: ${summary.join(', ')}`} className={cn('relative flex w-full overflow-hidden rounded-chip border border-line bg-raised', big ? 'h-12' : 'h-6')}>
                    {segments.map((s) => {
                      const share = (s.to - s.from) / span
                      return (
                        <span
                          key={`${String(s.from)}-${s.value ?? 'none'}`}
                          data-state={s.def.label}
                          title={segmentText(s)}
                          className={cn('flex h-full items-center justify-center overflow-hidden whitespace-nowrap px-1 text-data font-medium', TONE_PATTERN[s.def.tone])}
                          style={{
                            width: `${String(share * 100)}%`,
                            background: TONE_FILL[s.def.tone],
                            color: s.def.tone === 'muted' ? 'var(--text-secondary)' : 'var(--on-state)',
                            borderLeft: '1px solid var(--bg-surface)',
                          }}
                        >
                          {share >= MIN_LABEL_SHARE ? (
                            <span className={cn(TONE_PATTERN[s.def.tone] && 'rounded-chip bg-surface px-1 text-fg')}>{s.def.label}</span>
                          ) : null}
                        </span>
                      )
                    })}
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </div>
      {ready && legend.length > 0 && (
        <ul aria-label="States" className="flex flex-wrap gap-x-3 gap-y-1 text-data text-fg-2">
          {legend.map((d) => (
            <li key={`${d.label}|${d.tone}`} className="flex items-center gap-1.5">
              <span aria-hidden="true" className={cn('inline-block h-3 w-4 rounded-chip border border-line', TONE_PATTERN[d.tone])} style={{ background: TONE_FILL[d.tone] }} />
              {d.label}
            </li>
          ))}
        </ul>
      )}
      {ready && (
        <div className="sr-only">
          <table>
            <caption>{`${title}: every state change in the chosen range`}</caption>
            <thead>
              <tr>
                <th scope="col">Series</th>
                <th scope="col">State</th>
                <th scope="col">From</th>
                <th scope="col">To</th>
              </tr>
            </thead>
            <tbody>
              {rows.flatMap(({ line, segments }) =>
                segments.map((s) => (
                  <tr key={`${line.id}-${String(s.from)}-${s.value ?? 'none'}`}>
                    <th scope="row">{line.label}</th>
                    <td>{s.def.label}</td>
                    <td>{at(s.from)}</td>
                    <td>{at(s.to)}</td>
                  </tr>
                )),
              )}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
