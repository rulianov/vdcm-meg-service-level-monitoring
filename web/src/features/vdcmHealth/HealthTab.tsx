import { useQuery } from '@tanstack/react-query'
import { useId, useMemo, useState } from 'react'
import {
  metricsRangeQuery,
  vdcmMetricsQuery,
  type MetricEntry,
  type MetricsRange,
  type MetricsSeries,
} from '@/api/metrics'
import { vdcmHealthQuery, type HostEvent, type HostView, type VdcmHealth } from '@/api/vdcmHealth'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import type { HealthState } from '@/domain/health'
import { MetricsBlock } from '@/features/metrics/MetricsBlock'
import { formatNumber } from '@/features/metrics/units'
import { DEFAULT_RANGE, MIN_RANGE_S, zoomRange } from '@/features/metrics/range'
import { RangeSelector } from '@/features/metrics/RangeSelector'
import { formatClock, formatDateTime, type TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { ApplicationSection } from './ApplicationSection'
import { CpuCharts } from './CpuCharts'
import { eventText, formatBytes, formatOffset, formatPercent, formatSpan } from './format'
import { isCpuChip, isNearLimit, sensorName, tempState } from './cpuTemp'
import { highestLimiter, LIMITER_NORMALISED, LIMITER_THROTTLE } from './limiter'
import { NoData, Tile, Updated } from './parts'
import { Sparkline } from './Sparkline'
import { cpuTrend, diskTrend, maxTrendWhere, maxTrend, memoryTrend, plainTrend, timeAxis } from './trends'

/*
 * Thresholds that colour a tile. They follow DefaultThresholds in internal/health/conditions.go, where the
 * same limits raise the monitor alarms; keep the two in step.
 */
const DISK_WARN = 90
const DISK_MAJOR = 95
const SKEW_WARN_MS = 5000

/** The charts of the tab, in order: catalogue keys. A key the catalogue lacks, or has no data for, is left out. */
const HISTORY_KEYS = [
  // The CPU charts (load in percent, cores in use against the cores) come from `CpuCharts`, above these.
  'host.load1',
  'host.load15',
  'host.mem_available',
  'host.fs_avail',
  'host.temperature',
  'host.chrony_offset',
]
const TREND_KEYS = [
  'host.cpu',
  'host.load1',
  'host.mem_available',
  'host.mem_total',
  'host.fs_avail',
  'host.fs_size',
  'host.temperature',
  'host.chrony_offset',
  // The encoding load limiter of every processing service (Grafana "Codec Statistics"), for the throttle tile.
  LIMITER_THROTTLE,
  LIMITER_NORMALISED,
]
const HOUR: MetricsRange = { kind: 'preset', id: '1h', seconds: 3600 }
const WEEK: MetricsRange = { kind: 'preset', id: '7d', seconds: 7 * 24 * 3600 }
/** Context kept around an incident when the charts jump to it. */
const INCIDENT_MARGIN_S = 600

function diskState(pct: number): HealthState | undefined {
  return pct >= DISK_MAJOR ? 'ALARM' : pct >= DISK_WARN ? 'WARNING' : undefined
}

interface TilesProps {
  host: HostView
  summary: VdcmHealth
  series: readonly MetricsSeries[]
  trendsReady: boolean
  /** Opens the vDCM Metrics tab at a section (`host-codec`: Codec Statistics). */
  onOpenMetrics?: ((section: string) => void) | undefined
}

/** The tiles: CPU, memory, load, disk, CPU temperature, time sync and, where the vDCM reports it, the encoding load limiter. */
function Tiles({ host, summary, series, trendsReady, onOpenMetrics }: TilesProps) {
  const axis = useMemo(() => timeAxis(series), [series])
  const fullest = [...host.disks].sort((a, b) => b.usedPercent - a.usedPercent)[0]
  const others = host.disks.filter((d) => d !== fullest)
  // The CPU temperature is the hottest CPU sensor; the hottest sensor overall may be a NIC or a power supply.
  const cpuTemp = host.temperatures.cpu
  const hottest = host.temperatures.hottest
  const hotElsewhere =
    hottest && cpuTemp && (hottest.chip !== cpuTemp.chip || hottest.sensor !== cpuTemp.sensor) && isNearLimit(hottest) ? hottest : undefined
  const sync = host.timeSync
  const skew = summary.clock?.skewMs
  const skewBad = skew !== undefined && Math.abs(skew) >= SKEW_WARN_MS
  const syncState: HealthState | undefined = sync.synced === false || skewBad ? 'WARNING' : undefined
  const cpuTempState = tempState(cpuTemp)
  const uncorrectable = host.memoryErrors?.uncorrectable ?? 0

  const cpu = trendsReady ? cpuTrend(series, axis) : []
  const mem = trendsReady ? memoryTrend(series, axis) : []
  const load = trendsReady ? plainTrend(series, axis, 'host.load1') : []
  const disk = trendsReady && fullest ? diskTrend(series, axis, fullest.mountpoint) : []
  // The catalogue returns one series per chip and sensor: the trend is the hottest CPU sensor, as the tile's value is.
  const temp = trendsReady && cpuTemp ? maxTrendWhere(series, axis, 'host.temperature', (l) => isCpuChip(l.chip ?? '', undefined) || l.chip === cpuTemp.chip) : []
  const chrony = trendsReady ? maxTrend(series, axis, 'host.chrony_offset', true) : []
  const limiter = trendsReady ? highestLimiter(series, axis) : undefined

  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
      <Tile
        label="CPU"
        value={host.cpu.busyPercent === undefined ? '–' : formatPercent(host.cpu.busyPercent)}
        detail={
          host.cpu.cores
            ? `${host.cpu.busyCores === undefined ? '' : `${formatNumber(host.cpu.busyCores)} of `}${host.cpu.coresEstimated ? '≈ ' : ''}${String(host.cpu.cores)} cores${host.cpu.busyCores === undefined ? '' : ' in use'}`
            : undefined
        }
      >
        <Sparkline values={cpu} label="CPU busy share, last hour" min={0} max={100} />
      </Tile>
      <Tile
        label="Memory"
        value={formatPercent(host.memory.usedPercent)}
        state={uncorrectable > 0 ? 'WARNING' : undefined}
        detail={
          <>
            {formatBytes(host.memory.totalBytes - host.memory.availableBytes)} of {formatBytes(host.memory.totalBytes)}
            {uncorrectable > 0 && ` · ${String(uncorrectable)} uncorrectable memory errors`}
          </>
        }
      >
        <Sparkline values={mem} label="Memory used share, last hour" min={0} max={100} />
      </Tile>
      <Tile
        label="Load"
        value={String(host.load.load1)}
        detail={`5 min ${String(host.load.load5)} · 15 min ${String(host.load.load15)}${host.load.perCore !== undefined ? ` · ${host.load.perCore.toFixed(2)} per core` : ''}`}
      >
        <Sparkline values={load} label="Load average, last hour" min={0} />
      </Tile>
      <Tile
        label="Disk"
        value={fullest ? formatPercent(fullest.usedPercent) : '–'}
        state={fullest ? diskState(fullest.usedPercent) : undefined}
        detail={
          fullest ? (
            <>
              <span className="num">{fullest.mountpoint}</span>
              {others.length > 0 && ` · ${others.map((d) => `${d.mountpoint} ${d.usedPercent.toFixed(0)} %`).join(', ')}`}
            </>
          ) : (
            'no filesystem reported'
          )
        }
      >
        <Sparkline values={disk} label="Disk used share, last hour" min={0} max={100} />
      </Tile>
      <Tile
        label="CPU temperature"
        value={cpuTemp ? `${cpuTemp.celsius.toFixed(0)} °C` : '–'}
        state={cpuTempState}
        detail={
          cpuTemp ? (
            <>
              {sensorName(cpuTemp)}
              {cpuTemp.critCelsius ? ` · limit ${cpuTemp.critCelsius.toFixed(0)} °C` : ''}
              {hotElsewhere && (
                <span className="block text-state-warning" data-hot-elsewhere>
                  Hottest sensor overall: {hotElsewhere.label ?? `${hotElsewhere.chip}/${hotElsewhere.sensor}`} {hotElsewhere.celsius.toFixed(0)} °C
                </span>
              )}
            </>
          ) : (
            <>
              no CPU sensor
              {hottest && isNearLimit(hottest) && (
                <span className="block text-state-warning" data-hot-elsewhere>
                  Hottest sensor overall: {hottest.label ?? `${hottest.chip}/${hottest.sensor}`} {hottest.celsius.toFixed(0)} °C
                </span>
              )}
            </>
          )
        }
      >
        <Sparkline values={temp} label="Hottest CPU sensor, last hour" />
      </Tile>
      <Tile
        label="Time sync"
        value={sync.chronyOffsetSeconds !== undefined ? formatOffset(sync.chronyOffsetSeconds) : sync.synced === undefined ? '–' : sync.synced ? 'synced' : 'not synced'}
        state={syncState}
        detail={
          <>
            {sync.synced === undefined ? 'sync state unknown' : sync.synced ? 'Clock synchronised' : 'Clock not synchronised'}
            {skew !== undefined && ` · ${formatOffset(skew / 1000)} to the monitor`}
          </>
        }
      >
        <Sparkline values={chrony} label="Time source offset, last hour" min={0} />
      </Tile>
      {limiter && (
        <Tile
          label="Encoding load limiter"
          value={formatPercent(limiter.throttle)}
          detail={
            <>
              <span className="block truncate" title={limiter.name}>
                {limiter.name}
              </span>
              <span className="block" title="Normalized throttle is codec-independent and is always a fraction of the codec’s achievable maximum throttle range.">
                {limiter.normalised !== undefined ? `normalised ${formatPercent(limiter.normalised)}` : 'normalised value not reported'}
                {` · highest of ${String(limiter.services)} ${limiter.services === 1 ? 'service' : 'services'}`}
              </span>
            </>
          }
        >
          <Sparkline values={limiter.trend} label={`Encoding load limiter of ${limiter.name}, last hour`} min={0} max={100} />
          {onOpenMetrics && (
            <button type="button" className="self-start text-data text-accent underline-offset-2 hover:underline" onClick={() => { onOpenMetrics('host-codec') }}>
              Open Codec Statistics
            </button>
          )}
        </Tile>
      )}
    </div>
  )
}

