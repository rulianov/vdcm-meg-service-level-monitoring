import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Download, Printer } from 'lucide-react'
import { useMemo } from 'react'
import {
  availabilityReportQuery,
  failoversReportQuery,
  GROUP_BYS,
  reportCsvHref,
  topOffendersQuery,
  type GroupBy,
  type ReportParams,
} from '@/api/history'
import { serviceTagsQuery } from '@/api/serviceTags'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { SearchBox } from '@/components/ui/SearchBox'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { Tabs } from '@/components/ui/Tabs'
import { PageRangeLine, useLegacyWindowRewrite, usePageRange } from '@/features/timeWindow'
import { formatDateTime } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { AvailabilityTable } from './AvailabilityReport'
import { FailoversTables } from './FailoversReport'
import './reports.css'
import { legacyPeriodSpec } from './legacyPeriod'
import { DEFAULT_GROUP_BY, DEFAULT_PERIOD_SECONDS, REPORTS, type ReportId, type ReportsSearch } from './search'
import { TopOffendersTable } from './TopOffendersReport'
import { usePrintTheme } from './usePrintTheme'

/** Shown with the availability report grouped by device tag. */
const DEVICE_TAG_GROUPS_NOTE =
  'A device counts in every one of its tags, so the groups can add up to more than the total. Devices without a tag are in Untagged.'

const GROUP_LABEL: Record<GroupBy, string> = {
  service: 'Service',
  tag: 'Service tag',
  deviceTag: 'Device tag',
  haGroup: 'HA group',
  vdcm: 'Device',
}

const linkButton =
  'inline-flex items-center justify-center gap-1.5 rounded-chip border border-line bg-surface px-3 font-medium whitespace-nowrap text-fg hover:bg-raised'

interface ReportsPageProps {
  search: ReportsSearch
  onSearchChange: (next: ReportsSearch) => void
}

