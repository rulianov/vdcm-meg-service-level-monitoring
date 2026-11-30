import { useQueries, type UseQueryResult } from '@tanstack/react-query'
import { useMemo } from 'react'
import {
  chunkMetrics,
  metricsRangeQuery,
  type MetricEntry,
  type MetricsRange,
  type MetricsResult,
  type MetricsSubject,
} from '@/api/metrics'
import type { TimeZoneMode } from '@/lib/format'
import { metricFocusId, type FocusSubject } from './chartFocus/ids'
import { MetricChart } from './MetricChart'
import { toChartSeries } from './series'

interface EntryChartProps {
  entry: MetricEntry
  result: UseQueryResult<MetricsResult>
  syncKey: string
  zone: TimeZoneMode
  onZoom: (from: number, to: number) => void
  /** Names the part of a vDCM that host and application metrics are about; lines get "vDCM · scopeLabel" as their source. */
  scopeLabel?: string | undefined
  /** The focus view of the chart: whose it is and the range it shows (the device's History keeps its own, not the address's). */
  focus?: { subject: FocusSubject; range: MetricsRange } | undefined
}

/** One catalogue metric as a chart, from the request that carries it. */
function EntryChart({ entry, result, syncKey, zone, onZoom, scopeLabel, focus }: EntryChartProps) {
  const data = result.data
  const series = useMemo(
    () => toChartSeries(data?.series.filter((s) => s.metric === entry.key) ?? [], entry.title, scopeLabel),
    [data, entry.key, entry.title, scopeLabel],
  )
  const failed = result.isError && data === undefined
  const status = data === undefined ? (failed ? 'error' : 'loading') : 'ready'
  // The server names the metric in the warnings that concern it.
  const own = data?.warnings?.filter((w) => w.startsWith(entry.key))
  return (
    <MetricChart
      title={entry.title}
      unit={entry.unit}
      mode={entry.kind === 'events' ? 'events' : 'line'}
      series={series}
      step={data?.step ?? 60}
      window={data?.window ?? { from: 0, to: 0 }}
      status={status}
      stale={result.isPlaceholderData}
      annotations={data?.annotations}
      syncKey={syncKey}
      zone={zone}
      onZoom={onZoom}
      {...(focus && { focus: { id: metricFocusId(entry.key), ...focus } })}
      {...(own && own.length > 0 && { problem: own.join(' ') })}
    />
  )
}

interface MetricsBlockProps {
  subject: MetricsSubject
  /** Catalogue rows to chart; rows of one group stay together, in catalogue order. */
  entries: readonly MetricEntry[]
  range: MetricsRange
  syncKey: string
  zone: TimeZoneMode
  onZoom: (from: number, to: number) => void
  /** Group key -> title, from the catalogue. */
  groupTitles: Readonly<Record<string, string>>
  /** Put a heading over each group (the caller has none of its own). */
  groupHeadings?: boolean
  /** False while the section is folded: nothing is asked of the store, and the charts keep what they have. */
  enabled?: boolean
}

/**
 * The charts for one subject (a block of a service, or a whole vDCM). Metrics go to the server in requests of
 * at most 40 keys; each chart waits for, and fails with, its own request.
 */
export function MetricsBlock({ subject, entries, range, syncKey, zone, onZoom, groupTitles, groupHeadings = true, enabled = true }: MetricsBlockProps) {
  const chunks = chunkMetrics(entries.map((e) => e.key))
  // Only a device's charts have a page of their own (the Health tab's History); a block of a service has the Metrics tab's.
  const focusOf = subject.vdcmId !== undefined && subject.serviceId === undefined && subject.entityId === undefined ? { subject: { kind: 'device', id: subject.vdcmId } satisfies FocusSubject, range } : undefined
  const results = useQueries({ queries: chunks.map((keys) => ({ ...metricsRangeQuery(subject, keys, range), enabled: enabled && keys.length > 0 })) })

  const groups: { key: string; entries: MetricEntry[] }[] = []
  for (const entry of entries) {
    const group = groups.find((g) => g.key === entry.group)
    if (group) group.entries.push(entry)
    else groups.push({ key: entry.group, entries: [entry] })
  }
  const resultOf = (key: string) => {
    const index = chunks.findIndex((c) => c.includes(key))
    return results[index]
  }

  // Warnings that concern no single chart (series cut, incident markers).
  const keys = new Set(entries.map((e) => e.key))
  const general = [
    ...new Set(
      results.flatMap((r) => r.data?.warnings ?? []).filter((w) => ![...keys].some((k) => w.startsWith(k))),
    ),
  ]

  return (
    <div className="flex flex-col gap-3">
      {general.length > 0 && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Some history may be incomplete: {general.slice(0, 3).join('; ')}
        </p>
      )}
      {groups.map((group) => {
        const headingId = `${syncKey}-${subject.entityId ?? subject.vdcmId ?? ''}-${group.key}`
        return (
          <section key={group.key} aria-labelledby={groupHeadings ? headingId : undefined} className="flex flex-col gap-2">
            {groupHeadings && (
              <h3 id={headingId} className="section-label">
                {groupTitles[group.key] ?? group.key}
              </h3>
            )}
            <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
              {group.entries.map((entry) => {
                const result = resultOf(entry.key)
                return result ? (
                  <EntryChart key={entry.key} entry={entry} result={result} syncKey={syncKey} zone={zone} onZoom={onZoom} scopeLabel={groupTitles[entry.group]} focus={focusOf} />
                ) : null
              })}
            </div>
          </section>
        )
      })}
    </div>
  )
}
