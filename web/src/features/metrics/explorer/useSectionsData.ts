import { useQueries } from '@tanstack/react-query'
import { useMemo } from 'react'
import { chunkMetrics, metricsRangeQuery, type Annotation, type MetricsRange, type MetricsSeries, type MetricsSubject } from '@/api/metrics'
import type { ExplorerSection } from './model'

/** What a section knows once its charts are asked for. `idle`: never opened, nothing was requested. */
export interface SectionData {
  status: 'idle' | 'loading' | 'ready' | 'error'
  /** Series of the blocks of the section only (the service-wide answer also carries the other sections' blocks). */
  series: MetricsSeries[] | undefined
  step: number
  window: { from: number; to: number }
  annotations: readonly Annotation[]
  /** A refetch is under way. */
  stale: boolean
  /** Warnings that concern the section but no single chart. */
  general: string[]
  /** Warnings by catalogue key (the server names the metric a warning concerns). */
  problems: ReadonlyMap<string, string>
  refetch: () => void
}

const IDLE: SectionData = { status: 'idle', series: undefined, step: 60, window: { from: 0, to: 0 }, annotations: [], stale: false, general: [], problems: new Map(), refetch: () => undefined }

/**
 * One request (per 40 keys) for each OPEN section, for the whole service: the answer carries every block, and the
 * section keeps the lines of its own. A closed section is not queried (`enabled: false`); one that was open keeps the
 * data the cache holds, without polling.
 */
export function useSectionsData(
  sections: readonly ExplorerSection[],
  open: ReadonlySet<string>,
  subject: (section: ExplorerSection) => MetricsSubject,
  range: MetricsRange,
): ReadonlyMap<string, SectionData> {
  const plan = useMemo(() => sections.flatMap((s) => chunkMetrics(s.keys).map((keys) => ({ section: s, keys }))), [sections])
  const results = useQueries({
    queries: plan.map(({ section, keys }) => ({ ...metricsRangeQuery(subject(section), keys, range), enabled: open.has(section.id) && keys.length > 0 })),
  })
  // `results` is a new array on every render; what the charts get must only change when a query's data does.
  const signature = results.map((r) => `${String(r.dataUpdatedAt)}:${r.status}:${r.fetchStatus}:${String(r.isPlaceholderData)}`).join('|')
  return useMemo(() => {
    const out = new Map<string, SectionData>()
    for (const section of sections) {
      const mine = plan.flatMap((p, i) => (p.section === section ? [{ keys: p.keys, result: results[i] }] : []))
      const rs = mine.flatMap((m) => (m.result ? [m.result] : []))
      if (rs.length === 0 || rs.every((r) => r.status === 'pending' && r.fetchStatus === 'idle')) {
        out.set(section.id, IDLE)
        continue
      }
      const data = rs.flatMap((r) => (r.data ? [r.data] : []))
      const first = data[0]
      const loading = rs.some((r) => r.data === undefined && !r.isError)
      const failed = data.length === 0 && rs.some((r) => r.isError)
      const series = data.flatMap((d) => d.series).filter((s) => (section.scope === 'vdcm' ? true : s.entity !== undefined && section.blockIds.has(s.entity.entityId)))
      const keys = new Set(section.keys)
      const warnings = data.flatMap((d) => d.warnings ?? [])
      const problems = new Map<string, string>()
      for (const w of warnings) for (const k of keys) if (w.startsWith(k)) problems.set(k, [problems.get(k), w].filter(Boolean).join(' '))
      out.set(section.id, {
        status: failed ? 'error' : loading ? 'loading' : 'ready',
        series: data.length > 0 ? series : undefined,
        step: first?.step ?? 60,
        window: first?.window ?? { from: 0, to: 0 },
        annotations: first?.annotations ?? [],
        stale: rs.some((r) => r.isPlaceholderData || (r.isFetching && r.data !== undefined)),
        general: [...new Set(warnings.filter((w) => ![...keys].some((k) => w.startsWith(k))))],
        problems,
        refetch: () => {
          for (const r of rs) void r.refetch()
        },
      })
    }
    return out
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `signature` stands for `results`
  }, [sections, plan, signature])
}
