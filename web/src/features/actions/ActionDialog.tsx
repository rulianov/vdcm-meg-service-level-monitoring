import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, Loader2, TriangleAlert, X } from 'lucide-react'
import { useState, type SubmitEvent } from 'react'
import {
  actionKeys,
  runServiceAction,
  type ActionLeg,
  type ActionOutcome,
  type ActionState,
  type RedundancyAction,
} from '@/api/actions'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { legState } from './switchModel'
import { noteSwitch, refreshSwitch } from './switchSync'

export const LEVEL_LABEL: Record<string, string> = {
  input: 'Input (TS backup)',
  output: 'Output service',
  processing: 'Processing service',
  device: 'Device pair',
}

function legText(leg: ActionLeg | undefined): string {
  if (!leg || leg.label === '') return 'not known'
  return `${leg.role} · ${leg.label}`
}

/** What the request failed with, in words an operator can act on. Nothing was switched unless the outcome says so. */
export function actionErrorText(error: unknown): string {
  if (!(error instanceof ApiError)) {
    return 'The monitor did not answer. The switch may or may not have happened: check the state in a minute before trying again.'
  }
  const detail = error.message.replace(/[.\s]+$/, '')
  switch (error.status) {
    case 404:
      return `This action is no longer offered for the service: ${detail}. The list has been refreshed.`
    case 409:
      return `Nothing was switched: ${detail}.`
    case 422:
      return `The request was not accepted: ${detail}.`
    case 403:
      return 'Your role may not run redundancy actions. Engineers and admins can.'
    default:
      return `Nothing was switched. The monitor could not run the action: ${detail}.`
  }
}

interface ActionDialogProps {
  /** The service the action runs on (the member that owns it, on a merged service). */
  serviceId: string
  /** The service the page asks for, when it is not the one the action runs on: its lists are read again too. */
  pageServiceId?: string
  /** The action being confirmed; undefined closes the dialog. */
  action: RedundancyAction | undefined
  onClose: () => void
}

/**
 * Confirmation for a redundancy action (UI_DESIGN §3.6), the fallback of the switch on the path diagram: says exactly
 * what changes on which device and what is active now, can check first (a dry run: the device is read, nothing is
 * sent) and shows the result: done, failed or unverified. It asks for no reason; the audit log records who, what,
 * when and that it came from the panel.
 */
