import { Info, Radio, Scissors, Snowflake, X } from 'lucide-react'
import { formatRelative } from '@/lib/format'
import { describeWindow, formatLength } from '@/lib/timeWindow/display'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { formatSpanText, zoneName } from '@/lib/timeWindow/zone'
import { pageTime } from './timeSupport'
import { useTimeWindow } from './useTimeWindow'

/** A frozen window whose end is older than this gets a reminder under the top bar. */
export const OLD_FROZEN_MS = 60 * 60 * 1000

const BUTTON = 'inline-flex h-6 items-center gap-1 rounded-chip border border-line px-2 font-medium hover:bg-surface'

/**
 * A thin notice under the top bar, only in the unusual states of the shared window: frozen and old (so that nobody
 * mistakes old data for now), not applied by this page, or cut to what the page can show. Normal states are left to the pill.
 */
export function WindowStrip() {
  const tw = useTimeWindow()
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const { spec } = tw
  if (!spec || tw.requested === undefined) return null

  const page = pageTime(tw.pathname, tw.tab)
  const described = describeWindow(spec, zone, tw.nowMs)
  const old = tw.frozen && tw.nowMs - tw.requested.toMs > OLD_FROZEN_MS
  const notApplied = page?.support === 'window' && !page.adopted
  if (!old && !notApplied && !tw.clipped) return null

  return (
    <div
      role="region"
      aria-label="Time window notice"
      className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5 text-data"
    >
      {old && (
        <span className="inline-flex items-center gap-1.5">
          <Snowflake className="size-3.5 shrink-0" aria-hidden="true" />
          <span>
            <strong className="font-semibold">Frozen</strong> <span className="num">{described.text}</span> ·{' '}
            {formatRelative(new Date(tw.requested.toMs), new Date(tw.nowMs))}
          </span>
        </span>
      )}
      {notApplied && (
        <span className="inline-flex items-center gap-1.5">
          <Info className="size-3.5 shrink-0" aria-hidden="true" />
          This page does not apply the time window yet.
        </span>
      )}
      {tw.clipped && tw.from !== undefined && tw.to !== undefined && tw.limitSeconds !== undefined && (
        <span className="inline-flex items-center gap-1.5">
          <Scissors className="size-3.5 shrink-0" aria-hidden="true" />
          <span>
            This page shows at most {formatLength(tw.limitSeconds)}: <span className="num">{formatSpanText(tw.from, tw.to, zone, tw.nowMs)} {zoneName(zone)}</span>.
          </span>
        </span>
      )}
      <span className="ml-auto inline-flex gap-1.5">
        {tw.frozen && (
          <button type="button" onClick={tw.backToLive} className={BUTTON}>
            <Radio className="size-3.5" aria-hidden="true" /> Back to live
          </button>
        )}
        <button type="button" onClick={tw.clear} className={BUTTON}>
          <X className="size-3.5" aria-hidden="true" /> Clear window
        </button>
      </span>
    </div>
  )
}
