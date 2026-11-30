import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { Fragment, useMemo, useState } from 'react'
import { channelsQuery, deliveriesQuery, deliveryQuery, DELIVERY_STATUSES, type Delivery, type DeliveryStatus } from '@/api/notifications'
import { flatten } from '@/api/readApi'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SearchBox } from '@/components/ui/SearchBox'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { PageRangeLine, useLegacyWindowRewrite, usePageRange } from '@/features/timeWindow'
import { cn } from '@/lib/cn'
import { formatDateTime, formatRelative } from '@/lib/format'
import { specFromLegacyRange } from '@/lib/timeWindow/spec'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { DEFAULT_RANGE_SECONDS, type NotificationsSearch } from './search'

const STATUS_LABEL: Record<DeliveryStatus, string> = {
  queued: 'Queued',
  sending: 'Sending',
  sent: 'Sent',
  failed: 'Retrying',
  dead: 'Gave up',
  suppressed: 'Suppressed',
}

const STATUS_TONE: Record<DeliveryStatus, string> = {
  queued: 'border-line text-fg-2',
  sending: 'border-line text-fg-2',
  sent: 'border-state-ok text-fg',
  failed: 'border-state-warning text-fg',
  dead: 'border-state-alarm text-fg',
  suppressed: 'border-state-maintenance text-fg',
}

const EVENT_LABEL: Record<string, string> = { open: 'Opened', cleared: 'Resolved', flapping: 'Flapping', repeat: 'Reminder', test: 'Test' }

export function StatusChip({ status }: { status: DeliveryStatus }) {
  return <span className={cn('inline-flex rounded-chip border px-1.5 py-px text-data font-semibold whitespace-nowrap', STATUS_TONE[status])}>{STATUS_LABEL[status]}</span>
}

/** What happened to a delivery, in a few words: the error, the reason it was held back, or when it is tried again. */
export function detailText(d: Delivery, zone: 'local' | 'utc'): string {
  switch (d.status) {
    case 'suppressed':
      return d.note ?? 'Suppressed'
    case 'failed':
      return `${d.lastError ?? 'failed'}${d.nextAttemptAt ? `. Next try ${formatDateTime(new Date(d.nextAttemptAt), zone)}` : ''}`
    case 'dead':
      return d.lastError ?? 'Gave up'
    case 'queued':
      return d.nextAttemptAt ? `Due ${formatDateTime(new Date(d.nextAttemptAt), zone)}` : 'Waiting'
    default:
      return ''
  }
}

interface DeliveriesPanelProps {
  search: NotificationsSearch
  onSearchChange: (next: NotificationsSearch) => void
}

