import { Check, CircleAlert } from 'lucide-react'
import type { ReportItem, ReportStatus } from '@/api/bulkAck'
import type { AckKind } from '@/api/bulkAck'

const REASON: Record<Exclude<ReportStatus, 'acknowledged'>, string> = {
  already_acknowledged: 'was already acknowledged, left as it was',
  ended: 'has ended',
  not_found: 'no longer exists',
  not_sent: 'was not sent: the request before it failed',
}

const GROUP_LABEL: Record<Exclude<ReportStatus, 'acknowledged'>, string> = {
  already_acknowledged: 'already acknowledged',
  ended: 'ended',
  not_found: 'not found',
  not_sent: 'not sent',
}

const plural = (n: number, what: string) => `${n} ${what}${n === 1 ? '' : 's'}`

export function countStatuses(results: readonly ReportItem[]): Record<ReportStatus, number> {
  const counts: Record<ReportStatus, number> = { acknowledged: 0, already_acknowledged: 0, ended: 0, not_found: 0, not_sent: 0 }
  for (const r of results) counts[r.status] += 1
  return counts
}

interface AckReportProps {
  what: AckKind
  results: readonly ReportItem[]
  /** Names by id, captured when the request was sent. */
  labels: Readonly<Record<string, string>>
}

/**
 * What a bulk acknowledge did, item by item. Everything that was not acknowledged is listed with its reason:
 * partial success is shown, never summed up as "done".
 */
export function AckReport({ what, results, labels }: AckReportProps) {
  const counts = countStatuses(results)
  const problems = results.filter((r) => r.status !== 'acknowledged')
  const done = results.filter((r) => r.status === 'acknowledged')
  const name = (id: string) => labels[id] ?? id
  const parts = (Object.keys(GROUP_LABEL) as (keyof typeof GROUP_LABEL)[]).filter((k) => counts[k] > 0).map((k) => `${counts[k]} ${GROUP_LABEL[k]}`)
  return (
    <div className="flex flex-col gap-3" data-testid="ack-report">
      <p role="status" className="flex items-start gap-2">
        {problems.length === 0 ? (
          <Check className="mt-0.5 size-4 shrink-0 text-state-ok" aria-hidden="true" />
        ) : (
          <CircleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
        )}
        <span>
          Acknowledged <strong>{counts.acknowledged}</strong> of {plural(results.length, what)}
          {parts.length > 0 && <>. Not acknowledged: {parts.join(', ')}.</>}
        </span>
      </p>
      {problems.length > 0 && (
        <section aria-label="Not acknowledged">
          <h3 className="font-semibold">Not acknowledged ({problems.length})</h3>
          <ul className="mt-1 flex max-h-48 flex-col gap-1 overflow-y-auto">
            {problems.map((r) => (
              <li key={r.id} className="break-words">
                <span className="font-medium">{name(r.id)}</span>{' '}
                <span className="text-fg-2">{r.status === 'ended' && r.message ? r.message : REASON[r.status as keyof typeof REASON]}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {done.length > 0 && (
        <details>
          <summary className="cursor-pointer">Acknowledged ({done.length})</summary>
          <ul aria-label="Acknowledged" className="mt-1 flex max-h-48 flex-col gap-1 overflow-y-auto">
            {done.map((r) => (
              <li key={r.id} className="break-words">
                {name(r.id)}
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}
