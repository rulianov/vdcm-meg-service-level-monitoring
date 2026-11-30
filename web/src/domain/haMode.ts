/**
 * Operating mode of an HA pair (docs/API_SPEC.md §3.5 `ha-groups`, docs/UI_DESIGN.md "HA groups"). In `active_standby`
 * the backup is idle until the main fails; in `active_active` both devices carry the service all the time, so a backup
 * leg that is active is the normal state. Only a pair (1:1) has the choice; a pool is always active/standby.
 */
export const HA_MODES = ['active_standby', 'active_active'] as const
export type HaMode = (typeof HA_MODES)[number]

export const HA_MODE_LABEL: Record<HaMode, string> = {
  active_standby: 'Active / Standby',
  active_active: 'Active / Active',
}

/** One line of help per mode, as the HA group form shows it. */
export const HA_MODE_HELP: Record<HaMode, string> = {
  active_standby: 'The backup waits and takes over when the main fails. A service running on the backup is a warning.',
  active_active: 'Both devices carry the service all the time. Running on the backup is normal; losing one of the two is a warning.',
}

export const isHaMode = (v: string): v is HaMode => (HA_MODES as readonly string[]).includes(v)

/** The short marker on a path card and a leg name; the full words are its title and accessible name. */
export const ACTIVE_ACTIVE_MARK = 'A/A'
export const ACTIVE_ACTIVE_TITLE = 'Active / Active pair: both devices carry the service'
