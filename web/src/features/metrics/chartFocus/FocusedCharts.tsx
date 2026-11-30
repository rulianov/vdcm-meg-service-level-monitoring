import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useMemo, type ReactNode } from 'react'
import { ApiError } from '@/api/client'
import { timelineQuery } from '@/api/history'
import { serviceMetricsQuery, vdcmMetricsQuery } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { AlarmTimelineSection, EtrGroupFocus } from '@/features/alarmTimeline/AlarmGraphs'
import type { EtrKey } from '@/features/alarmTimeline/etr'
import { HealthBand } from '@/features/history/HealthBand'
import { PageRangeLine, usePageRange } from '@/features/timeWindow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { buildServiceSections, buildVdcmSections, vdcmSlotsOf } from '../explorer/model'
import { deriveSection, type SectionDerived } from '../explorer/panelData'
import { storageKey, useExplorerStored } from '../explorer/state'
import { PanelChart } from '../explorer/SectionView'
import { overviewId } from '../explorer/summary'
import { useSectionsData } from '../explorer/useSectionsData'
import { MetricsBlock } from '../MetricsBlock'
import { useGroupTitles, type useMetricsView } from '../MetricsPanels'
import { OverviewChart, useOverviewModel, useStandbyView } from '../OverviewPanel'
import type { FocusSubject } from './ids'

/**
 * What the page of a chart hands to the code that finds the chart again from the subject and the window: the shared view of the
 * Metrics tabs (window, cursor group, zoom, marker), and the frame to draw the chart in (`stage`) or the notice that there is none.
 */
export interface FocusedProps {
  subject: FocusSubject
  chartId: string
  tab: string | undefined
  view: ReturnType<typeof useMetricsView>
  user: string
  stage: (title: string, children: ReactNode, windowNote?: ReactNode) => ReactNode
  missing: (detail?: string) => ReactNode
}

const timelineSubject = (s: FocusSubject) => ({ kind: s.kind === 'service' ? ('service' as const) : ('vdcm' as const), id: s.id })

/** A catalogue or an answer that failed: the reason, a retry, and for a subject the monitor does not have, "not found". */
function Failure({ error, what, props, retry }: { error: Error; what: string; props: FocusedProps; retry: () => void }) {
  if (error instanceof ApiError && error.status === 404) return <>{props.missing(`This ${props.subject.kind === 'device' ? 'device' : 'service'} does not exist (any more).`)}</>
  return (
    <>
      {props.stage(
        'Chart',
        <EmptyState tone="error" title={`Could not load ${what}`} description={error.message} action={<Button onClick={retry}>Retry</Button>} />,
      )}
    </>
  )
}

const loading = (props: FocusedProps, title = 'Chart') => props.stage(title, <SkeletonRows rows={4} label="Loading the chart" />)

/** The alarm timeline: the section as the tab draws it, with its picker, over the whole height of the window. */
export function FocusedAlarmTimeline(props: FocusedProps) {
  const { view } = props
  return props.stage(
    'Alarm timeline',
    <AlarmTimelineSection subject={timelineSubject(props.subject)} range={view.range} zone={view.zone} syncKey={view.syncKey} onZoom={view.onZoom} storageUser={props.user} marker={view.marker} />,
  )
}

/** One ETR 290 group (P1, P2 or P3) with its chips and notes. */
export function FocusedEtrGroup(props: FocusedProps & { group: EtrKey }) {
  const { view, group } = props
  const title = `ETR 290 ${group.toUpperCase()}`
  return props.stage(
    title,
    <EtrGroupFocus
      group={group}
      missing={props.missing(`The alarm data of this ${props.subject.kind === 'device' ? 'device' : 'service'} has no ${title} group.`)}
      subject={timelineSubject(props.subject)}
      range={view.range}
      zone={view.zone}
      syncKey={view.syncKey}
      onZoom={view.onZoom}
      storageUser={props.user}
      marker={view.marker}
    />,
  )
}

/** One chart of the service overview (every block's line on one chart), from the service's catalogue and its one overview query. */
export function FocusedOverview(props: FocusedProps & { family: string }) {
  if (props.subject.kind !== 'service') return <>{props.missing('The overview charts belong to services.')}</>
  return <ServiceOverviewChart {...props} />
}

function ServiceOverviewChart(props: FocusedProps & { family: string }) {
  const { subject, view, family } = props
  const catalogue = useQuery(serviceMetricsQuery(subject.id))
  const hops = catalogue.data?.hops
  const charted = useMemo(() => hops?.filter((h) => h.metrics.some((m) => m.available !== false)) ?? [], [hops])
  const overview = useOverviewModel(subject.id, charted, view.range)
  const standby = useStandbyView(subject.id, props.user, overview.chain, view.range)
  if (catalogue.isError) return <Failure error={catalogue.error} what="the metric catalogue of this service" props={props} retry={() => void catalogue.refetch()} />
  if (catalogue.isPending || !overview.settled) return <>{loading(props)}</>
  const model = overview.charts.find((c) => overviewId(c.family.id) === props.chartId)
  if (!model) return <>{props.missing(`This service has no overview chart “${family}” in this window.`)}</>
  return props.stage(
    model.family.title,
    <OverviewChart model={model} result={overview.result.data} showStandby={standby.show} view={view} stale={overview.result.isPlaceholderData} focus={undefined} onHide={undefined} />,
  )
}

