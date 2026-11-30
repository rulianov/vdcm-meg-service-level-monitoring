import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight, CornerDownRight } from 'lucide-react'
import { useMemo, type ReactNode } from 'react'
import type { Incident } from '@/api/incidents'
import type { UnhealthyGroup } from '@/api/overview'
import type { ServiceSummary } from '@/api/services'
import { dataTableColumns, DataTable, type DataTableColumn } from '@/components/ui/DataTable'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { StateBadge } from '@/components/ui/StateBadge'
import { ProtectionMarks } from '@/features/services/Protection'
import { Where } from '@/components/ui/Where'
import { asHealth } from '@/domain/health'
import { asSeverity } from '@/domain/severity'
import { alarmName } from '@/features/alarms/parts'
import { IssueTitle, StandbyText } from '@/features/services/parts'
import type { TimeZoneMode } from '@/lib/format'
import { formatCount } from '@/lib/format'

/*
 * The Overview's "unhealthy services" list with root-cause grouping (docs/UI_DESIGN.md §4.1): the services one
 * open incident affects are one row, the worst of them, with a line under it that says how many others share the
 * cause and opens them. The server does the grouping and the ordering; this only lays it out.
 */

export type OverviewRow =
  /** The lead of a group, or a service of its own. */
  | { kind: 'service'; id: string; service: ServiceSummary }
  /** "13 more services share this cause", the control that opens the group. */
  | { kind: 'cause'; id: string; key: string; incident: Incident | null; others: number; expanded: boolean }
  /** An other service of an open group. */
  | { kind: 'member'; id: string; service: ServiceSummary }
  /** Services of the incident that the response did not list. */
  | { kind: 'more'; id: string; incident: Incident | null; count: number }

/** The key of a group: its incident, or its lead when no incident explains it. */
export const groupKey = (g: UnhealthyGroup): string => g.incident?.id ?? g.lead.id

/** Flattens the groups into table rows, with the others of the expanded groups under their group. */
export function overviewRows(groups: readonly UnhealthyGroup[], expanded: ReadonlySet<string>): OverviewRow[] {
  const rows: OverviewRow[] = []
  for (const g of groups) {
    const key = groupKey(g)
    rows.push({ kind: 'service', id: `lead:${g.lead.id}`, service: g.lead })
    if (g.others === 0) continue
    const open = expanded.has(key)
    rows.push({ kind: 'cause', id: `cause:${key}`, key, incident: g.incident, others: g.others, expanded: open })
    if (!open) continue
    for (const m of g.members) rows.push({ kind: 'member', id: `member:${key}:${m.id}`, service: m })
    const missing = g.others - g.members.length
    if (missing > 0) rows.push({ kind: 'more', id: `more:${key}`, incident: g.incident, count: missing })
  }
  return rows
}

/** The Alarms page in Incidents mode with the incident's drawer open. */
function IncidentLink({ incident, children, className }: { incident: Incident; children: ReactNode; className?: string }) {
  return (
    <Link
      to="/alarms"
      search={{ view: 'incidents', incident: incident.id }}
      onClick={(event) => {
        event.stopPropagation() // the row has its own action
      }}
      className={className ?? 'text-accent underline-offset-2 hover:underline'}
    >
      {children}
    </Link>
  )
}

function ServiceName({ service, indent }: { service: ServiceSummary; indent?: boolean }) {
  return (
    <span className={indent ? 'flex min-w-0 items-baseline gap-2 pl-6' : 'flex min-w-0 items-baseline gap-2'}>
      <Link
        to="/services/$id"
        params={{ id: service.id }}
        onClick={(event) => {
          event.stopPropagation() // the row opens the same page
        }}
        className="max-w-full min-w-[5rem] shrink truncate font-medium text-accent underline-offset-2 hover:underline"
        title={service.name}
      >
        {service.name}
      </Link>
      {service.channelId && <span className="min-w-0 shrink-[4] truncate text-fg-2">{service.channelId}</span>}
      <ProtectionMarks service={service} />
    </span>
  )
}

const col = dataTableColumns<OverviewRow>()

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['where', 'since'] as const

/** What the row shows as a service, or undefined for the rows that stand for a group. */
const serviceOf = (r: OverviewRow): ServiceSummary | undefined => (r.kind === 'service' || r.kind === 'member' ? r.service : undefined)

