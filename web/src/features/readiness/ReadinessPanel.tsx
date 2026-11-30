import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleHelp, CircleOff, CircleX, Loader2, RefreshCw } from 'lucide-react'
import { useId, useState } from 'react'
import { ApiError } from '@/api/client'
import {
  checkReadiness,
  readinessKeys,
  vdcmReadinessQuery,
  type ReadinessItem,
  type ReadinessItemState,
  type ReadinessState,
} from '@/api/readiness'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { formatRelative } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { EnableDialog } from './EnableDialog'
import { REFUSAL_TEXT, STATE_LABEL } from './labels'

const CHIP_TONE: Record<ReadinessState, { Icon: typeof CircleCheck; classes: string }> = {
  ok: { Icon: CircleCheck, classes: 'border-state-ok text-state-ok' },
  needs_enable: { Icon: CircleX, classes: 'border-state-alarm text-state-alarm' },
  unknown: { Icon: CircleHelp, classes: 'border-line text-fg-2' },
  not_supported: { Icon: CircleOff, classes: 'border-line text-fg-2' },
}

/** State of one item as a chip: icon and word, never colour alone. */
export function StateChip({ state }: { state: ReadinessState }) {
  const { Icon, classes } = CHIP_TONE[state]
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 rounded-chip border px-1.5 text-data font-medium ${classes}`}>
      <Icon className="size-3.5" aria-hidden="true" />
      {STATE_LABEL[state]}
    </span>
  )
}

function checkError(error: unknown): string {
  if (!(error instanceof ApiError)) return 'Could not reach the monitor to check the device.'
  if (error.status === 502 || error.status === 504) return `The device could not be read: ${error.message}`
  return error.message
}

interface ReadinessPanelProps {
  vdcmId: string
  vdcmName: string
}

/**
 * "Monitoring readiness" of a vDCM (UI_DESIGN §4.5, API_SPEC §3.10a): whether its alarms, the thumbnail service and the
 * metrics exposure are switched on, from the stored facts, with a live check and a confirmed switch-on for engineers.
 * Viewers and operators see the state only.
 */
export function ReadinessPanel({ vdcmId, vdcmName }: ReadinessPanelProps) {
  const headingId = useId()
  const session = useSession()
  const queryClient = useQueryClient()
  const now = useNow(30_000)
  const canEnable = hasRole(session.role, 'engineer')
  const isAdmin = hasRole(session.role, 'admin')
  const query = useQuery(vdcmReadinessQuery(vdcmId))
  const [dialog, setDialog] = useState<ReadinessItem[] | undefined>(undefined)

  const check = useMutation({
    mutationFn: () => checkReadiness(vdcmId, session.csrfToken),
    onSuccess: (data) => {
      queryClient.setQueryData(readinessKeys.detail(vdcmId), data)
    },
  })

  const data = query.data
  const off = (data?.items ?? []).filter((i) => i.state === 'needs_enable')
  // Engineers cannot switch alarms on; they are offered the rest.
  const offForMe = off.filter((i) => i.item !== 'alarms' || isAdmin)

  let body
  if (query.isPending) {
    body = <SkeletonRows rows={3} label="Loading monitoring readiness" />
  } else if (data === undefined) {
    body = <QueryError what="the monitoring readiness" error={query.error} onRetry={() => void query.refetch()} />
  } else {
    body = (
      <ul className="flex flex-col divide-y divide-line rounded-card border border-line">
        {data.items.map((it) => (
          <ItemRow
            key={it.item}
            it={it}
            now={now}
            detailed={canEnable}
            canEnable={canEnable && data.canEnable && (it.item !== 'alarms' || isAdmin)}
            onEnable={() => {
              setDialog([it.item])
            }}
          />
        ))}
      </ul>
    )
  }

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2 lg:col-span-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 id={headingId} className="font-semibold">
          Monitoring readiness
        </h2>
        {data !== undefined && <StateChip state={data.overall} />}
        {canEnable && (
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button
              onClick={() => {
                check.mutate()
              }}
              disabled={check.isPending}
              title="Read the device now with the read account; nothing is written"
            >
              {check.isPending ? <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" /> : <RefreshCw className="size-4" aria-hidden="true" />}
              {check.isPending ? 'Checking…' : 'Check now'}
            </Button>
            <Button
              variant="primary"
              disabled={data === undefined || !data.canEnable || offForMe.length === 0}
              onClick={() => {
                setDialog(offForMe.map((i) => i.item))
              }}
            >
              Enable all that are off…
            </Button>
          </div>
        )}
      </div>
      <p className="text-data text-fg-2">
        What the monitor needs on {vdcmName} to see it: the alarms it relies on, the thumbnail service and the REST metrics. The state is from
        the last audit and check{canEnable ? '; Check now reads the device again' : ''}.
      </p>
      {check.isError && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
          {checkError(check.error)}
        </p>
      )}
      {canEnable && data !== undefined && !data.canEnable && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          Switching on is not possible now: {data.canEnableCode !== undefined ? (REFUSAL_TEXT[data.canEnableCode] ?? data.canEnableReason) : data.canEnableReason}
        </p>
      )}
      {query.isError && data !== undefined && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh. Showing the last data.
        </p>
      )}
      {body}
      {canEnable && !isAdmin && off.some((i) => i.item === 'alarms') && (
        <p className="text-data text-fg-2">Switching alarms on needs an administrator.</p>
      )}
      <EnableDialog
        targets={dialog === undefined ? undefined : [{ id: vdcmId, name: vdcmName }]}
        initialItems={dialog ?? []}
        onClose={() => {
          setDialog(undefined)
        }}
      />
    </section>
  )
}

interface ItemRowProps {
  it: ReadinessItemState
  now: Date
  detailed: boolean
  canEnable: boolean
  onEnable: () => void
}

function ItemRow({ it, now, detailed, canEnable, onEnable }: ItemRowProps) {
  const detailId = useId()
  return (
    <li className="flex flex-wrap items-start gap-x-3 gap-y-1 px-3 py-2">
      <div className="min-w-0 flex-1 basis-64">
        <p className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{it.label}</span>
          <StateChip state={it.state} />
        </p>
        <div id={detailId}>
          {detailed && it.reason !== undefined && it.reason !== '' && <p className="mt-0.5">{it.reason}</p>}
          {detailed && it.current !== undefined && it.current !== '' && (
            <p className="mt-0.5 text-data text-fg-2">
              Now: <span className="num">{it.current}</span>
            </p>
          )}
          {it.checkedAt !== null && (
            <p className="mt-0.5 text-data text-fg-2">
              Read <time dateTime={it.checkedAt}>{formatRelative(new Date(it.checkedAt), now)}</time>
            </p>
          )}
        </div>
      </div>
      {canEnable && it.state === 'needs_enable' && (
        <Button onClick={onEnable} aria-label={`Enable ${it.label.toLowerCase()}…`} aria-describedby={detailId}>
          Enable…
        </Button>
      )}
    </li>
  )
}
