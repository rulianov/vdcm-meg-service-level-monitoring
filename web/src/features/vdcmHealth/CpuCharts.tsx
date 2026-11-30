import { useQuery } from '@tanstack/react-query'
import { useId, useMemo } from 'react'
import { metricsRangeQuery, vdcmMetricsQuery, type MetricPanel, type MetricsRange, type MetricsResult } from '@/api/metrics'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { panelFocusId } from '@/features/metrics/chartFocus/ids'
import { descriptorProps, panelLines } from '@/features/metrics/explorer/panelData'
import { MetricChart } from '@/features/metrics/MetricChart'
import { seriesStats } from '@/features/metrics/series'
import { formatNumber } from '@/features/metrics/units'
import type { TimeZoneMode } from '@/lib/format'
import { NoData } from './parts'

/** The two CPU charts of a device, by the id of their panel in `internal/metrics/panels.yaml` (section `host-cpu`). */
export const CPU_PANEL_IDS = ['host-cpu-load', 'host-cpu-cores'] as const

/** What the headline reads besides the charts' own parts: the load average and the core count it is read against. */
const LOAD_KEYS = ['host.load1', 'host.load5', 'host.load15', 'host.load_cores']

/** Plot height of the compact charts on the Overview. */
export const COMPACT_HEIGHT = 110

/** The newest finite value of a metric in an answer (the latest sample of the window), undefined when there is none. */
export function latestOf(result: MetricsResult | undefined, metric: string): number | undefined {
  const series = result?.series.filter((s) => s.metric === metric) ?? []
  let best: { t: number; v: number } | null = null
  for (const s of series) {
    const latest = seriesStats(s.points).latest
    if (latest && (best === null || latest.t > best.t)) best = latest
  }
  return best?.v
}

/** `37 %`, `4.2 %`: a percentage with the precision a small value needs. */
export const percentText = (v: number) => `${formatNumber(v)} %`

interface HeadlineProps {
  result: MetricsResult | undefined
  /** Red from this percentage (the panel's threshold, Grafana 80). */
  alarmFrom: number | undefined
}

/**
 * The newest figures of the window as text: CPU load, cores in use of the cores of the device, and the load average read against
 * the cores. It repeats what the charts' legends say, large enough to read from a distance and with the words a colour alone
 * would not give ("above the number of cores").
 */
export function CpuHeadline({ result, alarmFrom }: HeadlineProps) {
  const util = latestOf(result, 'host.cpu_util')
  const busy = latestOf(result, 'host.cpu_busy')
  const cores = latestOf(result, 'host.cpu_cores') ?? latestOf(result, 'host.load_cores')
  const l1 = latestOf(result, 'host.load1')
  const l5 = latestOf(result, 'host.load5')
  const l15 = latestOf(result, 'host.load15')
  const high = util !== undefined && alarmFrom !== undefined && util >= alarmFrom
  const queued = l1 !== undefined && cores !== undefined && l1 > cores
  const item = 'flex min-w-0 flex-col gap-0.5'
  return (
    <dl className="flex flex-wrap items-start gap-x-8 gap-y-2" aria-label="Latest CPU figures" data-testid="cpu-headline">
      <div className={item} data-figure="load">
        <dt className="section-label">CPU load</dt>
        <dd className="text-counter font-semibold tabular-nums" data-value>
          {util === undefined ? '–' : percentText(util)}
        </dd>
        {high && <dd className="text-data text-state-alarm">above {String(alarmFrom)} %</dd>}
      </div>
      <div className={item} data-figure="cores">
        <dt className="section-label">Cores in use</dt>
        <dd className="text-counter font-semibold tabular-nums" data-value>
          {busy === undefined ? '–' : formatNumber(busy)}{' '}
          {cores !== undefined && <span className="text-body font-normal text-fg-2">of {formatNumber(cores)}</span>}
        </dd>
      </div>
      <div className={item} data-figure="loadavg">
        <dt className="section-label">Load average (1 / 5 / 15 min)</dt>
        <dd className="text-counter font-semibold tabular-nums" data-value>
          {l1 === undefined ? '–' : [l1, l5, l15].map((v) => (v === undefined ? '–' : formatNumber(v))).join(' · ')}
        </dd>
        {l1 !== undefined && cores !== undefined && cores > 0 && (
          <dd className={queued ? 'text-data text-state-warning' : 'text-data text-fg-2'}>
            {(l1 / cores).toFixed(2)} per core{queued ? ', above the number of cores' : ''}
          </dd>
        )}
      </div>
    </dl>
  )
}

export interface CpuChartsProps {
  vdcmId: string
  range: MetricsRange
  zone: TimeZoneMode
  /** Charts with the same key share their cursor. */
  syncKey?: string
  onZoom: (from: number, to: number) => void
  /** Plot height in px; the Overview passes `COMPACT_HEIGHT`. */
  height?: number
  /** Heading of the block (the Overview's "CPU"); without it the caller has one of its own. */
  heading?: string
  /** Show the newest figures above the charts. */
  headline?: boolean
  /** False when the monitor cannot read the host metrics (:9103) of the device (unreachable, or monitoring is off). */
  hostReachable?: boolean
  /** A link to the CPU section of the Metrics tab. */
  onOpenMetrics?: () => void
}

