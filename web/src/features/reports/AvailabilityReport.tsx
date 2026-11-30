import { Link } from '@tanstack/react-router'
import type { AvailabilityReport, AvailabilityRow, GroupBy } from '@/api/history'
import { EmptyState } from '@/components/ui/EmptyState'
import { tagEmpty, useTagFilter } from '@/features/deviceTags'
import { alarmName } from '@/features/alarms/parts'
import { formatAvailability, formatDuration } from '@/lib/duration'
import { formatCount, formatDateTime, type TimeZoneMode } from '@/lib/format'
import { SortHeader } from './SortHeader'
import { sortRows, useSort } from './sort'

type Key =
  'name' | 'availability' | 'outages' | 'outage' | 'mttr' | 'longest' | 'failovers' | 'unknown' | 'maintenance' | 'unmonitored' | 'coverage'

function value(r: AvailabilityRow, k: Key): number | string | null {
  switch (k) {
    case 'name':
      return r.name
    case 'availability':
      return r.availability
    case 'outages':
      return r.outages
    case 'outage':
      return r.outageSeconds
    case 'mttr':
      return r.mttrSeconds
    case 'longest':
      return r.longestOutageSeconds
    case 'failovers':
      return r.failovers
    case 'unknown':
      return r.unknownSeconds
    case 'maintenance':
      return r.maintenanceSeconds
    case 'unmonitored':
      return r.unmonitoredSeconds
    case 'coverage':
      return r.coverage
  }
}

const GROUP_LABEL: Record<GroupBy, string> = {
  service: 'Service',
  tag: 'Service tag',
  deviceTag: 'Device tag',
  haGroup: 'HA group',
  vdcm: 'Device',
}

/** The availability figure, or why there is none. A service without history never reads 100 %. */
function Availability({ row, zone }: { row: AvailabilityRow; zone: TimeZoneMode }) {
  if (!row.hasData) {
    return (
      <span className="text-fg-2">
        No history yet
        <span className="block text-data">
          {row.collectingSince !== null ? (
            <>
              collecting since <time dateTime={row.collectingSince}>{formatDateTime(new Date(row.collectingSince), zone)}</time>
            </>
          ) : (
            'nothing recorded'
          )}
        </span>
      </span>
    )
  }
  return (
    <span>
      <span className="num font-semibold">{formatAvailability(row.availability)}</span>
      {row.coverage < 0.995 && (
        <span
          className="block text-data text-fg-2"
          title="Part of the period was not monitored: the monitor was not collecting yet, or was stopped"
        >
          covers {row.coverage > 0 && row.coverage < 0.01 ? '<1' : Math.floor(row.coverage * 100)} % of the period
        </span>
      )}
    </span>
  )
}

function Incidents({ row }: { row: AvailabilityRow }) {
  if (row.incidents === 0) return <span className="text-fg-muted">–</span>
  return (
    <span className="flex flex-col">
      <span className="text-fg-2">
        {row.incidents} {row.incidents === 1 ? 'incident' : 'incidents'}
      </span>
      {row.worstIncidents.map((i) => (
        <span key={i.id} className="text-data" title={`${i.severity}, opened ${i.openedAt}`}>
          {alarmName(i.title)} <span className="num text-fg-2">{formatDuration(i.durationSeconds)}</span>
        </span>
      ))}
    </span>
  )
}

interface AvailabilityTableProps {
  report: AvailabilityReport
  zone: TimeZoneMode
}

