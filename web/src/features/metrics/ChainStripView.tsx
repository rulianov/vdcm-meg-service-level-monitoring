import { AlertTriangle } from 'lucide-react'
import { SeverityIcon } from '@/components/icons'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { SEVERITY_META } from '@/domain/severity'
import { cn } from '@/lib/cn'
import type { MetricPoint } from '@/api/metrics'
import { cellLabel, CELL_KINDS, CELL_TITLE, type CellKind, type StripCell, type StripRow, type StripTarget } from './chainStrip'
import { mixCss } from './chartTheme'
import { LegendSwatch } from './LegendSwatch'
import type { LineStyle } from './series'

/** Row layout from the large width up (1024 px): the block, then one column per kind of cell. Below it, cells wrap inside the row. */
const COLUMNS = 'lg:grid lg:grid-cols-[minmax(11rem,1.5fr)_minmax(9.5rem,1.4fr)_repeat(4,minmax(0,1fr))] lg:gap-x-2'

const SPARK_W = 56
const SPARK_H = 16

/** The bit rate over the range as a thin line in the block's own colour and dash, from zero up so that a dip is a dip. */
export function Sparkline({ points, colour, style }: { points: readonly MetricPoint[]; colour: string; style: LineStyle }) {
  const finite = points.filter((p): p is readonly [number, number] => p[1] !== null && Number.isFinite(p[1]))
  if (finite.length === 0) return null
  const t0 = finite[0]?.[0] ?? 0
  const span = (finite.at(-1)?.[0] ?? t0) - t0
  const max = Math.max(...finite.map((p) => p[1]), 0)
  const x = (t: number) => (span > 0 ? ((t - t0) / span) * (SPARK_W - 2) + 1 : SPARK_W / 2)
  const y = (v: number) => (max > 0 ? SPARK_H - 1 - (v / max) * (SPARK_H - 2) : SPARK_H - 1)
  let d = ''
  let pen = false
  for (const [t, v] of points) {
    if (v === null || !Number.isFinite(v)) {
      pen = false
      continue
    }
    d += `${pen ? 'L' : 'M'}${x(t).toFixed(1)} ${y(v).toFixed(1)}`
    pen = true
  }
  const dash = style.dash && style.dash.length > 0 ? style.dash.join(' ') : undefined
  return (
    <svg aria-hidden="true" width={SPARK_W} height={SPARK_H} viewBox={`0 0 ${String(SPARK_W)} ${String(SPARK_H)}`} className="shrink-0" data-sparkline>
      <path d={d} fill="none" style={{ stroke: mixCss(colour, style.mix ?? 0), strokeWidth: 1.5 }} {...(dash !== undefined && { strokeDasharray: dash })} />
      {finite.length === 1 && <circle cx={x(finite[0]?.[0] ?? t0)} cy={y(finite[0]?.[1] ?? 0)} r={1.5} style={{ fill: mixCss(colour, style.mix ?? 0) }} />}
    </svg>
  )
}

function Cell({ row, cell, target, onPick }: { row: StripRow; cell: StripCell; target: StripTarget; onPick: () => void }) {
  const tone = cell.severity ? SEVERITY_META[cell.severity].tone : 'tone-warning'
  return (
    <button
      type="button"
      data-strip-cell={cell.kind}
      data-bad={cell.bad || undefined}
      aria-label={cellLabel(row, cell, target)}
      title={cell.bad ? cell.reason : cell.summary}
      onClick={onPick}
      className={cn(
        'flex min-w-0 flex-col items-start gap-0.5 rounded-chip border px-2 py-1 text-left hover:bg-raised focus-visible:outline-2',
        cell.bad ? cn('chip-tone', tone) : 'border-line',
      )}
    >
      <span className="text-data text-fg-2 lg:hidden">{cell.title}</span>
      <span className="flex max-w-full items-center gap-1.5">
        {cell.bad && (cell.severity ? <SeverityIcon name={SEVERITY_META[cell.severity].icon} className="tone-fg size-4 shrink-0" /> : <AlertTriangle aria-hidden="true" className="tone-fg size-4 shrink-0" />)}
        <span className={cn('num break-words', cell.bad ? 'font-semibold' : 'font-medium')}>{cell.text}</span>
        {cell.spark && <Sparkline points={cell.spark} colour={row.colour} style={row.style} />}
      </span>
      {cell.extra && <span className="max-w-full break-words text-data text-fg-2">{cell.extra}</span>}
      {cell.bad && !cell.severity && <span className="max-w-full text-data">{cell.reason}</span>}
    </button>
  )
}

