import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronLeft } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { alarmsQuery, serviceIssuesQuery } from '@/api/alarms'
import { ApiError } from '@/api/client'
import { flatten } from '@/api/readApi'
import type { ServiceRelation } from '@/api/relations'
import { serviceQuery, type MemberBrief, type ServiceMember } from '@/api/services'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { Tabs } from '@/components/ui/Tabs'
import { netText, netTitle } from '@/domain/netEndpoint'
import { AlarmDrawer } from '@/features/alarms/AlarmDrawer'
import { AlarmTable } from '@/features/alarms/AlarmTable'
import { AlarmWindowNote } from '@/features/alarms/AlarmWindowNote'
import { useAlarmWindow } from '@/features/alarms/windowFilter'
import { HistoryPanel } from '@/features/history/HistoryPanel'
import { IssueGroups } from '@/features/incidents/IssueGroups'
import { OutsideFilterBanner } from '@/features/deviceTags'
import { ServiceMetricsPanel } from '@/features/metrics/MetricsPanels'
import { PathPanel } from '@/features/path/PathPanel'
import { PidButton } from '@/features/pids/PidButton'
import { PidServiceContext } from '@/features/pids/usePids'
import { pidSide } from '@/api/pids'
import { ThumbnailsPanel } from '@/features/thumbnails/ThumbnailsPanel'
import { RedundancyActions } from '@/features/actions/RedundancyActions'
import { formatCount, formatDateTime } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { useTableEnv } from '@/preferences/useTableEnv'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { BackupIssues, backupsWithAlarms } from './BackupBanner'
import { ServiceHeader } from './ServiceHeader'
import { SERVICE_TABS, type ServiceTab } from './search'

interface PanelProps {
  serviceId: string
  onOpenAlarm: (id: string) => void
}

/** Why a service is not OK although no alarm is open: it runs on its backup leg or backup input. */
function StandbyNotice({ notes, health }: { notes: readonly string[]; health: string }) {
  return (
    <div role="status" className="rounded-card border border-state-warning px-4 py-3">
      <p className="font-medium">No alarm is open, and the service is {health}</p>
      <p className="mt-1 text-fg-2">It is not running on its normal path:</p>
      <ul className="mt-1 list-disc pl-5">
        {notes.map((n) => (
          <li key={n}>{n}</li>
        ))}
      </ul>
      <p className="mt-2 text-fg-2">A service on its backup is a warning until it is back on the main path. What counts as running on the backup is the Backup rule in Admin.</p>
    </div>
  )
}

/**
 * Open issues of the service, worst first (`GET /services/{id}/issues`), grouped by root cause: the alarms a root
 * cause explains are folded under it (UI_DESIGN §4.3).
 */
function IssuesPanel({
  serviceId,
  serviceName,
  relations,
  onOpenAlarm,
  notes,
  health,
}: PanelProps & { serviceName: string; relations: readonly ServiceRelation[] | undefined; notes: readonly string[]; health: string }) {
  const own = <OwnIssues serviceId={serviceId} onOpenAlarm={onOpenAlarm} notes={notes} health={health} />
  // The alarms of a backup service sit under the service's own issues; nothing changes for a service without one.
  if (backupsWithAlarms(relations).length === 0) return own
  return (
    <div className="flex flex-col gap-4">
      {own}
      <BackupIssues serviceName={serviceName} relations={relations} onOpenAlarm={onOpenAlarm} />
    </div>
  )
}

function OwnIssues({ serviceId, onOpenAlarm, notes, health }: PanelProps & { notes: readonly string[]; health: string }) {
  const env = useTableEnv()
  const query = useQuery(serviceIssuesQuery(serviceId))
  if (query.isError) return <QueryError what="the issues" error={query.error} onRetry={() => void query.refetch()} />
  if (query.isPending) return <SkeletonRows rows={3} label="Loading issues" />
  if (query.data.items.length === 0) {
    if (notes.length > 0) return <StandbyNotice notes={notes} health={health} />
    return <EmptyState tone="ok" title="No open issues" description="No alarm is open on any part of this service." />
  }
  return (
    <div className="flex flex-col gap-3">
      {notes.length > 0 && <StandbyNotice notes={notes} health={health} />}
      <IssueGroups alarms={query.data.items} now={env.now} zone={env.zone} onOpenAlarm={onOpenAlarm} />
    </div>
  )
}