export function ActionDialog({ serviceId, pageServiceId, action, onClose }: ActionDialogProps) {
  const [busy, setBusy] = useState(false)
  return (
    <Dialog.Root
      open={action !== undefined}
      onOpenChange={(next) => {
        if (!next && !busy) onClose() // a switch in flight must not be walked away from
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          onInteractOutside={(event) => {
            event.preventDefault()
          }}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(40rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]"
        >
          {action !== undefined && <Body serviceId={serviceId} {...(pageServiceId !== undefined && { pageServiceId })} action={action} busy={busy} onBusy={setBusy} onClose={onClose} />}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

interface BodyProps {
  serviceId: string
  pageServiceId?: string
  action: RedundancyAction
  busy: boolean
  onBusy: (busy: boolean) => void
  onClose: () => void
}

/** Mounted only while the dialog is open, so each opening starts with no result. */
function Body({ serviceId, pageServiceId, action, busy, onBusy, onClose }: BodyProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const [outcome, setOutcome] = useState<ActionOutcome | undefined>(undefined)
  const [error, setError] = useState<unknown>(undefined)

  const run = useMutation({
    mutationFn: (dryRun: boolean) =>
      runServiceAction(serviceId, action.id, { confirm: !dryRun, dryRun, via: 'panel' }, session.csrfToken),
    onMutate: () => {
      setError(undefined)
      onBusy(true)
    },
    onSuccess: (result) => {
      setOutcome(result)
      if (!result.dryRun) {
        // The lists of the service the action ran on and of the page's own are read again, with a back-off, until the path and the list agree.
        if (result.status !== 'failed') noteSwitch([serviceId, pageServiceId], action)
        refreshSwitch(queryClient, [serviceId, pageServiceId])
      }
    },
    onError: (e) => {
      setError(e)
      if (e instanceof ApiError && (e.status === 404 || e.status === 409)) {
        void queryClient.invalidateQueries({ queryKey: actionKeys.list(serviceId) })
      }
    },
    onSettled: () => {
      onBusy(false)
    },
  })

  const finished = outcome !== undefined && !outcome.dryRun

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!run.isPending && !finished) run.mutate(false)
  }

  return (
    <>
      <header className="flex items-start gap-3 border-b border-line px-4 py-3">
        <div className="min-w-0 flex-1">
          <Dialog.Title className="text-title font-semibold">{action.title}</Dialog.Title>
          <Dialog.Description className="mt-0.5 text-fg-2">
            Switches the redundancy on the device with the privileged credential stored on the monitor. The switch is written to the audit log.
          </Dialog.Description>
        </div>
        <Dialog.Close aria-label="Close" disabled={busy} className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg disabled:opacity-50">
          <X className="size-4" aria-hidden="true" />
        </Dialog.Close>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
          <dt className="text-fg-2">Device</dt>
          <dd>
            <span className="font-medium">{action.vdcmName}</span>{' '}
            <span className="text-fg-2">
              ({legState(action)})
            </span>
          </dd>
          <dt className="text-fg-2">Switch</dt>
          <dd>
            <span className="num">{action.entity.label}</span> <span className="text-fg-2">({LEVEL_LABEL[action.level] ?? action.level})</span>
          </dd>
          <dt className="text-fg-2">Active now</dt>
          <dd className="num">{legText(action.from)}</dd>
          <dt className="text-fg-2">Active after</dt>
          <dd className="num font-semibold">{legText(action.to)}</dd>
        </dl>
        <p className="mt-2 text-fg-2">{action.description}</p>
        <p className="mt-2 text-fg-2">
          The state shown is from the last inventory of the device. The device is read again before anything is sent, and nothing is sent if
          it already shows the target as active. Alarms raised by the switch itself are expected.
        </p>
        {action.warnings !== undefined && action.warnings.length > 0 && (
          <ul className="mt-2 flex flex-col gap-1">
            {action.warnings.map((w) => (
              <li key={w} className="flex items-start gap-2 rounded-chip border border-state-warning px-2 py-1.5">
                <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
                {w}
              </li>
            ))}
          </ul>
        )}

        {outcome !== undefined && <OutcomeView outcome={outcome} />}
        {error !== undefined && (
          <p role="alert" className="mt-3 flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
            {actionErrorText(error)}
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
          <div className="flex flex-wrap justify-end gap-2">
            <Dialog.Close asChild>
              <Button disabled={run.isPending}>Cancel</Button>
            </Dialog.Close>
            <Button
              disabled={run.isPending}
              onClick={() => {
                run.mutate(true)
              }}
            >
              Check only
            </Button>
            <Button type="submit" variant="danger" disabled={run.isPending}>
              {run.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
              {run.isPending ? 'Switching…' : 'Switch now'}
            </Button>
          </div>
        </form>
      )}
    </>
  )
}

function StateLine({ label, state }: { label: string; state: ActionState | undefined }) {
  return (
    <>
      <dt className="text-fg-2">{label}</dt>
      <dd className="num">{state === undefined ? 'not read' : legText(state.active)}</dd>
    </>
  )
}

const STATUS_COPY = {
  done: { title: 'Done', Icon: CheckCircle2, tone: 'text-state-ok' },
  unverified: { title: 'Unverified', Icon: TriangleAlert, tone: 'text-state-warning' },
  failed: { title: 'Failed', Icon: TriangleAlert, tone: 'text-state-alarm' },
} as const

/** The result of a check or a switch: the status in words and icon, the device's own message, before and after. */
function OutcomeView({ outcome }: { outcome: ActionOutcome }) {
  const copy = STATUS_COPY[outcome.status]
  const title = outcome.dryRun ? 'Check only: nothing was sent' : copy.title
  return (
    <section aria-label="Result" className="mt-3 flex flex-col gap-2 rounded-card border border-line bg-surface px-3 py-2">
      <p role="status" className="flex items-start gap-2 font-semibold">
        <copy.Icon className={`mt-0.5 size-4 shrink-0 ${copy.tone}`} aria-hidden="true" />
        <span>{title}</span>
      </p>
      <p>{outcome.message}</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5">
        <StateLine label="Before" state={outcome.before} />
        <StateLine label="After" state={outcome.after} />
      </dl>
      {outcome.warnings !== undefined && outcome.warnings.length > 0 && (
        <ul className="list-disc pl-5 text-fg-2">
          {outcome.warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}
      {outcome.payload !== undefined && outcome.payload !== '' && (
        <details>
          <summary className="cursor-pointer text-fg-2">{outcome.dryRun ? 'Request that would be sent' : 'Request that was sent'}</summary>
          <pre className="num mt-1 overflow-x-auto rounded-chip border border-line bg-canvas p-2 text-data whitespace-pre-wrap">{outcome.payload}</pre>
        </details>
      )}
    </section>
  )
}