export interface ChainStripProps {
  /** Heading id; the section is labelled by it. */
  id: string
  rows: readonly StripRow[]
  /** The numbers are on their way (the overview query has not answered). */
  loading: boolean
  /** The overview query failed: the rows still show what the alarms say. */
  failed: boolean
  /** A refetch is under way: the strip keeps its place, dimmed. */
  stale: boolean
  targetOf: (kind: CellKind, entityId: string) => StripTarget
  onPick: (row: StripRow, kind: CellKind, target: StripTarget) => void
}

/**
 * The signal chain in rows, one for each block in path order: what the block is, then its numbers. A value is tinted
 * only when it is bad, with an icon and the reason in words next to the colour; a standby leg's row says "standby" and
 * is drawn with the dashed look its lines have on the charts. Every value is a button that takes the reader to the chart.
 */
export function ChainStrip({ id, rows, loading, failed, stale, targetOf, onPick }: ChainStripProps) {
  return (
    <section aria-labelledby={id} data-chain-strip className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h2 id={id} className="font-semibold">
          Signal chain
        </h2>
        <span className="text-fg-2">Block by block, in path order. Pick a value to see it on its chart.</span>
      </header>
      {failed && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          The bit rates and counts could not be loaded, so only the alarms of each block are shown.
        </p>
      )}
      {loading && rows.length === 0 ? (
        <SkeletonRows rows={3} label="Loading the signal chain" />
      ) : (
        <div className={cn('flex flex-col transition-opacity duration-150 motion-reduce:transition-none', stale && 'opacity-60')} aria-busy={stale}>
          <div aria-hidden="true" className={cn('hidden px-1 pb-1 text-data text-fg-2', COLUMNS)}>
            <span>Block</span>
            {CELL_KINDS.map((k) => (
              <span key={k}>{CELL_TITLE[k]}</span>
            ))}
          </div>
          <ol aria-label="Blocks of the signal chain, in path order" className="flex flex-col divide-y divide-line border-t border-line">
            {rows.map((row) => (
              <li key={row.entityId} data-strip-row={row.entityId} data-standby={row.carrying ? undefined : 'true'} className={cn('flex flex-col gap-1.5 px-1 py-1.5 lg:items-center', COLUMNS, !row.carrying && 'text-fg-2')}>
                <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                  <LegendSwatch colour={row.colour} style={row.style} shape={row.shape} />
                  <span className="font-semibold">{row.vdcmName}</span>
                  <span className="text-data text-fg-2">{row.kindLabel}</span>
                  <span className="min-w-0 break-words">{row.label}</span>
                  {!row.carrying && <span className="shrink-0 rounded-chip border border-line px-1 text-data">standby</span>}
                </div>
                <div className="flex flex-wrap gap-2 lg:contents">
                  {CELL_KINDS.map((kind) => {
                    const cell = row.cells[kind]
                    if (!cell) return <span key={kind} aria-hidden="true" className="hidden lg:block" />
                    const target = targetOf(kind, row.entityId)
                    return (
                      <Cell
                        key={kind}
                        row={row}
                        cell={cell}
                        target={target}
                        onPick={() => {
                          onPick(row, kind, target)
                        }}
                      />
                    )
                  })}
                </div>
              </li>
            ))}
          </ol>
        </div>
      )}
    </section>
  )
}
