import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { flatten } from '@/api/readApi'
import { windowParams } from '@/api/alarms'
import { incidentsQuery, type Incident, type IncidentFilter } from '@/api/incidents'
import { vdcmsQuery } from '@/api/vdcms'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { DataTable, dataTableColumns, type DataTableColumn } from '@/components/ui/DataTable'
import { EmptyState } from '@/components/ui/EmptyState'
import { LoadMoreFooter } from '@/components/ui/LoadMoreFooter'
import { useLoadMoreList } from '@/components/ui/useLoadMoreList'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { Where } from '@/components/ui/Where'
import { hasRole } from '@/domain/roles'
import { SEVERITIES, SEVERITY_META } from '@/domain/severity'
import { AckMatchingDialog } from '@/features/ack/AckMatchingDialog'
import { tagEmpty, ShowAllDevices, useTagFilter } from '@/features/deviceTags'
import { BulkAckDialog } from '@/features/ack/BulkAckDialog'
import { SelectionBar } from '@/features/ack/SelectionBar'
import { useRowSelection } from '@/features/ack/useRowSelection'
import type { AlarmsSearch } from '@/features/alarms/search'
import { AlarmWindowNote } from '@/features/alarms/AlarmWindowNote'
import { ServiceFilterChip } from '@/features/alarms/ServiceFilterChip'
import { effectiveState, stateFromSelect, stateSelectValue, useAlarmWindow, useShowOpenNow } from '@/features/alarms/windowFilter'
import { describeWindow } from '@/lib/timeWindow/display'
import { usePublishMatchCount } from '@/features/search/matchCount'
import { alarmName } from '@/features/alarms/parts'
import { displayName } from '@/features/vdcms/display'
import { formatCount, type TimeZoneMode } from '@/lib/format'
import { describeMode, matchModeArrays, matchModeOf } from '@/lib/matchMode'
import { useTableEnv } from '@/preferences/useTableEnv'
import { IncidentDrawer } from './IncidentDrawer'
import { IncidentSeverity, IncidentStateText, durationText } from './parts'

const col = dataTableColumns<Incident>()

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['ack', 'duration', 'services'] as const

const SEVERITY_FILTER: FilterDef = {
  kind: 'select',
  id: 'severity',
  label: 'Severity',
  options: SEVERITIES.map((s) => ({ value: s, label: SEVERITY_META[s].label })),
}

const STATE_OPTIONS = [
  { value: 'resolved', label: 'Resolved' },
  { value: 'all', label: 'All' },
] as const

function columns(now: Date, zone: TimeZoneMode): DataTableColumn<Incident>[] {
  return [
    col.display({ id: 'severity', header: 'Severity', size: 150, minSize: 130, cell: (c) => <IncidentSeverity incident={c.row.original} /> }),
    col.display({
      id: 'title',
      header: 'Incident',
      size: 230,
      minSize: 170,
      cell: (c) => (
        // The click bubbles to the row, which opens the incident; the button gives keyboard and screen reader users a stop.
        <button type="button" className="truncate font-medium text-accent underline-offset-2 hover:underline">
          {alarmName(c.row.original.title)}
        </button>
      ),
    }),
    col.display({ id: 'root', header: 'Root cause at', size: 250, minSize: 200, cell: (c) => <Where where={c.row.original.root.subject} /> }),
    col.display({
      id: 'services',
      header: 'Services',
      size: 160,
      minSize: 130,
      cell: (c) => {
        const { count, items } = c.row.original.affectedServices
        if (count === 0) return <span className="text-fg-muted">–</span>
        return (
          <span title={(items ?? []).map((s) => s.name).join(', ')}>
            <span className="num">{count}</span>
            {items?.[0] && (
              <span className="text-fg-2">
                {' '}
                · {items[0].name}
                {count > 1 && ` +${String(count - 1)}`}
              </span>
            )}
          </span>
        )
      },
    }),
    col.display({ id: 'state', header: 'State', size: 130, minSize: 110, cell: (c) => <IncidentStateText incident={c.row.original} /> }),
    col.display({
      id: 'opened',
      header: 'Opened',
      size: 100,
      minSize: 84,
      cell: (c) => <RelativeTime iso={c.row.original.openedAt} now={now} zone={zone} className="text-fg-2" />,
    }),
    col.display({
      id: 'ack',
      header: 'Ack',
      size: 110,
      minSize: 90,
      cell: (c) => {
        const ack = c.row.original.ack
        return ack ? <span title={ack.comment}>{ack.by}</span> : <span className="text-fg-muted">–</span>
      },
    }),
    col.display({
      id: 'duration',
      header: 'Duration',
      size: 90,
      minSize: 76,
      cell: (c) => <span className="num text-fg-2">{durationText(c.row.original.openedAt, c.row.original.resolvedAt, now)}</span>,
    }),
  ]
}

