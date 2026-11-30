import type { MaintenanceWindow } from '@/api/notifications'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'
import { cn } from '@/lib/cn'

interface CalendarStripProps {
  windows: readonly MaintenanceWindow[]
  /** Start of the first day shown, and the number of days. */
  from: Date
  days: number
  now: Date
  zone: TimeZoneMode
}

const DAY_MS = 86_400_000

/**
 * Active and upcoming windows on a timeline, one lane per window. It repeats what the table below says, so it is
 * hidden from assistive technology; the table is the accessible form.
 */
export function CalendarStrip({ windows, from, days, now, zone }: CalendarStripProps) {
  const start = from.getTime()
  const span = days * DAY_MS
  const pos = (t: number) => Math.min(100, Math.max(0, ((t - start) / span) * 100))
  const nowPos = pos(now.getTime())
  const lanes = windows.filter((w) => w.occurrences.length > 0)
  const timeZone = zone === 'utc' ? 'UTC' : undefined
  // A day column can be as narrow as 46 px: "Thu 19" fits, the month goes into the tooltip.
  const label = (d: Date) => new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: '2-digit', timeZone }).format(d)
  const fullLabel = (d: Date) => new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: '2-digit', month: 'short', timeZone }).format(d)

  return (
    <div aria-hidden="true" data-testid="calendar-strip" className="overflow-x-auto rounded-card border border-line bg-surface">
      <div className="relative min-w-[40rem]">
        <div className="flex border-b border-line">
          {Array.from({ length: days }, (_, i) => (
            <div key={i} title={fullLabel(new Date(start + i * DAY_MS + DAY_MS / 2))} className="min-w-0 flex-1 truncate border-l border-line px-1 py-0.5 text-center text-data text-fg-2 first:border-l-0">
              {label(new Date(start + i * DAY_MS + DAY_MS / 2))}
            </div>
          ))}
        </div>
        {lanes.length === 0 ? (
          <p className="px-3 py-3 text-fg-2">No maintenance in these {days} days.</p>
        ) : (
          <div className="flex flex-col gap-1 p-1">
            {lanes.map((w) => (
              <div key={w.id} className="relative h-6 rounded-chip bg-canvas">
                {w.occurrences.map((o) => {
                  const left = pos(new Date(o.from).getTime())
                  const right = pos(new Date(o.to).getTime())
                  const active = new Date(o.from) <= now && now < new Date(o.to)
                  return (
                    <div
                      key={o.from}
                      title={`${w.reason}: ${formatDateTime(new Date(o.from), zone)} – ${formatDateTime(new Date(o.to), zone)}`}
                      className={cn(
                        'absolute top-0.5 bottom-0.5 min-w-1 overflow-hidden rounded-chip px-1 text-data leading-5 whitespace-nowrap',
                        active ? 'bg-state-maintenance text-on-state' : 'border border-state-maintenance bg-surface text-fg',
                      )}
                      style={{ left: `${left}%`, width: `${Math.max(right - left, 0.4)}%` }}
                    >
                      {right - left > 8 ? w.reason : ''}
                    </div>
                  )
                })}
              </div>
            ))}
          </div>
        )}
        {nowPos > 0 && nowPos < 100 && <div className="pointer-events-none absolute inset-y-0 w-px bg-accent" style={{ left: `${nowPos}%` }} />}
      </div>
    </div>
  )
}
