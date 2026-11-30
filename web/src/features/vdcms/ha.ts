import type { Vdcm } from '@/api/vdcms'
import { HA_ROLE_LABEL, type HaGroupType, type HaRole, type HaState } from '@/domain/vdcm'

type Ha = Vdcm['ha']

/** `ha.state` of the API; derived from groupId and role when the backend is older than the field. */
export function haStateOf(ha: Ha): HaState {
  if (ha.state !== undefined) return ha.state
  if (ha.groupId !== null) return 'member'
  return ha.role === 'standalone' ? 'standalone' : 'declared'
}

/** Pair or pool, from `groupType` or, failing that, from the role (main/backup are a pair's, member/spare a pool's). */
export function groupTypeOf(ha: Ha): HaGroupType | undefined {
  if (ha.groupType !== undefined) return ha.groupType
  if (ha.role === 'main' || ha.role === 'backup') return 'pair'
  if (ha.role === 'member' || ha.role === 'spare') return 'pool'
  return undefined
}

/** The type a declared or chosen role belongs to. */
export const groupTypeOfRole = (role: HaRole): HaGroupType => (role === 'member' || role === 'spare' ? 'pool' : 'pair')

/** The text of the HA column: "Main · Mux pair", "Declared main (not confirmed)" or an en dash. */
export function haColumnText(ha: Ha): string {
  switch (haStateOf(ha)) {
    case 'member':
      return `${HA_ROLE_LABEL[ha.role]} · ${ha.groupName ?? ha.groupId ?? 'group'}`
    case 'declared':
      return `Declared ${HA_ROLE_LABEL[ha.role].toLowerCase()} (not confirmed)`
    default:
      return '–'
  }
}

/** Single-device role words for the overview ("Main", "Declared main (not confirmed)", "Standalone"). */
export function haRoleText(ha: Ha): string {
  return haStateOf(ha) === 'declared' ? `Declared ${HA_ROLE_LABEL[ha.role].toLowerCase()} (not confirmed)` : HA_ROLE_LABEL[ha.role]
}
