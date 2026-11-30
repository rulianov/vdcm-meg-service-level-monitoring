import { useMemo } from 'react'
import { describeRange, rangeForApi, type ApiRange } from '@/lib/timeWindow/apiRange'
import type { TimeSpec } from '@/lib/timeWindow/spec'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { useTimeWindow } from './useTimeWindow'

export interface PageRangeOptions {
  /** Length of the live window shown when the URL has none. Absent: the page shows every entry. */
  defaultSeconds?: number
  /** The API's `to` is exclusive (audit log, delivery log): the end is moved by 1 ms (see `rangeForApi`). */
  exclusiveTo?: boolean
  /** A window read from a legacy parameter of the page (`range=7d`, `period=thisMonth`). It wins until the URL is rewritten. */
  legacy?: TimeSpec
  /** What the line says when the page shows every entry. */
  noneText?: string
}

export interface PageRange extends ApiRange {
  /** The sentence for the line under the page title. */
  text: string
}

/**
 * The shared window as the query of a window page: `from` / `to` for its API (after the page maximum in
 * `timeSupport.ts`), whether the window is live, and a sentence that says what is shown and in which zone.
 */
export function usePageRange(options: PageRangeOptions & { defaultSeconds: number }): PageRange & { from: string; fromMs: number; toMs: number }
export function usePageRange(options?: PageRangeOptions): PageRange
export function usePageRange(options: PageRangeOptions = {}): PageRange {
  const tw = useTimeWindow()
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const { defaultSeconds, exclusiveTo, legacy, noneText } = options
  const spec = legacy ?? tw.spec
  const { nowMs, limitSeconds } = tw
  return useMemo(() => {
    const range = rangeForApi({ spec, nowMs, maxSeconds: limitSeconds, defaultSeconds, exclusiveTo })
    return { ...range, text: describeRange(range, zone, nowMs, spec, { defaultSeconds, noneText }) }
  }, [spec, nowMs, limitSeconds, defaultSeconds, exclusiveTo, zone, noneText])
}
