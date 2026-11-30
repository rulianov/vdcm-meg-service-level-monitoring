import { AlertTriangle, ArrowDown, ArrowUp, CircleCheck, CircleHelp, CircleX, X } from 'lucide-react'
import { cn } from '@/lib/cn'
import { Skeleton } from '@/components/ui/Skeleton'
import { DIRECTION_TEXT, protocolCode } from './context'
import type { LinkState, RosterRow } from './roster'
import { formatCount, formatValue } from './units'

export interface ConnectionRosterProps {
  /** One row per connection of the section (`buildRoster`). */
  rows: readonly RosterRow[]
  /** "SRT · Input connections". */
  title?: string
  /** Connection key the section's charts are filtered to; its row reads as pressed. */
  activeKey?: string | null
  /** A click or Enter on a row: its key, or null when the row that is already the filter is pressed again (clear the filter). */
  onFilter?: (key: string | null) => void
  status?: 'loading' | 'ready' | 'error'
  /** What a lost packet is called in the "lost in range" cell. Default "packets". */
  lostUnit?: string
  /** Why there are no rows (the metrics store did not answer, the section has no connections). */
  emptyText?: string
  /** Colour per connection key (`connectionColours` of the section's rows), the one the section's charts draw it in; replaces the row's own. */
  colours?: ReadonlyMap<string, string>
}

const STATE_VIEW: Record<LinkState, { word: string; Icon: typeof CircleCheck; tone: string }> = {
  up: { word: 'Up', Icon: CircleCheck, tone: 'text-state-ok' },
  down: { word: 'Down', Icon: CircleX, tone: 'text-state-alarm' },
  unknown: { word: 'Unknown', Icon: CircleHelp, tone: 'text-fg-2' },
}

/** Grid of the wide layout: connection, address, state, bit rate, lost, RTT, sparkline. */
const COLUMNS = 'md:grid-cols-[minmax(0,2.4fr)_minmax(0,1.2fr)_5.5rem_6.5rem_7.5rem_5rem_5.5rem]'

/** The bit-rate history of a row as a tiny polyline; the line is the whole message, so it has no axes. */
function Sparkline({ values }: { values: readonly number[] }) {
  if (values.length < 2) return <span className="text-fg-muted">–</span>
  const max = Math.max(...values, 1)
  const w = 64
  const h = 18
  const points = values.map((v, i) => `${((i / (values.length - 1)) * w).toFixed(1)},${(h - 1 - (v / max) * (h - 2)).toFixed(1)}`).join(' ')
  return (
    <svg aria-hidden="true" width={w} height={h} viewBox={`0 0 ${String(w)} ${String(h)}`} className="shrink-0" data-spark={values.length}>
      <polyline points={points} fill="none" stroke="var(--text-secondary)" strokeWidth={1.25} strokeLinejoin="round" />
    </svg>
  )
}

/** A value with its name: visible on a phone (card), spoken on a wide screen where the column header says it. */
function Cell({ name, children, className }: { name: string; children: React.ReactNode; className?: string }) {
  return (
    <span className={cn('flex min-w-0 items-center gap-1.5', className)}>
      <span className="w-14 shrink-0 text-fg-2 md:sr-only">{name}</span>
      <span className="num min-w-0">{children}</span>
    </span>
  )
}

/**
 * The roster of connections at the top of a section: one row for each, with its state, bit rate, loss in the range, round-trip
 * time and a bit-rate sparkline. A row is a button: press it (click, Enter or Space) and the section's charts are filtered to
 * that connection; press it again to clear. The colour dot is the connection's colour in every chart of the section, and
 * everything it says is also written out. Below 768 px each row becomes a card with labelled values.
 */