/** All alarms that touched the service (`GET /alarms?serviceId=`), open or cleared. */
function AlarmsPanel({ serviceId, onOpenAlarm }: PanelProps) {
  const env = useTableEnv()
  const [state, setState] = useState('all')
  const aw = useAlarmWindow() // the shared time window filters this list too
  const list = useInfiniteQuery({ ...alarmsQuery({ serviceId, state, ...aw.filter }), placeholderData: keepPreviousData })
  const items = useMemo(() => flatten(list.data), [list.data])
  const total = list.data?.pages[0]?.total
  return (
    <div className="flex flex-col gap-3">
      <SelectFilter
        label="State"
        anyLabel="Open"
        value={state === 'open' ? '' : state}
        options={[
          { value: 'cleared', label: 'Cleared' },
          { value: 'all', label: 'All' },
        ]}
        onChange={(v) => { setState(v === '' ? 'open' : v) }}
      />
      <AlarmWindowNote what="Alarms" window={aw} onShowOpenNow={() => { aw.tw.clear(); setState('open') }} />
      {list.isError && !list.data ? (
        <QueryError what="the alarms" error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <>
          <AlarmTable
            label="Service alarms"
            alarms={items}
            isLoading={list.isPending}
            {...env}
            onOpen={(a) => { onOpenAlarm(a.id) }}
            className="max-h-[28rem]"
            empty={<EmptyState title="No alarms" description="No alarm has been raised on this service for the chosen state." />}
          />
          {list.hasNextPage && (
            <div className="flex items-center gap-3">
              <Button onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                {list.isFetchingNextPage ? 'Loading…' : 'Load more'}
              </Button>
              <span className="text-fg-2">
                Showing {formatCount(items.length)} of {formatCount(total ?? items.length)}
              </span>
            </div>
          )}
        </>
      )}
    </div>
  )
}

