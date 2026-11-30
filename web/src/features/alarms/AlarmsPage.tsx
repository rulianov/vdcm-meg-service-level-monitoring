import { useInfiniteQuery, useQuery, keepPreviousData } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { IncidentsView } from '@/features/incidents/IncidentsView'
import { cn } from '@/lib/cn'
import { alarmsQuery, windowParams, type AlarmBound, type AlarmFilter, type AlarmItem } from '@/api/alarms'
import { flatten } from '@/api/readApi'
import { vdcmsQuery } from '@/api/vdcms'
import { useSession } from '@/api/session'
import { hasRole } from '@/domain/roles'
import { AckMatchingDialog } from '@/features/ack/AckMatchingDialog'
import { BulkAckDialog } from '@/features/ack/BulkAckDialog'
import { SelectionBar } from '@/features/ack/SelectionBar'
import { useRowSelection } from '@/features/ack/useRowSelection'
import { Button } from '@/components/ui/Button'
import { LoadMoreFooter } from '@/components/ui/LoadMoreFooter'
import { useLoadMoreList } from '@/components/ui/useLoadMoreList'
import { EmptyState } from '@/components/ui/EmptyState'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { QueryError } from '@/components/ui/QueryError'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { SEVERITIES, SEVERITY_META } from '@/domain/severity'
import { formatCount } from '@/lib/format'
import { describeMode, matchModeArrays, matchModeOf } from '@/lib/matchMode'
import { usePublishMatchCount } from '@/features/search/matchCount'
import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { describeWindow } from '@/lib/timeWindow/display'
import { tagEmpty, ShowAllDevices, useTagFilter } from '@/features/deviceTags'
import { displayName } from '@/features/vdcms/display'
import { AlarmDrawer } from './AlarmDrawer'
import { AlarmTable } from './AlarmTable'
import { BulkDeleteDialog } from './BulkDeleteDialog'
import { alarmName } from './parts'
import { validateAlarmsSearch, type AlarmsSearch } from './search'
import { AlarmWindowNote } from './AlarmWindowNote'
import { ServiceFilterChip } from './ServiceFilterChip'
import { effectiveState, stateFromSelect, stateSelectValue, useAlarmWindow, useShowOpenNow } from './windowFilter'

const SEVERITY_FILTER: FilterDef = {
  kind: 'select',
  id: 'severity',
  label: 'Severity',
  options: SEVERITIES.map((s) => ({ value: s, label: SEVERITY_META[s].label })),
}

const STATE_OPTIONS = [
  { value: 'soaking', label: 'Soaking (not confirmed yet)' },
  { value: 'flapping', label: 'Flapping' },
  { value: 'cleared', label: 'Cleared' },
  { value: 'all', label: 'All' },
] as const
const BOUND_OPTIONS = [
  { value: 'true', label: 'Bound to an entity' },
  { value: 'false', label: 'Unbound (device-level)' },
] as const
interface AlarmsPageProps {
  search: AlarmsSearch
  onSearchChange: (next: AlarmsSearch) => void
}

/** What both modes of the page share, and so what a switch of the mode keeps: the text. The time window is global and stays in the URL on its own. */
function carried(search: AlarmsSearch): Partial<AlarmsSearch> {
  return {
    ...(search.q !== undefined && { q: search.q, ...matchModeOf(search) }),
    ...(search.serviceId !== undefined && { serviceId: search.serviceId }),
  }
}

