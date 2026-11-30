import type { MetricsSeries } from '@/api/metrics'
import { timeAxis, type Trend } from './trends'

/** Catalogue keys of the encoding load limiter, per processing service of the vDCM (series label `usertag`). */
export const LIMITER_THROTTLE = 'codec.throttle'
export const LIMITER_NORMALISED = 'codec.normalised_throttle'

/** A sample older than this at the end of the window is not "current" (the service stopped reporting). */
const CURRENT_WITHIN_S = 300

export interface LimiterReading {
  /** The processing service (`usertag`) with the highest non-normalised throttle. */
  name: string
  /** Its non-normalised throttle now, in percent: Grafana "Encoding Load Limiter Non-normalized". */
  throttle: number
  /** Its normalised throttle now, in percent, when the vDCM reports it. */
  normalised?: number
  /** How many processing services report a throttle now. */
  services: number
  /** The non-normalised throttle of that service over the window, on the shared time axis. */
  trend: Trend
}

const finitePoint = (v: number | null): v is number => v !== null && Number.isFinite(v)

function latest(s: MetricsSeries): { t: number; v: number } | undefined {
  let out: { t: number; v: number } | undefined
  for (const [t, v] of s.points) if (finitePoint(v) && (out === undefined || t > out.t)) out = { t, v }
  return out
}

/**
 * The encoding load limiter of a vDCM as Grafana shows it (eng-debug-stats, row "Codec Statistics"): the highest current
 * non-normalised throttle among the vDCM's processing services, with the service it belongs to. `undefined` when the vDCM
 * reports no `vdcm_mfp_throttle` series now: there is no fallback to another figure (vdcm_throttle_internal_usage is not the throttle).
 */
export function highestLimiter(series: readonly MetricsSeries[], axis: readonly number[] = timeAxis(series)): LimiterReading | undefined {
  const end = axis.length > 0 ? (axis[axis.length - 1] ?? 0) : 0
  const current = series
    .filter((s) => s.metric === LIMITER_THROTTLE && (s.labels.usertag ?? '') !== '')
    .flatMap((s) => {
      const at = latest(s)
      return at && at.t >= end - CURRENT_WITHIN_S ? [{ s, name: s.labels.usertag ?? '', value: at.v }] : []
    })
  if (current.length === 0) return undefined
  const top = current.reduce((a, b) => (b.value > a.value || (b.value === a.value && b.name < a.name) ? b : a))
  const normalised = series.filter((s) => s.metric === LIMITER_NORMALISED && s.labels.usertag === top.name).map(latest)[0]
  const byTime = new Map<number, number>()
  for (const [t, v] of top.s.points) if (finitePoint(v)) byTime.set(t, v)
  return {
    name: top.name,
    throttle: top.value,
    ...(normalised && { normalised: normalised.v }),
    services: current.length,
    trend: axis.map((t) => byTime.get(t) ?? null),
  }
}
