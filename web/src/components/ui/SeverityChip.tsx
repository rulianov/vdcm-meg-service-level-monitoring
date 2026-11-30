import { Check } from 'lucide-react'
import { SeverityIcon } from '@/components/icons'
import { SEVERITY_META, type Severity } from '@/domain/severity'
import { cn } from '@/lib/cn'

interface SeverityChipProps {
  severity: Severity
  /** Acknowledged alarms keep their colour at 50 % saturation and gain a check overlay (§3.3). */
  acknowledged?: boolean
  /** Flaps so far; renders the flap marker and count. The server counts them for the whole flapping episode, not a sliding window. */
  flapCount?: number
  /** Set only when the count really is limited to a window. */
  flapWindowMinutes?: number
  className?: string
}

/** Alarm severity: colour + icon shape + text label. */
export function SeverityChip({
  severity,
  acknowledged = false,
  flapCount,
  flapWindowMinutes,
  className,
}: SeverityChipProps) {
  const meta = SEVERITY_META[severity]
  const flapping = flapCount !== undefined && flapCount > 0
  return (
    <span
      data-severity={severity}
      data-acknowledged={acknowledged || undefined}
      className={cn(
        'chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data font-semibold whitespace-nowrap',
        meta.tone,
        className,
      )}
    >
      <span className="relative inline-flex">
        <SeverityIcon
          name={meta.icon}
          className={cn('tone-fg size-4 shrink-0', acknowledged && 'saturate-50')}
        />
        {acknowledged && (
          <Check
            data-icon="acknowledged"
            aria-hidden="true"
            strokeWidth={4}
            className="absolute -right-1 -bottom-1 size-2.5 rounded-full bg-surface text-fg"
          />
        )}
      </span>
      <span>{meta.label}</span>
      {acknowledged && <span className="sr-only">, acknowledged</span>}
      {flapping && (
        <span
          title={flapWindowMinutes ? `Flapped ${flapCount}× in ${flapWindowMinutes} min` : `Flapped ${flapCount}× since it started flapping`}
          className="num text-fg-2"
        >
          <span aria-hidden="true">↯ {flapCount}×</span>
          <span className="sr-only">
            , flapped {flapCount} times{flapWindowMinutes ? ` in ${flapWindowMinutes} minutes` : ' since it started flapping'}
          </span>
        </span>
      )}
    </span>
  )
}