function CauseText({ row }: { row: Extract<OverviewRow, { kind: 'cause' }> }) {
  const Chevron = row.expanded ? ChevronDown : ChevronRight
  const noun = row.others === 1 ? 'service' : 'services'
  return (
    <span className="flex min-w-0 items-baseline gap-1.5 pl-3 text-fg-2">
      <CornerDownRight className="size-3.5 shrink-0 self-center" aria-hidden="true" />
      <span className="truncate">
        <span className="num">{formatCount(row.others)}</span> more {noun} {row.others === 1 ? 'shares' : 'share'} this cause
      </span>
      <Chevron className="size-4 shrink-0 self-center" aria-hidden="true" />
      <span className="sr-only">
        {' '}
        ({row.expanded ? 'expanded' : 'collapsed'}. Press Enter to {row.expanded ? 'collapse' : 'expand'})
      </span>
    </span>
  )
}

function columns(now: Date, zone: TimeZoneMode): DataTableColumn<OverviewRow>[] {
  return [
    col.display({
      id: 'health',
      header: 'Health',
      size: 112,
      minSize: 108,
      cell: (c) => {
        const s = serviceOf(c.row.original)
        return s ? <StateBadge state={asHealth(s.health)} /> : null
      },
    }),
    col.display({
      id: 'name',
      header: 'Service',
      size: 340,
      minSize: 340,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'cause') return <CauseText row={r} />
        if (r.kind === 'more') {
          return (
            <span className="pl-6 text-fg-2">
              and <span className="num">{formatCount(r.count)}</span> more not listed here
            </span>
          )
        }
        return <ServiceName service={r.service} indent={r.kind === 'member'} />
      },
    }),
    col.display({
      id: 'issue',
      header: 'Worst issue',
      size: 200,
      minSize: 150,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'cause') {
          const inc = r.incident
          if (!inc) return <span className="text-fg-muted">–</span>
          return (
            <span className="flex min-w-0 items-center gap-2">
              <SeverityChip severity={asSeverity(inc.severity)} acknowledged={inc.ack !== undefined} />
              <IncidentLink incident={inc} className="truncate text-accent underline-offset-2 hover:underline">
                {alarmName(inc.title)}
              </IncidentLink>
            </span>
          )
        }
        if (r.kind === 'more') {
          return r.incident ? (
            <IncidentLink incident={r.incident}>Open the incident for the full list</IncidentLink>
          ) : (
            <span className="text-fg-muted">–</span>
          )
        }
        const w = r.service.worstIssue
        return w ? <IssueTitle title={w.title} severity={w.severity} /> : <StandbyText notes={r.service.notes} />
      },
    }),
    col.display({
      id: 'where',
      header: 'Where',
      size: 300,
      minSize: 170,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'cause') return r.incident ? <Where where={r.incident.root.subject} /> : null
        const w = serviceOf(r)?.worstIssue
        return w ? <Where where={w.where} /> : <span className="text-fg-muted">{r.kind === 'more' ? '' : '–'}</span>
      },
    }),
    col.display({
      id: 'since',
      header: 'Since',
      size: 80,
      minSize: 64,
      cell: (c) => {
        const r = c.row.original
        if (r.kind === 'cause') {
          return r.incident ? <RelativeTime iso={r.incident.openedAt} now={now} zone={zone} className="text-fg-2" /> : null
        }
        const s = serviceOf(r)
        return s ? <RelativeTime iso={s.healthSince} now={now} zone={zone} className="text-fg-2" /> : null
      },
    }),
    col.display({
      id: 'alarms',
      header: 'Alarms',
      size: 60,
      minSize: 60,
      cell: (c) => {
        const s = serviceOf(c.row.original)
        return s ? <span className="num">{s.alarmCount}</span> : null
      },
    }),
  ]
}

interface UnhealthyGroupsProps {
  label: string
  groups: readonly UnhealthyGroup[]
  /** Keys (see `groupKey`) of the groups that are open. */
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

/** Unhealthy services, worst first; services that share an incident are one row that opens into the others. */
export function UnhealthyGroups({ label, groups, expanded, onToggle, onOpen, isLoading, now, zone, rowHeight, empty, className }: UnhealthyGroupsProps) {
  // Columns must keep their identity between renders, or the table resets.
  const cols = useMemo(() => columns(now, zone), [now, zone])
  const rows = useMemo(() => overviewRows(groups, expanded), [groups, expanded])
  return (
    <DataTable
      label={label}
      columns={cols}
      data={rows}
      getRowId={(r) => r.id}
      rowHeight={rowHeight}
      isLoading={isLoading}
      onRowOpen={(r) => {
        if (r.kind === 'cause') onToggle(r.key)
        else if (r.kind === 'service' || r.kind === 'member') onOpen(r.service)
      }}
      openOnClick
      rowExpanded={(r) => (r.kind === 'cause' ? r.expanded : undefined)}
      empty={empty}
      hideOrder={HIDE_ORDER}
      className={className}
    />
  )
}
