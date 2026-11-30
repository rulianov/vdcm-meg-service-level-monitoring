import type { ReactElement, ReactNode } from 'react'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META, type HealthState } from '@/domain/health'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'

interface CounterTileProps {
  label: string
  /** null while loading or unknown: shown as an en dash, never as 0 (§5). */
  value: number | null
  /** Colours the tile and adds the state icon. */
  state?: HealthState
  /** Secondary line, e.g. "2 unacked". */
  detail?: string
  /** Greyed with its age when the live feed is down (§4.1). */
  stale?: boolean
  /** Makes the tile a filter toggle. */
  onSelect?: () => void
  selected?: boolean
  /**
   * Makes the tile a link (or any other element): receives the tile's classes and content.
   * Use it for tiles that navigate, which should be links rather than buttons.
   */
  render?: (props: { className: string; children: ReactNode }) => ReactElement
  className?: string
}

/** Big number with state colour; clickable tiles act as filters (§4.1). */
export function CounterTile({ label, value, state, detail, stale = false, onSelect, selected, render, className }: CounterTileProps) {
  const meta = state ? HEALTH_META[state] : undefined
  const body = (
    <>
      <span className="section-label flex items-center gap-1.5">
        {meta && <HealthIcon name={meta.icon} className="tone-fg size-4 shrink-0" />}
        <span>{label}</span>
      </span>
      <span className={cn('block text-counter font-semibold tabular-nums text-fg', stale && 'text-fg-muted')} data-value>
        {value === null ? '–' : formatCount(value)}
        {value === null && <span className="sr-only">no data</span>}
      </span>
      {detail && <span className="text-fg-2">{detail}</span>}
    </>
  )
  const base = cn(
    'flex min-w-36 flex-col gap-1 rounded-card border border-line bg-surface p-3 text-left',
    meta && cn(meta.tone, 'border-t-[3px] border-t-[var(--tone)]'),
    className,
  )
  if (render) return render({ className: cn(base, 'hover:bg-raised'), children: body })
  if (!onSelect) return <div className={base}>{body}</div>
  return (
    <button
      type="button"
      aria-pressed={selected ?? false}
      onClick={onSelect}
      className={cn(base, 'hover:bg-raised aria-pressed:outline-2 aria-pressed:outline-accent aria-pressed:-outline-offset-2')}
    >
      {body}
    </button>
  )
}
