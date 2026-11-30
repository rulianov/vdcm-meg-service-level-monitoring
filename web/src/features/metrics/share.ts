import { eventsSummary, type ChartSeries } from './series'

/*
 * The "Lost / TS" pie of the Grafana dashboards: each line's share of the total over the whole range
 * (`sum(round(increase(counter[$__range])))`). We have the same numbers in the events series, so the share is
 * derived client-side from them (eventsSummary), with no extra query.
 */

export interface Slice {
  id: string
  label: string
  /** Events in the range. */
  value: number
  /** 0..1 of the total. */
  fraction: number
  /** 1 is the biggest. */
  rank: number
  /** Several lines folded into "Other": how many. */
  folded?: number
}

export interface Shares {
  total: number
  slices: Slice[]
  /** Lines with events / all lines. */
  active: number
  lines: number
}

/** Ranked shares of the events of each line; lines without events are left out, and beyond `max` slices the rest is "Other". */
export function buildShares(series: readonly ChartSeries[], max = 8): Shares {
  const counted = series
    .map((s) => ({ id: s.id, label: s.label, value: Math.round(eventsSummary(s.points).total) }))
    .filter((s) => s.value > 0)
    .sort((a, b) => b.value - a.value || a.label.localeCompare(b.label, undefined, { numeric: true }))
  const total = counted.reduce((sum, s) => sum + s.value, 0)
  const kept = counted.length > max ? counted.slice(0, max - 1) : counted
  const rest = counted.slice(kept.length)
  const slices: Slice[] = kept.map((s, i) => ({ ...s, fraction: total > 0 ? s.value / total : 0, rank: i + 1 }))
  if (rest.length > 0) {
    const value = rest.reduce((sum, s) => sum + s.value, 0)
    slices.push({ id: '__other', label: `Other (${String(rest.length)})`, value, fraction: total > 0 ? value / total : 0, rank: slices.length + 1, folded: rest.length })
  }
  return { total, slices, active: counted.length, lines: series.length }
}

/** `42 %`, `3.5 %`, `< 1 %`: the percentage with the precision that tells slices apart. */
export function formatPercent(fraction: number): string {
  const pct = fraction * 100
  if (pct > 0 && pct < 1) return '< 1 %'
  return `${pct >= 10 ? String(Math.round(pct)) : String(Math.round(pct * 10) / 10)} %`
}

/** SVG arc paths of a donut: one `d` per slice, starting at 12 o'clock, clockwise. A lone slice is a full ring. */
export function donutArcs(fractions: readonly number[], outer: number, inner: number): string[] {
  const point = (angle: number, r: number) => `${(r * Math.sin(angle)).toFixed(3)} ${(-r * Math.cos(angle)).toFixed(3)}`
  let start = 0
  return fractions.map((f) => {
    const sweep = Math.min(f, 0.99999) * 2 * Math.PI
    const a0 = start
    const a1 = start + sweep
    start = a1
    const large = sweep > Math.PI ? 1 : 0
    return `M${point(a0, outer)}A${String(outer)} ${String(outer)} 0 ${String(large)} 1 ${point(a1, outer)}L${point(a1, inner)}A${String(inner)} ${String(inner)} 0 ${String(large)} 0 ${point(a0, inner)}Z`
  })
}
