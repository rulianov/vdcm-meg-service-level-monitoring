import { HA_MODE_LABEL } from '@/domain/haMode'
import { cn } from '@/lib/cn'

/** The small "Active / Active" badge on a pair that runs both devices at once. Active / Standby is the default and has none. */
export function HaModeBadge({ className }: { className?: string }) {
  return (
    <span
      className={cn('inline-flex items-center rounded-chip border border-line px-1.5 py-px text-data font-semibold', className)}
      title="Both devices carry the service all the time"
    >
      {HA_MODE_LABEL.active_active}
    </span>
  )
}