/** Reports (docs/UI_DESIGN.md §4.10): availability, top offenders and failovers, with CSV and a print view. */
export function ReportsPage({ search, onSearchChange }: ReportsPageProps) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(60_000)
  const printing = usePrintTheme()
  const report: ReportId = search.report ?? 'availability'
  const groupBy: GroupBy = search.groupBy ?? DEFAULT_GROUP_BY
  // An old link (`period=7d`) is read as the window it stood for and rewritten to the shared window once.
  const legacy = useMemo(
    () => (search.period === undefined ? undefined : { drop: ['period'], spec: legacyPeriodSpec(search.period, now.getTime()) }),
    [search.period, now],
  )
  useLegacyWindowRewrite(legacy)
  const range = usePageRange({ defaultSeconds: DEFAULT_PERIOD_SECONDS, legacy: legacy?.spec })
  const params: ReportParams = {
    from: range.from,
    to: range.to,
    groupBy,
    by: search.by === 'incidents' ? 'incidents' : 'downtime',
    tag: search.tag,
    q: search.q,
    includeMaintenance: search.maint === 'on',
    unknownAsDown: search.unk === 'on',
  }
  const set = (patch: Partial<ReportsSearch>) => {
    onSearchChange({ ...search, ...patch })
  }
  const serviceTags = useQuery(serviceTagsQuery())
  const availability = useQuery({
    ...availabilityReportQuery(params),
    placeholderData: keepPreviousData,
    enabled: report === 'availability',
  })
  const offenders = useQuery({
    ...topOffendersQuery(params),
    placeholderData: keepPreviousData,
    enabled: report === 'top-offenders',
  })
  const failovers = useQuery({
    ...failoversReportQuery(params),
    placeholderData: keepPreviousData,
    enabled: report === 'failovers',
  })
  const active = report === 'availability' ? availability : report === 'top-offenders' ? offenders : failovers
  const notes = active.data?.notes ?? []
  // The report of the previous window stays on screen, dimmed, while the new one is computed.
  const refreshing = active.isPlaceholderData
  const label = REPORTS.find((r) => r.id === report)?.label ?? report

  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-3">
      <h1 id="page-title" className="text-title font-semibold print:hidden">
        Reports
      </h1>
      <PageRangeLine range={range} className="print:hidden" />
      <Tabs
        label="Reports"
        tabs={REPORTS}
        value={report}
        onChange={(id) => {
          set({ report: id === 'availability' ? undefined : id })
        }}
      >
        <div className="flex flex-col gap-2 print:hidden">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
            {report === 'availability' && (
              <label className="inline-flex items-center gap-1.5 text-fg-2">
                Group by
                <select
                  value={groupBy}
                  onChange={(e) => {
                    set({
                      groupBy: e.target.value === DEFAULT_GROUP_BY ? undefined : (e.target.value as ReportsSearch['groupBy']),
                    })
                  }}
                  className="rounded-chip border border-line bg-surface px-2 py-0.5 text-fg hover:bg-raised"
                >
                  {GROUP_BYS.map((g) => (
                    <option key={g} value={g}>
                      {GROUP_LABEL[g]}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {report === 'top-offenders' && (
              <label className="inline-flex items-center gap-1.5 text-fg-2">
                Rank by
                <select
                  value={search.by ?? 'downtime'}
                  onChange={(e) => {
                    set({
                      by: e.target.value === 'incidents' ? 'incidents' : undefined,
                    })
                  }}
                  className="rounded-chip border border-line bg-surface px-2 py-0.5 text-fg hover:bg-raised"
                >
                  <option value="downtime">Downtime</option>
                  <option value="incidents">Incident count</option>
                </select>
              </label>
            )}
            <SearchBox
              value={search.q ?? ''}
              onCommit={(q) => {
                set({ q: q === '' ? undefined : q })
              }}
              label="Filter by name"
              placeholder="Filter by name…"
            />
            <SearchBox
              value={search.tag ?? ''}
              onCommit={(tag) => {
                set({ tag: tag === '' ? undefined : tag })
              }}
              label="Filter by service tag"
              suggestions={serviceTags.data?.map((t) => t.tag)}
              placeholder="Service tag…"
            />
            {report !== 'failovers' && (
              <>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={search.maint === 'on'}
                    onChange={(e) => {
                      set({ maint: e.target.checked ? 'on' : undefined })
                    }}
                  />
                  Count maintenance as available
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={search.unk === 'on'}
                    onChange={(e) => {
                      set({ unk: e.target.checked ? 'on' : undefined })
                    }}
                  />
                  Count UNKNOWN as down
                </label>
              </>
            )}
            <span className="ml-auto flex items-center gap-2">
              <a className={linkButton} style={{ minHeight: 'calc(var(--row-h) - 4px)' }} href={reportCsvHref(report, params)} download>
                <Download className="size-4" aria-hidden="true" />
                Download CSV
              </a>
              {report === 'failovers' && (
                <a
                  className={linkButton}
                  style={{ minHeight: 'calc(var(--row-h) - 4px)' }}
                  href={reportCsvHref(report, params, '&view=events')}
                  download
                >
                  <Download className="size-4" aria-hidden="true" />
                  CSV of events
                </a>
              )}
              <Button
                onClick={() => {
                  window.print()
                }}
              >
                <Printer className="size-4" aria-hidden="true" />
                Print / PDF
              </Button>
            </span>
          </div>
        </div>

        <div
          data-print-root
          data-theme={printing ? 'light' : undefined}
          aria-busy={refreshing}
          className={`flex flex-col gap-3 bg-canvas text-fg ${refreshing ? 'opacity-60' : ''}`}
        >
          <header className="hidden print:block">
            <h1 className="text-title font-semibold">{label} report</h1>
            <p>
              {formatDateTime(new Date(range.fromMs), zone)} to {range.live ? 'now' : formatDateTime(new Date(range.toMs), zone)}. Generated{' '}
              {formatDateTime(now, zone)}.
              {report === 'availability' && ` Grouped by ${GROUP_LABEL[groupBy]}.`}
            </p>
          </header>
          <p className="text-data text-fg-2 print:hidden">
            {label}. Availability counts OK and WARNING time as available and ALARM as down;
            {search.maint === 'on' ? ' maintenance counts as available' : ' maintenance'}
            {search.maint === 'on' ? '' : ' is left out'}
            {search.unk === 'on' ? ', UNKNOWN counts as down.' : ', and UNKNOWN is left out and shown on its own.'}
          </p>

          {active.isPending ? (
            <SkeletonRows rows={8} label={`Loading the ${label.toLowerCase()} report`} />
          ) : active.isError ? (
            <QueryError what={`the ${label.toLowerCase()} report`} error={active.error} onRetry={() => void active.refetch()} />
          ) : report === 'availability' && availability.data ? (
            <AvailabilityTable report={availability.data} zone={zone} />
          ) : report === 'top-offenders' && offenders.data ? (
            <TopOffendersTable report={offenders.data} />
          ) : failovers.data ? (
            <FailoversTables report={failovers.data} zone={zone} />
          ) : null}

          {report === 'availability' && groupBy === 'deviceTag' && (
            <p className="text-data text-fg-2">{DEVICE_TAG_GROUPS_NOTE}</p>
          )}
          {notes.map((n) => (
            <p key={n} className="text-data text-fg-2">
              {n}
            </p>
          ))}
        </div>
      </Tabs>
    </section>
  )
}
