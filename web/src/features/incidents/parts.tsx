import type { Incident } from '@/api/incidents'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { asSeverity } from '@/domain/severity'
import { cn } from '@/lib/cn'

/** Severity of an incident, with the acknowledgement check and (if it flaps) the flap marker. */
export function IncidentSeverity({ incident }: { incident: Pick<Incident, 'severity' | 'ack' | 'flapping'> }) {
  return (
    <span className="inline-flex items-center gap-2">
      <SeverityChip severity={asSeverity(incident.severity)} acknowledged={incident.ack !== undefined} />
      {incident.flapping && (
        <span className="num text-fg-2" title="An alarm of this incident keeps toggling">
          ↯ flapping
        </span>
      )}
    </span>
  )
}

const STATE_LABEL: Record<Incident['state'], { label: string; tone: string }> = {
  open: { label: 'Open', tone: 'tone-alarm' },
  acknowledged: { label: 'Acknowledged', tone: 'tone-warning' },
  resolved: { label: 'Resolved', tone: 'tone-ok' },
}

export function IncidentStateText({ incident }: { incident: Pick<Incident, 'state' | 'ack'> }) {
  const meta = STATE_LABEL[incident.state]
  return (
    <span data-state={incident.state} className={cn('whitespace-nowrap', meta.tone)}>
      <span className="text-fg">{meta.label}</span>
      {incident.ack?.stale === true && <span className="text-state-warning"> (stale)</span>}
    </span>
  )
}

/** "3 min", "2 h 5 min" between two times; open-ended when `to` is absent. */
export function durationText(from: string, to: string | undefined, now: Date): string {
  const seconds = Math.max(0, Math.round(((to ? new Date(to) : now).getTime() - new Date(from).getTime()) / 1000))
  if (seconds < 60) return `${seconds} s`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  if (hours < 48) return minutes % 60 === 0 ? `${hours} h` : `${hours} h ${minutes % 60} min`
  return `${Math.floor(hours / 24)} d`
}
