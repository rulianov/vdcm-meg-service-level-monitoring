import { useQuery } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { alarmTimelineQuery } from '@/api/alarmTimeline'
import { metricsCatalogueQuery, serviceMetricsQuery, vdcmMetricsQuery } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useSession } from '@/api/session'
import { AlarmTimelineSection, EtrSection } from '@/features/alarmTimeline/AlarmGraphs'
import { useSharedMetricsRange } from '@/features/timeWindow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { FocusSubject } from './chartFocus/ids'
import { buildStrip, resolveTarget, type CellKind, type StripRow, type StripTarget } from './chainStrip'
import { ChainStrip } from './ChainStripView'
import { Explorer, type RevealRequest } from './explorer/Explorer'
import { buildServiceSections, buildVdcmSections } from './explorer/model'
import { storageKey } from './explorer/state'
import { overviewId, type SummaryApi } from './explorer/summary'
import { prefsKey, visibilityKey } from './explorer/visibility'
import { FOCUS_MS, type FocusRequest } from './focus'
import { useIncidentMenu } from './IncidentMenu'
import { markerFromSearch } from './marker'
import { OverviewSection, useOverviewModel, useStandbyView } from './OverviewPanel'
import { blocksWithOpenAlarm } from './overview'
import { zoomRange } from './range'
import { MarkerNote, WindowNote, type AlarmScope } from './WindowNote'

function Unavailable({ what, onRetry, detail }: { what: string; onRetry: () => void; detail?: string }) {
  return (
    <EmptyState
      tone="error"
      title="History unavailable"
      description={detail ?? `The monitor could not load ${what}. Live states and alarms are not affected.`}
      action={<Button onClick={onRetry}>Retry</Button>}
    />
  )
}

function PartialNote({ warnings }: { warnings: readonly string[] | undefined }) {
  return (
    <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
      The metrics store could not be fully checked, so some charts may be empty.
      {warnings && warnings.length > 0 && <> {warnings.join(' ')}</>}
    </p>
  )
}

/**
 * Shared state of a metrics tab: the time range, the cursor group, the zoom handler and the marks.
 *
 * The range is the shared window of the URL (`useSharedMetricsRange`, docs/UI_DESIGN.md "Global time window"): a live window
 * is a sliding preset that polls, a frozen one a custom range that does not, none the default last hour. The header pill is
 * the one control that sets it; a drag-zoom on any chart pushes the zoomed span as a frozen window, so Back undoes it.
 * `range` is read by the overview, the alarm graphs and the explorer's queries. `subject` says whose charts these are, for the
 * focus view's own page. `marker` is the alarm of "Jump to this
 * alarm's time" (`at` and `alarm` in the URL); `onIncidentClick` and `menu` are the popover of a click on an incident mark.
 */
export function useMetricsView(scope: AlarmScope) {
  const { preferences } = usePreferences()
  const { range, setRange } = useSharedMetricsRange()
  const search = useSearch({ strict: false })
  const marker = useMemo(() => markerFromSearch(search.at, search.alarm), [search.at, search.alarm])
  const { onIncidentClick, menu } = useIncidentMenu(scope)
  const syncKey = `metrics-${useId()}`
  const onZoom = (from: number, to: number) => {
    const zoomed = zoomRange(from, to)
    if (zoomed) setRange(zoomed)
  }
  const subject = useMemo<FocusSubject>(() => (scope.serviceId !== undefined ? { kind: 'service', id: scope.serviceId } : { kind: 'device', id: scope.vdcmId }), [scope.serviceId, scope.vdcmId])
  return { range, syncKey, onZoom, zone: preferences.timeZone, marker, onIncidentClick, menu, subject }
}

export function useGroupTitles(): Record<string, string> {
  const { data } = useQuery(metricsCatalogueQuery())
  return Object.fromEntries(data?.groups.map((g) => [g.key, g.title]) ?? [])
}

/** The metrics a strip cell is about, to find the section that draws it when no overview chart does. */
const CELL_METRICS: Record<CellKind, string[]> = {
  bitrate: ['input.ts_bitrate', 'output.ts_bitrate'],
  cc: ['input.cc_errors'],
  fec: ['fec.missing_post', 'fec.missing_pre'],
  link: ['srt.rtt', 'rist.rtt', 'zixi.rtt'],
  status: [],
}

interface ServiceMetricsPanelProps {
  serviceId: string
  /** The block picked in the Path tab (an entity or block id): its sections start open (UI_DESIGN §4.3). */
  selectedId?: string | undefined
  onClearSelection?: () => void
}

