import { keepPreviousData, useInfiniteQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useMemo, useState } from 'react'
import { alarmsQuery } from '@/api/alarms'
import { flatten } from '@/api/readApi'
import { servicesQuery } from '@/api/services'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { AlarmDrawer } from '@/features/alarms/AlarmDrawer'
import { AlarmTable } from '@/features/alarms/AlarmTable'
import { AlarmWindowNote } from '@/features/alarms/AlarmWindowNote'
import { useAlarmWindow } from '@/features/alarms/windowFilter'
import { ServiceTable } from '@/features/services/ServiceTable'
import { formatCount } from '@/lib/format'
import { useTableEnv } from '@/preferences/useTableEnv'

function LoadMore({ shown, total, loading, onClick }: { shown: number; total: number | undefined; loading: boolean; onClick: () => void }) {
  return (
    <div className="flex items-center gap-3">
      <Button onClick={onClick} disabled={loading}>
        {loading ? 'Loading…' : 'Load more'}
      </Button>
      <span className="text-fg-2">
        Showing {formatCount(shown)} of {formatCount(total ?? shown)}
      </span>
    </div>
  )
}

/** Services that run on this device (`GET /services?vdcmId=`), worst first, with load-more paging. */
export function VdcmServicesPanel({ vdcmId }: { vdcmId: string }) {
  const env = useTableEnv()
  const navigate = useNavigate()
  const list = useInfiniteQuery({ ...servicesQuery({ vdcmId }), placeholderData: keepPreviousData })
  const items = useMemo(() => flatten(list.data), [list.data])
  const total = list.data?.pages[0]?.total

  if (list.isError && !list.data) return <QueryError what="the services" error={list.error} onRetry={() => void list.refetch()} />
  return (
    <div className="flex flex-col gap-3">
      {list.isError && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the list. Showing the data loaded earlier.
        </p>
      )}
      <ServiceTable
        label="Services on this device"
        variant="list"
        services={items}
        isLoading={list.isPending}
        {...env}
        onOpen={(s) => {
          void navigate({ to: '/services/$id', params: { id: s.id } })
        }}
        className="max-h-[32rem]"
        empty={<EmptyState title="No services" description="No service has been found on this device yet. Services appear after discovery." />}
      />
      {list.hasNextPage && (
        <LoadMore shown={items.length} total={total} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
      )}
    </div>
  )
}

/** Alarms raised on this device (`GET /alarms?vdcmId=`): open by default, with the state filter and load-more paging. */
export function VdcmAlarmsPanel({ vdcmId }: { vdcmId: string }) {
  const env = useTableEnv()
  const aw = useAlarmWindow() // the shared time window filters this list too
  // Looking back in time needs the cleared alarms as well, so with a window the state is All unless it was chosen.
  const [chosen, setState] = useState<string | undefined>(undefined)
  const state = chosen ?? (aw.active ? 'all' : 'open')
  const [alarmId, setAlarmId] = useState<string | undefined>(undefined)
  const list = useInfiniteQuery({ ...alarmsQuery({ vdcmId, state, ...aw.filter }), placeholderData: keepPreviousData })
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
        onChange={(v) => {
          setState(v === '' ? 'open' : v)
        }}
      />
      <AlarmWindowNote
        what="Alarms"
        window={aw}
        onShowOpenNow={() => {
          aw.tw.clear()
          setState(undefined)
        }}
      />
      {list.isError && !list.data ? (
        <QueryError what="the alarms" error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <>
          {list.isError && (
            <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
              Could not refresh the list. Showing the data loaded earlier.
            </p>
          )}
          <AlarmTable
            label="Alarms on this device"
            alarms={items}
            isLoading={list.isPending}
            {...env}
            onOpen={(a) => {
              setAlarmId(a.id)
            }}
            className="max-h-[32rem]"
            empty={
              state === 'open' ? (
                <EmptyState tone="ok" title="No open alarms" description="Nothing is alarming on this device right now." />
              ) : (
                <EmptyState title="No alarms" description="No alarm has been raised on this device for the chosen state." />
              )
            }
          />
          {list.hasNextPage && (
            <LoadMore shown={items.length} total={total} loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()} />
          )}
        </>
      )}
      <AlarmDrawer
        alarmId={alarmId}
        onClose={() => {
          setAlarmId(undefined)
        }}
      />
    </div>
  )
}
