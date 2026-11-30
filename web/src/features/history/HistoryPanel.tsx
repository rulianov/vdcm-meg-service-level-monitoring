import { keepPreviousData, useInfiniteQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { TIMELINE_KINDS, timelineQuery, type TimelineItem } from '@/api/history'
import type { MetricsRange } from '@/api/metrics'
import { flatten } from '@/api/readApi'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { QueryError } from '@/components/ui/QueryError'
import { SearchBox } from '@/components/ui/SearchBox'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { asHealth } from '@/domain/health'
import { SEVERITIES, asSeverity } from '@/domain/severity'
import { formatDuration } from '@/lib/duration'
import { formatCount, formatDateTime, type TimeZoneMode } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { HealthBand } from './HealthBand'
import { PageRangeLine, usePageRange } from '@/features/timeWindow'

const KIND_LABEL: Record<string, string> = {
  state: 'Health',
  incident: 'Incident',
  alarm: 'Alarm',
  failover: 'Failover',
  config_change: 'Configuration',
  maintenance: 'Maintenance',
  notification: 'Notification',
  ack: 'Acknowledgement',
}

const FILTERS: readonly FilterDef[] = [
  {
    kind: 'select',
    id: 'kind',
    label: 'Kind',
    options: TIMELINE_KINDS.map((k) => ({
      value: k,
      label: KIND_LABEL[k] ?? k,
    })),
  },
  {
    kind: 'select',
    id: 'severity',
    label: 'Severity',
    options: SEVERITIES.map((s) => ({ value: s, label: s })),
  },
]

/** Length of the window the tab shows when the URL has none. */
const DEFAULT_SECONDS = 24 * 3600
/** The window of that default as a range, for the link to the page of the health band when the address has none. */
const DEFAULT_RANGE: MetricsRange = { kind: 'preset', id: '24h', seconds: DEFAULT_SECONDS }

interface HistoryPanelProps {
  serviceId: string
  onOpenAlarm: (alarmId: string) => void
}

function Item({ item, zone, onOpenAlarm }: { item: TimelineItem; zone: TimeZoneMode; onOpenAlarm: (id: string) => void }) {
  const sub = item.sub?.replaceAll('_', ' ')
  return (
    <li className="grid grid-cols-[11rem_7.5rem_1fr] items-baseline gap-x-3 border-b border-line px-3 py-1.5 last:border-b-0">
      <time dateTime={item.at} className="num text-fg-2">
        {formatDateTime(new Date(item.at), zone)}
      </time>
      <span className="section-label">{KIND_LABEL[item.kind] ?? item.kind}</span>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
        {item.kind === 'state' && item.sub === 'service' && item.state !== undefined && <StateBadge state={asHealth(item.state)} />}
        {item.kind === 'alarm' && item.severity !== undefined && <SeverityChip severity={asSeverity(item.severity)} />}
        {item.alarmId !== undefined && item.kind === 'alarm' ? (
          <button
            type="button"
            onClick={() => {
              onOpenAlarm(item.alarmId as string)
            }}
            className="text-left text-accent underline-offset-2 hover:underline"
          >
            {item.title}
          </button>
        ) : (
          <span className="font-medium">{item.title}</span>
        )}
        {sub !== undefined && item.kind !== 'state' && <span className="text-fg-2">{sub}</span>}
        {item.kind === 'state' && item.until !== undefined && (
          <span className="text-fg-2">for {formatDuration((Date.parse(item.until) - Date.parse(item.at)) / 1000)}</span>
        )}
        {item.vdcmName !== undefined && item.vdcmId !== undefined && item.kind !== 'state' && (
          <Link to="/devices/$id" params={{ id: item.vdcmId }} className="text-accent underline-offset-2 hover:underline">
            {item.vdcmName}
          </Link>
        )}
        {item.entity !== undefined && <span className="text-fg-2">› {item.entity}</span>}
        {item.detail !== undefined && item.detail !== '' && <span className="text-fg-2">{item.detail}</span>}
        {item.actor !== undefined && item.actor !== '' && item.actor !== 'system' && <span className="text-fg-2">by {item.actor}</span>}
      </div>
    </li>
  )
}

/**
 * The History tab (docs/UI_DESIGN.md §4.3): the health of the service over a period as a band, and every
 * event that explains it, newest first. Before the monitor has recorded anything the tab says so, and
 * says since when it is collecting, instead of showing a healthy service.
 */
export function HistoryPanel({ serviceId, onOpenAlarm }: HistoryPanelProps) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  // The period is the shared window of the top bar; the start of a sliding window is rounded down (lib/timeWindow/apiRange.ts)
  // so the query, and the pages loaded with "Load more", stay put.
  const range = usePageRange({ defaultSeconds: DEFAULT_SECONDS })
  const [filters, setFilters] = useState<FilterValue>({})
  const [q, setQ] = useState('')
  const filter = {
    from: range.from,
    to: range.to,
    kind: filters.kind,
    severity: filters.severity,
    q: q === '' ? undefined : q,
  }
  const list = useInfiniteQuery({
    ...timelineQuery(serviceId, filter),
    placeholderData: keepPreviousData,
    // A frozen window is history: nothing to poll for.
    ...(!range.live && { refetchInterval: false as const }),
  })
  const items = useMemo(() => flatten(list.data), [list.data])
  const first = list.data?.pages[0]
  const filtered = (filters.kind?.length ?? 0) + (filters.severity?.length ?? 0) > 0 || q !== ''

  return (
    <div className="flex flex-col gap-3">
      <PageRangeLine range={range} />

      {list.isError && !first ? (
        <QueryError what="the history" error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isPending ? (
        <SkeletonRows rows={6} label="Loading history" />
      ) : (
        <>
          <CollectingNote
            since={first?.collectingSince ?? null}
            from={range.from}
            zone={zone}
            hasBands={(first?.bands.length ?? 0) > 0}
          />
          {first !== undefined && first.bands.length > 0 && <HealthBand bands={first.bands} zone={zone} subject={{ kind: 'service', id: serviceId }} {...(range.source === 'default' && { range: DEFAULT_RANGE })} />}
          {first?.notes.map((n) => (
            <p key={n} className="text-data text-fg-2">
              {n}
            </p>
          ))}

          <div className="flex flex-wrap items-center gap-3">
            <FilterBar filters={FILTERS} value={filters} onChange={setFilters} />
            <SearchBox value={q} onCommit={setQ} label="Search history" placeholder="Search title, entity, device…" />
            {first !== undefined && (
              <span className="text-fg-2" role="status">
                {formatCount(first.total)} {first.total === 1 ? 'event' : 'events'}
              </span>
            )}
          </div>

          {items.length === 0 ? (
            <EmptyState
              title={filtered ? 'Nothing matches these filters' : 'No events in this period'}
              description={
                filtered
                  ? 'Clear a filter or widen the period.'
                  : 'Nothing was recorded for this service in the chosen period. That is not the same as nothing happening before the monitor started collecting.'
              }
            />
          ) : (
            <div className="rounded-card border border-line bg-surface">
              <ul aria-label="Service history" className="max-h-[32rem] overflow-auto">
                {items.map((it) => (
                  <Item key={it.id} item={it} zone={zone} onOpenAlarm={onOpenAlarm} />
                ))}
              </ul>
            </div>
          )}
          {list.hasNextPage && (
            <div className="flex items-center gap-3">
              <Button onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                {list.isFetchingNextPage ? 'Loading…' : 'Load more'}
              </Button>
              <span className="text-fg-2">
                Showing {formatCount(items.length)} of {formatCount(first?.total ?? items.length)}
              </span>
            </div>
          )}
        </>
      )}
    </div>
  )
}

/** Says when the history of the service starts, or that it has not started. */
function CollectingNote({ since, from, zone, hasBands }: { since: string | null; from: string; zone: TimeZoneMode; hasBands: boolean }) {
  if (since === null) {
    return (
      <p role="status" className="rounded-card border border-line bg-surface px-3 py-2">
        <strong>No health history yet.</strong> The monitor has not recorded any state for this service, so there is nothing to show and no
        availability figure. This is not a healthy service: it is a service with no history.
      </p>
    )
  }
  if (Date.parse(since) > Date.parse(from) && hasBands) {
    return (
      <p role="status" className="rounded-card border border-line bg-surface px-3 py-2">
        Collecting since <time dateTime={since}>{formatDateTime(new Date(since), zone)}</time>. Time before that is not monitored and is not
        counted as available.
      </p>
    )
  }
  return null
}
