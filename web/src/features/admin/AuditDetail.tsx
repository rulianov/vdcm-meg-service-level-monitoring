import { useQuery } from '@tanstack/react-query'
import { auditEntryQuery, type AuditEntry } from '@/api/admin'
import { Drawer } from '@/components/ui/Drawer'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

const show = (v: unknown): string => (v === undefined ? '–' : typeof v === 'string' ? v : JSON.stringify(v, null, 1))

export interface ChangeRow {
  key: string
  before: unknown
  after: unknown
  changed: boolean
}

/** Field-by-field comparison of two audit values. Returns null when either side is not a plain object. */
export function compareValues(before: unknown, after: unknown): ChangeRow[] | null {
  const b = before ?? {}
  const a = after ?? {}
  if (!isRecord(b) || !isRecord(a)) return null
  const keys = [...new Set([...Object.keys(b), ...Object.keys(a)])].sort()
  return keys.map((key) => ({
    key,
    before: b[key],
    after: a[key],
    changed: JSON.stringify(b[key]) !== JSON.stringify(a[key]),
  }))
}

function Values({ entry }: { entry: AuditEntry }) {
  if (!entry.hasBefore && !entry.hasAfter) {
    return <p className="text-fg-2">This action recorded no before or after values.</p>
  }
  const rows = compareValues(entry.before, entry.after)
  if (rows === null) {
    return (
      <div className="grid gap-3">
        {(['before', 'after'] as const).map((side) => (
          <div key={side}>
            <h3 className="section-label uppercase">{side === 'before' ? 'Before' : 'After'}</h3>
            <pre className="num mt-1 overflow-x-auto rounded-chip bg-canvas p-2 whitespace-pre-wrap">{show(entry[side])}</pre>
          </div>
        ))}
      </div>
    )
  }
  return (
    <table className="w-full text-left">
      <caption className="sr-only">Recorded values</caption>
      <thead>
        <tr className="border-b border-line">
          <th scope="col" className="section-label py-1 font-normal uppercase">Field</th>
          <th scope="col" className="section-label py-1 font-normal uppercase">Before</th>
          <th scope="col" className="section-label py-1 font-normal uppercase">After</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.key} className={cn('border-b border-line align-top last:border-b-0', r.changed && 'bg-raised')}>
            <th scope="row" className="py-1 pr-2 font-medium">
              {r.key}
              {r.changed && <span className="sr-only"> (changed)</span>}
            </th>
            <td className="num py-1 pr-2 break-all whitespace-pre-wrap text-fg-2">{show(r.before)}</td>
            <td className={cn('num py-1 break-all whitespace-pre-wrap', r.changed ? 'text-fg' : 'text-fg-2')}>{show(r.after)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

/** One audit record with who, where from, and the before and after values (secrets are never stored). */
export function AuditDetail({ id, zone, onClose }: { id: string | null; zone: TimeZoneMode; onClose: () => void }) {
  const entry = useQuery({ ...auditEntryQuery(id ?? ''), enabled: id !== null })
  return (
    <Drawer
      open={id !== null}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={entry.data ? entry.data.action : 'Audit entry'}
      description={entry.data ? formatDateTime(new Date(entry.data.at), zone) : undefined}
    >
      {entry.isError ? (
        <QueryError what="the audit entry" error={entry.error} onRetry={() => void entry.refetch()} />
      ) : !entry.data ? (
        <SkeletonRows rows={4} label="Loading the audit entry" />
      ) : (
        <div className="flex flex-col gap-4">
          <dl className="grid grid-cols-[6rem_1fr] gap-x-3 gap-y-1">
            <dt className="text-fg-2">Actor</dt>
            <dd className="font-medium">{entry.data.actor}</dd>
            <dt className="text-fg-2">From</dt>
            <dd className="num">{entry.data.ip === '' ? '–' : entry.data.ip}</dd>
            <dt className="text-fg-2">Category</dt>
            <dd>{entry.data.category}</dd>
            <dt className="text-fg-2">Target</dt>
            <dd className="num break-all">{entry.data.target === '' ? '–' : entry.data.target}</dd>
            <dt className="text-fg-2">Entry</dt>
            <dd className="num break-all text-fg-2">{entry.data.id}</dd>
          </dl>
          <section aria-label="Recorded values">
            <h3 className="section-label mb-1 uppercase">Values</h3>
            <Values entry={entry.data} />
          </section>
        </div>
      )}
    </Drawer>
  )
}
