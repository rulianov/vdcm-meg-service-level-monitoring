/**
 * A merged service by name and size: "Halcyon Channel · 2 services". A service that stands alone is its name only.
 * A rule, silence, window, mask or purge attached to a merged service applies to every one of its services, so the
 * count is shown wherever a stored service is named (docs/UI_DESIGN.md, "Merged service in pickers").
 */
export function mergedLabel(name: string, memberCount: number | undefined): string {
  return memberCount !== undefined && memberCount > 1 ? `${name} · ${String(memberCount)} services` : name
}

/** "2 services", "1 service". */
export const serviceCountText = (n: number): string => `${String(n)} ${n === 1 ? 'service' : 'services'}`
