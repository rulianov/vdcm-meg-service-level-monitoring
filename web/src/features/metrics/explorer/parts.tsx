import { AlertTriangle, ArrowDown, ArrowUp, ArrowUpDown, Bell, Circle, CircleCheck, EyeOff } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'
import type { Health } from './outline'

const HEALTH: Record<Health, { word: string; Icon: typeof Circle; tone: string } | null> = {
  alarm: { word: 'open alarm', Icon: Bell, tone: 'text-state-alarm' },
  events: { word: 'events in range', Icon: AlertTriangle, tone: 'text-state-warning' },
  ok: { word: 'no events in range', Icon: CircleCheck, tone: 'text-state-ok' },
  unknown: { word: 'not opened yet', Icon: Circle, tone: 'text-fg-muted' },
  none: null,
}

/** The health of a section or connection: an icon with a spoken word, never a colour alone. */
export function HealthDot({ health, className }: { health: Health | undefined; className?: string }) {
  const view = health ? HEALTH[health] : null
  if (!view) return null
  return (
    <span className={cn('inline-flex shrink-0 items-center', view.tone, className)} data-health={health}>
      <view.Icon aria-hidden="true" className="size-3.5" strokeWidth={2} />
      <span className="sr-only">{view.word}</span>
    </span>
  )
}

export function DirectionGlyph({ direction, className }: { direction: 'in' | 'out' | 'both' | undefined; className?: string }) {
  if (!direction) return null
  const Icon = direction === 'in' ? ArrowDown : direction === 'out' ? ArrowUp : ArrowUpDown
  return <Icon aria-hidden="true" className={cn('size-3 shrink-0 text-fg-2', className)} />
}

/**
 * A chart with a "Hide this chart" button on its top-right corner: it sits on the card's padding, so it covers none of the
 * chart's own header (CSV download, time range). Hiding is remembered per service; the Hidden list brings the chart back.
 */
export function ChartFrame({ title, onHide, badge, children, className }: { title: string; onHide: (() => void) | undefined; badge?: string | undefined; children: ReactNode; className?: string }) {
  if (!onHide && !badge) return <>{children}</>
  return (
    <div className={cn('group/frame relative min-w-0', className)} data-chart-frame>
      {children}
      {badge && (
        <span className="pointer-events-none absolute -top-2 left-2 z-10 rounded-chip border border-line bg-surface px-1.5 text-data text-fg-2" data-chart-badge>
          {badge}
        </span>
      )}
      {onHide && (
        <button
          type="button"
          aria-label={`Hide chart ${title}`}
          title="Hide this chart (Unhide it from the Hidden list at the end of the page)"
          onClick={onHide}
          className="absolute -right-2 -top-2 z-10 inline-flex size-6 items-center justify-center rounded-full border border-line bg-surface text-fg-2 opacity-70 hover:bg-raised hover:text-fg hover:opacity-100 focus-visible:opacity-100 focus-visible:outline-2"
        >
          <EyeOff aria-hidden="true" className="size-3.5" />
        </button>
      )}
    </div>
  )
}
