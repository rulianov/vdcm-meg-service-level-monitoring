import { validAt } from '@/lib/timeWindow/windowAround'

/** The search of `/chart/$kind/$id/$chartId` besides the time window and the tag filter (which every page has): where it was opened from, and the alarm marker. */
export interface FocusSearch {
  /** The tab of the subject's page the chart was opened from; Back returns to it. */
  tab?: string
  /** "Jump to this alarm's time" (features/alarms): the instant to mark on the chart and the alarm it belongs to. */
  at?: string
  alarm?: string
}

const text = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' && v.length <= 200 ? v.trim() : undefined)

export function validateFocusSearch(search: Record<string, unknown>): FocusSearch {
  const [tab, alarm] = [search.tab, search.alarm].map(text)
  const at = validAt(search.at)
  return { ...(tab && { tab }), ...(at && { at }), ...(alarm && { alarm }) }
}
