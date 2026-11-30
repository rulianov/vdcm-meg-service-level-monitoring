import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { ackBulkChunked, MAX_BULK_ACK, type AckKind } from '@/api/bulkAck'
import { alarmKeys } from '@/api/alarms'
import { incidentKeys } from '@/api/incidents'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { Modal } from '@/features/admin/Modal'
import { actionError } from '@/features/incidents/actions'
import { AckReport } from './AckReport'

interface BulkAckDialogProps {
  kind: AckKind
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The ids to acknowledge, as selected when the dialog opened. */
  ids: readonly string[]
  /** Names of the selected items, by id, for the report. */
  labels: Readonly<Record<string, string>>
  /** Called with the ids that are acknowledged now (also those that were already). */
  onDone: (settled: string[]) => void
}

/** Refreshes everything that shows an acknowledgement: the lists, the drawers and the service issues. */
export function useRefreshAcks() {
  const client = useQueryClient()
  return () =>
    Promise.all([
      client.invalidateQueries({ queryKey: incidentKeys.all }),
      client.invalidateQueries({ queryKey: alarmKeys.all }),
      client.invalidateQueries({ queryKey: ['services'] }),
    ])
}

/**
 * Acknowledge the selected incidents or alarms with one comment. The answer is shown item by item; the dialog
 * stays open on the report so that nothing that was skipped goes unseen.
 */
export function BulkAckDialog({ kind, open, onOpenChange, ids, labels, onDone }: BulkAckDialogProps) {
  const session = useSession()
  const refresh = useRefreshAcks()
  const [comment, setComment] = useState('')
  const [snapshot, setSnapshot] = useState<{ labels: Readonly<Record<string, string>> } | null>(null)
  const what = kind === 'incident' ? 'incident' : 'alarm'

  const send = useMutation({
    mutationFn: () => ackBulkChunked(kind, ids, comment.trim() === '' ? undefined : comment.trim(), session.csrfToken),
    onSuccess: async (res) => {
      onDone(res.results.filter((r) => r.status === 'acknowledged' || r.status === 'already_acknowledged').map((r) => r.id))
      await refresh()
    },
  })
  const result = send.data
  const requests = Math.ceil(ids.length / MAX_BULK_ACK)

  const close = (next: boolean) => {
    if (!next) {
      send.reset()
      setComment('')
      setSnapshot(null)
    }
    onOpenChange(next)
  }

  return (
    <Modal
      open={open}
      onOpenChange={close}
      busy={send.isPending}
      title={result ? 'Acknowledgement result' : `Acknowledge ${ids.length} ${what}${ids.length === 1 ? '' : 's'}`}
      description={
        result
          ? 'What happened to each item.'
          : 'One comment is applied to every item. Acknowledging does not change health; it stops repeat notifications.'
      }
    >
      {result ? (
        <div className="flex flex-col gap-3">
          <AckReport what={kind} results={result.results} labels={snapshot?.labels ?? labels} />
          {result.error !== undefined && (
            <p role="alert" className="text-state-alarm">
              {actionError(result.error) ?? 'The request failed.'} The items after the failure were not sent: select them and try again.
            </p>
          )}
          <div className="flex justify-end">
            <Button variant="primary" onClick={() => { close(false) }}>
              Done
            </Button>
          </div>
        </div>
      ) : (
        <form
          className="flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            setSnapshot({ labels })
            send.mutate()
          }}
        >
          <label htmlFor="bulk-ack-comment" className="text-fg-2">
            Comment (optional)
          </label>
          <textarea
            id="bulk-ack-comment"
            value={comment}
            onChange={(e) => { setComment(e.target.value) }}
            maxLength={4000}
            rows={3}
            className="rounded-chip border border-line bg-canvas px-2 py-1"
          />
          {requests > 1 && (
            <p className="text-fg-2">
              More than {MAX_BULK_ACK} items are sent as {requests} requests, one after the other. The report says what each did.
            </p>
          )}
          <div className="flex justify-end gap-2">
            <Button onClick={() => { close(false) }} disabled={send.isPending}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={send.isPending || ids.length === 0}>
              {send.isPending ? 'Acknowledging…' : `Acknowledge ${ids.length}`}
            </Button>
          </div>
        </form>
      )}
    </Modal>
  )
}
