import { Check, CircleAlert } from 'lucide-react'
import { useId, useState } from 'react'
import {
  MAX_BULK_DELETE,
  useBulkDeleteAlarms,
  type AlarmItem,
  type BulkDeleteReportItem,
  type BulkDeleteReportStatus,
  type Reraise,
} from '@/api/alarms'
import { Button } from '@/components/ui/Button'
import { Modal } from '@/features/admin/Modal'
import { actionError } from '@/features/incidents/actions'
import { alarmName } from './parts'

/** States in which the condition is still raised: the choice of what happens when it holds at the next poll matters (as in DeleteAlarm). */
const RAISED_STATES = ['open', 'soaking', 'flapping']
/** "Still active" for the count in the dialog: the raised ones and the one that is only held back from clearing. */
const ACTIVE_STATES = ['soaking', 'open', 'flapping', 'clearing']

const plural = (n: number, what: string) => `${n} ${what}${n === 1 ? '' : 's'}`

/** What the report calls an alarm: its name and its device, since the same name is often raised on several. */
const labelOf = (a: AlarmItem) => `${alarmName(a.name)} on ${a.subject.vdcmName}`

/** The states of the selection, most urgent first, as "1 soaking, 2 open". */
export function activeBreakdown(alarms: readonly AlarmItem[]): { active: number; text: string } {
  const parts = ACTIVE_STATES.map((s) => [s, alarms.filter((a) => a.state === s).length] as const).filter(([, n]) => n > 0)
  return { active: parts.reduce((sum, [, n]) => sum + n, 0), text: parts.map(([s, n]) => `${n} ${s}`).join(', ') }
}

const REASON: Record<Exclude<BulkDeleteReportStatus, 'deleted'>, string> = {
  notFound: 'no longer exists (somebody deleted it first)',
  error: 'could not be deleted',
  not_sent: 'was not confirmed: the request that carried it failed',
}

const GROUP_LABEL: Record<Exclude<BulkDeleteReportStatus, 'deleted'>, string> = {
  notFound: 'not found',
  error: 'errors',
  not_sent: 'not confirmed',
}

