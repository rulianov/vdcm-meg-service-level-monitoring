import { Link } from '@tanstack/react-router'
import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { flatten } from '@/api/readApi'
import { useSession } from '@/api/session'
import { hasRole } from '@/domain/roles'
import { SERVICE_FUNCTIONS, serviceGroupsQuery, type ServiceFilter } from '@/api/services'
import { vdcmsQuery } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { QueryError } from '@/components/ui/QueryError'
import { SearchBox } from '@/components/ui/SearchBox'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { HEALTH_META, HEALTH_STATES } from '@/domain/health'
import { TAG_COUNT_NOTE, tagEmpty, ShowAllDevices, useTagFilter } from '@/features/deviceTags'
import { displayName } from '@/features/vdcms/display'
import { formatCount } from '@/lib/format'
import { matchModeOf } from '@/lib/matchMode'
import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { functionName } from './parts'
import type { ServicesSearch } from './search'
import { ChannelTable } from './ChannelTable'
import { usePublishMatchCount } from '@/features/search/matchCount'

const STATE_FILTER: FilterDef = {
  kind: 'select',
  id: 'state',
  label: 'State',
  options: HEALTH_STATES.map((s) => ({ value: s, label: HEALTH_META[s].label })),
}
const FUNCTION_FILTER: FilterDef = {
  kind: 'select',
  id: 'function',
  label: 'Function',
  options: SERVICE_FUNCTIONS.map((f) => ({ value: f, label: functionName(f) })),
}

const GROUPING_TEXT: Record<string, string> = {
  channel_id: 'Grouped by Channel ID',
  channel_id_only: 'Grouped by Channel ID (only services that have one)',
  name: 'Grouped by service name',
}

/** Says how the list is grouped, and where an administrator changes it. Nothing for an ungrouped list. */
function GroupingHint({ groupBy }: { groupBy: string }) {
  const session = useSession()
  const text = GROUPING_TEXT[groupBy]
  if (!text) return null
  return (
    <span className="text-fg-2">
      {text}
      {hasRole(session.role, 'admin') && (
        <>
          {' · '}
          <Link to="/admin" search={{ tab: 'services' } as never} className="text-accent underline-offset-2 hover:underline">
            Change
          </Link>
        </>
      )}
    </span>
  )
}

interface ServicesPageProps {
  search: ServicesSearch
  onSearchChange: (next: ServicesSearch) => void
  onOpen: (id: string) => void
}

export function ServicesPage({ search, onSearchChange, onOpen }: ServicesPageProps) {
  const { preferences } = usePreferences()
  const tagFilter = useTagFilter()
  const now = useNow()
  const filter: ServiceFilter = {
    ...(search.state && { state: search.state }),
    ...(search.q && { q: search.q, ...matchModeOf(search) }),
    ...(search.vdcmId && { vdcmId: search.vdcmId }),
    ...(search.function && { function: search.function }),
    ...(search.identity && { identity: search.identity }),
  }
  const list = useInfiniteQuery({ ...serviceGroupsQuery(filter), placeholderData: keepPreviousData })
  const vdcms = useQuery(vdcmsQuery({}))
  const items = useMemo(() => flatten(list.data), [list.data])
  const total = list.data?.pages[0]?.total
  const grouping = list.data?.pages[0]?.grouping
  usePublishMatchCount(total, list.isFetching, 'channels')
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  const toggle = (key: string) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }

  const vdcmOptions = useMemo(
    () =>
      [...(vdcms.data?.items ?? [])]
        .map((v) => ({ value: v.id, label: displayName(v) }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    [vdcms.data],
  )
  const filterValue: FilterValue = {
    ...(search.state && { state: search.state }),
    ...(search.function && { function: search.function }),
  }
  const filtered = Object.keys(search).length > 0

  return (
    <section aria-labelledby="page-title" className="flex h-full min-h-0 flex-col gap-3">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Services
        </h1>
        {total !== undefined && (
          <span
            className="num text-fg-2"
            aria-label={`${total} channels`}
            title={`Channels. Services that read the same input are one entry, and a channel carried on several paths is one row.${tagFilter.applied ? ` ${TAG_COUNT_NOTE}` : ''}`}
          >
            {formatCount(total)}
          </span>
        )}
        {grouping && <GroupingHint groupBy={grouping.groupBy} />}
      </header>

      <div className="flex flex-wrap items-center gap-3">
        <SearchBox
          label="Search services"
          placeholder="Search name, channel, address"
          value={search.q ?? ''}
          onCommit={(q, m) => { onSearchChange({ ...search, q: q === '' ? undefined : q, qWord: q === '' ? undefined : m.qWord, qRegex: q === '' ? undefined : m.qRegex }) }}
          mode={matchModeOf(search)}
        />
        <FilterBar
          filters={[STATE_FILTER, FUNCTION_FILTER]}
          value={filterValue}
          onChange={(next) => {
            onSearchChange({
              ...search,
              state: next.state ? [...next.state] : undefined,
              function: next.function ? [...next.function] : undefined,
            })
          }}
        />
        <SelectFilter
          label="Identity"
          anyLabel="Any identity"
          value={search.identity ?? ''}
          options={[{ value: 'unreliable', label: 'Unreliable' }]}
          onChange={(v) => { onSearchChange({ ...search, identity: v === 'unreliable' ? 'unreliable' : undefined }) }}
        />
        <SelectFilter
          label="Device"
          anyLabel="All devices"
          value={search.vdcmId ?? ''}
          options={vdcmOptions}
          onChange={(v) => { onSearchChange({ ...search, vdcmId: v === '' ? undefined : v }) }}
        />
      </div>

      {list.isError && list.data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the list. Showing the data loaded earlier.
        </p>
      )}

      {list.isError && !list.data ? (
        <QueryError what="the services" error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <>
          <ChannelTable
            label="Services"
            groups={items}
            expanded={expanded}
            onToggle={toggle}
            isLoading={list.isPending}
            now={now}
            zone={preferences.timeZone}
            rowHeight={ROW_HEIGHT_PX[preferences.density]}
            onOpen={(s) => { onOpen(s.id) }}
            className="min-h-0 flex-1"
            empty={
              filtered ? (
                <EmptyState
                  title="No services match these filters"
                  {...(tagFilter.applied && { description: `Only ${tagFilter.scope} are included.` })}
                  action={
                    <span className="flex flex-wrap justify-center gap-2">
                      <Button onClick={() => { onSearchChange({}) }}>Clear filters</Button>
                      {tagFilter.applied && <ShowAllDevices />}
                    </span>
                  }
                />
              ) : (
                <EmptyState
                  {...tagEmpty(
                    tagFilter,
                    { title: 'No services yet', description: 'Services appear after a device has been discovered.' },
                    'No services',
                    'No service runs on a device that matches the tag filter. Services on other devices are not shown.',
                  )}
                />
              )
            }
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
    </section>
  )
}