/** One panel of a section of the Metrics tab, drawn from the section's data as the tab draws it (same lines, colours and filter). */
export function FocusedPanel(props: FocusedProps & { panelId: string }) {
  const { subject, view, panelId } = props
  const isService = subject.kind === 'service'
  const service = useQuery({ ...serviceMetricsQuery(subject.id), enabled: isService })
  const device = useQuery({ ...vdcmMetricsQuery(subject.id), enabled: !isService })
  const titles = useGroupTitles()
  const sections = useMemo(
    () => (service.data ? buildServiceSections(service.data, titles) : device.data ? buildVdcmSections(device.data) : []),
    [service.data, device.data, titles],
  )
  const section = sections.find((s) => s.panels.some((p) => p.id === panelId))
  const open = useMemo(() => new Set(section ? [section.id] : []), [section])
  const asked = useMemo(() => (section ? [section] : []), [section])
  const data = useSectionsData(asked, open, () => (isService ? { serviceId: subject.id } : { vdcmId: subject.id }), view.range)
  // The connection the reader filtered the section to on the tab (kept in the browser, so a new tab knows it).
  const [saved, setSaved] = useExplorerStored(storageKey(props.user, isService ? 'service' : 'vdcm', subject.id))
  const vdcmSlots = useMemo(() => vdcmSlotsOf(sections), [sections])
  const sectionData = section ? data.get(section.id) : undefined
  const wanted = section ? (saved.filter[section.id] ?? null) : null
  const derived = useMemo<SectionDerived | undefined>(() => {
    if (!section || !sectionData || sectionData.status === 'idle') return undefined
    const options = { vdcmSlots, step: sectionData.step }
    const result = deriveSection(section, sectionData.series, { connection: wanted, devices: new Set() }, options)
    // A connection that is gone (the device was reconfigured) filters nothing.
    return wanted !== null && sectionData.status === 'ready' && !result.rows.some((r) => r.key === wanted)
      ? deriveSection(section, sectionData.series, { connection: null, devices: new Set() }, options)
      : result
  }, [section, sectionData, vdcmSlots, wanted])

  const catalogue = isService ? service : device
  if (catalogue.isError) return <Failure error={catalogue.error} what={`the metric catalogue of this ${isService ? 'service' : 'device'}`} props={props} retry={() => void catalogue.refetch()} />
  if (catalogue.isPending) return <>{loading(props)}</>
  if (!section) return <>{props.missing()}</>
  const model = derived?.units.flatMap((u) => [u.main, ...u.shares]).find((m) => m.panel.id === panelId)
  if (!derived || !model || !sectionData) return <>{loading(props, section.panels.find((p) => p.id === panelId)?.title)}</>
  const filterKey = wanted !== null && derived.rows.some((r) => r.key === wanted) ? wanted : null
  return props.stage(
    model.panel.title,
    <PanelChart
      model={model}
      data={sectionData}
      view={view}
      filterKey={filterKey}
      onFilter={(key) => {
        setSaved((prev) => {
          const rest = Object.fromEntries(Object.entries(prev.filter).filter(([k]) => k !== section.id))
          return { ...prev, filter: key === null ? rest : { ...rest, [section.id]: key } }
        })
      }}
    />,
  )
}

/** One catalogue metric of a device (a chart of the Health tab's History), from the device's catalogue. */
export function FocusedMetric(props: FocusedProps & { metricKey: string }) {
  const { subject, view, metricKey } = props
  const isDevice = subject.kind === 'device'
  const catalogue = useQuery({ ...vdcmMetricsQuery(subject.id), enabled: isDevice })
  const entry = useMemo(() => catalogue.data?.groups.flatMap((g) => g.metrics).find((m) => m.key === metricKey), [catalogue.data, metricKey])
  const groupTitles = useMemo(() => Object.fromEntries(catalogue.data?.groups.map((g) => [g.key, g.title]) ?? []), [catalogue.data])
  if (!isDevice) return <>{props.missing('These charts belong to devices.')}</>
  if (catalogue.isError) return <Failure error={catalogue.error} what="the metric catalogue of this device" props={props} retry={() => void catalogue.refetch()} />
  if (catalogue.isPending) return <>{loading(props)}</>
  if (!entry) return <>{props.missing()}</>
  return props.stage(
    entry.title,
    <MetricsBlock subject={{ vdcmId: subject.id }} entries={[entry]} range={view.range} syncKey={view.syncKey} zone={view.zone} onZoom={view.onZoom} groupTitles={groupTitles} groupHeadings={false} />,
  )
}

/** Length of the window the History tab shows when the address has none (the tab's own default, not the Metrics tabs'). */
const HISTORY_SECONDS = 24 * 3600

/** The health band of a service's History tab: its first page of the timeline, in the window of the address (or the tab's 24 h). */
export function FocusedHealthBand(props: FocusedProps) {
  if (props.subject.kind !== 'service') return <>{props.missing('The health band belongs to services.')}</>
  return <ServiceHealthBand {...props} />
}

function ServiceHealthBand(props: FocusedProps) {
  const { subject } = props
  const { preferences } = usePreferences()
  const range = usePageRange({ defaultSeconds: HISTORY_SECONDS })
  // The query of the History tab with no filter: the same key, so a tab that was open has already asked it.
  const list = useInfiniteQuery({
    ...timelineQuery(subject.id, { from: range.from, to: range.to, kind: undefined, severity: undefined, q: undefined }),
    placeholderData: keepPreviousData,
    ...(!range.live && { refetchInterval: false as const }),
  })
  if (list.isError && !list.data) return <Failure error={list.error} what="the health history of this service" props={props} retry={() => void list.refetch()} />
  if (list.isPending) return <>{loading(props, 'Health over the period')}</>
  const bands = list.data.pages[0]?.bands ?? []
  return props.stage(
    'Health over the period',
    bands.length === 0 ? (
      <EmptyState title="No health history in this window" description="The monitor has recorded no state for this service in the chosen window. That is not the same as a healthy service." />
    ) : (
      <HealthBand bands={bands} zone={preferences.timeZone} subject={subject} />
    ),
    <PageRangeLine range={range} />,
  )
}
