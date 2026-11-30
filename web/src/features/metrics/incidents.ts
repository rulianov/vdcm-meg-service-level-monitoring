import type { Annotation } from '@/api/metrics'

/*
 * How incident periods are marked on a chart. The data line has to stay the clearest thing in the plot, so an
 * incident is not painted over the plot: it is a thin strip along the top edge, and only a critical or major
 * incident also tints the plot, faintly. An incident open for the whole window is not drawn at all. Incidents that overlap or nearly touch are one mark: a flapping
 * service must not turn into a wall of stripes.
 */

/** Height of the marker strip in CSS px. */
export const STRIP_PX = 6
/** Opacity of the tint behind the line for critical and major incidents (never more than 0.06). */
export const TINT_ALPHA = 0.05
/** Incidents closer than this share of the window (about 6 px on a 600 px plot) are drawn as one. */
export const MERGE_FRACTION = 0.01

export interface IncidentSpan {
  /** Unix seconds. */
  from: number
  to: number
  severity: string
}

const RANK: Record<string, number> = { info: 0, warning: 1, minor: 2, major: 3, critical: 4 }
const rank = (severity: string) => RANK[severity] ?? 0

/** True for the severities that also tint the plot. */
export const tints = (severity: string) => severity === 'critical' || severity === 'major'

/**
 * Joins spans that overlap or lie within `gap` seconds of each other; a joined span has the highest severity
 * among its members. The input is not changed.
 */
export function mergeSpans(spans: readonly IncidentSpan[], gap = 0): IncidentSpan[] {
  const sorted = [...spans].sort((a, b) => a.from - b.from || a.to - b.to)
  const out: IncidentSpan[] = []
  for (const s of sorted) {
    const last = out.at(-1)
    if (last && s.from <= last.to + gap) {
      last.to = Math.max(last.to, s.to)
      if (rank(s.severity) > rank(last.severity)) last.severity = s.severity
    } else {
      out.push({ ...s })
    }
  }
  return out
}

/** Incidents as spans clipped to the window; an open incident runs to the end of the window; unreadable or outside ones are dropped. */
export function toSpans(annotations: readonly Annotation[], window: { from: number; to: number }): IncidentSpan[] {
  const out: IncidentSpan[] = []
  for (const a of annotations) {
    const from = Date.parse(a.from) / 1000
    const to = a.to === null ? window.to : Date.parse(a.to) / 1000
    if (!Number.isFinite(from) || !Number.isFinite(to) || to < from) continue
    if (to < window.from || from > window.to) continue
    out.push({ from: Math.max(from, window.from), to: Math.min(to, window.to), severity: a.severity })
  }
  return out
}

/** A span this share of the window or more says nothing a caption does not: it is not drawn. */
export const WHOLE_FRACTION = 0.98

export interface IncidentMarks {
  /** Marker strips: the incidents merged into spans, each in the colour of its worst incident. */
  strips: IncidentSpan[]
  /** The strips whose worst incident is critical or major: these also tint the plot. */
  tint: IncidentSpan[]
  /** Distinct periods in which at least one incident was open, drawn or not; what the caption counts. */
  periods: number
  /**
   * An incident was open for the whole window. A strip across the entire plot marks no start or end, only
   * repeats on every chart of the page, so it is left out and the caption says it instead.
   */
  whole: boolean
}

/** Everything the chart draws for its incidents; never more marks than merged spans. */
export function incidentMarks(annotations: readonly Annotation[], window: { from: number; to: number }): IncidentMarks {
  const spans = toSpans(annotations, window)
  const gap = Math.max(window.to - window.from, 0) * MERGE_FRACTION
  const merged = mergeSpans(spans, gap)
  const length = Math.max(window.to - window.from, 0)
  const isWhole = (s: IncidentSpan) => length > 0 && s.to - s.from >= length * WHOLE_FRACTION
  const strips = merged.filter((s) => !isWhole(s))
  return { strips, tint: strips.filter((s) => tints(s.severity)), periods: merged.length, whole: merged.some(isWhole) }
}

/**
 * The incident a click at time `t` (unix seconds) on the marker strip means: among those open within `slack` seconds of
 * `t` the one with the worst severity, then the one that contains `t`, then the newest. Strips merge incidents, so a click
 * on one strip can stand for several; this picks the one to open. Undefined when none is near.
 */
export function incidentAt(annotations: readonly Annotation[], window: { from: number; to: number }, t: number, slack: number): Annotation | undefined {
  let best: { a: Annotation; from: number; to: number } | undefined
  const better = (c: { a: Annotation; from: number; to: number }, b: { a: Annotation; from: number; to: number }) => {
    if (rank(c.a.severity) !== rank(b.a.severity)) return rank(c.a.severity) > rank(b.a.severity)
    const cIn = c.from <= t && t <= c.to
    const bIn = b.from <= t && t <= b.to
    if (cIn !== bIn) return cIn
    return c.from > b.from
  }
  for (const a of annotations) {
    const from = Date.parse(a.from) / 1000
    const to = a.to === null ? window.to : Date.parse(a.to) / 1000
    if (!Number.isFinite(from) || !Number.isFinite(to) || to < from) continue
    if (to < t - slack || from > t + slack) continue
    const c = { a, from, to }
    if (!best || better(c, best)) best = c
  }
  return best?.a
}
