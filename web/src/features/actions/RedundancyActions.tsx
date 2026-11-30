import { useQueryClient } from '@tanstack/react-query'
import { Info } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import type { RedundancyAction } from '@/api/actions'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { ActionDialog, LEVEL_LABEL } from './ActionDialog'
import { SyncNote } from './SyncNote'
import { actionKey, legState } from './switchModel'
import { refreshSwitch } from './switchSync'
import { useActionsView } from './useActionsView'

interface Group {
  vdcmId: string
  vdcmName: string
  hopLeg: string
  hopActive: boolean
  haMode: RedundancyAction['haMode']
  entities: { entityId: string; label: string; level: string; actions: RedundancyAction[] }[]
}

/** Actions by device, then by the thing they switch, in the order the server sent them. */
function groupActions(items: readonly RedundancyAction[]): Group[] {
  const groups: Group[] = []
  for (const a of items) {
    let g = groups.find((x) => x.vdcmId === a.vdcmId)
    if (!g) {
      g = { vdcmId: a.vdcmId, vdcmName: a.vdcmName, hopLeg: a.hopLeg, hopActive: a.hopActive, haMode: a.haMode, entities: [] }
      groups.push(g)
    }
    let e = g.entities.find((x) => x.entityId === a.entity.entityId && x.level === a.level)
    if (!e) {
      e = { entityId: a.entity.entityId, label: a.entity.label, level: a.level, actions: [] }
      g.entities.push(e)
    }
    e.actions.push(a)
  }
  return groups
}

/**
 * `held`: the list and the live path disagree about which leg carries (a switch has just happened): the title is there, the button and the
 * ACTIVE mark are not, the note at the top of the panel says why.
 */
function ActionRow({ action, canExecute, held, onPick }: { action: RedundancyAction; canExecute: boolean; held: boolean; onPick: (a: RedundancyAction) => void }) {
  const noteId = useId()
  if (held) {
    return (
      <li data-action-held className="flex flex-col gap-0.5 py-1">
        <span className="py-1 text-fg-2">{action.title}</span>
      </li>
    )
  }
  const runnable = action.available && canExecute
  const note = !action.available
    ? (action.reason ?? 'This action is not available.')
    : !canExecute
      ? 'Engineers and admins can run this action.'
      : undefined
  return (
    <li className="flex flex-col gap-0.5 py-1">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="secondary"
          className="h-auto max-w-full py-1 text-left whitespace-normal"
          disabled={!runnable}
          aria-describedby={note !== undefined ? noteId : undefined}
          onClick={() => {
            onPick(action)
          }}
        >
          {action.title}
        </Button>
        {action.currentlyActive && (
          <span className="tone-ok inline-flex items-center rounded-chip border border-[var(--tone)] px-1.5 py-px text-data font-semibold">ACTIVE</span>
        )}
      </div>
      {note !== undefined && (
        <p id={noteId} className="flex items-start gap-1 text-data text-fg-2">
          <Info className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          {note}
        </p>
      )}
    </li>
  )
}

interface RedundancyActionsProps {
  serviceId: string
}

/**
 * Redundancy actions of a service (`GET /services/{id}/actions`): switch the output, the active input or the processing
 * backup by hand. Operators see the list read-only; engineers and admins run an action through a confirmation that
 * asks for a reason. Viewers do not see the panel.
 */
export function RedundancyActions({ serviceId }: RedundancyActionsProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const headingId = useId()
  const allowed = hasRole(session.role, 'operator')
  // The same reading of the list as the Make active buttons of the diagram (useActionsView.ts).
  const view = useActionsView(serviceId, { enabled: allowed })
  const query = view.query
  const [picked, setPicked] = useState<RedundancyAction | undefined>(undefined)
  const groups = useMemo(() => groupActions(view.items), [view.items])
  if (!allowed) return null

  const forbidden = query.error instanceof ApiError && query.error.status === 403
  if (forbidden) return null
  const canExecute = query.data?.canExecute ?? false

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3 rounded-card border border-line bg-surface p-3">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <h2 id={headingId} className="text-title font-semibold">
          Redundancy actions
        </h2>
        <p className="text-fg-2">Switch between main and backup by hand. State is from the last inventory; the device is read again when you confirm.</p>
      </div>

      {query.isPending ? (
        <SkeletonRows rows={3} label="Loading redundancy actions" />
      ) : query.isError ? (
        <QueryError what="the redundancy actions" error={query.error} onRetry={() => void query.refetch()} />
      ) : groups.length === 0 ? (
        <EmptyState
          title="No redundancy to switch"
          description="No backup input, alternate or processing backup is configured on this service."
          className="py-6"
        />
      ) : (
        <div className="flex flex-col gap-3">
          {!canExecute && (
            <p role="status" className="text-fg-2">
              You can see these actions but not run them: switching needs the engineer role.
            </p>
          )}
          <SyncNote view={view} />
          {groups.map((g) => (
            <section key={g.vdcmId} aria-label={g.vdcmName} className="flex flex-col gap-2">
              <h3 className="font-semibold">
                {g.vdcmName}{' '}
                <span className="font-normal text-fg-2">
                  ({legState(g)})
                </span>
              </h3>
              {g.entities.map((e) => (
                <div key={`${e.level}:${e.entityId}`} className="rounded-card border border-line px-3 py-2">
                  <p className="text-fg-2">
                    <span className="num font-medium text-fg">{e.label}</span> · {LEVEL_LABEL[e.level] ?? e.level}
                  </p>
                  <ul aria-label={`${g.vdcmName} ${e.label} actions`} className="flex flex-col divide-y divide-line">
                    {e.actions.map((a) => (
                      <ActionRow key={a.id} action={a} canExecute={canExecute} held={view.stale.has(actionKey(a, serviceId))} onPick={setPicked} />
                    ))}
                  </ul>
                </div>
              ))}
            </section>
          ))}
        </div>
      )}

      <ActionDialog
        serviceId={picked?.serviceId ?? serviceId}
        pageServiceId={serviceId}
        action={picked}
        onClose={() => {
          setPicked(undefined)
          // The page asks for a merged service by its own id and the action runs on the member that owns it: both are read again.
          refreshSwitch(queryClient, [serviceId, picked?.serviceId])
        }}
      />
    </section>
  )
}
