import type { TimelineBand } from '@/api/history'
import type { MetricsRange } from '@/api/metrics'
import { HEALTH_META, asHealth } from '@/domain/health'
import { ExpandButton, useChartFocus } from '@/features/metrics/chartFocus/context'
import { FocusableChart } from '@/features/metrics/chartFocus/FocusableChart'
import { HEALTH_BAND_ID, type FocusSubject } from '@/features/metrics/chartFocus/ids'
import { cn } from '@/lib/cn'
import { formatDuration } from '@/lib/duration'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'

/** What the band can show: the five health states and time the monitor was not watching. */
const BAND_LABEL: Record<string, string> = {
  OK: 'OK',
  WARNING: 'WARNING',
  ALARM: 'ALARM',
  UNKNOWN: 'UNKNOWN',
  MAINTENANCE: 'MAINT',
  UNMONITORED: 'NOT MONITORED',
}
const BAND_ORDER = ['ALARM', 'WARNING', 'UNKNOWN', 'MAINTENANCE', 'OK', 'UNMONITORED']

const BAND_BG: Record<string, string> = {
  OK: 'bg-state-ok',
  WARNING: 'bg-state-warning',
  ALARM: 'bg-state-alarm',
  UNKNOWN: 'bg-state-unknown',
  MAINTENANCE: 'bg-state-maintenance',
}

/** Hatched, so that "not monitored" is told apart from UNKNOWN by pattern and not only by a grey tone. */
const HATCH = 'repeating-linear-gradient(135deg, var(--text-muted) 0 2px, var(--bg-surface) 2px 5px)'

const seconds = (b: TimelineBand) => Math.max(0, (Date.parse(b.to) - Date.parse(b.from)) / 1000)

interface HealthBandProps {
  bands: readonly TimelineBand[]
  zone: TimeZoneMode
  /** Whose band it is, for the focus view's own page; without it the overlay has no "Open in new tab" link. */
  subject?: FocusSubject | undefined
  /** The window the page shows when it is not in the address (the page's default), for that link. */
  range?: MetricsRange | undefined
}

/**
 * The health of the service over the period as one strip, with the time spent in each state below it.
 * Time the monitor was not watching is hatched and counted separately: it is neither up nor down.
 * It has a focus view like the charts: the same strip, taller, over the whole window.
 */
export function HealthBand({ bands, zone, subject, range }: HealthBandProps) {
  return (
    <FocusableChart id={HEALTH_BAND_ID} title="Health over the period" subject={subject} range={range}>
      <HealthBandView bands={bands} zone={zone} />
    </FocusableChart>
  )
}

function HealthBandView({ bands, zone }: { bands: readonly TimelineBand[]; zone: TimeZoneMode }) {
  const big = useChartFocus()?.focused === true
  const totals = new Map<string, number>()
  for (const b of bands) totals.set(b.state, (totals.get(b.state) ?? 0) + seconds(b))
  const sum = [...totals.values()].reduce((a, b) => a + b, 0)
  const present = BAND_ORDER.filter((s) => (totals.get(s) ?? 0) > 0)
  const summary = present.map((s) => `${BAND_LABEL[s] ?? s} ${formatDuration(totals.get(s) ?? 0)}`).join(', ')

  return (
    <section aria-label="Health over the period" className="flex flex-col gap-2">
      <div
        role="img"
        aria-label={`Health over the period: ${summary}`}
        className={cn('flex w-full overflow-hidden rounded-chip border border-line bg-surface', big ? 'h-20' : 'h-6')}
      >
        {bands.map((b, i) => {
          const s = seconds(b)
          const bg = BAND_BG[b.state]
          return (
            <span
              key={`${b.from}-${String(i)}`}
              data-band={b.state}
              title={`${BAND_LABEL[b.state] ?? b.state}: ${formatDateTime(new Date(b.from), zone)} to ${formatDateTime(new Date(b.to), zone)} (${formatDuration(s)})`}
              className={bg}
              style={{
                flex: `${String(s)} 1 0`,
                minWidth: 2,
                ...(bg === undefined && { backgroundImage: HATCH }),
              }}
            />
          )
        })}
      </div>
      <div className="flex items-start gap-x-5">
      <dl className="flex min-w-0 flex-1 flex-wrap gap-x-5 gap-y-1 text-data">
        {present.map((s) => {
          const meta = HEALTH_META[asHealth(s)]
          const share = sum > 0 ? ((totals.get(s) ?? 0) / sum) * 100 : 0
          return (
            <div key={s} className="flex items-center gap-1.5">
              <dt className="flex items-center gap-1.5">
                <span
                  aria-hidden="true"
                  className={`size-3 rounded-sm border border-line ${BAND_BG[s] ?? ''}`}
                  style={BAND_BG[s] === undefined ? { backgroundImage: HATCH } : undefined}
                />
                <span className={s === 'UNMONITORED' ? 'text-fg-2' : meta.tone}>{BAND_LABEL[s]}</span>
              </dt>
              <dd className="num text-fg-2">
                {formatDuration(totals.get(s) ?? 0)} ({share.toFixed(share < 10 && share > 0 ? 2 : 1)} %)
              </dd>
            </div>
          )
        })}
      </dl>
      <ExpandButton />
      </div>
    </section>
  )
}
