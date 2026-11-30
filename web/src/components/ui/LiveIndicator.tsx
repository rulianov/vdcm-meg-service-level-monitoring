import { Clock, Radio, RefreshCw, Timer } from 'lucide-react'
import { cn } from '@/lib/cn'

export type LiveStatus = 'live' | 'reconnecting' | 'polling' | 'stale'

interface LiveIndicatorProps {
  status: LiveStatus
  /** Extra text after the label, e.g. "12 s ago". */
  detail?: string
  className?: string
}

const META = {
  live: { label: 'Live', tone: 'tone-ok', Icon: Radio, hint: 'Receiving live updates' },
  reconnecting: {
    label: 'Reconnecting…',
    tone: 'tone-warning',
    Icon: RefreshCw,
    hint: 'The live feed dropped and is being re-established; pages poll meanwhile',
  },
  polling: { label: 'Polling', tone: 'tone-info', Icon: Timer, hint: 'No live feed connection: pages refresh by polling' },
  stale: { label: 'Stale', tone: 'tone-unknown', Icon: Clock, hint: 'No live feed: data is not updating' },
} as const

/** Live feed status in the top bar (§1.6): colour + icon + label. Announced politely on change. */
export function LiveIndicator({ status, detail, className }: LiveIndicatorProps) {
  const { label, tone, Icon, hint } = META[status]
  return (
    <span
      role="status"
      data-status={status}
      title={hint}
      className={cn(
        'chip-tone inline-flex items-center gap-1.5 rounded-chip px-2 py-0.5 text-data font-semibold whitespace-nowrap',
        tone,
        className,
      )}
    >
      <Icon className="tone-fg size-4 shrink-0" aria-hidden="true" data-icon={status} strokeWidth={2.2} />
      <span>{label}</span>
      {detail && <span className="num font-normal text-fg-2">{detail}</span>}
    </span>
  )
}
