import { useRouter } from '@tanstack/react-router'
import { useCallback } from 'react'
import type { TimeWindow } from '@/api/alarms'
import { formatRelative, type TimeZoneMode } from '@/lib/format'
import { formatLength } from '@/lib/timeWindow/display'
import { formatInstantShort, formatSpanText, zoneName } from '@/lib/timeWindow/zone'
import { formatInstant } from '@/lib/timeWindow/spec'
import { useTimeWindow, type TimeWindowState } from '@/features/timeWindow'

/*
 * The Alarms page, its Incidents view and the Alarms tabs of a service and a vDCM take their time filter from the shared
 * window in the URL (docs/UI_DESIGN.md "Global time window"). The server reads it as "was open at any time in
 * [from, to]" (API_SPEC §3.4), so a window that ends now includes everything still open.
 */

/** What the range means, for the tooltip of the note under the filter bar. */
export const WINDOW_HELP =
  'Shows what was open at any time in this window: raised before its end and not cleared before its start. Alarms that are still open are included.'

type WindowFields = Pick<TimeWindowState, 'spec' | 'from' | 'to' | 'clipped' | 'limitSeconds'>

/**
 * The window as the alarm and incident queries take it. A live window with a relative start stays relative (`lastSeconds`):
 * the query key does not change while the window slides, and every poll asks for the current "now - length".
 */
export function alarmWindowOf(tw: WindowFields): TimeWindow {
  const { spec } = tw
  if (!spec || tw.from === undefined || tw.to === undefined) return {}
  if (spec.to.kind === 'now') {
    if (spec.from.kind === 'rel') return { lastSeconds: tw.clipped && tw.limitSeconds !== undefined ? tw.limitSeconds : spec.from.seconds }
    return { from: formatInstant(tw.from) } // since an instant; cut to the page maximum when clipped
  }
  return { from: formatInstant(tw.from), to: formatInstant(tw.to) }
}

export const hasAlarmWindow = (w: TimeWindow): boolean => w.lastSeconds !== undefined || w.from !== undefined || w.to !== undefined

/*
 * The state filter. Without a window the list shows what is open now. With one, looking back needs the cleared alarms
 * too, so the state is "all" unless the user picked one; an explicit "open" in the URL is kept for that case.
 */

/** The `state` the server gets: undefined is "open". */
export function effectiveState(state: string | undefined, windowed: boolean): string | undefined {
  if (state === undefined) return windowed ? 'all' : undefined
  return state === 'open' ? undefined : state
}

/** The value of the State select (`''` is Open). */
export function stateSelectValue(state: string | undefined, windowed: boolean): string {
  return effectiveState(state, windowed) ?? ''
}

/** The URL `state` for a choice in the State select. */
export function stateFromSelect(value: string, windowed: boolean): string | undefined {
  return value === '' ? (windowed ? 'open' : undefined) : value
}

/** The sentence under the filter bar for a window; `what` is "Alarms" or "Incidents". */
export function describeAlarmWindow(tw: WindowFields & { requested: TimeWindowState['requested']; nowMs: number }, zone: TimeZoneMode, what: string): string | undefined {
  const { spec, requested } = tw
  if (!spec || requested === undefined || tw.from === undefined || tw.to === undefined) return undefined
  const zoneText = zoneName(zone)
  if (spec.to.kind === 'now') {
    const body =
      spec.from.kind === 'rel'
        ? `in the last ${formatLength(tw.clipped && tw.limitSeconds !== undefined ? tw.limitSeconds : spec.from.seconds)}`
        : `since ${formatInstantShort(tw.from, zone, tw.nowMs)} ${zoneText}`
    return `${what} active ${body} (live)`
  }
  const span = formatSpanText(tw.from, tw.to, zone, tw.nowMs).replace(/ ?[–] ?/, ' and ')
  return `${what} active between ${span} ${zoneText}, ${formatRelative(new Date(tw.to), new Date(tw.nowMs))}, frozen`
}

export interface AlarmWindow {
  tw: ReturnType<typeof useTimeWindow>
  /** For `alarmsQuery` and `incidentsQuery`. Empty without a window. */
  filter: TimeWindow
  active: boolean
}

/** The shared window as the alarm lists use it. */
export function useAlarmWindow(): AlarmWindow {
  const tw = useTimeWindow()
  const { spec, from, to, clipped, limitSeconds } = tw
  // Query keys hash by value, so the 30 s tick of a live window does not refetch: a relative window has no moving part.
  const filter = alarmWindowOf({ spec, from, to, clipped, limitSeconds })
  return { tw, filter, active: hasAlarmWindow(filter) }
}

/**
 * "Show open now": release the window and leave the state filter at its default, in one history entry. The other filters stay.
 * For the tabs of a service or vDCM, whose state filter is local, call `clear()` of `useTimeWindow()` and reset the state.
 */
export function useShowOpenNow(): () => void {
  const router = useRouter({ warn: false })
  return useCallback(() => {
    void router.navigate({
      to: '.',
      search: ((prev: Record<string, unknown>) => ({ ...prev, state: undefined, from: undefined, to: undefined })) as never,
      resetScroll: false,
    })
  }, [router])
}