/**
 * The CPU of a device as charts: the load in percent of all cores, and the cores in use stacked by mode against the number of
 * cores. They are the panels `host-cpu-load` and `host-cpu-cores` of the device catalogue (the Metrics tab draws the same two
 * in its "CPU and load" section), drawn from the one request this component makes for the shared window. A device whose host
 * metrics are not scraped has no such series: the catalogue then does not offer the parts, and the block says so instead of
 * drawing an empty frame. A gap (the device was unreachable) is a gap in the lines, and incident periods are marked on top.
 */
export function CpuCharts({ vdcmId, range, zone, syncKey, onZoom, height, heading, headline = false, hostReachable = true, onOpenMetrics }: CpuChartsProps) {
  const own = useId()
  const sync = syncKey ?? `cpu-${own}`
  const headingId = `${own}-cpu`
  const catalogue = useQuery(vdcmMetricsQuery(vdcmId))
  const available = useMemo(() => {
    const byKey = new Map<string, { title: string; available: boolean }>()
    for (const g of catalogue.data?.groups ?? []) for (const m of g.metrics) byKey.set(m.key, { title: m.title, available: m.available !== false })
    return byKey
  }, [catalogue.data])
  // The panels the device offers, each cut to the parts with data: a part without any (no idle series) is not asked for.
  const panels = useMemo(() => {
    const out: MetricPanel[] = []
    for (const id of CPU_PANEL_IDS) {
      const p = catalogue.data?.panels?.find((q) => q.id === id)
      if (!p) continue
      const parts = p.parts.filter((k) => available.get(k)?.available === true)
      if (parts.length === 0 || !parts.some((k) => !p.reference?.includes(k))) continue
      out.push({ ...p, parts, ...(p.stack && { stack: p.stack.filter((k) => parts.includes(k)) }), ...(p.reference && { reference: p.reference.filter((k) => parts.includes(k)) }) })
    }
    return out
  }, [catalogue.data, available])
  const keys = useMemo(() => {
    const k = new Set(panels.flatMap((p) => p.parts))
    if (headline) for (const l of LOAD_KEYS) if (available.get(l)?.available === true) k.add(l)
    return [...k]
  }, [panels, headline, available])
  const result = useQuery({ ...metricsRangeQuery({ vdcmId }, keys, range), enabled: keys.length > 0 })
  const data = result.data
  const failed = result.isError && data === undefined
  const status = data === undefined ? (failed ? 'error' : 'loading') : 'ready'
  const alarmFrom = panels.find((p) => p.id === 'host-cpu-load')?.thresholds?.[0]?.value

  let body
  if (catalogue.isPending) body = <SkeletonRows rows={3} label="Loading the CPU charts" />
  else if (catalogue.isError)
    body = <NoData title="CPU history unavailable" description={`The metric catalogue of this device could not be loaded: ${catalogue.error.message}.`} />
  else if (panels.length === 0)
    body = (
      <NoData
        title="No CPU history yet"
        description={
          hostReachable
            ? 'The metrics store has no CPU samples for this device. They appear after the first scrape of its host metrics (:9103).'
            : 'The host metrics (:9103) of this device are not being read, and the store has no CPU samples from before.'
        }
      />
    )
  else {
    body = (
      <>
        {headline && <CpuHeadline result={data} alarmFrom={alarmFrom} />}
        {!hostReachable && (
          <p role="status" className="text-data text-state-warning" data-testid="cpu-unreachable">
            The host metrics (:9103) of this device are not being read: the charts end at the last scrape.
          </p>
        )}
        <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
          {panels.map((panel) => {
            const lines = panelLines(panel, data?.series ?? [], (k) => available.get(k)?.title, 'Host')
            const own = data?.warnings?.filter((w) => panel.parts.some((k) => w.startsWith(k)))
            return (
              <MetricChart
                key={panel.id}
                title={panel.title}
                unit={panel.unit}
                view="line"
                series={lines}
                step={data?.step ?? 60}
                window={data?.window ?? { from: 0, to: 0 }}
                status={status}
                stale={result.isPlaceholderData}
                annotations={data?.annotations}
                syncKey={sync}
                zone={zone}
                onZoom={onZoom}
                focus={{ id: panelFocusId(panel.id), subject: { kind: 'device', id: vdcmId }, range }}
                {...(height !== undefined && { height })}
                {...(own && own.length > 0 && { problem: own.join(' ') })}
                {...descriptorProps(panel)}
              />
            )
          })}
        </div>
      </>
    )
  }

  if (heading === undefined) return <div className="flex flex-col gap-3">{body}</div>
  return (
    <section aria-labelledby={headingId} data-section="cpu" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h2 id={headingId} className="font-semibold">
          {heading}
        </h2>
        {onOpenMetrics && panels.length > 0 && (
          <button type="button" className="text-data text-accent underline-offset-2 hover:underline" onClick={onOpenMetrics}>
            Open CPU and load in Metrics
          </button>
        )}
      </div>
      {body}
    </section>
  )
}
