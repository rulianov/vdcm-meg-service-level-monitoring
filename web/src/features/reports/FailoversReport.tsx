import { Link } from '@tanstack/react-router'
import type { FailoversReport } from '@/api/history'
import { EmptyState } from '@/components/ui/EmptyState'
import { tagEmpty, useTagFilter } from '@/features/deviceTags'
import { formatCount, formatDateTime, type TimeZoneMode } from '@/lib/format'
import { SortHeader } from './SortHeader'
import { sortRows, useSort } from './sort'

type Key = 'name' | 'failovers' | 'switchBacks' | 'last'

/** Failovers and switch-backs per service, and the events behind them. */
export function FailoversTables({ report, zone }: { report: FailoversReport; zone: TimeZoneMode }) {
  const { sort, toggle } = useSort<Key>({ key: 'failovers', dir: 'desc' })
  const tagFilter = useTagFilter()
  if (report.items.length === 0) {
    return (
      <EmptyState
        tone="ok"
        {...tagEmpty(
          tagFilter,
          {
            title: 'No failovers',
            description: 'No service changed its active leg in this period, as far as the stored path versions show.',
          },
          'No failovers',
          'No service on a device that matches the tag filter changed its active leg in this period.',
        )}
      />
    )
  }
  const rows = sortRows(report.items, sort, (r, k) =>
    k === 'name' ? r.name : k === 'failovers' ? r.failovers : k === 'switchBacks' ? r.switchBacks : r.last,
  )
  return (
    <div className="flex flex-col gap-4">
      <div className="overflow-auto rounded-card border border-line bg-surface print:overflow-visible print:border-0">
        <table className="w-full border-collapse">
          <caption className="sr-only">Failovers and switch-backs per service</caption>
          <thead>
            <tr className="border-b border-line">
              <SortHeader
                label="Service"
                sortKey="name"
                sort={sort}
                onSort={(k) => {
                  toggle(k, 'asc')
                }}
              />
              <SortHeader label="Failovers" sortKey="failovers" sort={sort} onSort={toggle} align="right" />
              <SortHeader label="Switch-backs" sortKey="switchBacks" sort={sort} onSort={toggle} align="right" />
              <SortHeader label="Last" sortKey="last" sort={sort} onSort={toggle} align="right" />
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.serviceId} className="border-b border-line last:border-b-0">
                <th scope="row" className="px-2 py-1.5 text-left font-normal">
                  <Link
                    to="/services/$id"
                    params={{ id: r.serviceId }}
                    search={{ tab: 'history' }}
                    className="text-accent underline-offset-2 hover:underline"
                  >
                    {r.name}
                  </Link>
                </th>
                <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(r.failovers)}</td>
                <td className="num whitespace-nowrap px-2 py-1.5 text-right">{formatCount(r.switchBacks)}</td>
                <td className="num whitespace-nowrap px-2 py-1.5 text-right">
                  {r.last !== null ? formatDateTime(new Date(r.last), zone) : '–'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <section aria-labelledby="failover-events" className="flex flex-col gap-1">
        <h2 id="failover-events" className="section-label">
          Events, newest first
        </h2>
        <ul className="rounded-card border border-line bg-surface print:border-0">
          {report.events.map((e) => (
            <li
              key={`${e.serviceId}-${e.at}-${String(e.stage)}-${e.kind}`}
              className="flex flex-wrap items-baseline gap-x-3 border-b border-line px-3 py-1.5 last:border-b-0"
            >
              <time dateTime={e.at} className="num text-fg-2">
                {formatDateTime(new Date(e.at), zone)}
              </time>
              <span className="font-medium">{e.kind === 'switch_back' ? 'Switch back' : 'Failover'}</span>
              <span>{e.name}</span>
              <span className="text-fg-2">
                stage {e.stage}
                {e.from !== undefined && e.to !== undefined && e.from !== '' && ` · ${e.from} → ${e.to}`}
              </span>
            </li>
          ))}
        </ul>
      </section>
    </div>
  )
}
