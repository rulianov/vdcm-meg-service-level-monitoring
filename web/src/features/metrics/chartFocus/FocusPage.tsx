import { Link } from '@tanstack/react-router'
import { ArrowLeft } from 'lucide-react'
import { useMemo, type ReactNode } from 'react'
import { EmptyState } from '@/components/ui/EmptyState'
import { SERVICE_TABS, validateServiceDetailSearch } from '@/features/services/search'
import { DETAIL_TABS, validateDetailSearch } from '@/features/vdcms/search'
import { useSession } from '@/api/session'
import { useMetricsView } from '../MetricsPanels'
import { WindowNote, type AlarmScope } from '../WindowNote'
import { ChartFocusContext, useFocusHeight, type ChartFocusValue } from './context'
import { FocusedAlarmTimeline, FocusedEtrGroup, FocusedHealthBand, FocusedMetric, FocusedOverview, FocusedPanel, type FocusedProps } from './FocusedCharts'
import { isFocusKind, parseChartId, type FocusSubject } from './ids'

/** The tab Back returns to: the one the chart was opened from when it is a tab of the page, else the Metrics tab. */
function backTab(subject: FocusSubject, tab: string | undefined): { id: string; label: string } {
  const tabs: readonly { id: string; label: string }[] = subject.kind === 'service' ? SERVICE_TABS : DETAIL_TABS
  return tabs.find((t) => t.id === tab) ?? tabs.find((t) => t.id === 'metrics') ?? { id: 'metrics', label: 'Metrics' }
}

const LINK = 'inline-flex min-h-7 items-center gap-1.5 rounded-chip px-2 text-accent hover:bg-raised hover:underline focus-visible:outline-2'

/** "Back to Metrics": the page the chart belongs to, with the same time window (the router keeps it in the address). */
export function BackLink({ subject, tab }: { subject: FocusSubject; tab: string | undefined }) {
  const target = backTab(subject, tab)
  const content = (
    <>
      <ArrowLeft aria-hidden="true" className="size-4" />
      Back to {target.label}
    </>
  )
  return subject.kind === 'service' ? (
    <Link to="/services/$id" params={{ id: subject.id }} search={validateServiceDetailSearch({ tab: target.id })} className={LINK}>
      {content}
    </Link>
  ) : (
    <Link to="/devices/$id" params={{ id: subject.id }} search={validateDetailSearch({ tab: target.id })} className={LINK}>
      {content}
    </Link>
  )
}

interface ChartNotFoundProps {
  chartId: string
  /** Absent when the address names no service or device either: Back then goes to Overview. */
  subject: FocusSubject | undefined
  tab?: string | undefined
  /** What was not found, when more is known than the id. */
  detail?: string
}

/** The page of a chart that the address names but the subject does not have (or an address that is no chart at all). */
export function ChartNotFound({ chartId, subject, tab, detail }: ChartNotFoundProps) {
  return (
    <EmptyState
      title="Chart not found"
      description={detail ?? `There is no chart “${chartId}” for this ${subject?.kind === 'device' ? 'device' : 'service'}. The link may be old, or the chart may not have data here any more.`}
      action={subject ? <BackLink subject={subject} tab={tab} /> : <Link to="/" className={LINK}>Go to Overview</Link>}
    />
  )
}

interface FocusStageProps {
  title: string
  subject: FocusSubject
  tab: string | undefined
  scope: AlarmScope
  range: ReturnType<typeof useMetricsView>['range']
  /** What says which window the chart shows, for a chart whose page has a default of its own (the History tab's 24 h). Default: the Metrics tab's line. */
  windowNote?: ReactNode
  children: ReactNode
}

/**
 * The frame of a chart on its page: a Back link, the chart's name, the window it shows in words, and the chart, told that it is in the
 * focus view (large, no Expand button). The charts are the ones the tab draws, from the subject and the window in the address.
 */
export function FocusStage({ title, subject, tab, scope, range, windowNote, children }: FocusStageProps) {
  const height = useFocusHeight()
  const value = useMemo<ChartFocusValue>(() => ({ focused: true, height, title }), [height, title])
  return (
    <div className="flex flex-col gap-3" data-testid="chart-focus-page">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <BackLink subject={subject} tab={tab} />
        <h1 className="min-w-0 text-title font-semibold">{title}</h1>
      </div>
      {windowNote ?? <WindowNote range={range} scope={scope} />}
      <ChartFocusContext.Provider value={value}>{children}</ChartFocusContext.Provider>
    </div>
  )
}

export interface FocusPageProps {
  /** `$kind`, `$id` and `$chartId` of the path, as the router decoded them. */
  kind: string
  id: string
  chartId: string
  /** `?tab=`: where the chart was opened from. */
  tab?: string | undefined
}

/**
 * `/chart/$kind/$id/$chartId`: the focus view of one chart as a page, so that it can be shared and reloaded. The subject and the chart
 * are in the path, the time window (`from`, `to`) and the alarm marker in the search. An address that names no chart says so, with a
 * way back.
 */
export function FocusPage({ kind, id, chartId, tab }: FocusPageProps) {
  const parsed = parseChartId(chartId)
  if (!isFocusKind(kind) || parsed === undefined) {
    return <ChartNotFound chartId={chartId} subject={isFocusKind(kind) ? { kind, id } : undefined} tab={tab} />
  }
  return <FocusBody subject={{ kind, id }} chartId={chartId} parsed={parsed} tab={tab} />
}

function FocusBody({ subject, chartId, parsed, tab }: { subject: FocusSubject; chartId: string; parsed: NonNullable<ReturnType<typeof parseChartId>>; tab: string | undefined }) {
  const scope: AlarmScope = subject.kind === 'service' ? { serviceId: subject.id } : { vdcmId: subject.id }
  const view = useMetricsView(scope)
  const { user } = useSession()
  const props: FocusedProps = {
    subject,
    chartId,
    tab,
    view,
    user: user.username,
    stage: (title, children, windowNote) => (
      <FocusStage title={title} subject={subject} tab={tab} scope={scope} range={view.range} windowNote={windowNote}>
        {children}
      </FocusStage>
    ),
    missing: (detail) => <ChartNotFound chartId={chartId} subject={subject} tab={tab} {...(detail !== undefined && { detail })} />,
  }
  return (
    <>
      {parsed.kind === 'alarm-timeline' && <FocusedAlarmTimeline {...props} />}
      {parsed.kind === 'health-band' && <FocusedHealthBand {...props} />}
      {parsed.kind === 'etr' && <FocusedEtrGroup {...props} group={parsed.group} />}
      {parsed.kind === 'overview' && <FocusedOverview {...props} family={parsed.family} />}
      {parsed.kind === 'panel' && <FocusedPanel {...props} panelId={parsed.panelId} />}
      {parsed.kind === 'metric' && <FocusedMetric {...props} metricKey={parsed.key} />}
      {view.menu}
    </>
  )
}
