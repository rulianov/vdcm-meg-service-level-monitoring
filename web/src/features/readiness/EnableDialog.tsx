import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, CircleAlert, Loader2, MinusCircle, TriangleAlert, X } from 'lucide-react'
import { useId, useState, type SubmitEvent } from 'react'
import { auditKeys } from '@/api/alarmAudit'
import { ApiError } from '@/api/client'
import {
  ITEM_CHANGE,
  ITEM_LABEL,
  MAX_BULK,
  READINESS_ITEMS,
  enableReadiness,
  enableReadinessMany,
  readinessKeys,
  type BulkResult,
  type ReadinessItem,
  type RunItem,
  type RunResult,
} from '@/api/readiness'
import { useSession } from '@/api/session'
import { thumbKeys } from '@/api/thumbnails'
import { vdcmKeys } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { hasRole } from '@/domain/roles'
import { REFUSAL_TEXT, RUN_STATUS_LABEL } from './labels'

const MIN_REASON = 3
const MAX_REASON = 500

export interface EnableTarget {
  id: string
  name: string
}

interface EnableDialogProps {
  /** The vDCMs to switch settings on for; undefined closes the dialog. One vDCM uses the single route, several the bulk route. */
  targets: EnableTarget[] | undefined
  /** Items ticked when the dialog opens. */
  initialItems: ReadinessItem[]
  onClose: () => void
  /** Called after a real run that was answered (not after a check only): refresh whatever shows the old state. */
  onRan?: () => void
}

/** What the request failed with, in words an operator can act on. Nothing was changed unless a result says so. */
export function enableErrorText(error: unknown): string {
  if (!(error instanceof ApiError)) return 'Could not reach the monitor. Nothing was changed. Check your network connection and try again.'
  const detail = error.message.replace(/[.\s]+$/, '')
  switch (error.status) {
    case 403:
      return 'Your role may not do this: switching alarms on needs an administrator; engineers can switch thumbnails and metrics exposure on.'
    case 404:
      return 'The device no longer exists. Nothing was changed.'
    case 409:
      return `Nothing was changed: ${detail}.`
    case 422:
      return `The request was not accepted: ${detail}.`
    case 502:
    case 504:
      return `Nothing was changed. The monitor could not read the device: ${detail}.`
    default:
      return `Nothing was changed. The monitor could not run the request: ${detail}.`
  }
}

function fieldMessage(error: unknown, field: string): string | undefined {
  if (!(error instanceof ApiError) || error.status !== 422) return undefined
  return error.problem?.errors?.find((e) => e.field === field)?.message
}

/**
 * Confirmation for switching the monitoring settings of one vDCM (or several) on: says exactly which setting on which
 * device changes, asks for a reason that goes to the audit log, can check first (a dry run: the device is read, nothing
 * is written) and shows the result per item (and per vDCM).
 */
