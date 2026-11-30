/** Roles in ascending privilege (docs/UI_DESIGN.md §2.2, API_SPEC §1). */
export const ROLES = ['viewer', 'operator', 'engineer', 'admin'] as const
export type Role = (typeof ROLES)[number]

export function hasRole(actual: Role, minimum: Role): boolean {
  return ROLES.indexOf(actual) >= ROLES.indexOf(minimum)
}