/** Switches between the two modes of the page (UI_DESIGN §4.4); the mode is in the URL. */
function ViewToggle({ search, onSearchChange }: AlarmsPageProps) {
  const incidents = search.view === 'incidents'
  const options = [
    { id: 'incidents', label: 'Incidents', on: incidents },
    { id: 'alarms', label: 'Raw alarms', on: !incidents },
  ] as const
  return (
    <div role="group" aria-label="Alarm view" className="ml-auto inline-flex rounded-chip border border-line">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          aria-pressed={o.on}
          onClick={() => {
            if (!o.on) onSearchChange({ ...(o.id === 'incidents' && { view: 'incidents' as const }), ...carried(search) })
          }}
          className={cn('px-3 py-0.5 font-medium first:rounded-l-chip last:rounded-r-chip', o.on ? 'bg-accent text-on-state' : 'text-fg-2 hover:bg-surface')}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

/** The incidents mode: rolled-up problems with their drawer. A raw alarm opened from an incident replaces the incident drawer until it is closed. */
function IncidentsPage({ search, onSearchChange }: AlarmsPageProps) {
  return (
    <section aria-labelledby="page-title" className="flex h-full min-h-0 flex-col gap-3">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Alarms
        </h1>
        <ViewToggle search={search} onSearchChange={onSearchChange} />
      </header>
      <IncidentsView
        search={{ ...search, incident: search.alarm ? undefined : search.incident }}
        onSearchChange={(next) => { onSearchChange({ ...next, ...(search.alarm && search.incident && { incident: search.incident }), ...(search.alarm && { alarm: search.alarm }) }) }}
        onOpenAlarm={(id) => { onSearchChange({ ...search, alarm: id }) }}
      />
      <AlarmDrawer alarmId={search.alarm} onClose={() => { onSearchChange({ ...search, alarm: undefined }) }} />
    </section>
  )
}

/** The alarms page: incidents or the raw alarm list. The raw list is the default. */
export function AlarmsPage({ search: urlSearch, ...rest }: AlarmsPageProps) {
  // The router keeps the keys the validation dropped (a range that ends before it starts) in the search it hands out:
  // read the URL through the validation here too, so that the page shows what the list shows.
  const search = useMemo(() => validateAlarmsSearch({ ...urlSearch }), [urlSearch])
  return search.view === 'incidents' ? <IncidentsPage search={search} {...rest} /> : <RawAlarms search={search} {...rest} />
}

/** The list's filters as the server's ack-matching endpoint reads them (the same parameters as GET /alarms). */
function matchFilterOf(filter: AlarmFilter): Record<string, string[]> {
  // A relative range is fixed at the moment the operator asks, so the preview and the acknowledge agree.
  const { from, to } = windowParams(filter)
  return {
    ...(filter.state && { state: [filter.state] }),
    ...(filter.severity && filter.severity.length > 0 && { severity: [...filter.severity] }),
    ...(filter.bound && { bound: [filter.bound] }),
    ...(filter.vdcmId && { vdcmId: [filter.vdcmId] }),
    ...(filter.serviceId && { serviceId: [filter.serviceId] }),
    ...(from && { from: [from] }),
    ...(to && { to: [to] }),
    ...(filter.q && { q: [filter.q], ...matchModeArrays(filter) }),
  }
}

function RawAlarms({ search, onSearchChange }: AlarmsPageProps) {
  const { preferences } = usePreferences()
  const session = useSession()
  const canAck = hasRole(session.role, 'operator')
  const canDelete = hasRole(session.role, 'engineer')
  const [dialog, setDialog] = useState<'selected' | 'delete' | null>(null)
  const [matching, setMatching] = useState<Record<string, string[]> | null>(null)
  const now = useNow()
  const aw = useAlarmWindow()
  const tagFilter = useTagFilter()
  const showOpenNow = useShowOpenNow()
  const state = effectiveState(search.state, aw.active)
  const filter: AlarmFilter = {
    ...(state !== undefined && { state }),
    ...(search.severity && { severity: search.severity }),
    ...(search.bound && { bound: search.bound }),
    ...(search.vdcmId && { vdcmId: search.vdcmId }),
    ...(search.serviceId && { serviceId: search.serviceId }),
    ...aw.filter,
    ...(search.q && { q: search.q, ...matchModeOf(search) }),
  }
  const query = alarmsQuery(filter)
  const list = useInfiniteQuery({ ...query, placeholderData: keepPreviousData })
  const vdcms = useQuery(vdcmsQuery({}))
  const items = useMemo(() => flatten(list.data), [list.data])
  const total = list.data?.pages[0]?.total
  usePublishMatchCount(total, list.isFetching, 'alarms')
  const { watchEnd, footer } = useLoadMoreList(list, query.queryKey, items.length, 'alarms')
  const ids = useMemo(() => items.map((a) => a.id), [items])
  const selection = useRowSelection(ids, JSON.stringify(filter))
  const selectedLabels = useMemo(
    () => Object.fromEntries(items.filter((a) => selection.selected.has(a.id)).map((a) => [a.id, alarmName(a.name)])),
    [items, selection.selected],
  )
  const selectedAlarms = useMemo(() => items.filter((a) => selection.selected.has(a.id)), [items, selection.selected])
  const vdcmChoice = vdcms.data?.items.find((v) => v.id === search.vdcmId)
  const filterText = [
    state === undefined ? 'open alarms' : state === 'all' ? 'all states' : `${state} alarms`,
    ...(search.severity && search.severity.length > 0 ? [`severity ${search.severity.join(', ')}`] : []),
    ...(search.bound ? [search.bound === 'true' ? 'bound to an entity' : 'unbound'] : []),
    ...(search.vdcmId ? [`Device ${vdcmChoice ? displayName(vdcmChoice) : search.vdcmId}`] : []),
    ...(search.serviceId ? [`service ${search.serviceId}`] : []),
    ...(aw.tw.spec ? [`active in window: ${describeWindow(aw.tw.spec, preferences.timeZone, aw.tw.nowMs).text}`] : []),
    ...(search.q ? [`matching “${search.q}”${describeMode(matchModeOf(search))}`] : []),
  ].join(' · ')

  const vdcmOptions = useMemo(
    () =>
      [...(vdcms.data?.items ?? [])]
        .map((v) => ({ value: v.id, label: displayName(v) }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    [vdcms.data],
  )
  const filtered = Object.keys(search).some((k) => k !== 'alarm' && k !== 'view' && k !== 'incident' && k !== 'unacked')
  const set = (patch: Partial<AlarmsSearch>) => {
    const next = { ...search, ...patch }
    // "Open" is the default only while no window is set; with one it has to stay in the URL to mean something.
    onSearchChange(next.state === 'open' && !aw.active ? { ...next, state: undefined } : next)
  }

  return (
    <section aria-labelledby="page-title" className="flex h-full min-h-0 flex-col gap-3">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Alarms
        </h1>
        {total !== undefined && (
          <span className="num text-fg-2" aria-label={`${total} alarms`}>
            {formatCount(total)}
          </span>
        )}
        <ViewToggle search={search} onSearchChange={onSearchChange} />
      </header>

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
          label="Bound"
          anyLabel="Any"
          value={search.bound ?? ''}
          options={BOUND_OPTIONS}
          onChange={(v) => { set({ bound: v === '' ? undefined : (v as AlarmBound) }) }}
        />
        <SelectFilter
          label="Device"
          anyLabel="All devices"
          value={search.vdcmId ?? ''}
          options={vdcmOptions}
          onChange={(v) => { set({ vdcmId: v === '' ? undefined : v }) }}
        />
        {search.serviceId && <ServiceFilterChip serviceId={search.serviceId} onClear={() => { set({ serviceId: undefined }) }} />}
        {filtered && (
          <button
            type="button"
            className="text-body text-accent underline-offset-2 hover:underline"
            onClick={() => { onSearchChange(search.alarm ? { alarm: search.alarm } : {}) }}
          >
            Clear filters
          </button>
        )}
        {canAck && search.state !== 'cleared' && items.length > 0 && (
          <Button
            className="ml-auto"
            onClick={() => { setMatching(matchFilterOf(filter)) }}
          >
            Acknowledge all matching…
          </Button>
        )}
      </div>

      <AlarmWindowNote what="Alarms" window={aw} onShowOpenNow={showOpenNow} explainDefault />

      {list.isError && list.data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the list. Showing the data loaded earlier.
        </p>
      )}

      {list.isError && !list.data ? (
        <QueryError what="the alarms" error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <>
          <AlarmTable
            label="Alarms"
            alarms={items}
            isLoading={list.isPending}
            now={now}
            zone={preferences.timeZone}
            rowHeight={ROW_HEIGHT_PX[preferences.density]}
            onOpen={(a) => { set({ alarm: a.id }) }}
            {...(canAck && {
              selection: {
                selected: selection.selected,
                onToggle: selection.toggle,
                onToggleAll: selection.toggleAll,
                onClear: selection.clear,
                rowLabel: (a: AlarmItem) => `Select ${alarmName(a.name)}`,
              },
            })}
            scrollEnd={<div ref={watchEnd} aria-hidden="true" data-testid="load-more-sentinel" className="h-px" />}
            className="min-h-0 flex-1"
            empty={
              filtered ? (
                <EmptyState
                  title="No alarms match these filters"
                  {...(tagFilter.applied && { description: `Only ${tagFilter.scope} are included.`, action: <ShowAllDevices /> })}
                />
              ) : aw.active ? (
                <EmptyState
                  {...tagEmpty(
                    tagFilter,
                    { title: 'No alarms in this window', description: 'Nothing was open on any device in the chosen time window.' },
                    'No alarms',
                    'Nothing was open on a device that matches the tag filter in the chosen time window.',
                  )}
                />
              ) : (
                <EmptyState
                  tone="ok"
                  {...tagEmpty(
                    tagFilter,
                    { title: 'No open alarms', description: 'Nothing is alarming on any device right now.' },
                    'No open alarms',
                    'Nothing is alarming on a device that matches the tag filter right now. Alarms on other devices are not shown.',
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
          what="alarm"
          onAcknowledge={() => { setDialog('selected') }}
          {...(canDelete && { onDelete: () => { setDialog('delete') } })}
          onClear={selection.clear}
        />
      )}
      {canAck && (
        <>
          <BulkAckDialog
            kind="alarm"
            open={dialog === 'selected'}
            onOpenChange={(o) => { setDialog(o ? 'selected' : null) }}
            ids={[...selection.selected]}
            labels={selectedLabels}
            onDone={selection.remove}
          />
          {canDelete && (
            <BulkDeleteDialog
              open={dialog === 'delete'}
              onOpenChange={(o) => { setDialog(o ? 'delete' : null) }}
              alarms={selectedAlarms}
              onDone={(gone) => {
                selection.remove(gone)
                // The drawer must not stay on an alarm that no longer exists.
                if (search.alarm !== undefined && gone.includes(search.alarm)) set({ alarm: undefined })
              }}
            />
          )}
          <AckMatchingDialog
            kind="alarm"
            open={matching !== null}
            onOpenChange={(o) => { if (!o) setMatching(null) }}
            filter={matching ?? {}}
            filterText={filterText}
          />
        </>
      )}

      <AlarmDrawer alarmId={search.alarm} onClose={() => { set({ alarm: undefined }) }} />
    </section>
  )
}
