import type { ReactNode } from 'react'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META, type HealthState } from '@/domain/health'
import { cn } from '@/lib/cn'
import { formatDateTime, formatRelative, type TimeZoneMode } from '@/lib/format'

interface TileProps {
  label: string
  /** The current value; "–" when unknown. */
  value: string
  detail?: ReactNode
  /** Colours the tile and adds the state icon: the shape and the word carry the state, not only the colour. */
  state?: HealthState
  children?: ReactNode
}

/** One health figure with its trend (UI_DESIGN §4.5). */
export function Tile({ label, value, detail, state, children }: TileProps) {
  const meta = state && state !== 'OK' ? HEALTH_META[state] : undefined
  return (
    <section
      aria-label={label}
      data-state={state}
      data-tile={label}
      className={cn('flex min-w-0 flex-col gap-1 rounded-card border border-line bg-surface p-3', meta?.tone)}
    >
      <h3 className="section-label flex items-center gap-1.5">
        {meta && <HealthIcon name={meta.icon} className="tone-fg size-4 shrink-0" />}
        <span>{label}</span>
        {meta && <span className="sr-only">({meta.label})</span>}
      </h3>
      <p className="text-counter font-semibold tabular-nums text-fg" data-value>
        {value}
      </p>
      {detail !== undefined && <p className="min-h-4 text-data text-fg-2">{detail}</p>}
      {children}
    </section>
  )
}

/** "updated 12 s ago" with the full time in the tooltip, and a note when the data is stale. */
export function Updated({ iso, now, zone, stale = false }: { iso: string | null | undefined; now: Date; zone: TimeZoneMode; stale?: boolean }) {
  if (!iso) return null
  const date = new Date(iso)
  return (
    <p className={cn('text-data', stale ? 'text-state-warning' : 'text-fg-2')}>
      <time dateTime={iso} title={formatDateTime(date, zone)}>
        Updated {formatRelative(date, now)}
      </time>
      {stale && ' – the host metrics have stopped arriving, so these figures are out of date.'}
    </p>
  )
}

/** A small caption-less table with the look of the other tables of the detail page. */
export function PlainTable({ caption, headers, children }: { caption: string; headers: { label: string; align?: 'right' }[]; children: ReactNode }) {
  return (
    <div className="overflow-auto rounded-card border border-line bg-surface">
      <table className="w-full border-collapse text-left">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="border-b border-line">
            {headers.map((h) => (
              <th key={h.label} scope="col" className={cn('section-label px-3 py-1.5 font-medium whitespace-nowrap', h.align === 'right' && 'text-right')}>
                {h.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}

export const cell = 'px-3 py-1.5 align-top'
export const numCell = 'px-3 py-1.5 align-top text-right num'

/** Icon + word chip for a state of a thing (up/down, running/stopped), so colour is never the only signal. */
export function StateWord({ tone, label, title }: { tone: 'ok' | 'alarm' | 'warning' | 'unknown'; label: string; title?: string }) {
  const icon = tone === 'ok' ? 'circle-check' : tone === 'alarm' ? 'octagon-x' : tone === 'warning' ? 'triangle-alert' : 'circle-help'
  return (
    <span className={cn('inline-flex items-center gap-1 whitespace-nowrap', `tone-${tone}`)} title={title} data-tone={tone}>
      <HealthIcon name={icon} className="tone-fg size-3.5 shrink-0" />
      <span className="text-fg">{label}</span>
    </span>
  )
}

export function NoData({ title, description }: { title: string; description: string }) {
  return (
    <div role="status" className="rounded-card border border-line bg-surface px-4 py-6 text-center">
      <p className="font-semibold">{title}</p>
      <p className="mt-1 text-fg-2">{description}</p>
    </div>
  )
}
