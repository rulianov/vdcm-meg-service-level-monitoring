import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { CircleHelp, OctagonX, ShieldAlert, ShieldCheck, type LucideIcon } from 'lucide-react'
import { auditSummaryQuery, type SummaryRow } from '@/api/alarmAudit'
import { cn } from '@/lib/cn'

interface Look {
  text: string
  Icon: LucideIcon
  tone: string
}

function look(row: SummaryRow, profileRequired: number): Look {
  const required = row.required > 0 ? row.required : profileRequired
  if (row.checkedAt === null) {
    return row.status === 'error'
      ? { text: 'Alarm audit failed', Icon: OctagonX, tone: 'tone-alarm' }
      : { text: 'Alarm audit: never run', Icon: CircleHelp, tone: 'tone-unknown' }
  }
  const suffix = row.status === 'error' ? ' (stale: last attempt failed)' : row.unknown > 0 ? ` (${row.unknown} not checked)` : ''
  return {
    text: `${row.drifted} of ${required} required alarms disabled${suffix}`,
    Icon: row.drifted > 0 || row.status === 'error' ? ShieldAlert : ShieldCheck,
    tone: row.drifted > 0 ? 'tone-warning' : row.status === 'error' ? 'tone-warning' : 'tone-ok',
  }
}

/**
 * Compliance of one vDCM with the default alarm-audit profile, as a link to its audit page. Icon and words, never
 * colour alone. Uses the fleet summary (one request shared by every vDCM page); while it loads or fails, the link
 * still works.
 */
export function ComplianceBadge({ vdcmId }: { vdcmId: string }) {
  const summary = useQuery(auditSummaryQuery())
  const row = summary.data?.items.find((r) => r.vdcmId === vdcmId)
  const shown = row && summary.data ? look(row, summary.data.profile.required) : { text: 'Alarm audit', Icon: ShieldCheck, tone: 'tone-unknown' }
  return (
    <Link
      to="/devices/$id/alarm-audit"
      params={{ id: vdcmId }}
      search={{}}
      data-compliance={row ? (row.drifted > 0 ? 'drifted' : row.checkedAt === null ? 'unknown' : 'ok') : 'loading'}
      title="Open the alarm-settings audit of this device"
      className={cn(
        'chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data whitespace-nowrap hover:underline',
        shown.tone,
      )}
    >
      <shown.Icon className="tone-fg size-3.5 shrink-0" aria-hidden="true" strokeWidth={2.4} />
      <span className="text-fg">{shown.text}</span>
    </Link>
  )
}
