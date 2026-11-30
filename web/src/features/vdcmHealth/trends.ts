import type { MetricPoint, MetricsSeries } from '@/api/metrics'

/** Values on a common time axis; null is a gap. */
export type Trend = readonly (number | null)[]

const finite = (v: number | null): v is number => v !== null && Number.isFinite(v)

const ofMetric = (series: readonly MetricsSeries[], metric: string) => series.filter((s) => s.metric === metric)

/** The shared time axis of a result: every timestamp any series has, ascending. */
export function timeAxis(series: readonly MetricsSeries[]): number[] {
  const ts = new Set<number>()
  for (const s of series) for (const [t] of s.points) ts.add(t)
  return [...ts].sort((a, b) => a - b)
}

function valuesAt(points: readonly MetricPoint[]): Map<number, number> {
  const m = new Map<number, number>()
  for (const [t, v] of points) if (finite(v)) m.set(t, v)
  return m
}

/** Per timestamp of the axis: the combination of the values of the given series, null where there are none. */
function onAxis(axis: readonly number[], series: readonly MetricsSeries[], f: (values: number[]) => number | null): Trend {
  const maps = series.map((s) => valuesAt(s.points))
  return axis.map((t) => {
    const vs = maps.map((m) => m.get(t)).filter((v): v is number => v !== undefined)
    return vs.length === 0 ? null : f(vs)
  })
}

/**
 * CPU: share of busy time in percent, from the CPU-seconds-per-second of each mode (`host.cpu`, one series per mode). Busy is
 * everything but idle (100 - idle, as the Grafana CPU Load and the `host.cpu_util` chart count it): waiting for the disk is busy.
 */
export function cpuTrend(series: readonly MetricsSeries[], axis: readonly number[]): Trend {
  const modes = ofMetric(series, 'host.cpu')
  if (modes.length === 0) return []
  const idle = (s: MetricsSeries) => s.labels.mode === 'idle'
  const total = onAxis(axis, modes, (vs) => vs.reduce((a, b) => a + b, 0))
  const idleSum = onAxis(axis, modes.filter(idle), (vs) => vs.reduce((a, b) => a + b, 0))
  return axis.map((_, i) => {
    const t = total[i]
    if (t === null || t === undefined || t <= 0) return null
    return Math.max(0, Math.min(100, (100 * (t - (idleSum[i] ?? 0))) / t))
  })
}

/** Memory: used share in percent from available and total bytes. */
export function memoryTrend(series: readonly MetricsSeries[], axis: readonly number[]): Trend {
  const avail = onAxis(axis, ofMetric(series, 'host.mem_available'), (vs) => vs[0] ?? null)
  const total = onAxis(axis, ofMetric(series, 'host.mem_total'), (vs) => vs[0] ?? null)
  return axis.map((_, i) => {
    const a = avail[i]
    const t = total[i]
    return a === null || a === undefined || t === null || t === undefined || t <= 0 ? null : (100 * (t - a)) / t
  })
}

/**
 * Disk: used share in percent of one mount point from size and available bytes. This is 1 - avail / size, a
 * few percent above `df` on a filesystem with reserved blocks; the tile's number comes from the server.
 */
export function diskTrend(series: readonly MetricsSeries[], axis: readonly number[], mountpoint: string): Trend {
  const at = (metric: string) => ofMetric(series, metric).filter((s) => s.labels.mountpoint === mountpoint)
  const avail = onAxis(axis, at('host.fs_avail'), (vs) => vs[0] ?? null)
  const size = onAxis(axis, at('host.fs_size'), (vs) => vs[0] ?? null)
  return axis.map((_, i) => {
    const a = avail[i]
    const s = size[i]
    return a === null || a === undefined || s === null || s === undefined || s <= 0 ? null : (100 * (s - a)) / s
  })
}

/** The largest value over all series of a metric at each time (temperature: the hottest sensor). */
export function maxTrend(series: readonly MetricsSeries[], axis: readonly number[], metric: string, abs = false): Trend {
  return onAxis(axis, ofMetric(series, metric), (vs) => Math.max(...vs.map((v) => (abs ? Math.abs(v) : v))))
}

/** A single series of a metric as it is. */
export function plainTrend(series: readonly MetricsSeries[], axis: readonly number[], metric: string): Trend {
  return onAxis(axis, ofMetric(series, metric), (vs) => vs[0] ?? null)
}


/** The largest value over the series of a metric whose label `chip` satisfies `keep` at each time (the hottest CPU sensor). */
export function maxTrendWhere(series: readonly MetricsSeries[], axis: readonly number[], metric: string, keep: (labels: Record<string, string>) => boolean): Trend {
  return onAxis(axis, ofMetric(series, metric).filter((s) => keep(s.labels)), (vs) => Math.max(...vs))
}
