import { Shield } from 'lucide-react'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META, type HealthState } from '@/domain/health'
import { cn } from '@/lib/cn'

interface StateBadgeProps {
  state: HealthState
  className?: string
}

/** Health state: colour + icon shape + text label, always all three (§3.2). */
export function StateBadge({ state, className }: StateBadgeProps) {
  const meta = HEALTH_META[state]
  return (
    <span
      data-state={state}
      title={meta.meaning}
      className={cn(
        'chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data font-semibold whitespace-nowrap',
        meta.tone,
        className,
      )}
    >
      <HealthIcon name={meta.icon} className="tone-fg size-4 shrink-0" />
      <span>{meta.label}</span>
    </span>
  )
}

/** Amber outline chip for a service running on its backup leg (§3.2). Counted under WARNING. */
export function ProtectedChip({ className }: { className?: string }) {
  return (
    <span
      title="Running on its backup leg: on air, redundancy lost"
      className={cn(
        'tone-warning inline-flex items-center gap-1 rounded-chip border border-[var(--tone)] px-1.5 py-px text-data font-semibold whitespace-nowrap text-fg',
        className,
      )}
    >
      <Shield className="tone-fg size-4 shrink-0" aria-hidden="true" data-icon="shield" strokeWidth={2.2} />
      <span>PROTECTED</span>
    </span>
  )
}
