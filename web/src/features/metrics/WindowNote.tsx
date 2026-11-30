import { Link, useNavigate } from '@tanstack/react-router'
import { Siren, X } from 'lucide-react'
import { useMemo } from 'react'
import type { MetricsRange } from '@/api/metrics'
import { PageRangeLine, useTimeWindow } from '@/features/timeWindow'
import { Button } from '@/components/ui/Button'
import { formatDateTime } from '@/lib/format'
import { describeRange, type ApiRange } from '@/lib/timeWindow/apiRange'
import { formatLength } from '@/lib/timeWindow/display'
import { formatInstantShort, zoneName } from '@/lib/timeWindow/zone'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { markerInside, MARKER_LABEL, type AlarmMarker } from './marker'

/** Whose alarms the Metrics tab links to: the service or the vDCM of the tab. */
export type AlarmScope = { serviceId: string; vdcmId?: undefined } | { vdcmId: string; serviceId?: undefined }

/**
 * The search of "Alarms in this window". The shared window travels in the URL by itself; without one the tab shows its
 * default last hour, so the link names it, or the Alarms page would answer "open now" for a tab that says "last hour".
 */
export function useAlarmsSearch(scope: AlarmScope): { serviceId?: string; vdcmId?: string; from?: string } {
  const { spec } = useTimeWindow()
  return {
    ...(scope.serviceId !== undefined && { serviceId: scope.serviceId }),
    ...(scope.vdcmId !== undefined && { vdcmId: scope.vdcmId }),
    ...(spec === undefined && { from: 'now-1h' }),
  }
}

export const ALARMS_IN_WINDOW = 'Alarms in this window'

interface WindowNoteProps {
  range: MetricsRange
  scope: AlarmScope
}

/**
 * The toolbar's place of the old range selector: the window the tab shows in words and zone (the header pill is the one
 * control that changes it), and a link to the alarms of the same scope in the same window.
 */
export function WindowNote({ range, scope }: WindowNoteProps) {
  const tw = useTimeWindow()
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const search = useAlarmsSearch(scope)
  const { spec, clipped, limitSeconds, nowMs } = tw

  const pageRange = useMemo(() => {
    const live = range.kind === 'preset'
    const fromMs = range.kind === 'preset' ? nowMs - range.seconds * 1000 : range.from * 1000
    const toMs = range.kind === 'preset' ? nowMs : range.to * 1000
    const api: ApiRange = { source: spec ? 'window' : 'default', live, clipped, fromMs, toMs }
    const cut = clipped && !live && limitSeconds !== undefined ? ` Cut to the longest range this tab shows (${formatLength(limitSeconds)}), keeping the newest end.` : ''
    // Without a window the tab says what it shows by default, in one short line (the sentence of the other pages is longer).
    const text = spec
      ? describeRange(api, zone, nowMs, spec) + cut
      : `Last 1 h (default): ${formatInstantShort(fromMs, zone, nowMs)} to now ${zoneName(zone)}. Pick a window in the top bar.`
    return { ...api, text }
  }, [range, nowMs, spec, clipped, limitSeconds, zone])

  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1" data-testid="metrics-window">
      <PageRangeLine range={pageRange} />
      <Link to="/alarms" search={search} className="inline-flex items-center gap-1.5 text-data text-accent underline-offset-2 hover:underline">
        <Siren className="size-3.5 shrink-0" aria-hidden="true" />
        {ALARMS_IN_WINDOW}
      </Link>
    </div>
  )
}

/** Says that the charts carry the marker of "Jump to this alarm's time", and removes it (`at` and `alarm` leave the URL). */
export function MarkerNote({ marker, range }: { marker: AlarmMarker; range: MetricsRange }) {
  const navigate = useNavigate()
  const { preferences } = usePreferences()
  const { nowMs } = useTimeWindow()
  const win =
    range.kind === 'preset' ? { from: nowMs / 1000 - range.seconds, to: nowMs / 1000 } : { from: range.from, to: range.to }
  const inside = markerInside(marker, win)
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-fg-2" data-testid="marker-note">
      <span>
        <span className="font-medium text-fg">{`Marker "${MARKER_LABEL}"`}</span>{' '}
        <span className="num">{formatDateTime(new Date(marker.at * 1000), preferences.timeZone)}</span>
        {inside ? ': the dashed line on the charts and the outlined bar in the alarm graphs.' : ': outside the window shown, so no line is drawn. Move the window to see it.'}
      </span>
      <Button
        onClick={() => {
          void navigate({ search: ((prev: Record<string, unknown>) => ({ ...prev, at: undefined, alarm: undefined })) as never, replace: true })
        }}
      >
        <X className="size-4" aria-hidden="true" />
        Clear marker
      </Button>
    </div>
  )
}
