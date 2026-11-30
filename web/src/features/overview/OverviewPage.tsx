import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { CheckCircle2, CircleDot, Repeat2, Settings2, type LucideIcon } from 'lucide-react'
import { overviewQuery, type ActivityItem } from '@/api/overview'
import { CounterTile } from '@/components/ui/CounterTile'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { type HealthState } from '@/domain/health'
import { tagEmpty, scopeSuffix, ShowAllDevices, useTagFilter } from '@/features/deviceTags'
import { ServiceTable } from '@/features/services/ServiceTable'
import { UnhealthyGroups } from './UnhealthyGroups'
import { formatClock, formatCount, formatRelative } from '@/lib/format'
import { cn } from '@/lib/cn'
import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'

const ACTIVITY: Record<string, { label: string; Icon: LucideIcon; tone: string }> = {
  'alarm.raised': { label: 'Alarm raised', Icon: CircleDot, tone: 'tone-alarm' },
  'alarm.cleared': { label: 'Alarm cleared', Icon: CheckCircle2, tone: 'tone-ok' },
  // One entry when an alarm starts to toggle; the raise/clear cycles that follow are not in the feed.
  'alarm.flapping': { label: 'Alarm flapping', Icon: Repeat2, tone: 'tone-warning' },
  config_change: { label: 'Config change', Icon: Settings2, tone: 'tone-unknown' },
}

function ActivityRow({ item, now, zone }: { item: ActivityItem; now: Date; zone: 'local' | 'utc' }) {
  const meta = ACTIVITY[item.kind] ?? { label: item.kind, Icon: CircleDot, tone: 'tone-unknown' }
  const at = new Date(item.at)
  return (
    <li className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line px-3 py-1.5 last:border-b-0">
      <time dateTime={item.at} className="num shrink-0 text-fg-2" title={formatRelative(at, now)}>
        {formatClock(at, zone)}
      </time>
      <span className={cn('inline-flex shrink-0 items-center gap-1', meta.tone)}>
        <meta.Icon className="tone-fg size-3.5" aria-hidden="true" strokeWidth={2.4} />
        <span className="text-fg">{meta.label}</span>
      </span>
      {item.vdcmId && (
        <Link
          to="/devices/$id"
          params={{ id: item.vdcmId }}
          title="The device that produced this entry"
          className="max-w-40 shrink-0 truncate rounded-chip border border-line px-1.5 text-accent underline-offset-2 hover:underline"
        >
          {item.vdcmName ?? 'Device'}
        </Link>
      )}
      <span className="min-w-[12rem] flex-1 break-words">{item.text}</span>
    </li>
  )
}

const tileLink =
  (state: HealthState | undefined) =>
  ({ className, children }: { className: string; children: React.ReactNode }) => (
    <Link to="/services" search={state ? { state: [state] } : {}} className={className}>
      {children}
    </Link>
  )