export function DeliveriesPanel({ search, onSearchChange }: DeliveriesPanelProps) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(60_000)
  const channels = useQuery(channelsQuery)
  // An old link (`range=24h`) is read as the window it stood for and rewritten to the shared window once.
  const legacy = useMemo(
    () => (search.range === undefined ? undefined : { drop: ['range'], spec: specFromLegacyRange(search.range) }),
    [search.range],
  )
  useLegacyWindowRewrite(legacy)
  // The period is the shared window. A sliding window sends `from` only, a frozen one both ends; the log's `to` is exclusive.
  const period = usePageRange({ defaultSeconds: DEFAULT_RANGE_SECONDS, exclusiveTo: true, legacy: legacy?.spec })
  const filter = { status: search.status ? [search.status] : undefined, channelId: search.channel, q: search.q, from: period.from, to: period.to }
  const list = useInfiniteQuery({
    ...deliveriesQuery(filter),
    placeholderData: keepPreviousData,
    // A frozen window is history: nothing to poll for.
    ...(!period.live && { refetchInterval: false as const }),
  })
  const rows = flatten(list.data)
  const total = list.data?.pages[0]?.total
  const [open, setOpen] = useState<string | null>(null)
  const set = (patch: Partial<NotificationsSearch>) => {
    onSearchChange({ ...search, ...patch })
  }
  const filtered = search.status !== undefined || search.channel !== undefined || search.q !== undefined

  return (
    <div className="flex flex-col gap-3">
      <PageRangeLine range={period} />
      <div className="flex flex-wrap items-center gap-3">
        <SelectFilter
          label="Result"
          anyLabel="All"
          value={search.status ?? ''}
          options={DELIVERY_STATUSES.map((s) => ({ value: s, label: STATUS_LABEL[s] }))}
          onChange={(v) => { set({ status: v === '' ? undefined : (v as DeliveryStatus) }) }}
        />
        <SelectFilter
          label="Channel"
          anyLabel="All channels"
          value={search.channel ?? ''}
          options={(channels.data?.items ?? []).map((c) => ({ value: c.id, label: c.name }))}
          onChange={(v) => { set({ channel: v === '' ? undefined : v }) }}
        />
        <SearchBox label="Search the delivery log" placeholder="Search alarm or rule names" value={search.q ?? ''} onCommit={(q) => { set({ q: q === '' ? undefined : q }) }} />
        {filtered && (
          <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { onSearchChange(search.tab ? { tab: search.tab } : {}) }}>
            Clear filters
          </button>
        )}
        {total !== undefined && <span className="num text-fg-2">{total} {total === 1 ? 'entry' : 'entries'}</span>}
      </div>

      {list.isError && list.data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the log. Showing the data loaded earlier.
        </p>
      )}

      {list.isPending ? (
        <SkeletonRows label="Loading the delivery log" rows={8} />
      ) : list.isError && !list.data ? (
        <QueryError what="the delivery log" error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        filtered ? (
          <EmptyState
            title="Nothing matches"
            description="No delivery in this window matches the filters."
            action={<Button onClick={() => { onSearchChange(search.tab ? { tab: search.tab } : {}) }}>Clear filters</Button>}
          />
        ) : (
          period.source === 'window' ? (
            <EmptyState title="Nothing was sent in this window" description="Widen the window in the top bar, or clear it to see the last 7 days." />
          ) : (
            <EmptyState title="Nothing has been sent yet" description="Every message the notifier sends, retries or holds back appears here, with the reason. Send a test message from a channel to see the first entry." />
          )
        )
      ) : (
        <div className="overflow-x-auto rounded-card border border-line">
          <table className="w-full min-w-[56rem] text-left">
            <caption className="sr-only">Delivery log, newest first</caption>
            <thead className="border-b border-line bg-surface text-fg-2">
              <tr>
                <th scope="col" className="w-8 px-2 py-1.5"><span className="sr-only">Attempts</span></th>
                <th scope="col" className="px-3 py-1.5 font-medium">Time</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Result</th>
                <th scope="col" className="px-3 py-1.5 font-medium">What</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Rule</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Channel</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Tries</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Detail</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((d) => {
                const expanded = open === d.id
                return (
                  <Fragment key={d.id}>
                    <tr className="border-b border-line align-top">
                      <td className="px-2 py-1.5">
                        <button
                          type="button"
                          aria-expanded={expanded}
                          aria-label={`${expanded ? 'Hide' : 'Show'} the attempts of ${d.title}`}
                          onClick={() => { setOpen(expanded ? null : d.id) }}
                          className="rounded-chip p-0.5 text-fg-2 hover:bg-surface hover:text-fg"
                        >
                          {expanded ? <ChevronDown className="size-4" aria-hidden="true" /> : <ChevronRight className="size-4" aria-hidden="true" />}
                        </button>
                      </td>
                      <td className="px-3 py-1.5 whitespace-nowrap">
                        <time dateTime={d.createdAt} title={formatDateTime(new Date(d.createdAt), zone)}>
                          {formatRelative(new Date(d.createdAt), now)}
                        </time>
                      </td>
                      <td className="px-3 py-1.5"><StatusChip status={d.status} /></td>
                      <td className="max-w-[24rem] px-3 py-1.5">
                        <div className="font-medium">{d.title}</div>
                        <div className="text-fg-2">{EVENT_LABEL[d.event] ?? d.event}{d.alarmCount > 1 ? ` · ${d.alarmCount} alarms` : ''}</div>
                      </td>
                      <td className="px-3 py-1.5">{d.ruleName ?? <span className="text-fg-2">–</span>}</td>
                      <td className="px-3 py-1.5">{d.channelName || <span className="text-fg-2">deleted</span>}</td>
                      <td className="num px-3 py-1.5 text-right">{d.attempts}</td>
                      <td className="max-w-[22rem] px-3 py-1.5 break-words text-fg-2">{detailText(d, zone)}</td>
                    </tr>
                    {expanded && (
                      <tr className="border-b border-line bg-canvas">
                        <td />
                        <td colSpan={7} className="px-3 py-2">
                          <Attempts id={d.id} zone={zone} />
                        </td>
                      </tr>
                    )}
                  </Fragment>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {list.hasNextPage && (
        <div>
          <Button disabled={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
            {list.isFetchingNextPage ? 'Loading…' : 'Show more'}
          </Button>
        </div>
      )}
    </div>
  )
}

function Attempts({ id, zone }: { id: string; zone: 'local' | 'utc' }) {
  const { data, error, isPending } = useQuery(deliveryQuery(id))
  if (isPending) return <p role="status">Loading the attempts…</p>
  if (error) return <p role="alert" className="text-state-alarm">Could not load the attempts: {error.message}</p>
  if (data.attempts.length === 0) return <p className="text-fg-2">No attempt was made{data.delivery.status === 'suppressed' ? `: ${data.delivery.note ?? 'suppressed'}` : ''}.</p>
  return (
    <ol aria-label="Attempts" className="flex flex-col gap-1">
      {data.attempts.map((a, i) => (
        <li key={i} className="flex flex-wrap gap-x-3">
          <span className="num text-fg-2">{formatDateTime(new Date(a.at), zone)}</span>
          <span className={a.ok ? 'text-state-ok' : 'text-state-alarm'}>{a.ok ? 'Succeeded' : 'Failed'}</span>
          {a.httpStatus !== undefined && a.httpStatus > 0 && <span className="num">HTTP {a.httpStatus}</span>}
          <span className="num text-fg-2">{a.durationMs} ms</span>
          {a.error && <span className="min-w-0 break-words">{a.error}</span>}
        </li>
      ))}
    </ol>
  )
}
