import * as Dialog from '@radix-ui/react-dialog'
import { useMutation } from '@tanstack/react-query'
import { CheckCircle2, Loader2, TriangleAlert, X } from 'lucide-react'
import { useEffect, useRef, useState, type SubmitEvent } from 'react'
import { remediate, type ItemRef, type Outcome, type RemediateRequest, type RemediateResponse } from '@/api/alarmAudit'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { TextField } from '@/features/vdcms/fields'
import { ChangeSettings, FindingStatusChip, auditErrorText, changedKeys, fieldError, scopeLabel } from './parts'

interface RemediationDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  vdcmId: string
  profileId: string | undefined
  /** The rows chosen in the table; absent or empty means every fixable row. */
  items: ItemRef[] | undefined
  /** Called with the response of a successful apply (200, or 207 with failed changes), whose `audit` is the re-read result. */
  onApplied: (response: RemediateResponse) => void
}

/**
 * Fix drift (admin only; UI_DESIGN §4.9). Opening it makes a dry run (`POST .../remediate` with `{}`) and shows
 * the exact changes; applying needs the vDCM's name typed exactly, as the server asks (`confirmWith`).
 */
export function RemediationDialog({ open, onOpenChange, vdcmId, profileId, items, onApplied }: RemediationDialogProps) {
  const [applying, setApplying] = useState(false)
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!applying) onOpenChange(next) // a write in flight must not be walked away from
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          onInteractOutside={(event) => {
            event.preventDefault()
          }}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(44rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]"
        >
          <header className="flex items-start gap-3 border-b border-line px-4 py-3">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="text-title font-semibold">Fix drift</Dialog.Title>
              <Dialog.Description className="mt-0.5 text-fg-2">
                Switches alarms on with the privileged credential stored on the monitor. Every change is written to the audit log.
              </Dialog.Description>
            </div>
            <Dialog.Close
              aria-label="Close"
              disabled={applying}
              className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg disabled:opacity-50"
            >
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          {open && (
            <Panel
              vdcmId={vdcmId}
              profileId={profileId}
              items={items}
              onApplied={onApplied}
              onApplyingChange={setApplying}
              onClose={() => {
                onOpenChange(false)
              }}
            />
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

interface PanelProps {
  vdcmId: string
  profileId: string | undefined
  items: ItemRef[] | undefined
  onApplied: (response: RemediateResponse) => void
  onApplyingChange: (applying: boolean) => void
  onClose: () => void
}

/** Mounted only while the dialog is open, so every opening starts with a fresh dry run and an empty confirmation. */
function Panel({ vdcmId, profileId, items, onApplied, onApplyingChange, onClose }: PanelProps) {
  const session = useSession()
  const rootRef = useRef<HTMLDivElement>(null)
  const [confirm, setConfirm] = useState('')
  const [confirmError, setConfirmError] = useState<string | undefined>(undefined)
  const [applyError, setApplyError] = useState<string | null>(null)

  const scope = (): Pick<RemediateRequest, 'profileId' | 'items'> => ({
    ...(profileId !== undefined && profileId !== '' && { profileId }),
    ...(items !== undefined && items.length > 0 && { items }),
  })

  const preview = useMutation({
    mutationFn: () => remediate(vdcmId, scope(), session.csrfToken),
  })
  const apply = useMutation({
    mutationFn: (typed: string) => remediate(vdcmId, { ...scope(), apply: true, confirm: typed }, session.csrfToken),
    onMutate: () => {
      setApplyError(null)
      setConfirmError(undefined)
      onApplyingChange(true)
    },
    onSuccess: (response) => {
      onApplied(response)
    },
    onError: (error) => {
      const wrongName = fieldError(error, 'confirm')
      if (wrongName !== undefined) setConfirmError(wrongName)
      else setApplyError(auditErrorText(error, 'apply'))
    },
    onSettled: () => {
      onApplyingChange(false)
    },
  })

  const start = preview.mutate
  useEffect(() => {
    start()
  }, [start])

  const plan = preview.data
  const ready = plan !== undefined && apply.data?.outcome === undefined
  useEffect(() => {
    if (ready) rootRef.current?.querySelector<HTMLInputElement>('input[type="text"]')?.focus()
  }, [ready])

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (plan && confirm === plan.confirmWith && plan.canApply && plan.changes.length > 0 && !apply.isPending) {
      apply.mutate(confirm)
    }
  }

  const outcome = apply.data?.outcome

  return (
    <div ref={rootRef} className="flex min-h-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        {outcome !== undefined ? (
          <OutcomeView outcome={outcome} />
        ) : preview.isError ? (
          <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
            {auditErrorText(preview.error, 'preview')}
          </p>
        ) : plan === undefined ? (
          <p role="status" className="inline-flex items-center gap-2">
            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
            Reading the device to work out the changes…
          </p>
        ) : (
          <PlanView plan={plan} />
        )}
        {applyError !== null && (
          <p role="alert" className="mt-3 flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
            {applyError}
          </p>
        )}
      </div>

      {outcome !== undefined ? (
        <footer className="flex justify-end gap-2 border-t border-line px-4 py-3">
          <Button variant="primary" onClick={onClose}>
            Done
          </Button>
        </footer>
      ) : (
        <form onSubmit={submit} className="flex flex-col gap-3 border-t border-line px-4 py-3">
          {plan?.canApply === true && plan.changes.length > 0 && (
            <TextField
              label="Type the name of the device to confirm"
              value={confirm}
              onChange={(value) => {
                setConfirm(value)
                setConfirmError(undefined)
              }}
              mono
              required
              disabled={apply.isPending}
              hint={
                <>
                  Type <span className="num font-semibold text-fg">{plan.confirmWith}</span> exactly.
                </>
              }
              error={confirmError}
            />
          )}
          <div className="flex justify-end gap-2">
            <Dialog.Close asChild>
              <Button disabled={apply.isPending}>Cancel</Button>
            </Dialog.Close>
            {preview.isError && (
              <Button
                onClick={() => {
                  start()
                }}
              >
                Try again
              </Button>
            )}
            <Button
              type="submit"
              variant="danger"
              disabled={
                plan === undefined || !plan.canApply || plan.changes.length === 0 || confirm !== plan.confirmWith || apply.isPending
              }
            >
              {apply.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
              {apply.isPending ? 'Applying…' : `Apply ${plan?.changes.length ?? 0} ${plan?.changes.length === 1 ? 'change' : 'changes'}`}
            </Button>
          </div>
        </form>
      )}
    </div>
  )
}