export function ConnectionRoster({ rows, title = 'Connections', activeKey, onFilter, status = 'ready', lostUnit = 'packets', emptyText, colours }: ConnectionRosterProps) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-1.5 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h4 className="font-medium">{title}</h4>
        <span className="num text-fg-2">{rows.length === 1 ? '1 connection' : `${String(rows.length)} connections`}</span>
        {activeKey && onFilter && (
          <button
            type="button"
            className="ml-auto inline-flex items-center gap-1 rounded-chip border border-line px-2 py-0.5 text-data hover:bg-raised focus-visible:outline-2"
            onClick={() => {
              onFilter(null)
            }}
          >
            <X aria-hidden="true" className="size-3.5" />
            Show all connections
          </button>
        )}
      </header>
      {status === 'loading' ? (
        <div role="status">
          <span className="sr-only">Loading {title}…</span>
          <Skeleton className="h-16 w-full" />
        </div>
      ) : status === 'error' || rows.length === 0 ? (
        <div role="status" className="flex items-center gap-2 py-3 text-fg-2">
          <AlertTriangle className="size-5 shrink-0" aria-hidden="true" strokeWidth={1.5} />
          <span>{emptyText ?? (status === 'error' ? 'The metrics store did not answer, so the connections cannot be listed.' : 'No connections found in this section.')}</span>
        </div>
      ) : (
        <>
          <div aria-hidden="true" className={cn('hidden gap-3 px-2 text-label uppercase text-fg-2 md:grid', COLUMNS)}>
            <span>Connection</span>
            <span>Address</span>
            <span>State</span>
            <span className="text-right">Bit rate</span>
            <span className="text-right">Lost in range</span>
            <span className="text-right">RTT</span>
            <span>Bit rate trend</span>
          </div>
          <ul aria-label={`${title}, one row for each`} className="flex flex-col gap-1">
            {rows.map((row) => {
              const pressed = activeKey === row.key
              const state = STATE_VIEW[row.state]
              const dir = row.direction ? DIRECTION_TEXT[row.direction] : undefined
              const lostBad = (row.lost ?? 0) > 0
              const lostText = row.lost === null ? '–' : `${row.lostEstimated ? '≈ ' : ''}${formatCount(row.lost)} ${lostUnit}`
              const bitrate = formatValue('bit/s', row.bitrate)
              const rtt = formatValue('ms', row.rtt)
              const name = `${row.device} › ${row.block}`
              const where = row.address ? `${name} ${row.address}` : name
              const spoken = [
                `${where}${row.peer ? `, ${row.peer}` : ''}`,
                state.word,
                row.bitrate !== null ? bitrate : null,
                row.lost !== null ? `${lostText} lost in range` : null,
                row.rtt !== null ? `RTT ${rtt}` : null,
              ]
                .filter((p): p is string => !!p)
                .join(', ')
              const body = (
                <>
                  <span className="flex min-w-0 flex-col">
                    <span className="flex min-w-0 items-center gap-1.5">
                      <span aria-hidden="true" className="inline-block size-2.5 shrink-0 rounded-full" style={{ background: colours?.get(row.key) ?? row.colour }} />
                      {row.protocol && (
                        <span aria-hidden="true" className="shrink-0 rounded-chip border border-line px-1 text-label font-semibold">
                          {protocolCode(row.protocol)}
                        </span>
                      )}
                      {dir && (
                        <span aria-hidden="true" title={dir.word} className="inline-flex shrink-0 items-center gap-0.5 rounded-chip border border-line px-1 text-label font-semibold">
                          {row.direction === 'in' ? <ArrowDown className="size-3" /> : <ArrowUp className="size-3" />}
                          {dir.code}
                        </span>
                      )}
                      <span className="min-w-0 truncate font-medium" title={name}>
                        {name}
                      </span>
                    </span>
                    {row.peer && (
                      <span className="truncate pl-4 text-data text-fg-2" title={row.peer}>
                        {row.peer}
                      </span>
                    )}
                  </span>
                  <Cell name="Address">{row.address ?? <span className="text-fg-muted">–</span>}</Cell>
                  <Cell name="State">
                    <span className={cn('inline-flex items-center gap-1 font-medium', state.tone)}>
                      <state.Icon aria-hidden="true" className="size-3.5 shrink-0" strokeWidth={2} />
                      {state.word}
                    </span>
                  </Cell>
                  <Cell name="Bit rate" className="md:justify-end">
                    {bitrate}
                  </Cell>
                  <Cell name="Lost" className="md:justify-end">
                    <span className={cn('inline-flex items-center gap-1', lostBad && 'font-semibold text-state-warning')}>
                      {lostBad && <AlertTriangle aria-hidden="true" className="size-3.5 shrink-0" strokeWidth={2} />}
                      {lostText}
                    </span>
                  </Cell>
                  <Cell name="RTT" className="md:justify-end">
                    {rtt}
                  </Cell>
                  <Cell name="Trend">
                    <Sparkline values={row.spark} />
                  </Cell>
                </>
              )
              const layout = cn('grid w-full grid-cols-1 gap-x-3 gap-y-1 rounded-chip border px-2 py-1.5 text-left md:items-center', COLUMNS, pressed ? 'border-accent bg-raised' : 'border-line')
              return (
                <li key={row.key}>
                  {onFilter ? (
                    <button
                      type="button"
                      aria-pressed={pressed}
                      aria-label={`${spoken}. ${pressed ? 'Charts are filtered to this connection, press to show all' : 'Press to filter the charts to this connection'}`}
                      data-connection={row.key}
                      className={cn(layout, 'hover:bg-raised focus-visible:outline-2')}
                      onClick={() => {
                        onFilter(pressed ? null : row.key)
                      }}
                    >
                      {body}
                    </button>
                  ) : (
                    <div role="group" aria-label={spoken} data-connection={row.key} className={layout}>
                      {body}
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        </>
      )}
    </section>
  )
}