function DeleteReport({ results, labels }: { results: readonly BulkDeleteReportItem[]; labels: Readonly<Record<string, string>> }) {
  const count = (s: BulkDeleteReportStatus) => results.filter((r) => r.status === s).length
  const deleted = results.filter((r) => r.status === 'deleted')
  const problems = results.filter((r) => r.status === 'error' || r.status === 'not_sent')
  const gone = results.filter((r) => r.status === 'notFound')
  const held = results.filter((r) => r.status === 'deleted' && r.held === true).length
  const name = (id: string) => labels[id] ?? id
  const parts = (Object.keys(GROUP_LABEL) as (keyof typeof GROUP_LABEL)[]).filter((k) => count(k) > 0).map((k) => `${count(k)} ${GROUP_LABEL[k]}`)
  return (
    <div className="flex flex-col gap-3" data-testid="delete-report">
      <p role="status" className="flex items-start gap-2">
        {problems.length === 0 ? (
          <Check className="mt-0.5 size-4 shrink-0 text-state-ok" aria-hidden="true" />
        ) : (
          <CircleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
        )}
        <span>
          Deleted <strong>{deleted.length}</strong> of {plural(results.length, 'alarm')}
          {parts.length > 0 && <>. Not deleted: {parts.join(', ')}.</>}
          {held > 0 && <> {held} held until the device stops reporting {held === 1 ? 'it' : 'them'}.</>}
        </span>
      </p>
      {problems.length > 0 && (
        <section aria-label="Not deleted">
          <h3 className="font-semibold">Not deleted ({problems.length}) · still selected</h3>
          <ul className="mt-1 flex max-h-48 flex-col gap-1 overflow-y-auto">
            {problems.map((r) => (
              <li key={r.id} className="break-words">
                <span className="font-medium">{name(r.id)}</span>{' '}
                <span className="text-fg-2">
                  {REASON[r.status as keyof typeof REASON]}
                  {r.message ? `: ${r.message}` : ''}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {gone.length > 0 && (
        <section aria-label="Not found">
          <h3 className="font-semibold">Not found ({gone.length})</h3>
          <ul className="mt-1 flex max-h-32 flex-col gap-1 overflow-y-auto">
            {gone.map((r) => (
              <li key={r.id} className="break-words">
                <span className="font-medium">{name(r.id)}</span> <span className="text-fg-2">{REASON.notFound}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {deleted.length > 0 && (
        <details>
          <summary className="cursor-pointer">Deleted ({deleted.length})</summary>
          <ul aria-label="Deleted" className="mt-1 flex max-h-48 flex-col gap-1 overflow-y-auto">
            {deleted.map((r) => (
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

interface BulkDeleteDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The alarms to delete, as selected when the dialog opened. */
  alarms: readonly AlarmItem[]
  /** Called with the ids that are gone now (deleted, or found already deleted); the ones that failed are left out, so they stay selected. */
  onDone: (gone: string[]) => void
}

/**
 * Delete the selected alarms (engineers and above). States what is lost and how many alarms are still active, offers the
 * same keep-away choice as DeleteAlarm, and asks for `DELETE` to be typed when more than one alarm is selected (the idiom of
 * "acknowledge all matching"). Then shows progress and the result alarm by alarm; the dialog stays open on the report so
 * that nothing that failed goes unseen.
 */
export function BulkDeleteDialog({ open, onOpenChange, alarms, onDone }: BulkDeleteDialogProps) {
  const del = useBulkDeleteAlarms()
  const [hold, setHold] = useState(true)
  const [typed, setTyped] = useState('')
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null)
  const [snapshot, setSnapshot] = useState<Readonly<Record<string, string>> | null>(null)
  const checkboxId = useId()
  const helperId = useId()
  const inputId = useId()

  const n = alarms.length
  const phrase = 'DELETE'
  const needsPhrase = n > 1
  const { active, text: activeText } = activeBreakdown(alarms)
  const raised = alarms.filter((a) => RAISED_STATES.includes(a.state)).length
  const requests = Math.ceil(n / MAX_BULK_DELETE)
  const result = del.data
  const error = result?.error !== undefined ? (actionError(result.error) ?? 'The request failed.') : undefined
  const ready = n > 0 && (!needsPhrase || typed.trim() === phrase)
  const examples = alarms.slice(0, 5)

  const close = (next: boolean) => {
    if (!next) {
      del.reset()
      setHold(true)
      setTyped('')
      setProgress(null)
      setSnapshot(null)
    }
    onOpenChange(next)
  }

  const run = () => {
    setSnapshot(Object.fromEntries(alarms.map((a) => [a.id, labelOf(a)])))
    const reraise: Reraise | undefined = raised > 0 ? (hold ? 'hold' : 'allow') : undefined
    del.mutate(
      { ids: alarms.map((a) => a.id), reraise, onProgress: (done, total) => { setProgress({ done, total }) } },
      {
        onSuccess: (res) => {
          onDone(res.results.filter((r) => r.status === 'deleted' || r.status === 'notFound').map((r) => r.id))
        },
      },
    )
  }

  return (
    <Modal
      open={open}
      onOpenChange={close}
      busy={del.isPending}
      title={result ? 'Delete result' : `Delete ${plural(n, 'alarm')}?`}
      description={
        result
          ? 'What happened to each alarm. The ones that were not deleted are still selected.'
          : 'This removes the alarms with their history, comments and acknowledgements. It cannot be undone.'
      }
    >
      {result ? (
        <div className="flex flex-col gap-3">
          <DeleteReport results={result.results} labels={snapshot ?? {}} />
          {error !== undefined && (
            <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
              {error} The alarms from the failed request on were not confirmed as deleted: they are still selected. Check the list before you try again.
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
            if (ready && !del.isPending) run()
          }}
        >
          <p>
            <strong className="num">{n}</strong> {n === 1 ? 'alarm' : 'alarms'} will be deleted from the database permanently.
          </p>
          <p>
            {active > 0 ? (
              <>
                Still active: <strong className="num">{active}</strong> ({activeText}).
              </>
            ) : (
              'None of them is still active: all are cleared.'
            )}
          </p>
          <ul aria-label="Alarms to delete" className="list-disc pl-5 text-fg-2">
            {examples.map((a) => (
              <li key={a.id} className="break-words">
                {labelOf(a)}
              </li>
            ))}
            {n > examples.length && <li>and {n - examples.length} more</li>}
          </ul>
          {raised > 0 && (
            <div className="flex items-start gap-2">
              <input
                id={checkboxId}
                type="checkbox"
                checked={hold}
                disabled={del.isPending}
                aria-describedby={helperId}
                onChange={(e) => { setHold(e.target.checked) }}
                className="mt-1 size-4 accent-accent"
              />
              <div>
                <label htmlFor={checkboxId} className="font-medium text-fg">
                  {raised === 1 ? 'Keep it away until the device stops reporting it' : 'Keep them away until the device stops reporting them'}
                </label>
                <p id={helperId} className="text-data text-fg-2">
                  Checked: the device&rsquo;s current condition stays hidden until it ends. Unchecked: if the condition still holds, the alarm comes back
                  at the next poll as a new alarm and notifications fire again. This applies to the {plural(raised, 'alarm')} that {raised === 1 ? 'is' : 'are'}{' '}
                  still raised.
                </p>
              </div>
            </div>
          )}
          {requests > 1 && (
            <p className="text-fg-2">
              More than {MAX_BULK_DELETE} alarms are sent as {requests} requests, one after the other. The report says what each did.
            </p>
          )}
          {needsPhrase && (
            <>
              <label htmlFor={inputId} className="text-fg-2">
                Type <code className="text-fg">{phrase}</code> to confirm
              </label>
              <input
                id={inputId}
                value={typed}
                disabled={del.isPending}
                onChange={(e) => { setTyped(e.target.value) }}
                autoComplete="off"
                spellCheck={false}
                placeholder={phrase}
                className="rounded-chip border border-line bg-canvas px-2 py-1"
              />
            </>
          )}
          {del.isPending && progress && (
            <div role="status" className="flex flex-col gap-1">
              <progress aria-label="Deleting alarms" value={progress.done} max={progress.total} className="w-full" />
              <span>
                Deleting… {progress.done} of {progress.total}
              </span>
            </div>
          )}
          <div className="flex justify-end gap-2">
            <Button onClick={() => { close(false) }} disabled={del.isPending}>
              Cancel
            </Button>
            <Button type="submit" variant="danger" disabled={del.isPending || !ready}>
              {del.isPending ? 'Deleting…' : `Delete ${plural(n, 'alarm')}`}
            </Button>
          </div>
        </form>
      )}
    </Modal>
  )
}
