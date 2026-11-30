import type { Mask, MaskScopeKind, MaskSelector } from '@/api/masks'
import { mergedLabel } from '@/features/services/mergedLabel'
import { functionShort } from '@/features/services/parts'

/** The alarm a mask selects, in words: `PID Error (alarm 9) · PID 4001 · port 25007`. */
export function describeSelector(s: MaskSelector): string {
  const parts: string[] = []
  if (s.name !== undefined && s.name !== '') parts.push(s.alarmId !== undefined ? `${s.name} (alarm ${s.alarmId})` : s.name)
  else if (s.alarmId !== undefined) parts.push(`Alarm ${s.alarmId}`)
  if (s.pid !== undefined) parts.push(`PID ${s.pid}`)
  if (s.port !== undefined) parts.push(`port ${s.port}`)
  for (const [k, v] of Object.entries(s.detail ?? {})) parts.push(`${k} = ${v}`)
  return parts.join(' · ')
}

export const SCOPE_LABEL: Record<MaskScopeKind, string> = {
  source: 'Source and everything correlated',
  vdcm: 'One device',
  service: 'A service',
}

/** Where a mask applies, in words. */
export function describeScope(m: Pick<Mask, 'scope' | 'scopeRefs'>): string {
  const r = m.scopeRefs
  switch (m.scope.kind) {
    case 'source': {
      const where = r.entityVdcmName ? ` on ${r.entityVdcmName}` : ''
      return `${r.entityName ?? 'a source'}${where} and everything correlated to it`
    }
    case 'vdcm':
      return r.entityName ? `${r.vdcmName ?? 'a device'}, only ${r.entityName}` : (r.vdcmName ?? 'a device')
    case 'service':
      return `Service ${mergedLabel(r.serviceName ?? '', r.serviceMemberCount)}`.trim()
  }
}

/** The one-line meaning of each scope, shown when it is chosen. */
export const SCOPE_HINT: Record<MaskScopeKind, string> = {
  source:
    'The alarm is dropped on this source and on everything correlated to it: every member of the services it belongs to (on any device) and every entity linked to it by the correlation.',
  vdcm: 'The alarm is dropped on this device only.',
  service:
    'The alarm is dropped on every entity of this service, on any device it spans. A service shown with a number (“2 services”) stands for all of those services: the mask covers each of them, also when a service joins or leaves it later.',
}

/** Presets for the expiry of a mask. */
export const EXPIRY_PRESETS = [
  { value: 'never', label: 'Never', ms: 0 },
  { value: '1h', label: 'In 1 hour', ms: 3_600_000 },
  { value: '1d', label: 'In 1 day', ms: 86_400_000 },
  { value: '7d', label: 'In 7 days', ms: 7 * 86_400_000 },
  { value: '30d', label: 'In 30 days', ms: 30 * 86_400_000 },
] as const
export type ExpiryPreset = (typeof EXPIRY_PRESETS)[number]['value']

export function expiryFrom(preset: ExpiryPreset, now: number): string | null {
  const p = EXPIRY_PRESETS.find((x) => x.value === preset)
  return p === undefined || p.ms === 0 ? null : new Date(now + p.ms).toISOString()
}

/**
 * The owner of a source of a merged service, for the list of sources: the services it belongs to. A source that belongs
 * to one service of a merged service names it; the shared input belongs to all of them.
 */
export function sourceOwner(
  entity: { serviceIds?: readonly string[] | undefined },
  service: { memberCount: number; members: readonly { id: string; name: string; functions: readonly string[] }[] },
): string {
  if (service.memberCount < 2) return ''
  const ids = entity.serviceIds ?? []
  if (ids.length === 0) return ''
  if (ids.length > 1) return ids.length >= service.memberCount ? `shared by all ${String(service.memberCount)} services` : `shared by ${String(ids.length)} services`
  const owner = service.members.find((m) => m.id === ids[0])
  if (owner === undefined) return `service ${(ids[0] ?? '').slice(0, 8)}`
  return `${owner.name}${owner.functions.length > 0 ? ` (${owner.functions.map(functionShort).join(' ')})` : ''}`
}