/** The newest host events (restarts, stops, reboots) as a list. */
export function EventList({ events, zone, empty }: { events: readonly HostEvent[]; zone: TimeZoneMode; empty: string }) {
  if (events.length === 0) return <p className="text-fg-2">{empty}</p>
  return (
    <ul className="flex flex-col gap-1">
      {events.map((e) => (
        <li key={e.id ?? `${e.at}-${e.kind}-${e.subject ?? ''}`} className="flex flex-wrap gap-x-3">
          <time dateTime={e.at} title={formatDateTime(new Date(e.at), zone)} className="num text-fg-2">
            {formatDateTime(new Date(e.at), zone).slice(0, 10)} {formatClock(new Date(e.at), zone)}
          </time>
          <span>{eventText(e)}</span>
        </li>
      ))}
    </ul>
  )
}

interface IncidentOption {
  id: string
  title: string
  severity: string
  from: number
  to: number | null
}

/** Incidents of the last 7 days that touched this vDCM, from the annotations of the metrics API. */
function useIncidents(vdcmId: string, enabled: boolean): { options: IncidentOption[]; loading: boolean } {
  const q = useQuery({ ...metricsRangeQuery({ vdcmId }, ['host.load1'], WEEK), enabled, refetchInterval: false })
  const options = useMemo(() => {
    const seen = new Map<string, IncidentOption>()
    for (const a of q.data?.annotations ?? []) {
      const from = Date.parse(a.from) / 1000
      if (!Number.isFinite(from) || seen.has(a.incidentId)) continue
      seen.set(a.incidentId, { id: a.incidentId, title: a.title, severity: a.severity, from, to: a.to === null ? null : Date.parse(a.to) / 1000 })
    }
    return [...seen.values()].sort((x, y) => y.from - x.from)
  }, [q.data])
  return { options, loading: enabled && q.isPending }
}