const th = 'section-label px-2 py-1 font-medium'
const td = 'px-2 py-1 align-top'

function PlanView({ plan }: { plan: RemediateResponse }) {
  return (
    <div className="flex flex-col gap-4">
      {!plan.canApply && (
        <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
          <span>
            <span className="font-semibold">Cannot be applied.</span> {plan.reason ?? 'The monitor cannot write to this device.'}
          </span>
        </p>
      )}

      <section aria-labelledby="fix-changes" className="flex flex-col gap-2">
        <h3 id="fix-changes" className="font-semibold">
          Changes ({plan.changes.length})
        </h3>
        {plan.changes.length === 0 ? (
          <p role="status" className="text-fg-2">
            There is nothing the monitor can change right now.
          </p>
        ) : (
          <div className="overflow-auto rounded-card border border-line bg-surface">
            <table className="w-full border-collapse text-left">
              <caption className="sr-only">Changes that will be written to the device</caption>
              <thead>
                <tr className="border-b border-line">
                  <th scope="col" className={th}>Alarm</th>
                  <th scope="col" className={th}>Before</th>
                  <th scope="col" className={th}>After</th>
                </tr>
              </thead>
              <tbody>
                {plan.changes.map((c) => (
                  <tr key={`${c.scope}:${c.alarmId}`} className="border-b border-line last:border-b-0">
                    <td className={td}>
                      <span className="font-medium">{c.name}</span> <span className="text-fg-2">{scopeLabel(c.scope)}</span>
                    </td>
                    <td className={td}>
                      <ChangeSettings setting={c.before} keys={changedKeys(c.after)} />
                    </td>
                    <td className={td}>
                      <ChangeSettings setting={c.after} keys={changedKeys(c.after)} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {plan.skipped.length > 0 && (
        <section aria-labelledby="fix-skipped" className="flex flex-col gap-2">
          <h3 id="fix-skipped" className="font-semibold">
            Not changed ({plan.skipped.length})
          </h3>
          <ul className="flex flex-col gap-1">
            {plan.skipped.map((s) => (
              <li key={`${s.scope}:${s.alarmId}`} className="flex flex-wrap items-baseline gap-x-2">
                <span className="font-medium">{s.name}</span>
                <FindingStatusChip status={s.status} />
                <span className="text-fg-2">{s.reason}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

function OutcomeView({ outcome }: { outcome: Outcome }) {
  const partial = outcome.failed.length > 0
  const total = outcome.applied.length + outcome.failed.length
  return (
    <div className="flex flex-col gap-4">
      <p role="status" className="flex items-center gap-2 font-semibold">
        {partial ? (
          <TriangleAlert className="size-4 text-state-warning" aria-hidden="true" />
        ) : (
          <CheckCircle2 className="size-4 text-state-ok" aria-hidden="true" />
        )}
        {partial
          ? `Partly applied: ${outcome.applied.length} of ${total} changes were written.`
          : `Applied: ${outcome.applied.length} of ${total} changes were written.`}
      </p>
      {outcome.applied.length > 0 && (
        <section aria-labelledby="fix-applied" className="flex flex-col gap-2">
          <h3 id="fix-applied" className="font-semibold">
            Written ({outcome.applied.length})
          </h3>
          <ul className="flex flex-col gap-1">
            {outcome.applied.map((a) => (
              <li key={`${a.scope}:${a.alarmId}`} className="flex flex-wrap items-baseline gap-x-2">
                <span className="font-medium">{a.name}</span>
                <span className="text-fg-2">{scopeLabel(a.scope)}</span>
                <span>
                  <ChangeSettings setting={a.actual} keys={changedKeys(a.after)} />
                </span>
                {a.verified ? (
                  <span className="inline-flex items-center gap-1">
                    <CheckCircle2 className="size-3.5 text-state-ok" aria-hidden="true" />
                    Verified by reading it back
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1">
                    <TriangleAlert className="size-3.5 text-state-warning" aria-hidden="true" />
                    Not verified
                  </span>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      {partial && (
        <section aria-labelledby="fix-failed" className="flex flex-col gap-2">
          <h3 id="fix-failed" className="font-semibold">
            Failed ({outcome.failed.length})
          </h3>
          <ul className="flex flex-col gap-1">
            {outcome.failed.map((f) => (
              <li key={`${f.scope}:${f.alarmId}`} className="flex flex-wrap items-baseline gap-x-2">
                <TriangleAlert className="size-3.5 self-center text-state-alarm" aria-hidden="true" />
                <span className="font-medium">{f.name}</span>
                <span className="text-fg-2">{scopeLabel(f.scope)}</span>
                <span>{f.error}</span>
                {f.actual !== undefined && (
                  <span className="text-fg-2">
                    On the device now: <ChangeSettings setting={f.actual} keys={changedKeys(f.after)} />
                  </span>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      {outcome.skipped.length > 0 && (
        <section aria-labelledby="fix-outcome-skipped" className="flex flex-col gap-2">
          <h3 id="fix-outcome-skipped" className="font-semibold">
            Skipped ({outcome.skipped.length})
          </h3>
          <ul className="flex flex-col gap-1">
            {outcome.skipped.map((s) => (
              <li key={`${s.scope}:${s.alarmId}`}>
                <span className="font-medium">{s.name}</span> <span className="text-fg-2">{s.reason}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      <p className="text-fg-2">The audit on the page has been refreshed from a new read of the device.</p>
    </div>
  )
}