/**
 * Metrics tab of a service: a sticky toolbar (the window in words, search, chips), an outline, and below it the Summary (the signal-chain
 * strip, the overview of comparable metrics, the alarm graphs) and one fold-out section for each protocol and direction
 * (`features/metrics/explorer`). The strip sits in the Summary, so the overview model, the open alarms and the click that
 * ties a strip cell to a chart are held here, above both.
 */
export function ServiceMetricsPanel({ serviceId, selectedId, onClearSelection }: ServiceMetricsPanelProps) {
  const view = useMetricsView({ serviceId })
  const titles = useGroupTitles()
  const catalogue = useQuery(serviceMetricsQuery(serviceId))
  const { user } = useSession()
  const subject = { kind: 'service', id: serviceId } as const

  const hops = catalogue.data?.hops
  const charted = useMemo(() => hops?.filter((h) => h.metrics.some((m) => m.available !== false)) ?? [], [hops])
  const silent = (hops ?? []).filter((h) => !h.metrics.some((m) => m.available !== false))
  const sections = useMemo(() => (catalogue.data ? buildServiceSections(catalogue.data, titles) : []), [catalogue.data, titles])
  const overview = useOverviewModel(serviceId, charted, view.range)
  const standby = useStandbyView(serviceId, user.username, overview.chain, view.range)
  // The sections open or rise on the open alarms of their blocks, and the strip shows them: the alarm graphs' own query (same key, one request).
  const timeline = useQuery(alarmTimelineQuery(subject, view.range))
  const intervals = timeline.data?.intervals
  const alarmed = useMemo(() => blocksWithOpenAlarm(intervals ?? []), [intervals])

  const answer = overview.result.data
  const rows = useMemo(
    () => buildStrip({ chain: overview.chain, lineSets: overview.lineSets, step: answer?.step ?? 60, windowTo: answer?.window.to ?? 0, intervals }),
    [overview.chain, overview.lineSets, answer, intervals],
  )
  // Rows need two blocks and a comparable metric to say more than the sections do; on a single block the strip would repeat them.
  const stripShown = catalogue.isSuccess && overview.planned && (rows.length > 0 || !overview.settled)

  const [focus, setFocus] = useState<FocusRequest | undefined>(undefined)
  const [reveal, setReveal] = useState<RevealRequest | undefined>(undefined)
  const tokens = useRef(0)
  useEffect(() => {
    if (!focus) return
    const timer = setTimeout(() => {
      setFocus(undefined)
    }, FOCUS_MS)
    return () => {
      clearTimeout(timer)
    }
  }, [focus])
  const drawn = (family: string, entityId: string) =>
    overview.charts.some((c) => c.family.id === family && c.lines.some((l) => l.entityId === entityId && (l.carrying || standby.show)))
  const targetOf = (kind: CellKind, entityId: string): StripTarget => resolveTarget(kind, entityId, drawn)
  const pick = (row: StripRow, kind: CellKind, target: StripTarget) => {
    tokens.current += 1
    // No overview chart draws it: the explorer opens the section that does and shows the chart.
    if (target.kind === 'section') setReveal({ token: tokens.current, entityId: row.entityId, metrics: CELL_METRICS[kind] })
    else setFocus({ token: tokens.current, entityId: row.entityId, target })
  }

  const showOverview = charted.length > 0 && overview.planned && (overview.shown || !overview.settled || overview.result.isError)
  const summary = (api: SummaryApi) => (
    <>
      {stripShown && (
        <ChainStrip
          id={`${view.syncKey}-chain`}
          rows={rows}
          loading={!overview.settled}
          failed={overview.result.isError && !overview.result.data}
          stale={overview.result.isPlaceholderData}
          targetOf={targetOf}
          onPick={pick}
        />
      )}
      <AlarmTimelineSection subject={subject} range={view.range} zone={view.zone} syncKey={view.syncKey} onZoom={view.onZoom} storageUser={user.username} marker={view.marker} />
      <EtrSection subject={subject} range={view.range} zone={view.zone} syncKey={view.syncKey} onZoom={view.onZoom} storageUser={user.username} marker={view.marker} />
      {showOverview && <OverviewSection model={overview} view={view} standby={standby} focus={focus} hidden={api.hidden} onHide={api.hide} open={api.overviewOpen} onOpenChange={api.setOverviewOpen} />}
    </>
  )

  // The overview charts this service has (for the Hidden list): the families with enough lines, whether hidden or not.
  const summaryCharts = useMemo(() => overview.charts.map((c) => ({ id: overviewId(c.family.id), title: c.family.title })), [overview.charts])

  const selectedShown = selectedId !== undefined && sections.some((s) => s.blockIds.has(selectedId))
  const notes = catalogue.data && (
    <>
      {catalogue.data.partial && <PartialNote warnings={catalogue.data.warnings} />}
      {selectedShown && onClearSelection && (
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-fg-2">
          <span>The sections of the block picked in Path are open.</span>
          <Button onClick={onClearSelection}>Clear the block picked in Path</Button>
        </div>
      )}
      {sections.length > 0 && silent.length > 0 && <p className="text-data text-fg-2">No metric history yet for: {silent.map((h) => h.entity.label).join(', ')}.</p>}
    </>
  )

  let empty
  if (catalogue.isError) {
    empty = <Unavailable what="the metric catalogue of this service" onRetry={() => void catalogue.refetch()} detail={catalogue.error.message} />
  } else {
    empty = (
      <EmptyState
        title="No metric history yet"
        description={hops?.length === 0 ? 'No block of this service offers metrics.' : 'The metrics store has no samples for the blocks of this service in the last hour.'}
      />
    )
  }

  return (
    <>
      <Explorer
        sections={sections}
        storage={storageKey(user.username, 'service', serviceId)}
        visibilityStorage={visibilityKey(user.username, 'service', serviceId)}
        prefsStorage={prefsKey(user.username)}
        summaryCharts={summaryCharts}
        subject={() => ({ serviceId })}
        view={view}
        alarmed={alarmed}
        selectedId={selectedId}
        rangeControl={<WindowNote range={view.range} scope={{ serviceId }} />}
        banner={view.marker && <MarkerNote marker={view.marker} range={view.range} />}
        summary={summary}
        empty={empty}
        notes={notes}
        reveal={reveal}
        {...(catalogue.isPending && { loading: <SkeletonRows rows={4} label="Loading metrics" /> })}
      />
      {view.menu}
    </>
  )
}

