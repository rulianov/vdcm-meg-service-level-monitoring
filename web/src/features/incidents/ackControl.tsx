import { Check } from 'lucide-react'
import { useId, useState } from 'react'
import type { AckInfo, CommentItem } from '@/api/alarms'
import { Button } from '@/components/ui/Button'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'

interface AckControlProps {
  /** What is acknowledged, for the labels: "incident" or "alarm". */
  what: 'incident' | 'alarm'
  ack: AckInfo | undefined
  /** Operators and above may acknowledge; others see the state only. */
  canAck: boolean
  /** False for something that has ended: it cannot be acknowledged any more. */
  active: boolean
  zone: TimeZoneMode
  pending?: boolean
  error?: string
  onAck: (comment: string | undefined) => void
  onUnack: () => void
}

/**
 * Acknowledge with an optional comment, and the record of who did. Acknowledging does not change health: it
 * stops repeat notifications (docs/ARCHITECTURE.md §8.5). An acknowledgement goes stale when the incident escalates.
 */
export function AckControl({ what, ack, canAck, active, zone, pending, error, onAck, onUnack }: AckControlProps) {
  const [comment, setComment] = useState('')
  const id = useId()
  const submit = (e: { preventDefault: () => void }) => {
    e.preventDefault()
    const text = comment.trim()
    onAck(text === '' ? undefined : text)
    setComment('')
  }
  return (
    <section aria-labelledby={`${id}-title`} className="flex flex-col gap-2">
      <h3 id={`${id}-title`} className="font-semibold">
        Acknowledgement
      </h3>
      {ack && (
        <div className="flex flex-col gap-1 rounded-chip border border-line bg-surface px-3 py-2">
          <p className="flex flex-wrap items-center gap-x-2">
            <Check className="size-4 text-state-ok" aria-hidden="true" />
            <span>
              Acknowledged by <strong>{ack.by}</strong>
            </span>
            <time dateTime={ack.at} className="num text-fg-2">
              {formatDateTime(new Date(ack.at), zone)}
            </time>
          </p>
          {ack.comment && <p className="break-words text-fg-2">“{ack.comment}”</p>}
          {ack.stale && (
            <p role="status" className="text-state-warning">
              The {what} escalated after this acknowledgement. Acknowledge again to stop the repeat notifications.
            </p>
          )}
        </div>
      )}
      {!ack && <p className="text-fg-2">Nobody has acknowledged this {what}.</p>}
      {canAck && active && (
        <form onSubmit={submit} className="flex flex-col gap-2">
          <label htmlFor={`${id}-comment`} className="text-fg-2">
            Comment (optional)
          </label>
          <textarea
            id={`${id}-comment`}
            value={comment}
            onChange={(e) => {
              setComment(e.target.value)
            }}
            maxLength={4000}
            rows={2}
            className="rounded-chip border border-line bg-canvas px-2 py-1"
          />
          <div className="flex flex-wrap gap-2">
            <Button type="submit" variant="primary" disabled={pending}>
              {ack?.stale ? 'Acknowledge again' : ack ? 'Update acknowledgement' : 'Acknowledge'}
            </Button>
            {ack && (
              <Button onClick={onUnack} disabled={pending}>
                Remove acknowledgement
              </Button>
            )}
          </div>
          {error && (
            <p role="alert" className="text-state-alarm">
              {error}
            </p>
          )}
        </form>
      )}
    </section>
  )
}

interface CommentsProps {
  comments: readonly CommentItem[]
  canComment: boolean
  zone: TimeZoneMode
  pending?: boolean
  error?: string
  onAdd: (text: string) => void
}

/** The comments on an alarm or incident, oldest first, and a box to add one. */
export function Comments({ comments, canComment, zone, pending, error, onAdd }: CommentsProps) {
  const [text, setText] = useState('')
  const id = useId()
  return (
    <section aria-labelledby={`${id}-title`} className="flex flex-col gap-2">
      <h3 id={`${id}-title`} className="font-semibold">
        Comments
      </h3>
      {comments.length > 0 ? (
        <ul aria-label="Comments" className="flex flex-col gap-2">
          {comments.map((c) => (
            <li key={c.id} className="rounded-chip border border-line bg-surface px-3 py-2">
              <p className="flex flex-wrap items-baseline gap-x-2 text-fg-2">
                <strong className="text-fg">{c.author}</strong>
                <time dateTime={c.at} className="num">
                  {formatDateTime(new Date(c.at), zone)}
                </time>
                {c.alarmName && <span>on {c.alarmName}</span>}
              </p>
              <p className="break-words whitespace-pre-wrap">{c.text}</p>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-fg-2">No comments yet.</p>
      )}
      {canComment && (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            const t = text.trim()
            if (t === '') return
            onAdd(t)
            setText('')
          }}
          className="flex flex-col gap-2"
        >
          <label htmlFor={`${id}-text`} className="text-fg-2">
            Add a comment
          </label>
          <textarea
            id={`${id}-text`}
            value={text}
            onChange={(e) => {
              setText(e.target.value)
            }}
            maxLength={4000}
            rows={2}
            className="rounded-chip border border-line bg-canvas px-2 py-1"
          />
          <div>
            <Button type="submit" disabled={pending || text.trim() === ''}>
              Add comment
            </Button>
          </div>
          {error && (
            <p role="alert" className="text-state-alarm">
              {error}
            </p>
          )}
        </form>
      )}
    </section>
  )
}
