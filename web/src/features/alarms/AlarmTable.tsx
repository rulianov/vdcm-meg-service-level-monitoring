import { Link } from '@tanstack/react-router'
import { HealthIcon } from '@/components/icons'
import { dataTableColumns, DataTable, type DataTableColumn, type RowSelection } from '@/components/ui/DataTable'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { Where } from '@/components/ui/Where'
import type { AlarmItem, ServiceRef } from '@/api/alarms'
import { HEALTH_META, asHealth } from '@/domain/health'
import { asSeverity } from '@/domain/severity'
import type { TimeZoneMode } from '@/lib/format'
import { useMemo, type ReactNode } from 'react'
import { durationText } from '@/features/incidents/parts'
import { AlarmTimeJump } from './AlarmTimeJump'
import { AlarmStateChip, alarmName, categoryLabel } from './parts'

const col = dataTableColumns<AlarmItem>()

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['cleared', 'pid', 'services', 'duration'] as const

interface AlarmTableProps {
  label: string
  alarms: readonly AlarmItem[]
  isLoading?: boolean
  now: Date
  zone: TimeZoneMode
  rowHeight: number
  onOpen: (alarm: AlarmItem) => void
  /** For lists that do not carry `services` (`/services/{id}/issues`) or already are about one service. */
  hideServices?: boolean
  empty?: ReactNode
  /** Adds the checkbox column (operators acknowledging several alarms at once). */
  selection?: RowSelection<AlarmItem>
  /** After the last row, inside the scroll area (the sentinel of `useLoadMoreOnScroll`). */
  scrollEnd?: ReactNode
  className?: string
}

/**
 * The first service as a link and "+N" for the rest (all of them in the tooltip). Health is a glyph with its word
 * for assistive technology. The links stop the click so that the row does not open the drawer as well.
 */
export function ServiceLinks({ services }: { services: readonly ServiceRef[] | undefined }) {
  const [first, ...rest] = services ?? []
  if (!first) return <span className="text-fg-muted">–</span>
  const meta = HEALTH_META[asHealth(first.health)]
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <span className={meta.tone} title={meta.meaning}>
        <HealthIcon name={meta.icon} className="tone-fg size-4 shrink-0" />
        <span className="sr-only">{meta.label}</span>
      </span>
      <Link
        to="/services/$id"
        params={{ id: first.id }}
        onClick={(event) => {
          event.stopPropagation()
        }}
        className="truncate text-accent underline-offset-2 hover:underline"
      >
        {first.name}
      </Link>
      {rest.length > 0 && (
        <span className="num shrink-0 text-fg-2" title={rest.map((s) => s.name).join(', ')}>
          +{rest.length}
          <span className="sr-only"> more: {rest.map((s) => s.name).join(', ')}</span>
        </span>
      )}
    </span>
  )
}

/** The PIDs an alarm is about: the first two, "+N" for the rest (all in the tooltip). */
export function PidList({ pids }: { pids: readonly string[] | undefined }) {
  if (!pids || pids.length === 0) return <span className="text-fg-muted">–</span>
  const rest = pids.length - 2
  return (
    <span className="num" title={`PID ${pids.join(', ')}`}>
      {pids.slice(0, 2).join(', ')}
      {rest > 0 && <span className="text-fg-2"> +{rest}</span>}
    </span>
  )
}

function columns(now: Date, zone: TimeZoneMode): DataTableColumn<AlarmItem>[] {
  return [
    col.display({
      id: 'severity',
      header: 'Severity',
      size: 105,
      minSize: 130,
      cell: (c) => (
        <SeverityChip
          severity={asSeverity(c.row.original.severity)}
          acknowledged={c.row.original.ack !== undefined}
          flapCount={c.row.original.state === 'flapping' ? c.row.original.flapCount : undefined}
        />
      ),
    }),
    col.display({
      id: 'name',
      header: 'Alarm',
      size: 200,
      minSize: 150,
      cell: (c) => {
        const a = c.row.original
        return (
          <span className="flex min-w-0 items-baseline gap-2">
            {/* The click bubbles to the row, which opens the alarm; the button gives keyboard and screen reader users a stop. */}
            <button
              type="button"
              className="truncate font-medium text-accent underline-offset-2 hover:underline"
            >
              {alarmName(a.name)}
            </button>
            <span className="truncate text-fg-2">{categoryLabel(a.category)}</span>
          </span>
        )
      },
    }),
    col.display({
      id: 'pid',
      header: 'PID',
      size: 65,
      minSize: 64,
      cell: (c) => <PidList pids={c.row.original.pids} />,
    }),
    col.display({
      id: 'where',
      // Wide enough for `vDCM › OUT RIST listener :26000 net :34004` (the network endpoint of an SRT or RIST stream, components/ui/Where).
      header: 'Where',
      size: 340,
      minSize: 200,
      cell: (c) => <Where where={c.row.original.subject} />,
    }),
    col.display({
      id: 'services',
      header: 'Services',
      size: 150,
      minSize: 130,
      cell: (c) => <ServiceLinks services={c.row.original.services} />,
    }),
    col.display({ id: 'state', header: 'State', size: 125, minSize: 115, cell: (c) => <AlarmStateChip alarm={c.row.original} /> }),
    col.display({
      id: 'raised',
      header: 'Raised',
      size: 90,
      minSize: 72,
      cell: (c) => <RelativeTime iso={c.row.original.openedAt} now={now} zone={zone} className="text-fg-2" />,
    }),
    col.display({
      id: 'cleared',
      header: 'Cleared',
      size: 90,
      minSize: 72,
      cell: (c) => {
        const at = c.row.original.clearedAt
        return at ? <RelativeTime iso={at} now={now} zone={zone} className="text-fg-2" /> : <span className="text-fg-muted" title="Not cleared">–</span>
      },
    }),
    col.display({
      id: 'duration',
      header: 'Duration',
      size: 105,
      minSize: 96,
      cell: (c) => {
        const a = c.row.original
        return a.clearedAt ? (
          <span className="num text-fg-2" title="From raised to cleared">
            {durationText(a.openedAt, a.clearedAt, now)}
          </span>
        ) : (
          <span className="num text-fg-2" title="Still open: since it was raised">
            open {durationText(a.openedAt, undefined, now)}
          </span>
        )
      },
    }),
    col.display({
      id: 'jump',
      header: () => <span className="sr-only">Metrics at the time of the alarm</span>,
      size: 44,
      minSize: 44,
      cell: (c) => <AlarmTimeJump alarm={c.row.original} now={now} variant="icon" />,
    }),
  ]
}

/** Alarm rows, in the order the server sends them (critical first). */
export function AlarmTable({ label, alarms, isLoading, now, zone, rowHeight, onOpen, hideServices = false, empty, selection, scrollEnd, className }: AlarmTableProps) {
  // Columns must keep their identity between renders, or the table resets.
  const cols = useMemo(
    () => columns(now, zone).filter((c) => !hideServices || c.id !== 'services'),
    [now, zone, hideServices],
  )
  return (
    <DataTable
      label={label}
      columns={cols}
      data={alarms}
      getRowId={(a) => a.id}
      rowHeight={rowHeight}
      isLoading={isLoading}
      onRowOpen={onOpen}
      openOnClick
      empty={empty}
      {...(selection && { selection })}
      scrollEnd={scrollEnd}
      hideOrder={HIDE_ORDER}
      className={className}
    />
  )
}