function MembersPanel({ serviceId, members, services }: { serviceId: string; members: readonly ServiceMember[]; services: readonly MemberBrief[] }) {
  if (members.length === 0) return <EmptyState title="No members" description="This service has no entities attached." />
  // A merged service lists the entities of all its services once; the Service column says whose each one is.
  const merged = services.length > 1
  const nameOf = new Map(services.map((m) => [m.id, m.name]))
  // The column exists only when the server sent an endpoint for some member: an older server, or a service of UDP and files only, has the table it always had.
  const network = members.some((m) => m.endpoint !== undefined)
  const owners = (m: ServiceMember) => {
    const ids = m.serviceIds ?? []
    if (ids.length === 0) return '–'
    if (ids.length === services.length) return 'All services'
    return ids.map((id) => nameOf.get(id) ?? 'another service').join(', ')
  }
  return (
    <PidServiceContext value={serviceId}>
      <div className="overflow-auto rounded-card border border-line bg-surface">
        <table className="w-full border-collapse text-left">
          <caption className="sr-only">Entities that make up the service</caption>
          <thead>
            <tr className="border-b border-line">
              {['Role', 'Kind', 'Label', 'Device', 'Protocol', ...(network ? ['Network endpoint'] : []), ...(merged ? ['Service'] : []), 'PIDs'].map((h) => (
                <th key={h} scope="col" className="section-label px-3 py-1.5 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {members.map((m, i) => (
              <tr key={m.entityId ?? i} className="border-b border-line last:border-b-0">
                <td className="px-3 py-1.5">
                  {m.role === 'receiver' ? (
                    <span title="This device gets the service's stream and forwards none of it. Its alarms warn the service at most.">
                      receiver <span className="section-label rounded-chip border border-line px-1">not forwarded</span>
                    </span>
                  ) : (
                    m.role.replaceAll('_', ' ')
                  )}
                </td>
                <td className="px-3 py-1.5">{m.kind?.replaceAll('_', ' ') ?? '–'}</td>
                <td className="px-3 py-1.5">{m.label}</td>
                <td className="px-3 py-1.5">
                  <Link to="/devices/$id" params={{ id: m.vdcmId }} className="text-accent underline-offset-2 hover:underline">
                    {m.vdcmName}
                  </Link>
                </td>
                <td className="px-3 py-1.5 text-fg-2">{m.protocol ?? '–'}</td>
                {network && (
                  <td className="num px-3 py-1.5" {...(m.endpoint && { title: netTitle(m.endpoint) })}>
                    {m.endpoint ? netText(m.endpoint, { prefix: false }) : <span className="text-fg-muted"><span aria-hidden="true">–</span><span className="sr-only">No network endpoint</span></span>}
                  </td>
                )}
                {merged && <td className="px-3 py-1.5 text-fg-2">{owners(m)}</td>}
                <td className="px-3 py-1.5">
                  {pidSide(m.kind) !== undefined && m.entityId !== undefined ? (
                    <PidButton entityId={m.entityId} kind={m.kind} label={m.label} vdcmName={m.vdcmName} {...(m.protocol !== undefined && { protocol: m.protocol })} />
                  ) : (
                    <span className="text-fg-2"><span aria-hidden="true">–</span><span className="sr-only">No PID list</span></span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </PidServiceContext>
  )
}

/** An UNKNOWN service whose health started less than this long ago has just been built: it has no state yet, which is not a fault. */
const NEW_SERVICE_MS = 5 * 60_000

interface ServiceDetailPageProps {
  id: string
  tab: ServiceTab
  onTabChange: (tab: ServiceTab) => void
  /**
   * Called when `id` is not the canonical id of the merged service it belongs to (an old link to one of its services):
   * the route replaces the URL with the canonical one. The page shows the same content meanwhile.
   */
  onCanonicalId?: (canonicalId: string) => void
}

export function ServiceDetailPage({ id, tab, onTabChange, onCanonicalId }: ServiceDetailPageProps) {
  const { preferences } = usePreferences()
  const now = useNow()
  const query = useQuery(serviceQuery(id))
  const canonical = query.data?.service.id
  // The server says "merged into this one" only to the request for the retired id; the URL then becomes the canonical one and the next
  // answer has no `forwardedFrom`. The note stays for as long as the page shows the survivor.
  const [forwarded, setForwarded] = useState<{ to: string; id: string; name: string } | undefined>(undefined)
  const forwardedFromServer = query.data?.forwardedFrom
  if (canonical !== undefined && forwardedFromServer && (forwarded?.to !== canonical || forwarded.id !== forwardedFromServer.id)) {
    setForwarded({ to: canonical, ...forwardedFromServer })
  }
  useEffect(() => {
    if (canonical !== undefined && canonical !== id) onCanonicalId?.(canonical)
  }, [canonical, id, onCanonicalId])
  const [alarmId, setAlarmId] = useState<string | undefined>(undefined)
  // The block picked in the path diagram (an entity or block ID); other tabs can filter by it.
  const [selectedPathId, setSelectedPathId] = useState<string | undefined>(undefined)

  const back = (
    <Link to="/services" className="inline-flex items-center gap-1 text-accent underline-offset-2 hover:underline">
      <ChevronLeft className="size-4" aria-hidden="true" />
      Services
    </Link>
  )

  if (query.isPending) {
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Service</h1>
        {back}
        <SkeletonRows rows={4} label="Loading service" />
      </section>
    )
  }
  if (query.isError) {
    const notFound = query.error instanceof ApiError && query.error.status === 404
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Service</h1>
        {back}
        {notFound ? (
          <EmptyState tone="error" title="This service does not exist" description="It may have been retired. Go back to the list to pick another." />
        ) : (
          <QueryError what="the service" error={query.error} onRetry={() => void query.refetch()} />
        )}
      </section>
    )
  }

  const { service, members } = query.data
  const forwardedFrom = forwarded?.to === service.id ? forwarded : undefined
  // Every tab asks for the merged service by its canonical id, so a member id and the canonical id share one cache entry.
  const sid = service.id
  const deviceTags = query.data.deviceTags ?? service.deviceTags
  const tabs = SERVICE_TABS.map((t) =>
    t.id === 'issues' && service.alarmCount > 0 ? { ...t, label: `Issues (${service.alarmCount})` } : t,
  )

  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-3">
      {back}
      <OutsideFilterBanner what="service" deviceTags={deviceTags} />
      {forwardedFrom && (
        <p role="note" data-forwarded-from={forwardedFrom.id} className="rounded-card border border-line bg-surface px-3 py-2 text-fg-2">
          “{forwardedFrom.name}” was merged into this service: its devices and alarms are part of it now. Incidents and
          history recorded under the old service stay readable.
        </p>
      )}
      {query.data.retiredAt !== undefined && (
        <p role="note" data-retired className="rounded-card border border-line bg-surface px-3 py-2 text-fg-2">
          This service was retired {formatDateTime(new Date(query.data.retiredAt), preferences.timeZone)}: the monitor no longer builds it, so its UNKNOWN health is not a lost
          contact.{' '}
          {query.data.successor !== undefined ? (
            <>
              It is now{' '}
              <Link to="/services/$id" params={{ id: query.data.successor.id }} className="font-medium text-accent underline-offset-2 hover:underline">
                {query.data.successor.name}
              </Link>
              .
            </>
          ) : (
            'Open the service list to find what replaced it.'
          )}
        </p>
      )}
      {query.data.retiredAt === undefined && service.health === 'UNKNOWN' && now.getTime() - new Date(service.healthSince).getTime() < NEW_SERVICE_MS && (
        <p role="note" data-new-service className="rounded-card border border-line bg-surface px-3 py-2 text-fg-2">
          This service is new: the monitor has just built it and has no state for it yet, so it shows UNKNOWN. Health, the path and the redundancy state
          fill in after the first evaluation, within a minute or two.
        </p>
      )}
      <ServiceHeader service={service} deviceTags={deviceTags} now={now} zone={preferences.timeZone} onOpenPath={() => { onTabChange('path') }} />

      <Tabs label="Service sections" tabs={tabs} value={tab} onChange={onTabChange}>
        {tab === 'issues' ? (
          <IssuesPanel serviceId={sid} serviceName={service.name} relations={service.relations} onOpenAlarm={setAlarmId} notes={service.notes ?? []} health={service.health} />
        ) : tab === 'alarms' ? (
          <AlarmsPanel serviceId={sid} onOpenAlarm={setAlarmId} />
        ) : tab === 'members' ? (
          <MembersPanel serviceId={sid} members={members} services={service.members} />
        ) : tab === 'path' ? (
          <div className="flex flex-col gap-3">
            <PathPanel serviceId={sid} merged={service.memberCount > 1} selectedId={selectedPathId} onSelect={setSelectedPathId} />
            <RedundancyActions serviceId={sid} />
          </div>
        ) : tab === 'thumbnails' ? (
          <ThumbnailsPanel serviceId={sid} selectedId={selectedPathId} onClearSelection={() => { setSelectedPathId(undefined) }} />
        ) : tab === 'metrics' ? (
          <ServiceMetricsPanel serviceId={sid} selectedId={selectedPathId} onClearSelection={() => { setSelectedPathId(undefined) }} />
        ) : (
          <HistoryPanel serviceId={sid} onOpenAlarm={setAlarmId} />
        )}
      </Tabs>

      <AlarmDrawer alarmId={alarmId} onClose={() => { setAlarmId(undefined) }} />
    </section>
  )
}
