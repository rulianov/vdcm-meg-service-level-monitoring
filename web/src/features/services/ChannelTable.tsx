import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useMemo, type ReactNode } from 'react'
import type { ServiceGroup, ServiceSummary } from '@/api/services'
import { dataTableColumns, DataTable, type DataTableColumn } from '@/components/ui/DataTable'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { ProtectedChip, StateBadge } from '@/components/ui/StateBadge'
import { Where } from '@/components/ui/Where'
import { asHealth } from '@/domain/health'
import { DeviceTagChips } from '@/features/deviceTags'
import { cn } from '@/lib/cn'
import type { TimeZoneMode } from '@/lib/format'
import { IdentityMark, identityOf } from './Identity'
import { GroupProtectionMarks, ProtectionMarks, RowBackupChip } from './Protection'
import { FUNCTION_CHIPS_MAX, FunctionChips, IssueTitle, MergedChip, StandbyText } from './parts'

/**
 * A row of the channel list: a channel with one instance is an ordinary service row; a channel carried
 * more than once is a group row that opens into one row per instance.
 */
export type ChannelRow =
  | { kind: 'service'; id: string; service: ServiceSummary; /** What the setting calls the channel. */ name: string }
  | { kind: 'group'; id: string; group: ServiceGroup; expanded: boolean }
  | { kind: 'instance'; id: string; service: ServiceSummary }

/** Flattens the groups into table rows, with the instances of the expanded groups under their group. */
export function channelRows(groups: readonly ServiceGroup[], expanded: ReadonlySet<string>): ChannelRow[] {
  const rows: ChannelRow[] = []
  for (const g of groups) {
    const only = g.services[0]
    if (g.services.length === 1 && only) {
      rows.push({ kind: 'service', id: only.id, service: only, name: g.name })
      continue
    }
    const open = expanded.has(g.key)
    rows.push({ kind: 'group', id: `group:${g.key}`, group: g, expanded: open })
    if (open) for (const s of g.services) rows.push({ kind: 'instance', id: s.id, service: s })
  }
  return rows
}

/** What every kind of row shows in the shared columns. */
function viewOf(row: ChannelRow): Pick<ServiceGroup, 'health' | 'healthSince' | 'functions' | 'vdcms' | 'worstIssue' | 'alarmCount' | 'notes' | 'deviceTags'> {
  return row.kind === 'group' ? row.group : row.service
}

const col = dataTableColumns<ChannelRow>()

function ServiceName({ service, name = service.name, className }: { service: ServiceSummary; name?: string; className?: string }) {
  return (
    <span className={cn('flex min-w-0 items-baseline gap-2', className)}>
      <Link
        to="/services/$id"
        params={{ id: service.id }}
        onClick={(event) => {
          event.stopPropagation() // the row opens the same page
        }}
        className="max-w-full min-w-[5rem] shrink truncate font-medium text-accent underline-offset-2 hover:underline"
        {...(service.names.length > 0 && { title: `${name}. Also named: ${service.names.join(', ')}` })}
      >
        {name}
      </Link>
      {service.channelId && service.channelId !== name && <span className="min-w-0 shrink-[4] truncate text-fg-2">{service.channelId}</span>}
      {/* The protection has a column; only a service the server does not describe keeps the old chip next to its name. */}
      {!service.redundancy && service.protected && <ProtectedChip />}
      <MergedChip service={service} />
      <RowBackupChip service={service} />
    </span>
  )
}

function GroupName({ group, expanded }: { group: ServiceGroup; expanded: boolean }) {
  const Chevron = expanded ? ChevronDown : ChevronRight
  return (
    <span className="flex min-w-0 items-baseline gap-2">
      <Chevron className="size-4 shrink-0 self-center text-fg-2" aria-hidden="true" />
      <span className="truncate font-medium">{group.name}</span>
      <span
        className="num shrink-0 rounded-chip border border-line px-1 text-data text-fg-2"
        title={`${String(group.count)} instances of this channel on separate paths`}
      >
        ×{group.count}
      </span>
      <span className="sr-only">
        {' '}
        ({group.count} instances, {expanded ? 'expanded' : 'collapsed'}. Press Enter to {expanded ? 'collapse' : 'expand'})
      </span>
    </span>
  )
}

