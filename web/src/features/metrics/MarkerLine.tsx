import { formatDateTime, type TimeZoneMode } from '@/lib/format'
import { MARKER_LABEL, markerInside, type AlarmMarker } from './marker'

interface MarkerLineProps {
  marker: AlarmMarker | undefined
  window: { from: number; to: number }
  zone: TimeZoneMode
  /**
   * `both`: the line with the word at its top. `line` and `label` draw the two halves in two containers that share the
   * time axis (the plot of a timeline, and the row of its tick labels above it).
   */
  part?: 'both' | 'line' | 'label'
}

/**
 * The alarm marker on a DOM timeline: a thin dashed vertical line and the word "alarm" (the instant is its title). It
 * ignores pointer events, so the shared cursor, drag-zoom and the bars under it keep working.
 */
export function MarkerLine({ marker, window: win, zone, part = 'both' }: MarkerLineProps) {
  if (!markerInside(marker, win) || win.to <= win.from) return null
  const left = ((marker.at - win.from) / (win.to - win.from)) * 100
  const when = formatDateTime(new Date(marker.at * 1000), zone)
  const word = (
    <span
      data-testid="alarm-marker-label"
      className="num absolute top-0 left-0.5 whitespace-nowrap rounded-chip border border-accent bg-surface px-1 text-data leading-4 text-fg"
    >
      {MARKER_LABEL}
    </span>
  )
  return (
    <div
      aria-hidden="true"
      data-testid={part === 'label' ? 'alarm-marker-head' : 'alarm-marker'}
      title={`${MARKER_LABEL} ${when}`}
      className={`pointer-events-none absolute z-[5] w-0 ${part === 'label' ? 'inset-y-0' : 'inset-y-0 border-l border-dashed border-accent'}`}
      style={{ left: `${String(left)}%` }}
    >
      {part !== 'line' && word}
    </div>
  )
}