interface HistoryProps {
  vdcmId: string
  entries: MetricEntry[]
  groupTitles: Record<string, string>
  zone: TimeZoneMode
}

function History({ vdcmId, entries, groupTitles, zone }: HistoryProps) {
  const [range, setRange] = useState<MetricsRange>(DEFAULT_RANGE)
  const syncKey = `health-${useId()}`
  const incidents = useIncidents(vdcmId, entries.length > 0)
  const [picked, setPicked] = useState('')
  const now = useNow(60_000)

  function jump(id: string) {
    setPicked(id)
    const incident = incidents.options.find((o) => o.id === id)
    if (!incident) return
    const end = incident.to ?? Math.floor(now.getTime() / 1000)
    const from = incident.from - INCIDENT_MARGIN_S
    const to = Math.max(end + INCIDENT_MARGIN_S, from + MIN_RANGE_S)
    const next = zoomRange(from, to)
    if (next) setRange(next)
  }

  return (
    <section aria-labelledby="health-history" className="flex flex-col gap-3">
      <h2 id="health-history" className="font-semibold">
        History
      </h2>
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
        <RangeSelector
          range={range}
          onChange={(r) => {
            setPicked('')
            setRange(r)
          }}
          zone={zone}
        />
        <label className="flex items-center gap-1.5 text-fg-2">
          Jump to incident
          <select
            value={picked}
            disabled={incidents.options.length === 0}
            onChange={(e) => {
              jump(e.target.value)
            }}
            className="h-7 max-w-64 rounded-chip border border-line bg-surface px-1.5 text-fg disabled:opacity-60"
          >
            <option value="">{incidents.loading ? 'Loading…' : incidents.options.length === 0 ? 'No incidents in the last 7 days' : 'Choose…'}</option>
            {incidents.options.map((o) => (
              <option key={o.id} value={o.id}>
                {formatDateTime(new Date(o.from * 1000), zone)} · {o.severity} · {o.title}
              </option>
            ))}
          </select>
        </label>
      </div>
      <CpuCharts
        vdcmId={vdcmId}
        range={range}
        zone={zone}
        syncKey={syncKey}
        onZoom={(from, to) => {
          const next = zoomRange(from, to)
          if (next) setRange(next)
        }}
      />
      <MetricsBlock
        subject={{ vdcmId }}
        entries={entries}
        range={range}
        syncKey={syncKey}
        zone={zone}
        onZoom={(from, to) => {
          const next = zoomRange(from, to)
          if (next) setRange(next)
        }}
        groupTitles={groupTitles}
      />
    </section>
  )
}

