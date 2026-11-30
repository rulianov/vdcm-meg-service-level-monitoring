import type { TimeZoneMode } from '@/lib/format'
import { relativePreset } from './presets'
import { isLive, resolveSpec, type TimeSpec } from './spec'
import { formatInstantShort, formatSpanText, zoneName } from './zone'

/** A length as one unit: 15 min, 1 h, 24 h, 7 d, 90 min. */
export function formatLength(seconds: number): string {
  if (seconds % 86_400 === 0 && seconds >= 2 * 86_400) return `${String(seconds / 86_400)} d`
  if (seconds % 3600 === 0) return `${String(seconds / 3600)} h`
  if (seconds % 60 === 0) return `${String(seconds / 60)} min`
  return `${String(seconds)} s`
}

export interface WindowDescription {
  state: 'live' | 'frozen'
  /** `Last 1 h`, `Since 07 Nov 09:00 Local`, `07 Nov 09:00–10:00 Local`. */
  text: string
  /** The same with more words, for tooltips and assistive technology. */
  long: string
}

/** What the pill and the strip say about a window. The zone is the top-bar toggle; the URL is not affected. */
export function describeWindow(spec: TimeSpec, zone: TimeZoneMode, nowMs: number): WindowDescription {
  const { fromMs, toMs } = resolveSpec(spec, nowMs)
  const zoneText = zoneName(zone)
  if (isLive(spec)) {
    const text =
      spec.from.kind === 'rel'
        ? `Last ${formatLength(spec.from.seconds)}`
        : `Since ${formatInstantShort(fromMs, zone, nowMs)} ${zoneText}`
    const preset = spec.from.kind === 'rel' ? relativePreset(spec.from.seconds) : undefined
    return { state: 'live', text, long: `Live: ${preset?.long ?? text}, ending now` }
  }
  const text = `${formatSpanText(fromMs, toMs, zone, nowMs)} ${zoneText}`
  return { state: 'frozen', text, long: `Frozen: ${text}` }
}
