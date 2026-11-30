import { useQuery } from '@tanstack/react-query'
import { haGroupsQuery, modeOf } from '@/api/haGroups'
import type { Vdcm } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { HA_MODE_LABEL } from '@/domain/haMode'
import { HA_ROLE_LABEL } from '@/domain/vdcm'
import type { GroupsIntent } from './HaGroupsDialog'
import { groupTypeOf, groupTypeOfRole, haStateOf } from './ha'

interface DeviceHaBlockProps {
  vdcm: Vdcm
  /** Opens the HA groups dialog (on top of this one) on the given view. */
  onOpenGroups: (intent: GroupsIntent) => void
}

/**
 * The HA of one device, read-only: the membership is edited in the HA group dialog only. Three states: in a group, declared
 * by a role without a group (an implicit pair), or alone.
 */
export function DeviceHaBlock({ vdcm, onOpenGroups }: DeviceHaBlockProps) {
  const { ha } = vdcm
  const state = haStateOf(ha)
  const groups = useQuery({ ...haGroupsQuery, enabled: state === 'member' })
  const group = groups.data?.items.find((g) => g.id === ha.groupId)
  const groupName = ha.groupName ?? group?.name ?? ha.groupId ?? 'group'
  const type = groupTypeOf(ha) ?? 'pair'
  const makeLabel = type === 'pool' ? 'Make a group…' : 'Make a pair with…'
  return (
    <section aria-labelledby="dev-ha" className="flex flex-col gap-2 sm:col-span-2">
      <h3 id="dev-ha" className="font-medium">
        High availability
      </h3>
      {state === 'member' && ha.groupId !== null ? (
        <div className="flex flex-wrap items-center gap-2">
          <p>
            Member of group <span className="font-semibold">{groupName}</span> as {HA_ROLE_LABEL[ha.role].toLowerCase()}
            {type === 'pair' && group !== undefined && <> · {HA_MODE_LABEL[modeOf(group)]}</>}
            {type === 'pool' && <> · pool</>}
          </p>
          <Button
            onClick={() => {
              onOpenGroups({ kind: 'edit', groupId: ha.groupId as string })
            }}
          >
            Open group {groupName}
          </Button>
        </div>
      ) : state === 'declared' ? (
        <div className="flex flex-col gap-2">
          <p role="note" className="rounded-chip border border-state-warning px-2 py-1.5">
            Declared as {HA_ROLE_LABEL[ha.role].toLowerCase()}, but not in an HA group. The name, the mode, notifications and joining services by name only work for a group.
          </p>
          <div>
            <Button
              onClick={() => {
                onOpenGroups({ kind: 'create', prefill: { type: groupTypeOfRole(ha.role), members: [{ vdcmId: vdcm.id, role: ha.role as Exclude<typeof ha.role, 'standalone'> }] } })
              }}
            >
              Make a group…
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <p>Not in a group.</p>
          <Button
            onClick={() => {
              onOpenGroups({ kind: 'create', prefill: { type: 'pair', members: [{ vdcmId: vdcm.id, role: 'main' }] } })
            }}
          >
            {makeLabel}
          </Button>
        </div>
      )}
      {(ha.warnings ?? []).map((w) => (
        <p key={w} role="status" className="text-data text-fg-2">
          {w}
        </p>
      ))}
    </section>
  )
}
