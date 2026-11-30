import { Link } from '@tanstack/react-router'
import { useMemo, type ReactNode } from 'react'
import type { ServiceSummary } from '@/api/services'
import { dataTableColumns, DataTable, type DataTableColumn } from '@/components/ui/DataTable'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { ProtectedChip, StateBadge } from '@/components/ui/StateBadge'
import { Where } from '@/components/ui/Where'
import { asHealth } from '@/domain/health'
import type { TimeZoneMode } from '@/lib/format'
import { IdentityMark } from './Identity'
import { ProtectionMarks, RowBackupChip } from './Protection'
import { FUNCTION_CHIPS_MAX, FunctionChips, IssueTitle, MergedChip, StandbyText } from './parts'

const col = dataTableColumns<ServiceSummary>()

export type ServiceTableVariant = 'list' | 'overview'

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER: Record<ServiceTableVariant, readonly string[]> = {
  list: ['functions', 'vdcms', 'where', 'since'],
  overview: ['where', 'since'],
}

function columns(variant: ServiceTableVariant, now: Date, zone: TimeZoneMode): DataTableColumn<ServiceSummary>[] {
  const health = col.display({
    id: 'health',
    header: 'Health',
    size: 112,
    minSize: 108,
    cell: (c) => <StateBadge state={asHealth(c.row.original.health)} />,
  })
  const name = col.display({
    id: 'name',
    header: 'Service',
    // The overview has no protection column: the marks sit next to the name.
    size: variant === 'overview' ? 340 : 200,
    minSize: variant === 'overview' ? 340 : 170,
    cell: (c) => {
      const s = c.row.original
      return (
        <span className="flex min-w-0 items-baseline gap-2">
          <Link
            to="/services/$id"
            params={{ id: s.id }}
            onClick={(event) => {
              event.stopPropagation() // the row opens the same page
            }}
            className="max-w-full min-w-[5rem] shrink truncate font-medium text-accent underline-offset-2 hover:underline"
            title={s.name}
          >
            {s.name}
          </Link>
          {s.channelId && <span className="min-w-0 shrink-[4] truncate text-fg-2">{s.channelId}</span>}
          {/* The list has a column for the protection; the overview, which has none, keeps the marks next to the name. */}
          {variant === 'list' ? !s.redundancy && s.protected && <ProtectedChip /> : <ProtectionMarks service={s} />}
          <MergedChip service={s} />
          <RowBackupChip service={s} />
        </span>
      )
    },
  })
  const protection = col.display({
    id: 'protection',
    header: 'Protection',
    size: 290,
    minSize: 215,
    cell: (c) => {
      const s = c.row.original
      return s.redundancy ? (
        <span className="flex min-w-0 flex-nowrap items-center gap-1 overflow-hidden">
          <ProtectionMarks service={s} />
        </span>
      ) : (
        <span className="text-fg-muted">–</span>
      )
    },
  })
  const issue = col.display({
    id: 'issue',
    header: 'Worst issue',
    size: 200,
    minSize: 150,
    cell: (c) => {
      const w = c.row.original.worstIssue
      return w ? <IssueTitle title={w.title} severity={w.severity} /> : <StandbyText notes={c.row.original.notes} />
    },
  })
  const where = col.display({
    id: 'where',
    header: 'Where',
    size: 300,
    minSize: 170,
    cell: (c) => {
      const w = c.row.original.worstIssue
      return w ? <Where where={w.where} /> : <span className="text-fg-muted">–</span>
    },
  })
  const since = col.display({
    id: 'since',
    header: 'Since',
    size: 80,
    minSize: 64,
    cell: (c) => <RelativeTime iso={c.row.original.healthSince} now={now} zone={zone} className="text-fg-2" />,
  })
  const alarms = col.display({
    id: 'alarms',
    header: 'Alarms',
    size: 60,
    minSize: 60,
    cell: (c) => <span className="num">{c.row.original.alarmCount}</span>,
  })
  if (variant === 'overview') return [health, name, issue, where, since, alarms]
  return [
    health,
    name,
    protection,
    col.display({
      id: 'functions',
      header: 'Functions',
      size: 176,
      minSize: 150,
      cell: (c) => <FunctionChips functions={c.row.original.functions} max={FUNCTION_CHIPS_MAX} />,
    }),
    col.display({
      id: 'identity',
      header: 'Identity',
      size: 148,
      minSize: 118,
      cell: (c) => <IdentityMark identity={c.row.original.identity} />,
    }),
    col.display({
      id: 'vdcms',
      header: 'Devices',
      size: 150,
      minSize: 120,
      cell: (c) => {
        const names = c.row.original.vdcms.map((v) => v.name).join(', ')
        return <span className="text-fg-2" title={names}>{names}</span>
      },
    }),
    alarms,
    issue,
    where,
    since,
  ]
}

interface ServiceTableProps {
  label: string
  variant: ServiceTableVariant
  services: readonly ServiceSummary[]
  isLoading?: boolean
  now: Date
  zone: TimeZoneMode
  rowHeight: number
  onOpen: (service: ServiceSummary) => void
  empty?: ReactNode
  className?: string
}

/** Service rows in the order the server sends them (worst first). */
export function ServiceTable({ label, variant, services, isLoading, now, zone, rowHeight, onOpen, empty, className }: ServiceTableProps) {
  // Columns must keep their identity between renders, or the table resets.
  const cols = useMemo(() => columns(variant, now, zone), [variant, now, zone])
  return (
    <DataTable
      label={label}
      columns={cols}
      data={services}
      getRowId={(s) => s.id}
      rowHeight={rowHeight}
      isLoading={isLoading}
      onRowOpen={onOpen}
      openOnClick
      empty={empty}
      hideOrder={HIDE_ORDER[variant]}
      className={className}
    />
  )
}
