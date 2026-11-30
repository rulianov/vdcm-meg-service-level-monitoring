import { Link } from '@tanstack/react-router'
import type { Offender, TopOffendersReport } from '@/api/history'
import { EmptyState } from '@/components/ui/EmptyState'
import { tagEmpty, useTagFilter } from '@/features/deviceTags'
import { formatAvailability, formatDuration } from '@/lib/duration'
import { formatCount } from '@/lib/format'
import { SortHeader } from './SortHeader'
import { sortRows, useSort } from './sort'

type Key = 'name' | 'kind' | 'incidents' | 'outages' | 'downtime' | 'longest' | 'availability'

function value(o: Offender, k: Key): number | string | null {
  switch (k) {
    case 'name':
      return o.name
    case 'kind':
      return o.kind
    case 'incidents':
      return o.incidents
    case 'outages':
      return o.outages
    case 'downtime':
      return o.downtimeSeconds
    case 'longest':
      return o.longestOutageSeconds
    case 'availability':
      return o.availability
  }
}

/** Services and vDCMs with the most incidents or downtime. Only subjects with at least one are listed. */
export function TopOffendersTable({ report }: { report: TopOffendersReport }) {
  const initial: Key = report.by === 'incidents' ? 'incidents' : 'downtime'
  const { sort, toggle } = useSort<Key>({ key: initial, dir: 'desc' })
  const tagFilter = useTagFilter()
  if (report.items.length === 0) {
    return (
      <EmptyState
        tone="ok"
        {...tagEmpty(
          tagFilter,
          { title: 'No offenders', description: 'No service or device had an incident or any downtime in this period.' },
          'No offenders',
          'No service or device that matches the tag filter had an incident or any downtime in this period.',
        )}
      />
    )
  }
  const rows = sortRows(report.items, sort, value)
  const worst = Math.max(1, ...report.items.map((o) => o.downtimeSeconds))
  const head = (key: Key, label: string, align: 'left' | 'right' = 'right') => (
    <SortHeader
      label={label}
      sortKey={key}
      sort={sort}
      onSort={(k) => {
        toggle(k, k === 'name' || k === 'kind' ? 'asc' : 'desc')
      }}
      align={align}
    />
  )
  return (
    <div className="overflow-auto rounded-card border border-line bg-surface print:overflow-visible print:border-0">
      <table className="w-full border-collapse">
        <caption className="sr-only">Services and devices with the most {report.by === 'incidents' ? 'incidents' : 'downtime'}</caption>
        <thead>
          <tr className="border-b border-line">
            {head('name', 'Name', 'left')}
            {head('kind', 'Kind', 'left')}
            {head('incidents', 'Incidents')}
            {head('outages', 'Outages')}
            {head('downtime', 'Downtime')}
            {head('longest', 'Longest outage')}
            {head('availability', 'Availability')}
          </tr>
        </thead>
        <tbody>
          {rows.map((o) => (
            <tr key={`${o.kind}-${o.id}`} className="border-b border-line last:border-b-0">
              <th scope="row" className="min-w-48 px-2 py-1.5 text-left font-normal">
                {o.kind === 'service' ? (
                  <Link
                    to="/services/$id"
                    params={{ id: o.id }}
                    search={{ tab: 'history' }}
                    className="text-accent underline-offset-2 hover:underline"
                  >
                    {o.name}
                  </Link>
                ) : (
                  <Link to="/devices/$id" params={{ id: o.id }} className="text-accent underline-offset-2 hover:underline">
                    {o.name}
                  </Link>
                )}
              </th>
              <td className="px-2 py-1.5 text-fg-2">{o.kind === 'service' ? 'Service' : 'Device'}</td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(o.incidents)}</td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(o.outages)}</td>
              <td className="px-2 py-1.5">
                <span className="flex items-center justify-end gap-2">
                  {/* The bar repeats the number next to it; it is for comparing rows at a glance. */}
                  <span aria-hidden="true" className="h-2 w-24 overflow-hidden rounded-sm bg-raised">
                    <span
                      className="block h-full bg-state-alarm"
                      style={{
                        width: `${String((o.downtimeSeconds / worst) * 100)}%`,
                      }}
                    />
                  </span>
                  <span className="num w-20 text-right">{formatDuration(o.downtimeSeconds)}</span>
                </span>
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                {o.longestOutageSeconds > 0 ? formatDuration(o.longestOutageSeconds) : '–'}
              </td>
              <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatAvailability(o.availability)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
