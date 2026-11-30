import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Download, Loader2 } from 'lucide-react'
import { useId, useMemo, useState, type SubmitEvent } from 'react'
import { auditExportUrl, auditFacetsQuery, auditLogQuery, type AuditFilter } from '@/api/admin'
import { flatten } from '@/api/readApi'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { formatCount, formatDateTime } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { PageRangeLine, usePageRange } from '@/features/timeWindow'
import { TextField } from '@/features/vdcms/fields'
import { AuditDetail } from './AuditDetail'

interface Draft {
  actor: string
  category: string
  action: string
  target: string
  q: string
}

const EMPTY: Draft = { actor: '', category: '', action: '', target: '', q: '' }

const control = 'rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg'

/** Audit log section of the Admin page: filters, pages, the before and after values of an entry, CSV export. */
export function AuditLogPanel() {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  // The time range is the shared window of the top bar, applied at once; the other filters wait for "Apply filters". No
  // window means every entry. The audit log's `to` is exclusive; usePageRange converts the inclusive window end.
  const range = usePageRange({ exclusiveTo: true })
  const [draft, setDraft] = useState<Draft>(EMPTY)
  const [applied, setApplied] = useState<AuditFilter>({})
  const filter = useMemo<AuditFilter>(() => ({ ...applied, from: range.from, to: range.to }), [applied, range.from, range.to])
  const [open, setOpen] = useState<string | null>(null)
  const [moreFailed, setMoreFailed] = useState(false)
  const listId = useId()

  const facets = useQuery(auditFacetsQuery())
  const log = useInfiniteQuery(auditLogQuery(filter))
  const entries = useMemo(() => flatten(log.data), [log.data])
  const first = log.data?.pages[0]

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setDraft((d) => ({ ...d, [key]: value }))
  }

  function apply(event?: SubmitEvent<HTMLFormElement>) {
    event?.preventDefault()
    const text = (v: string) => (v.trim() === '' ? undefined : v.trim())
    setApplied({
      actor: text(draft.actor),
      category: text(draft.category),
      action: text(draft.action),
      target: text(draft.target),
      q: text(draft.q),
    })
  }

  function clear() {
    setDraft(EMPTY)
    setApplied({})
  }

  const filtered = Object.values(applied).some((v) => v !== undefined)
  const windowed = range.source === 'window'
  const total = first
    ? `${formatCount(first.total)}${first.totalCapped ? '+' : ''} ${first.total === 1 && !first.totalCapped ? 'entry' : 'entries'}`
    : null

  return (
    <div className="flex flex-col gap-3">
      <PageRangeLine range={range} />
      <form onSubmit={apply} className="flex flex-col gap-3 rounded-card border border-line bg-surface p-3" aria-label="Audit log filters">
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <label className="flex flex-col gap-1">
            <span className="font-medium">Actor</span>
            {/* The suggestions are the actors seen in the last 90 days; any text is allowed. */}
            <input
              list={`${listId}-actors`}
              value={draft.actor}
              onChange={(e) => { set('actor', e.target.value) }}
              placeholder="alice or token:ci"
              autoComplete="off"
              className={`${control} num`}
            />
            <datalist id={`${listId}-actors`}>{facets.data?.actors.map((a) => <option key={a} value={a} />)}</datalist>
          </label>
          <label className="flex flex-col gap-1">
            <span className="font-medium">Category</span>
            <select value={draft.category} onChange={(e) => { set('category', e.target.value) }} className={control}>
              <option value="">Any category</option>
              {facets.data?.categories.map((c) => <option key={c} value={c}>{c}</option>)}
            </select>
          </label>
          <label className="flex flex-col gap-1">
            <span className="font-medium">Action</span>
            <input
              list={`${listId}-actions`}
              value={draft.action}
              onChange={(e) => { set('action', e.target.value) }}
              placeholder="vdcm.update or vdcm.*"
              autoComplete="off"
              className={control}
            />
            <datalist id={`${listId}-actions`}>{facets.data?.actions.map((a) => <option key={a} value={a} />)}</datalist>
          </label>
          <TextField label="Target contains" value={draft.target} onChange={(v) => { set('target', v) }} mono />
          <TextField label="Any field contains" value={draft.q} onChange={(v) => { set('q', v) }} />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" variant="primary">Apply filters</Button>
          <Button onClick={clear} disabled={!filtered && JSON.stringify(draft) === JSON.stringify(EMPTY)}>Clear</Button>
          <span className="ml-auto flex items-center gap-3">
            {total !== null && <span className="text-fg-2" aria-live="polite">{total}</span>}
            <a
              href={auditExportUrl(filter)}
              download
              className="inline-flex items-center gap-1.5 rounded-chip border border-line bg-surface px-3 py-1 font-medium hover:bg-raised"
            >
              <Download className="size-4" aria-hidden="true" /> Export CSV
            </a>
          </span>
        </div>
      </form>

      {log.isPending ? (
        <SkeletonRows rows={8} label="Loading the audit log" />
      ) : log.isError ? (
        <QueryError what="the audit log" error={log.error} onRetry={() => void log.refetch()} />
      ) : entries.length === 0 ? (
        <EmptyState
          title={filtered ? 'No entries match these filters' : windowed ? 'No entries in this window' : 'The audit log is empty'}
          description={
            filtered
              ? 'Widen the window in the top bar or clear a filter.'
              : windowed
                ? 'Widen the window in the top bar, or clear it to see every entry.'
                : 'Changes made through the monitor are recorded here.'
          }
          action={filtered ? <Button onClick={clear}>Clear filters</Button> : undefined}
        />
      ) : (
        <>
          <div className="overflow-x-auto rounded-card border border-line bg-surface">
            <table className="w-full text-left">
              <caption className="sr-only">Audit log, newest first</caption>
              <thead>
                <tr className="border-b border-line">
                  {['Time', 'Actor', 'Action', 'Target', 'From', 'Values'].map((h) => (
                    <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">{h}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {entries.map((e) => (
                  <tr
                    key={e.id}
                    onClick={() => { setOpen(e.id) }}
                    className="cursor-pointer border-b border-line last:border-b-0 hover:bg-raised"
                  >
                    <td className="num px-3 py-1.5 whitespace-nowrap text-fg-2">
                      <time dateTime={e.at}>{formatDateTime(new Date(e.at), zone)}</time>
                    </td>
                    <td className="px-3 py-1.5 wrap-anywhere">{e.actor}</td>
                    <td className="px-3 py-1.5">
                      <button
                        type="button"
                        onClick={(event) => {
                          event.stopPropagation()
                          setOpen(e.id)
                        }}
                        className="font-medium text-accent underline-offset-2 hover:underline"
                        aria-label={`Show details of ${e.action} by ${e.actor}`}
                      >
                        {e.action}
                      </button>
                    </td>
                    <td className="num max-w-64 truncate px-3 py-1.5" title={e.target}>{e.target === '' ? '–' : e.target}</td>
                    <td className="num px-3 py-1.5 text-fg-2">{e.ip === '' ? '–' : e.ip}</td>
                    <td className="px-3 py-1.5 text-fg-2">
                      {e.hasBefore && e.hasAfter ? 'before and after' : e.hasAfter ? 'after' : e.hasBefore ? 'before' : '–'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="flex items-center gap-3">
            <span className="text-fg-2">Showing {formatCount(entries.length)}</span>
            {log.hasNextPage && (
              <Button
                onClick={() => {
                  void log.fetchNextPage().then((r) => { setMoreFailed(r.isError) })
                }}
                disabled={log.isFetchingNextPage}
              >
                {log.isFetchingNextPage && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
                Load more
              </Button>
            )}
            {moreFailed && <span role="alert" className="text-state-alarm">The next page could not be loaded.</span>}
          </div>
        </>
      )}
      <AuditDetail id={open} zone={zone} onClose={() => { setOpen(null) }} />
    </div>
  )
}
