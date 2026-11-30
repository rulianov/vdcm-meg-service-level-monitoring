import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useMemo, useState } from 'react'
import type { AlarmItem } from '@/api/alarms'
import { Button } from '@/components/ui/Button'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { Where } from '@/components/ui/Where'
import { asSeverity } from '@/domain/severity'
import { AlarmStateChip, alarmName } from '@/features/alarms/parts'
import type { TimeZoneMode } from '@/lib/format'
import { useAckActions } from './actions'

interface Group {
  root: AlarmItem
  below: AlarmItem[]
}

/**
 * Root causes first, the alarms they explain folded below them (UI_DESIGN §4.3). An alarm whose root cause is not
 * among these (it sits upstream, outside the service) stands on its own and says so.
 */
export function groupIssues(alarms: readonly AlarmItem[]): Group[] {
  const ids = new Set(alarms.map((a) => a.id))
  const below = new Map<string, AlarmItem[]>()
  const top: AlarmItem[] = []
  for (const a of alarms) {
    if (a.role === 'consequential' && a.rootCauseId !== undefined && ids.has(a.rootCauseId)) {
      below.set(a.rootCauseId, [...(below.get(a.rootCauseId) ?? []), a])
    } else {
      top.push(a)
    }
  }
  return top.map((root) => ({ root, below: below.get(root.id) ?? [] }))
}

function Ack({ alarm }: { alarm: AlarmItem }) {
  // The incident is what the NOC acknowledges; an alarm without one is acknowledged on its own.
  const incident = useAckActions('incident', alarm.incidentId)
  const single = useAckActions('alarm', alarm.id)
  if (!single.canAct) return null
  if (alarm.ack) return <span className="text-fg-2" title={alarm.ack.comment}>Ack: {alarm.ack.by}</span>
  const m = alarm.incidentId ? incident.ack : single.ack
  return (
    <Button
      disabled={m.isPending}
      aria-label={`Acknowledge ${alarmName(alarm.name)}`}
      onClick={(e) => {
        e.stopPropagation()
        m.mutate(undefined)
      }}
    >
      Ack
    </Button>
  )
}

function Line({ alarm, now, zone, onOpen, children }: { alarm: AlarmItem; now: Date; zone: TimeZoneMode; onOpen: (id: string) => void; children?: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <SeverityChip severity={asSeverity(alarm.severity)} acknowledged={alarm.ack !== undefined} flapCount={alarm.state === 'flapping' ? alarm.flapCount : undefined} />
      <button type="button" onClick={() => { onOpen(alarm.id) }} className="font-medium text-accent underline-offset-2 hover:underline">
        {alarmName(alarm.name)}
      </button>
      <span className="text-fg-2">
        <Where where={alarm.subject} />
      </span>
      <RelativeTime iso={alarm.openedAt} now={now} zone={zone} className="text-fg-2" />
      <AlarmStateChip alarm={alarm} />
      {children}
    </div>
  )
}

function GroupView({ group, now, zone, onOpen }: { group: Group; now: Date; zone: TimeZoneMode; onOpen: (id: string) => void }) {
  const [open, setOpen] = useState(false)
  const { root, below } = group
  const names = [...new Set(below.map((a) => alarmName(a.name)))]
  // Siblings on the item that owns the root (the same alarm for another format
  // or port) are related alarms there, not consequences further downstream.
  const sameItem = below.length > 0 && root.subject.entityId !== undefined && below.every((a) => a.subject.entityId === root.subject.entityId)
  const isRoot = root.role === 'root' && (below.length > 0 || root.incidentId !== undefined)
  return (
    <li className="flex flex-col gap-1 border-b border-line py-2 last:border-b-0">
      <Line alarm={root} now={now} zone={zone} onOpen={onOpen}>
        {isRoot && <span className="rounded-chip border border-line px-1.5 text-fg-2">ROOT CAUSE</span>}
        {root.role === 'consequential' && (
          <span className="text-fg-2">
            grouped under a root-cause alarm
            {root.incidentId && (
              <>
                {' · '}
                <Link to="/alarms" search={{ view: 'incidents', incident: root.incidentId }} className="text-accent underline-offset-2 hover:underline">
                  incident
                </Link>
              </>
            )}
          </span>
        )}
        {root.role !== 'consequential' && root.incidentId && (
          <Link to="/alarms" search={{ view: 'incidents', incident: root.incidentId }} className="text-accent underline-offset-2 hover:underline">
            Incident
          </Link>
        )}
        {root.impact === 'redundancy' && <span className="text-fg-2">redundancy only</span>}
        {root.impact === 'receiver' && <span className="text-fg-2">receiver only</span>}
        <span className="ml-auto">
          <Ack alarm={root} />
        </span>
      </Line>
      {below.length > 0 && (
        <div className="ml-6 flex flex-col gap-1">
          <button
            type="button"
            aria-expanded={open}
            onClick={() => { setOpen(!open) }}
            className="inline-flex items-center gap-1 text-left text-fg-2 hover:text-fg"
          >
            {open ? <ChevronDown className="size-4" aria-hidden="true" /> : <ChevronRight className="size-4" aria-hidden="true" />}
            <span>
              {sameItem
                ? `${String(below.length)} related ${below.length === 1 ? 'alarm' : 'alarms'} on this item (${names.join(', ')})`
                : `${String(below.length)} consequential ${below.length === 1 ? 'alarm' : 'alarms'} downstream (${names.join(', ')})`}
            </span>
            <span className="text-accent">{open ? 'hide' : 'show'}</span>
          </button>
          {open && (
            <ul aria-label={`Alarms explained by ${alarmName(root.name)}`} className="flex flex-col gap-1">
              {below.map((a) => (
                <li key={a.id}>
                  <Line alarm={a} now={now} zone={zone} onOpen={onOpen} />
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </li>
  )
}

interface IssueGroupsProps {
  alarms: readonly AlarmItem[]
  now: Date
  zone: TimeZoneMode
  onOpenAlarm: (id: string) => void
}

/** The current issues of a service: root causes with their consequential alarms folded under them. */
export function IssueGroups({ alarms, now, zone, onOpenAlarm }: IssueGroupsProps) {
  const groups = useMemo(() => groupIssues(alarms), [alarms])
  return (
    <ul aria-label="Open issues" className="rounded-card border border-line bg-surface px-3">
      {groups.map((g) => (
        <GroupView key={g.root.id} group={g} now={now} zone={zone} onOpen={onOpenAlarm} />
      ))}
    </ul>
  )
}