/**
 * Health tab (UI_DESIGN §4.5): the current figures of the host with a one-hour trend each, the application
 * status the vDCM reports about itself, the recent host events, and the history charts with a range and a
 * jump to any incident of the last week. "Jump to incident" selects the time of an incident from the
 * annotations the metrics API attaches; there is no incident page to link to yet.
 */
export function HealthTab({
  vdcmId,
  onOpenTab,
  onOpenMetrics,
}: {
  vdcmId: string
  onOpenTab?: (tab: 'processes' | 'interfaces') => void
  /** Opens the vDCM Metrics tab at a section id of its sections (`host-codec`). */
  onOpenMetrics?: (section: string) => void
}) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(15_000)
  const summary = useQuery(vdcmHealthQuery(vdcmId))
  const catalogue = useQuery(vdcmMetricsQuery(vdcmId))

  const available = useMemo(() => {
    const byKey = new Map<string, MetricEntry>()
    for (const g of catalogue.data?.groups ?? []) for (const m of g.metrics) byKey.set(m.key, m)
    return byKey
  }, [catalogue.data])
  const trendKeys = TREND_KEYS.filter((k) => available.get(k)?.available !== false && available.has(k))
  const historyEntries = HISTORY_KEYS.flatMap((k) => {
    const e = available.get(k)
    return e && e.available !== false ? [e] : []
  })
  const trends = useQuery({ ...metricsRangeQuery({ vdcmId }, trendKeys, HOUR), enabled: trendKeys.length > 0 })
  const groupTitles = useMemo(() => Object.fromEntries((catalogue.data?.groups ?? []).map((g) => [g.key, g.title])), [catalogue.data])

  if (summary.isPending) return <SkeletonRows rows={5} label="Loading the health of the device" />
  if (summary.isError && !summary.data) return <QueryError what="the health of the device" error={summary.error} onRetry={() => void summary.refetch()} />
  const s = summary.data

  return (
    <div className="flex flex-col gap-5">
      {summary.isError && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh. Showing the figures loaded earlier.
        </p>
      )}
      {s.host === null ? (
        <NoData
          title="No host metrics yet"
          description="The monitor has not read the host metrics (:9103) of this device. The figures appear after the first scrape; if they do not, check the Host metrics chip in the header."
        />
      ) : (
        <>
          <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
            <Updated iso={s.observed.host} now={now} zone={zone} stale={s.hostStale} />
            {s.host.os && <span className="text-data text-fg-2">{s.host.os}</span>}
            {s.host.uptimeSeconds !== undefined && <span className="text-data text-fg-2">up {formatSpan(s.host.uptimeSeconds)}</span>}
            {s.lastReboot && (
              <span className="text-data text-fg-2">last reboot seen {formatDateTime(new Date(s.lastReboot.at), zone)}</span>
            )}
          </div>
          <Tiles host={s.host} summary={s} series={trends.data?.series ?? []} trendsReady={trends.data !== undefined} onOpenMetrics={onOpenMetrics} />
          {s.interfaces && s.interfaces.degraded ? (
            <p className="text-state-warning">
              A bond runs on fewer members than configured.{' '}
              {onOpenTab && (
                <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { onOpenTab('interfaces') }}>
                  Open Interfaces
                </button>
              )}
            </p>
          ) : null}
        </>
      )}

      <ApplicationSection vdcmId={vdcmId} />

      <section aria-labelledby="health-events" className="flex flex-col gap-2">
        <h2 id="health-events" className="font-semibold">
          Recent host events
        </h2>
        <EventList events={s.events} zone={zone} empty="No process restart, stop or reboot has been seen on this device." />
        {s.events.length > 0 && onOpenTab && (
          <div>
            <Button onClick={() => { onOpenTab('processes') }}>Open Processes</Button>
          </div>
        )}
      </section>

      {catalogue.isPending ? (
        <SkeletonRows rows={3} label="Loading the history charts" />
      ) : catalogue.isError ? (
        <EmptyState tone="error" title="History unavailable" description={`The metric catalogue could not be loaded: ${catalogue.error.message}. The current figures above are not affected.`} />
      ) : historyEntries.length === 0 ? (
        <EmptyState title="No metric history yet" description="The metrics store has no host samples for this device in the last hour." />
      ) : (
        <History vdcmId={vdcmId} entries={historyEntries} groupTitles={groupTitles} zone={zone} />
      )}
    </div>
  )
}