/** The list's filters as the server's ack-matching endpoint reads them (the same parameters as GET /incidents). */
function matchFilterOf(filter: IncidentFilter): Record<string, string[]> {
  // A relative range is fixed at the moment the operator asks, so the preview and the acknowledge agree.
  const { from, to } = windowParams(filter)
  return {
    ...(filter.state && { state: [filter.state] }),
    ...(filter.severity && filter.severity.length > 0 && { severity: [...filter.severity] }),
    ...(filter.vdcmId && { vdcmId: [filter.vdcmId] }),
    ...(filter.serviceId && { serviceId: [filter.serviceId] }),
    ...(filter.acknowledged !== undefined && { acknowledged: [String(filter.acknowledged)] }),
    ...(from && { from: [from] }),
    ...(to && { to: [to] }),
    ...(filter.q && { q: [filter.q], ...matchModeArrays(filter) }),
  }
}

interface IncidentsViewProps {
  search: AlarmsSearch
  onSearchChange: (next: AlarmsSearch) => void
  onOpenAlarm: (alarmId: string) => void
}

/** The incidents mode of the Alarms page (UI_DESIGN §4.4): rolled-up problems, what the NOC works on. */
export function IncidentsView({ search, onSearchChange, onOpenAlarm }: IncidentsViewProps) {
  const { now, zone, rowHeight } = useTableEnv()
  const session = useSession()
  const canAck = hasRole(session.role, 'operator')
  const [dialog, setDialog] = useState<'selected' | 'matching' | null>(null)
  const aw = useAlarmWindow()
  const tagFilter = useTagFilter()
  const showOpenNow = useShowOpenNow()
  const state = effectiveState(search.state, aw.active)
  const filter: IncidentFilter = {
    ...(state !== undefined && { state }),
    ...(search.severity && { severity: search.severity }),
    ...(search.vdcmId && { vdcmId: search.vdcmId }),
    ...(search.serviceId && { serviceId: search.serviceId }),
    ...(search.unacked && { acknowledged: false }),
    ...aw.filter,
    ...(search.q && { q: search.q, ...matchModeOf(search) }),
  }
  const query = incidentsQuery(filter)
  const list = useInfiniteQuery({ ...query, placeholderData: keepPreviousData })
  const vdcms = useQuery(vdcmsQuery({}))
  const items = useMemo(() => flatten(list.data), [list.data])
  const total = list.data?.pages[0]?.total
  usePublishMatchCount(total, list.isFetching, 'incidents')
  const { watchEnd, footer } = useLoadMoreList(list, query.queryKey, items.length, 'incidents')
  const ids = useMemo(() => items.map((i) => i.id), [items])
  const filterKey = JSON.stringify(filter)
  const selection = useRowSelection(ids, filterKey)
  const selectedLabels = useMemo(
    () => Object.fromEntries(items.filter((i) => selection.selected.has(i.id)).map((i) => [i.id, alarmName(i.title)])),
    [items, selection.selected],
  )
  const vdcmName = vdcms.data?.items.find((v) => v.id === search.vdcmId)
  const filterText = [
    state === 'all' ? 'all states' : state === undefined ? 'open incidents' : `${state} incidents`,
    ...(search.severity && search.severity.length > 0 ? [`severity ${search.severity.join(', ')}`] : []),
    ...(search.vdcmId ? [`Device ${vdcmName ? displayName(vdcmName) : search.vdcmId}`] : []),
    ...(search.unacked ? ['unacknowledged only'] : []),
    ...(aw.tw.spec ? [`active in window: ${describeWindow(aw.tw.spec, zone, aw.tw.nowMs).text}`] : []),
    ...(search.serviceId ? [`service ${search.serviceId}`] : []),
    ...(search.q ? [`matching “${search.q}”${describeMode(matchModeOf(search))}`] : []),
  ].join(' · ')
  const cols = useMemo(() => columns(now, zone), [now, zone])
  const vdcmOptions = useMemo(
    () =>
      [...(vdcms.data?.items ?? [])]
        .map((v) => ({ value: v.id, label: displayName(v) }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    [vdcms.data],
  )
  const filtered = Boolean(search.state ?? search.severity ?? search.vdcmId ?? search.serviceId ?? search.unacked ?? search.q)
  const set = (patch: Partial<AlarmsSearch>) => {
    const next = { ...search, ...patch }
    // "Open" is the default only while no window is set; with one it has to stay in the URL to mean something.
    onSearchChange(next.state === 'open' && !aw.active ? { ...next, state: undefined } : next)
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <SelectFilter
          label="State"
          anyLabel="Open"
          value={stateSelectValue(search.state, aw.active)}
          options={STATE_OPTIONS}
          onChange={(v) => { set({ state: stateFromSelect(v, aw.active) }) }}
        />
        <FilterBar
          filters={[SEVERITY_FILTER]}
          value={search.severity ? ({ severity: search.severity } satisfies FilterValue) : {}}
          onChange={(next) => { set({ severity: next.severity ? [...next.severity] : undefined }) }}
        />
        <SelectFilter
          label="Device"
          anyLabel="All devices"
          value={search.vdcmId ?? ''}
          options={vdcmOptions}
          onChange={(v) => { set({ vdcmId: v === '' ? undefined : v }) }}
        />
        <label className="inline-flex items-center gap-1.5">
          <input
            type="checkbox"
            checked={search.unacked === true}
            onChange={(e) => { set({ unacked: e.target.checked ? true : undefined }) }}
          />
          Unacknowledged only
        </label>
        {search.serviceId && <ServiceFilterChip serviceId={search.serviceId} onClear={() => { set({ serviceId: undefined }) }} />}
        {total !== undefined && (
          <span className="num text-fg-2" aria-label={`${total} incidents`}>
            {formatCount(total)}
          </span>
        )}
        {filtered && (
          <button
            type="button"
            className="text-body text-accent underline-offset-2 hover:underline"
            onClick={() => { onSearchChange({ view: 'incidents', ...(search.incident && { incident: search.incident }) }) }}
          >
            Clear filters
          </button>
        )}
        {canAck && search.state !== 'resolved' && items.length > 0 && (
          <Button
            className="ml-auto"
            onClick={() => { setDialog('matching') }}
          >
            Acknowledge all matching…
          </Button>
        )}
      </div>

      <AlarmWindowNote what="Incidents" window={aw} onShowOpenNow={showOpenNow} explainDefault />

      {list.isError && list.data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the list. Showing the data loaded earlier.
        </p>
      )}

      {list.isError && !list.data ? (
        <QueryError what="the incidents" error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <>
          <DataTable
            label="Incidents"
            columns={cols}
            data={items}
            getRowId={(i) => i.id}
            rowHeight={rowHeight}
            isLoading={list.isPending}
            onRowOpen={(i) => { set({ incident: i.id }) }}
            openOnClick
            {...(canAck && {
              selection: {
                selected: selection.selected,
                onToggle: selection.toggle,
                onToggleAll: selection.toggleAll,
                onClear: selection.clear,
                rowLabel: (i: Incident) => `Select ${alarmName(i.title)}`,
              },
            })}
            scrollEnd={<div ref={watchEnd} aria-hidden="true" data-testid="load-more-sentinel" className="h-px" />}
            hideOrder={HIDE_ORDER}
            className="min-h-0 flex-1"
            empty={
              filtered ? (
                <EmptyState
                  title="No incidents match these filters"
                  {...(tagFilter.applied && { description: `Only ${tagFilter.scope} are included.`, action: <ShowAllDevices /> })}
                />
              ) : aw.active ? (
                <EmptyState
                  {...tagEmpty(
                    tagFilter,
                    { title: 'No incidents in this window', description: 'No service had a problem in the chosen time window.' },
                    'No incidents',
                    'No service on a device that matches the tag filter had a problem in the chosen time window.',
                  )}
                />
              ) : (
                <EmptyState
                  tone="ok"
                  {...tagEmpty(
                    tagFilter,
                    { title: 'No open incidents', description: 'Nothing is wrong on any service right now.' },
                    'No open incidents',
                    'Nothing is wrong on a service on a device that matches the tag filter right now.',
                  )}
                />
              )
            }
          />
          <LoadMoreFooter {...footer} shown={items.length} total={total} />
        </>
      )}

      {canAck && selection.count > 0 && (
        <SelectionBar
          count={selection.count}
          what="incident"
          onAcknowledge={() => { setDialog('selected') }}
          onClear={selection.clear}
        />
      )}
      {canAck && (
        <>
          <BulkAckDialog
            kind="incident"
            open={dialog === 'selected'}
            onOpenChange={(o) => { setDialog(o ? 'selected' : null) }}
            ids={[...selection.selected]}
            labels={selectedLabels}
            onDone={selection.remove}
          />
          <AckMatchingDialog
            kind="incident"
            open={dialog === 'matching'}
            onOpenChange={(o) => { setDialog(o ? 'matching' : null) }}
            filter={matchFilterOf(filter)}
            filterText={filterText}
          />
        </>
      )}

      <IncidentDrawer
        incidentId={search.incident}
        onClose={() => { set({ incident: undefined }) }}
        onOpenAlarm={onOpenAlarm}
      />
    </div>
  )
}