function columns(now: Date, zone: TimeZoneMode, withDeviceTags: boolean): DataTableColumn<ChannelRow>[] {
  return [
    col.display({
      id: 'health',
      header: 'Health',
      size: 112,
      minSize: 108,
      cell: (c) => <StateBadge state={asHealth(viewOf(c.row.original).health)} />,
    }),
    col.display({
      id: 'name',
      header: 'Channel',
      size: 330,
      minSize: 190,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'group') return <GroupName group={r.group} expanded={r.expanded} />
        return r.kind === 'service' ? <ServiceName service={r.service} name={r.name} /> : <ServiceName service={r.service} className="pl-6" />
      },
    }),
    col.display({
      id: 'protection',
      header: 'Protection',
      size: 290,
      minSize: 215,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'group') return <GroupProtectionMarks services={r.group.services} />
        return r.service.redundancy ? (
          <span className="flex min-w-0 flex-nowrap items-center gap-1 overflow-hidden">
            <ProtectionMarks service={r.service} />
          </span>
        ) : (
          <span className="text-fg-muted">–</span>
        )
      },
    }),
    col.display({
      id: 'functions',
      header: 'Functions',
      size: 176,
      minSize: 150,
      cell: (c) => <FunctionChips functions={viewOf(c.row.original).functions} max={FUNCTION_CHIPS_MAX} />,
    }),
    col.display({
      id: 'identity',
      header: 'Identity',
      size: 148,
      minSize: 118,
      cell: (c) => {
        const r = c.row.original
        return <IdentityMark identity={identityOf(r.kind === 'group' ? r.group.services : [r.service])} />
      },
    }),
    col.display({
      id: 'vdcms',
      header: 'Devices',
      size: 190,
      minSize: 120,
      cell: (c) => {
        const names = viewOf(c.row.original).vdcms.map((v) => v.name).join(', ')
        return <span className="text-fg-2" title={names}>{names}</span>
      },
    }),
    ...(withDeviceTags
      ? [
          col.display({
            id: 'deviceTags',
            header: 'Device tags',
            size: 150,
            minSize: 110,
            cell: (c) => <DeviceTagChips tags={viewOf(c.row.original).deviceTags} dash oneLine />,
          }),
        ]
      : []),
    col.display({ id: 'alarms', header: 'Alarms', size: 60, minSize: 60, cell: (c) => <span className="num">{viewOf(c.row.original).alarmCount}</span> }),
    col.display({
      id: 'issue',
      header: 'Worst issue',
      size: 200,
      minSize: 150,
      cell: (c) => {
        const v = viewOf(c.row.original)
        return v.worstIssue ? <IssueTitle title={v.worstIssue.title} severity={v.worstIssue.severity} /> : <StandbyText notes={v.notes} />
      },
    }),
    col.display({
      id: 'where',
      header: 'Where',
      size: 300,
      minSize: 170,
      cell: (c) => {
        const w = viewOf(c.row.original).worstIssue
        return w ? <Where where={w.where} /> : <span className="text-fg-muted">–</span>
      },
    }),
    col.display({
      id: 'since',
      header: 'Since',
      size: 80,
      minSize: 64,
      cell: (c) => <RelativeTime iso={viewOf(c.row.original).healthSince} now={now} zone={zone} className="text-fg-2" />,
    }),
  ]
}

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['deviceTags', 'functions', 'vdcms', 'where', 'since'] as const

interface ChannelTableProps {
  label: string
  groups: readonly ServiceGroup[]
  /** Keys of the groups that are open. */
  expanded: ReadonlySet<string>
  onToggle: (key: string) => void
  onOpen: (service: ServiceSummary) => void
  isLoading?: boolean
  now: Date
  zone: TimeZoneMode
  rowHeight: number
  empty?: ReactNode
  className?: string
}

/** The service list by channel, worst first: a channel on several paths is one row that opens into its instances. */
export function ChannelTable({ label, groups, expanded, onToggle, onOpen, isLoading, now, zone, rowHeight, empty, className }: ChannelTableProps) {
  // Columns must keep their identity between renders, or the table resets.
  // The column exists only once some service runs on a tagged device: before devices are tagged it would be empty.
  const withDeviceTags = groups.some((g) => (g.deviceTags?.length ?? 0) > 0 || g.services.some((s) => (s.deviceTags?.length ?? 0) > 0))
  const cols = useMemo(() => columns(now, zone, withDeviceTags), [now, zone, withDeviceTags])
  const rows = useMemo(() => channelRows(groups, expanded), [groups, expanded])
  return (
    <DataTable
      label={label}
      columns={cols}
      data={rows}
      getRowId={(r) => r.id}
      rowHeight={rowHeight}
      isLoading={isLoading}
      onRowOpen={(r) => {
        if (r.kind === 'group') onToggle(r.group.key)
        else onOpen(r.service)
      }}
      openOnClick
      empty={empty}
      hideOrder={HIDE_ORDER}
      className={className}
    />
  )
}
