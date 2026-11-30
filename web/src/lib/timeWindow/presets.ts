import { liveSpec, type TimeSpec } from './spec'
import { calendarWindow, type CalendarId } from './zone'
import type { TimeZoneMode } from '@/lib/format'

/** Presets that end now. The ids are the `from` values they write (`now-6h`). */
export const RELATIVE_PRESETS = [
  { id: 'now-15m', label: '15 min', long: 'Last 15 minutes', seconds: 15 * 60 },
  { id: 'now-1h', label: '1 h', long: 'Last hour', seconds: 3600 },
  { id: 'now-6h', label: '6 h', long: 'Last 6 hours', seconds: 6 * 3600 },
  { id: 'now-24h', label: '24 h', long: 'Last 24 hours', seconds: 24 * 3600 },
  { id: 'now-7d', label: '7 d', long: 'Last 7 days', seconds: 7 * 86_400 },
  { id: 'now-30d', label: '30 d', long: 'Last 30 days', seconds: 30 * 86_400 },
  { id: 'now-90d', label: '90 d', long: 'Last 90 days', seconds: 90 * 86_400 },
] as const

export type RelativePresetId = (typeof RELATIVE_PRESETS)[number]['id']

/** Calendar presets are cut at midnight in the zone of the top bar and then fixed to instants. */
export const CALENDAR_PRESETS: readonly { id: CalendarId; label: string }[] = [
  { id: 'today', label: 'Today' },
  { id: 'yesterday', label: 'Yesterday' },
  { id: 'thisMonth', label: 'This month' },
  { id: 'lastMonth', label: 'Last month' },
]

export function relativePreset(seconds: number): (typeof RELATIVE_PRESETS)[number] | undefined {
  return RELATIVE_PRESETS.find((p) => p.seconds === seconds)
}

export function presetSpec(id: RelativePresetId): TimeSpec {
  const preset = RELATIVE_PRESETS.find((p) => p.id === id)
  return liveSpec(preset?.seconds ?? 3600)
}

export function calendarSpec(id: CalendarId, nowMs: number, zone: TimeZoneMode): TimeSpec {
  const { fromMs, toMs } = calendarWindow(id, nowMs, zone)
  return { from: { kind: 'abs', ms: fromMs }, to: { kind: 'abs', ms: toMs } }
}