/**
 * Metrics tab of a vDCM: the same shell with the host and application sections (Network, CPU and load, Memory, Disk,
 * Time sync, Processes, Application, ...) from `GET /vdcms/{id}/metrics`.
 */
export function VdcmMetricsPanel({ vdcmId }: { vdcmId: string }) {
  const view = useMetricsView({ vdcmId })
  const catalogue = useQuery(vdcmMetricsQuery(vdcmId))
  const { user } = useSession()
  const subject = { kind: 'vdcm', id: vdcmId } as const
  const sections = useMemo(() => (catalogue.data ? buildVdcmSections(catalogue.data) : []), [catalogue.data])
  const noAlarms = useMemo(() => new Set<string>(), [])

  const summary = (
    <>
      {catalogue.data && (
        <p className="text-fg-2">
          Source of every metric chart below: <span className="font-medium text-fg" data-testid="vdcm-source">{catalogue.data.vdcm.vdcmName}</span>
        </p>
      )}
      <AlarmTimelineSection subject={subject} range={view.range} zone={view.zone} syncKey={view.syncKey} onZoom={view.onZoom} storageUser={user.username} marker={view.marker} />
      <EtrSection subject={subject} range={view.range} zone={view.zone} syncKey={view.syncKey} onZoom={view.onZoom} storageUser={user.username} marker={view.marker} />
    </>
  )

  return (
    <>
      <Explorer
        sections={sections}
        storage={storageKey(user.username, 'vdcm', vdcmId)}
        visibilityStorage={visibilityKey(user.username, 'vdcm', vdcmId)}
        prefsStorage={prefsKey(user.username)}
        subject={() => ({ vdcmId })}
        view={view}
        alarmed={noAlarms}
        rangeControl={<WindowNote range={view.range} scope={{ vdcmId }} />}
        banner={view.marker && <MarkerNote marker={view.marker} range={view.range} />}
        summary={summary}
        summaryNote="Alarms of this device over the range"
        notes={catalogue.data?.partial ? <PartialNote warnings={catalogue.data.warnings} /> : undefined}
        empty={
          catalogue.isError ? (
            <Unavailable what="the metric catalogue of this device" onRetry={() => void catalogue.refetch()} detail={catalogue.error.message} />
          ) : (
            <EmptyState title="No metric history yet" description="The metrics store has no host or application samples for this device in the last hour." />
          )
        }
        {...(catalogue.isPending && { loading: <SkeletonRows rows={4} label="Loading metrics" /> })}
      />
      {view.menu}
    </>
  )
}
