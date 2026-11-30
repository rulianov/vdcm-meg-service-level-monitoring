import { useMutation, useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { ApiError } from '@/api/client'
import { ackMatching, bulkKeys, previewAckMatching, type AckKind, type BulkResponse, type MatchFilter } from '@/api/bulkAck'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { Modal } from '@/features/admin/Modal'
import { actionError } from '@/features/incidents/actions'
import { useTagFilter } from '@/features/deviceTags'
import { namesItsOwnScope } from '@/lib/deviceTags/transport'
import { AckReport } from './AckReport'
import { useRefreshAcks } from './BulkAckDialog'

interface AckMatchingDialogProps {
  kind: AckKind
  open: boolean
  onOpenChange: (open: boolean) => void
  /** What the server evaluates: the query parameters of the list as shown. */
  filter: MatchFilter
  /** The filters in words, so that the operator reads what "all" means. */
  filterText: string
}

/**
 * "Acknowledge all matching the current filters". The server counts what the filters match (preview), the operator
 * sees the count and a few examples and types `ACK <count>`; the server evaluates the filter again and refuses if
 * the count has changed meanwhile or is above its limit. Nothing is sent from the list the browser holds.
 */
export function AckMatchingDialog({ kind, open, onOpenChange, filter: listFilter, filterText: listText }: AckMatchingDialogProps) {
  const session = useSession()
  // The list is narrowed by the tag filter at the transport; the acknowledge must reach exactly what the list shows,
  // so the filter carries the tags explicitly (and the operator reads them in the words).
  const tagFilter = useTagFilter()
  const withTags = tagFilter.applied && !namesItsOwnScope(Object.keys(listFilter))
  const filter: MatchFilter = withTags ? { ...listFilter, deviceTag: [...tagFilter.tags] } : listFilter
  const filterText = withTags ? `${listText}, ${tagFilter.scope}` : listText
  const refresh = useRefreshAcks()
  const inputId = useId()
  const commentId = useId()
  const [typed, setTyped] = useState('')
  const [comment, setComment] = useState('')
  const what = kind === 'incident' ? 'incident' : 'alarm'

  const preview = useQuery({
    queryKey: bulkKeys.preview(kind, filter),
    queryFn: ({ signal }) => previewAckMatching(kind, filter, session.csrfToken, signal),
    enabled: open,
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
  const labels: Record<string, string> = Object.fromEntries((preview.data?.sample ?? []).map((s) => [s.id, s.title]))

  const run = useMutation<BulkResponse, Error, number>({
    mutationFn: (expected) => ackMatching(kind, filter, expected, typed, comment.trim() === '' ? undefined : comment.trim(), session.csrfToken),
    onSuccess: () => refresh(),
  })
  const changed = run.error instanceof ApiError && run.error.status === 409

  const close = (next: boolean) => {
    if (!next) {
      run.reset()
      setTyped('')
      setComment('')
    }
    onOpenChange(next)
  }

  const p = preview.data
  const matching = p?.matching ?? 0
  const phrase = p?.confirmPhrase ?? ''

  return (
    <Modal
      open={open}
      onOpenChange={close}
      busy={run.isPending}
      title={`Acknowledge all matching ${what}s`}
      description={run.data ? 'What happened to each item.' : 'The server counts what the current filters match. Nothing is acknowledged until you type the confirmation.'}
    >
      {run.data ? (
        <div className="flex flex-col gap-3">
          <AckReport what={kind} results={run.data.results} labels={labels} />
          <div className="flex justify-end">
            <Button variant="primary" onClick={() => { close(false) }}>
              Done
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <p>
            <span className="text-fg-2">Filters: </span>
            {filterText}
          </p>
          {preview.isPending && <p role="status">Counting what matches…</p>}
          {preview.isError && <QueryError what="the count" error={preview.error} onRetry={() => void preview.refetch()} />}
          {p && p.matching === 0 && (
            <p role="status">Nothing to acknowledge: no open {what} without an acknowledgement matches these filters.</p>
          )}
          {p && p.tooMany && (
            <p role="alert" className="text-state-alarm">
              {p.matching} {what}s match, more than the {p.limit} that can be acknowledged at once. Narrow the filters (severity, device) and try again.
            </p>
          )}
          {p && p.matching > 0 && !p.tooMany && (
            <form
              className="flex flex-col gap-3"
              onSubmit={(e) => {
                e.preventDefault()
                run.mutate(p.matching)
              }}
            >
              <p role="status">
                <strong className="num">{matching}</strong> {what}
                {matching === 1 ? '' : 's'} will be acknowledged, for example:
              </p>
              <ul aria-label="Examples" className="list-disc pl-5 text-fg-2">
                {p.sample.map((s) => (
                  <li key={s.id} className="break-words">
                    {s.title}
                  </li>
                ))}
                {p.matching > p.sample.length && <li>and {p.matching - p.sample.length} more</li>}
              </ul>
              <label htmlFor={commentId} className="text-fg-2">
                Comment (optional, applied to all)
              </label>
              <textarea
                id={commentId}
                value={comment}
                onChange={(e) => { setComment(e.target.value) }}
                maxLength={4000}
                rows={2}
                className="rounded-chip border border-line bg-canvas px-2 py-1"
              />
              <label htmlFor={inputId} className="text-fg-2">
                Type <code className="text-fg">{phrase}</code> to confirm
              </label>
              <input
                id={inputId}
                value={typed}
                onChange={(e) => { setTyped(e.target.value) }}
                autoComplete="off"
                spellCheck={false}
                className="rounded-chip border border-line bg-canvas px-2 py-1"
              />
              {run.isError && (
                <p role="alert" className="text-state-alarm">
                  {changed
                    ? `${actionError(run.error) ?? ''} Check the count again below.`
                    : (actionError(run.error) ?? 'The request failed.')}
                </p>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                {changed && (
                  <Button
                    onClick={() => {
                      run.reset()
                      setTyped('')
                      void preview.refetch()
                    }}
                  >
                    Count again
                  </Button>
                )}
                <Button onClick={() => { close(false) }} disabled={run.isPending}>
                  Cancel
                </Button>
                <Button type="submit" variant="primary" disabled={run.isPending || typed !== phrase}>
                  {run.isPending ? 'Acknowledging…' : `Acknowledge ${matching}`}
                </Button>
              </div>
            </form>
          )}
          {p && (p.matching === 0 || p.tooMany) && (
            <div className="flex justify-end">
              <Button onClick={() => { close(false) }}>Done</Button>
            </div>
          )}
        </div>
      )}
    </Modal>
  )
}
