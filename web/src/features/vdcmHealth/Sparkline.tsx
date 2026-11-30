import { cn } from '@/lib/cn'
import type { Trend } from './trends'

interface SparklineProps {
  values: Trend
  /** Spoken description, e.g. "CPU, last hour". */
  label: string
  /** Fix the vertical range (a percentage is 0..100); otherwise it spans the data. */
  min?: number
  max?: number
  className?: string
}

const W = 120
const H = 28
const PAD = 2

/**
 * A tiny trend line. A missing value breaks the line, as in the charts; a value on its own gets a dot.
 * It has no axes: the exact numbers are in the tile and in the history charts below.
 */
export function Sparkline({ values, label, min, max, className }: SparklineProps) {
  const finite = values.filter((v): v is number => v !== null && Number.isFinite(v))
  if (finite.length === 0) {
    return (
      <span role="img" aria-label={`${label}: no data`} className={cn('block text-data text-fg-muted', className)} style={{ height: H }}>
        no history
      </span>
    )
  }
  const lo = min ?? Math.min(...finite)
  let hi = max ?? Math.max(...finite)
  if (hi - lo < 1e-9) hi = lo + 1
  const x = (i: number) => PAD + (values.length <= 1 ? 0 : (i * (W - 2 * PAD)) / (values.length - 1))
  const y = (v: number) => H - PAD - ((Math.min(Math.max(v, lo), hi) - lo) / (hi - lo)) * (H - 2 * PAD)

  const parts: string[] = []
  const dots: { cx: number; cy: number }[] = []
  let run: string[] = []
  const flush = () => {
    if (run.length === 1) {
      const [cx, cy] = (run[0] ?? '').split(',').map(Number)
      if (cx !== undefined && cy !== undefined) dots.push({ cx, cy })
    } else if (run.length > 1) parts.push(`M${run.join('L')}`)
    run = []
  }
  values.forEach((v, i) => {
    if (v === null || !Number.isFinite(v)) flush()
    else run.push(`${x(i).toFixed(1)},${y(v).toFixed(1)}`)
  })
  flush()

  return (
    <svg role="img" aria-label={label} viewBox={`0 0 ${String(W)} ${String(H)}`} preserveAspectRatio="none" className={cn('block h-7 w-full text-accent', className)}>
      <path d={parts.join(' ')} fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
      {dots.map((d) => (
        <circle key={`${String(d.cx)}-${String(d.cy)}`} cx={d.cx} cy={d.cy} r="1.6" fill="currentColor" />
      ))}
    </svg>
  )
}