export function OverviewPage() {
  const { preferences } = usePreferences()
  const tagFilter = useTagFilter()
  const now = useNow()
  const navigate = useNavigate()
  const query = useQuery(overviewQuery())
  const data = query.data
  const count = (k: string) => (data ? (data.services[k] ?? 0) : null)
  const maintenance = data?.services.MAINTENANCE ?? 0
  const serviceTotal = data?.services.total ?? 0
  // Groups the operator opened, by group key; they stay open when the numbers refresh.
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  const toggle = (key: string) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }
  const groups = data?.unhealthy.groups
  const emptyState = (
    <EmptyState
      tone="ok"
      {...(serviceTotal > 0
        ? {
            title: `All ${formatCount(serviceTotal)} services OK${scopeSuffix(tagFilter)}`,
            description: 'Nothing is in alarm, warning or unknown state.',
            ...(tagFilter.applied && { action: <ShowAllDevices /> }),
          }
        : tagEmpty(
            tagFilter,
            { title: 'No services yet', description: 'Services appear after a device has been discovered.' },
            'No services',
            'No service runs on a device that matches the tag filter.',
          ))}
    />
  )
  const openService = (s: { id: string }) => {
    void navigate({ to: '/services/$id', params: { id: s.id } })
  }

  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-4">
      <header className="flex flex-wrap items-baseline gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Overview
        </h1>
        {data && (
          <span className="ml-auto text-fg-2">
            Last update <span className="num">{formatClock(new Date(data.generatedAt), preferences.timeZone)}</span>
          </span>
        )}
      </header>

      {query.isError && !data ? (
        <QueryError what="the overview" error={query.error} onRetry={() => void query.refetch()} />
      ) : (
        <>
          {query.isError && (
            <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
              Could not refresh the overview. The numbers below are from {formatClock(new Date(query.dataUpdatedAt), preferences.timeZone)}.
            </p>
          )}
          <div role="group" aria-label="Health counters" className="flex flex-wrap gap-3">
            <CounterTile label="Services" value={count('total')} render={tileLink(undefined)} />
            <CounterTile label="ALARM" state="ALARM" value={count('ALARM')} render={tileLink('ALARM')} />
            <CounterTile label="WARNING" state="WARNING" value={count('WARNING')} render={tileLink('WARNING')} />
            <CounterTile label="OK" state="OK" value={count('OK')} render={tileLink('OK')} />
            <CounterTile
              label="UNKNOWN"
              state="UNKNOWN"
              value={count('UNKNOWN')}
              detail={data ? `${formatCount(maintenance)} in maintenance` : undefined}
              render={tileLink('UNKNOWN')}
            />
            <CounterTile
              label="Devices down"
              value={data ? data.vdcms.down : null}
              detail={data ? `${formatCount(data.vdcms.up)} up · ${formatCount(data.vdcms.degraded)} degraded · ${formatCount(data.vdcms.total)} total` : undefined}
              render={({ className, children }) => (
                <Link to="/devices" className={className}>
                  {children}
                </Link>
              )}
            />
            <CounterTile
              label="Open alarms"
              value={data ? data.alarms.open : null}
              render={({ className, children }) => (
                // "open" is explicit: with a time window in the header the list otherwise defaults to every state, cleared ones too.
                <Link to="/alarms" search={{ state: 'open' }} className={className}>
                  {children}
                </Link>
              )}
            />
          </div>

          <section aria-labelledby="unhealthy-title" className="flex flex-col gap-2">
            <h2 id="unhealthy-title" className="font-semibold">
              Unhealthy services{data ? ` (${formatCount(data.unhealthy.total)})` : ''}
            </h2>
            {groups || query.isPending ? (
              <UnhealthyGroups
                label="Unhealthy services"
                groups={groups ?? []}
                expanded={expanded}
                onToggle={toggle}
                isLoading={query.isPending}
                now={now}
                zone={preferences.timeZone}
                rowHeight={ROW_HEIGHT_PX[preferences.density]}
                onOpen={openService}
                className="max-h-96"
                empty={emptyState}
              />
            ) : (
              // A server without the grouping (or one that could not group) still sends the flat list.
              <ServiceTable
                label="Unhealthy services"
                variant="overview"
                services={data?.unhealthy.items ?? []}
                now={now}
                zone={preferences.timeZone}
                rowHeight={ROW_HEIGHT_PX[preferences.density]}
                onOpen={openService}
                className="max-h-96"
                empty={emptyState}
              />
            )}
            {groups && (data.unhealthy.groupTotal ?? groups.length) < data.unhealthy.total && (
              <p className="text-fg-2">
                {formatCount(data.unhealthy.total)} services in {formatCount(data.unhealthy.groupTotal ?? groups.length)} groups: services that share an
                incident are one row.
              </p>
            )}
            {data && (groups ? (data.unhealthy.groupedServices ?? 0) < data.unhealthy.total : data.unhealthy.total > data.unhealthy.items.length) && (
              <p className="text-fg-2">
                {groups
                  ? `Showing the ${formatCount(groups.length)} worst groups, ${formatCount(data.unhealthy.groupedServices ?? 0)} of ${formatCount(data.unhealthy.total)} services.`
                  : `Showing the ${formatCount(data.unhealthy.items.length)} worst of ${formatCount(data.unhealthy.total)}.`}{' '}
                <Link
                  to="/services"
                  search={{ state: ['ALARM', 'WARNING', 'UNKNOWN'] }}
                  className="text-accent underline-offset-2 hover:underline"
                >
                  See all in Services
                </Link>
              </p>
            )}
          </section>

          <section aria-labelledby="activity-title" className="flex flex-col gap-2">
            <h2 id="activity-title" className="font-semibold">
              Activity
            </h2>
            {data && data.activity.length > 0 ? (
              <ol aria-label="Recent activity" className="rounded-card border border-line bg-surface">
                {data.activity.map((a, i) => (
                  <ActivityRow key={`${a.at}-${i}`} item={a} now={now} zone={preferences.timeZone} />
                ))}
              </ol>
            ) : (
              <p className="text-fg-2">{data ? 'No alarm or configuration activity in the last 2 days.' : 'Loading…'}</p>
            )}
          </section>
        </>
      )}
    </section>
  )
}
