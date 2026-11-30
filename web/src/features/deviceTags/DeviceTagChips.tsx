import { cn } from '@/lib/cn'

const ADD_UP =
  'A service on devices with several tags is counted under each of them, so the counts of the tags can add up to more than the total.'

const chip = 'inline-flex max-w-32 items-center rounded-chip border border-line px-1 text-data text-fg-2'
/** In a fixed-height table row the chips stay on one line: a long tag is cut with an ellipsis (the tooltip has all of them), and "+N" is never cut. */
const chipOneLine = 'min-w-0 shrink'

/**
 * Small chips for the tags of a device, or the tags of the devices an object runs on (`deviceTags` of a service, an alarm
 * or an incident). At most `max` are shown, the rest as "+N" whose tooltip lists them. Nothing when there are none, or a
 * dash with `dash`. With `oneLine` (table cells, whose rows have a fixed height) the chips never wrap onto a second line.
 */
export function DeviceTagChips({
  tags,
  max = 3,
  dash = false,
  oneLine = false,
  className,
}: {
  tags: readonly string[] | undefined
  max?: number
  dash?: boolean
  oneLine?: boolean
  className?: string
}) {
  if (!tags || tags.length === 0) return dash ? <span className="text-fg-muted">–</span> : null
  const shown = tags.slice(0, max)
  const rest = tags.slice(max)
  return (
    <span
      className={cn('inline-flex max-w-full items-center gap-1 align-middle', oneLine ? 'min-w-0 flex-nowrap' : 'flex-wrap', className)}
      title={`Tags: ${tags.join(', ')}`}
    >
      {shown.map((t) => (
        <span key={t} className={cn(chip, oneLine && chipOneLine)}>
          <span className="truncate">{t}</span>
        </span>
      ))}
      {rest.length > 0 && (
        <span className={cn(chip, oneLine && 'shrink-0')} title={rest.join(', ')}>
          +{rest.length}
        </span>
      )}
    </span>
  )
}

export { ADD_UP as TAG_COUNT_NOTE }