export function EnableDialog({ targets, initialItems, onClose, onRan }: EnableDialogProps) {
  const [busy, setBusy] = useState(false)
  return (
    <Dialog.Root
      open={targets !== undefined}
      onOpenChange={(next) => {
        if (!next && !busy) onClose() // a run in flight must not be walked away from
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          onInteractOutside={(event) => {
            event.preventDefault()
          }}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(42rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]"
        >
          {targets !== undefined && (
            <Body targets={targets} initialItems={initialItems} busy={busy} onBusy={setBusy} onClose={onClose} onRan={onRan} />
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

interface BodyProps {
  targets: EnableTarget[]
  initialItems: ReadinessItem[]
  busy: boolean
  onBusy: (busy: boolean) => void
  onClose: () => void
  onRan: (() => void) | undefined
}

type Outcome = { kind: 'single'; result: RunResult } | { kind: 'bulk'; result: BulkResult }

/** Mounted only while the dialog is open, so each opening starts with an empty reason and no result. */
function Body({ targets, initialItems, busy, onBusy, onClose, onRan }: BodyProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const reasonId = useId()
  const isAdmin = hasRole(session.role, 'admin')
  const bulk = targets.length > 1
  const [items, setItems] = useState<ReadinessItem[]>(initialItems.filter((i) => i !== 'alarms' || isAdmin))
  const [reason, setReason] = useState('')
  const [outcome, setOutcome] = useState<Outcome | undefined>(undefined)
  const [error, setError] = useState<unknown>(undefined)
  const [reasonError, setReasonError] = useState<string | undefined>(undefined)

  const only = targets[0]
  const title = bulk ? `Enable monitoring settings on ${String(targets.length)} devices` : `Enable monitoring settings on ${only?.name ?? 'the device'}`
  const tooMany = targets.length > MAX_BULK

  const run = useMutation({
    mutationFn: async (dryRun: boolean): Promise<Outcome> => {
      const body = { items, confirm: !dryRun, reason: reason.trim(), dryRun }
      if (bulk) return { kind: 'bulk', result: await enableReadinessMany(targets.map((t) => t.id), body, session.csrfToken) }
      return { kind: 'single', result: await enableReadiness(only?.id ?? '', body, session.csrfToken) }
    },
    onMutate: () => {
      setError(undefined)
      setReasonError(undefined)
      onBusy(true)
    },
    onSuccess: (result, dryRun) => {
      setOutcome(result)
      if (!dryRun) {
        void queryClient.invalidateQueries({ queryKey: readinessKeys.all })
        void queryClient.invalidateQueries({ queryKey: auditKeys.all })
        void queryClient.invalidateQueries({ queryKey: vdcmKeys.all })
        void queryClient.invalidateQueries({ queryKey: thumbKeys.all })
        onRan?.()
      }
    },
    onError: (e, dryRun) => {
      setReasonError(fieldMessage(e, 'reason'))
      setError(e)
      if (!dryRun && e instanceof ApiError && e.status === 409) void queryClient.invalidateQueries({ queryKey: readinessKeys.all })
    },
    onSettled: () => {
      onBusy(false)
    },
  })

  const reasonOk = reason.trim().length >= MIN_REASON
  const ready = reasonOk && items.length > 0 && !tooMany && !run.isPending
  const finished = outcome !== undefined && !isDry(outcome)

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (ready && !finished) run.mutate(false)
  }

  function toggle(item: ReadinessItem, on: boolean) {
    setItems((prev) => READINESS_ITEMS.filter((i) => (i === item ? on : prev.includes(i))))
  }

  return (
    <>
      <header className="flex items-start gap-3 border-b border-line px-4 py-3">
        <div className="min-w-0 flex-1">
          <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
          <Dialog.Description className="mt-0.5 text-fg-2">
            Writes to {bulk ? 'each device' : 'the device'} with the privileged credential stored on the monitor. Every setting is read first,
            written only if it differs and read back. The run is written to the audit log.
          </Dialog.Description>
        </div>
        <Dialog.Close aria-label="Close" disabled={busy} className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg disabled:opacity-50">
          <X className="size-4" aria-hidden="true" />
        </Dialog.Close>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        <section aria-label="Device" className="mb-3">
          {bulk ? (
            <>
              <p className="font-medium">{targets.length} devices</p>
              <ul className="mt-1 max-h-24 list-disc overflow-y-auto pl-5 text-fg-2">
                {targets.map((t) => (
                  <li key={t.id}>{t.name}</li>
                ))}
              </ul>
            </>
          ) : (
            <p>
              <span className="text-fg-2">Device </span>
              <span className="font-medium">{only?.name}</span>
            </p>
          )}
          {tooMany && (
            <p role="alert" className="mt-2 rounded-chip border border-state-alarm px-2 py-1.5">
              At most {MAX_BULK} devices can be switched in one go. Narrow the list with a filter and try again.
            </p>
          )}
        </section>

        {!finished && (
          <fieldset className="flex flex-col gap-2" disabled={run.isPending}>
            <legend className="mb-1 font-medium">Settings to switch on</legend>
            {READINESS_ITEMS.map((item) => {
              const needsAdmin = item === 'alarms' && !isAdmin
              const id = `${reasonId}-${item}`
              return (
                <div key={item} className="flex items-start gap-2">
                  <input
                    id={id}
                    type="checkbox"
                    className="mt-1 size-4 accent-accent"
                    checked={items.includes(item)}
                    disabled={needsAdmin}
                    aria-describedby={`${id}-d`}
                    onChange={(e) => {
                      toggle(item, e.target.checked)
                    }}
                  />
                  <div className="min-w-0">
                    <label htmlFor={id} className="font-medium">
                      {ITEM_LABEL[item]}
                    </label>
                    <p id={`${id}-d`} className="text-data text-fg-2">
                      {ITEM_CHANGE[item]}
                      {needsAdmin && ' Needs an administrator.'}
                    </p>
                  </div>
                </div>
              )
            })}
          </fieldset>
        )}

        {outcome !== undefined && <OutcomeView outcome={outcome} />}
        {error !== undefined && (
          <p role="alert" className="mt-3 flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
            {enableErrorText(error)}
          </p>
        )}
      </div>

      {finished ? (
        <footer className="flex justify-end gap-2 border-t border-line px-4 py-3">
          <Button variant="primary" onClick={onClose}>
            Done
          </Button>
        </footer>
      ) : (
        <form onSubmit={submit} className="flex flex-col gap-3 border-t border-line px-4 py-3">
          <div className="flex flex-col gap-1">
            <label htmlFor={reasonId} className="font-medium after:ml-0.5 after:text-state-alarm after:content-['*']">
              Reason
            </label>
            <textarea
              id={reasonId}
              value={reason}
              onChange={(e) => {
                setReason(e.target.value)
                setReasonError(undefined)
              }}
              maxLength={MAX_REASON}
              rows={2}
              required
              aria-required="true"
              aria-invalid={reasonError !== undefined}
              aria-describedby={`${reasonId}-hint`}
              disabled={run.isPending}
              className="w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg placeholder:text-fg-muted aria-[invalid=true]:border-state-alarm disabled:opacity-60"
              placeholder="Why are these settings being switched on?"
            />
            <p id={`${reasonId}-hint`} className="text-data text-fg-2">
              At least {MIN_REASON} characters. Written to the audit log with your name.
            </p>
            {reasonError !== undefined && <p className="text-data text-state-alarm">{reasonError}</p>}
          </div>
          <div className="flex flex-wrap justify-end gap-2">
            <Dialog.Close asChild>
              <Button disabled={run.isPending}>Cancel</Button>
            </Dialog.Close>
            <Button
              disabled={!ready}
              onClick={() => {
                run.mutate(true)
              }}
            >
              Check only
            </Button>
            <Button type="submit" variant="danger" disabled={!ready}>
              {run.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
              {run.isPending ? 'Working…' : 'Enable now'}
            </Button>
          </div>
        </form>
      )}
    </>
  )
}

function isDry(o: Outcome): boolean {
  return o.result.dryRun
}

const STATUS_ICON = {
  done: { Icon: CheckCircle2, tone: 'text-state-ok' },
  unchanged: { Icon: MinusCircle, tone: 'text-fg-2' },
  planned: { Icon: CircleAlert, tone: 'text-accent' },
  unverified: { Icon: TriangleAlert, tone: 'text-state-warning' },
  failed: { Icon: TriangleAlert, tone: 'text-state-alarm' },
  refused: { Icon: TriangleAlert, tone: 'text-state-alarm' },
} as const

function StatusLine({ status, children }: { status: keyof typeof STATUS_ICON; children: React.ReactNode }) {
  const { Icon, tone } = STATUS_ICON[status]
  return (
    <p className="flex items-start gap-2 font-medium">
      <Icon className={`mt-0.5 size-4 shrink-0 ${tone}`} aria-hidden="true" />
      <span>
        {RUN_STATUS_LABEL[status]}
        {children !== undefined && children !== null && <span className="font-normal text-fg-2"> · {children}</span>}
      </span>
    </p>
  )
}

function ItemView({ item }: { item: RunItem }) {
  return (
    <li className="flex flex-col gap-0.5 rounded-chip border border-line bg-surface px-3 py-2">
      <p className="font-semibold">{item.label}</p>
      <StatusLine status={item.status}>{undefined}</StatusLine>
      <p>{item.message}</p>
      {item.before !== undefined && item.before !== '' && (
        <p className="text-data text-fg-2">
          Before: <span className="num">{item.before}</span>
          {item.after !== undefined && item.after !== '' && (
            <>
              {' '}
              · After: <span className="num">{item.after}</span>
            </>
          )}
        </p>
      )}
      {item.changes !== undefined && item.changes.length > 0 && (
        <details className="mt-1">
          <summary className="cursor-pointer text-fg-2">{item.changes.length} alarm settings</summary>
          <ul className="mt-1 flex flex-col gap-0.5 text-data">
            {item.changes.map((c) => (
              <li key={`${c.scope}/${c.name}`} className="num">
                {c.name} <span className="text-fg-2">({c.scope})</span>: {c.before} → {c.after}
                {c.error !== undefined && c.error !== '' && <span className="text-state-alarm"> · {c.error}</span>}
              </li>
            ))}
          </ul>
        </details>
      )}
    </li>
  )
}

function RunView({ result }: { result: RunResult }) {
  if (result.refused !== undefined) {
    return (
      <div className="flex flex-col gap-0.5">
        <StatusLine status="refused">{REFUSAL_TEXT[result.refused.code] ?? result.refused.message}</StatusLine>
        <p className="text-fg-2">{result.refused.message}</p>
      </div>
    )
  }
  return (
    <ul className="flex flex-col gap-2">
      {result.items.map((i) => (
        <ItemView key={i.item} item={i} />
      ))}
    </ul>
  )
}

/** The result of a check or a run: the status of each item in words and icon, the monitor's message, before and after. */
function OutcomeView({ outcome }: { outcome: Outcome }) {
  const dry = outcome.result.dryRun
  return (
    <section aria-label="Result" className="mt-3 flex flex-col gap-2">
      <p role="status" className="font-semibold">
        {dry ? 'Check only: nothing was written to the device' : outcome.kind === 'bulk' ? bulkTitle(outcome.result) : singleTitle(outcome.result)}
      </p>
      {outcome.kind === 'single' ? (
        <RunView result={outcome.result} />
      ) : (
        <ul className="flex flex-col gap-2">
          {outcome.result.results.map((r) => (
            <li key={r.vdcm.id} className="flex flex-col gap-1 rounded-card border border-line px-3 py-2">
              <p className="font-semibold">{r.vdcm.name === '' ? r.vdcm.id : r.vdcm.name}</p>
              <RunView result={r} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

function singleTitle(r: RunResult): string {
  switch (r.status) {
    case 'done':
      return 'Done'
    case 'unchanged':
      return 'Nothing to change'
    case 'unverified':
      return 'Written, but not confirmed'
    case 'refused':
      return 'Nothing was changed'
    default:
      return 'Finished with a problem'
  }
}

function bulkTitle(r: BulkResult): string {
  const t = r.totals
  const parts = [`${String(t.done)} switched on`, `${String(t.unchanged)} already on`]
  if (t.failed > 0) parts.push(`${String(t.failed)} failed`)
  if (t.unverified > 0) parts.push(`${String(t.unverified)} not confirmed`)
  if (t.refused > 0) parts.push(`${String(t.refused)} not attempted`)
  return `${String(t.vdcms)} devices: ${parts.join(', ')}`
}