export function AvailabilityTable({ report, zone }: AvailabilityTableProps) {
  const { sort, toggle } = useSort<Key>({ key: 'availability', dir: 'asc' })
  const tagFilter = useTagFilter()
  const rows = sortRows(report.items, sort, value)
  if (report.items.length === 0) {
    return (
      <EmptyState
        {...tagEmpty(
          tagFilter,
          { title: 'Nothing to report', description: 'No service, tag, HA group or device matches these filters, or none exists yet.' },
          'Nothing to report',
          'Nothing that matches the tag filter also matches these filters.',
        )}
      />
    )
  }
  const onSort = (k: Key) => {
    toggle(k, k === 'name' ? 'asc' : k === 'availability' || k === 'coverage' ? 'asc' : 'desc')
  }
  const grouped = report.groupBy === 'tag' || report.groupBy === 'deviceTag' || report.groupBy === 'haGroup'
  const header = (key: Key, label: string, title?: string) => (
    <SortHeader key={key} label={label} sortKey={key} sort={sort} onSort={onSort} align={key === 'name' ? 'left' : 'right'} title={title} />
  )
  return (
    <div className="overflow-auto rounded-card border border-line bg-surface print:overflow-visible print:border-0">
      <table className="w-full border-collapse">
        <caption className="sr-only">Availability per {GROUP_LABEL[report.groupBy]}, worst first</caption>
        <thead>
          <tr className="border-b border-line align-bottom">
            {header('name', GROUP_LABEL[report.groupBy])}
            {grouped && (
              <th scope="col" className="section-label px-2 py-1.5 text-right font-medium">
                Services
              </th>
            )}
            {header('availability', 'Availability', 'Available time (OK and WARNING) over available plus ALARM time')}
            {header('outages', 'Outages', 'Outages that started in the period')}
            {header('outage', 'Outage time', 'Total time in ALARM')}
            {header('mttr', 'MTTR', 'Mean time to restore, over outages that ended in the period')}
            {header('longest', 'Longest')}
            {header('failovers', 'Failovers')}
            {header('unknown', 'Unknown', 'Time the state could not be told')}
            {header('maintenance', 'Maint.', 'Time inside maintenance windows')}
            {header('unmonitored', 'Not monitored', 'Time the monitor was not collecting')}
            <th scope="col" className="section-label px-2 py-1.5 text-left font-medium">
              Worst incidents
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.key} className="border-b border-line align-top last:border-b-0">
              <th scope="row" className="min-w-48 px-2 py-1.5 text-left font-normal">
                {r.serviceId !== undefined ? (
                  <Link
                    to="/services/$id"
                    params={{ id: r.serviceId }}
                    search={{ tab: 'history' }}
                    className="text-accent underline-offset-2 hover:underline"
                  >
                    {r.name}
                  </Link>
                ) : r.vdcmId !== undefined ? (
                  <Link to="/devices/$id" params={{ id: r.vdcmId }} className="text-accent underline-offset-2 hover:underline">
                    {r.name}
                  </Link>
                ) : (
                  r.name
                )}
                {r.vdcms !== undefined && r.vdcms.length > 0 && (
                  <span className="block text-data text-fg-2">{r.vdcms.join(' › ')}</span>
                )}
              </th>
              {grouped && <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(r.count)}</td>}
              <td className="px-2 py-1.5 text-right">
                <Availability row={r} zone={zone} />
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(r.outages)}</td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{r.hasData ? formatDuration(r.outageSeconds) : '–'}</td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {r.mttrSeconds !== null ? formatDuration(r.mttrSeconds) : '–'}
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {r.longestOutageSeconds > 0 ? formatDuration(r.longestOutageSeconds) : '–'}
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(r.failovers)}</td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {r.unknownSeconds > 0 ? formatDuration(r.unknownSeconds) : '–'}
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {r.maintenanceSeconds > 0 ? formatDuration(r.maintenanceSeconds) : '–'}
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {r.unmonitoredSeconds > 0 ? formatDuration(r.unmonitoredSeconds) : '–'}
              </td>
              <td className="px-2 py-1.5">
                <Incidents row={r} />
              </td>
            </tr>
          ))}
        </tbody>
        <tfoot>
          <tr className="border-t border-line align-top font-medium">
            <th scope="row" className="px-2 py-1.5 text-left">
              All ({formatCount(report.totals.count)})
            </th>
            {grouped && <td />}
            <td className="px-2 py-1.5 text-right">
              <Availability row={report.totals} zone={zone} />
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(report.totals.outages)}</td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.hasData ? formatDuration(report.totals.outageSeconds) : '–'}
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.mttrSeconds !== null ? formatDuration(report.totals.mttrSeconds) : '–'}
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.longestOutageSeconds > 0 ? formatDuration(report.totals.longestOutageSeconds) : '–'}
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(report.totals.failovers)}</td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.unknownSeconds > 0 ? formatDuration(report.totals.unknownSeconds) : '–'}
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.maintenanceSeconds > 0 ? formatDuration(report.totals.maintenanceSeconds) : '–'}
            </td>
            <td className="num whitespace-nowrap px-2 py-1.5 text-right">
              {report.totals.unmonitoredSeconds > 0 ? formatDuration(report.totals.unmonitoredSeconds) : '–'}
            </td>
            <td className="px-2 py-1.5">
              <Incidents row={report.totals} />
            </td>
          </tr>
        </tfoot>
      </table>
    </div>
  )
}
