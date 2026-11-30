import * as AlertDialog from '@radix-ui/react-alert-dialog'
import { useId, useState, type ReactNode } from 'react'
import { ApiError } from '@/api/client'
import { Button } from '@/components/ui/Button'

export interface ActionChoice {
  muteAlarms: boolean
  /** ISO time of a scheduled start; undefined: now. */
  startAt?: string
}

interface ActionDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description: ReactNode
  confirmLabel: string
  cancelLabel?: string
  destructive?: boolean
  /** A word the user must type before the confirm button works (bulk, on-air impact). */
  typeToConfirm?: string | undefined
  /** Offers "mute the alarms of these devices while it runs" and a scheduled start. */
  withSchedule?: boolean
  onConfirm: (choice: ActionChoice) => Promise<void>
}

function message(e: unknown): string {
  if (e instanceof ApiError) return e.problem?.errors?.[0]?.message ?? e.message
  return 'Could not reach the monitor.'
}

/**
 * Confirmation of an upgrade action. States exactly what happens; Cancel has the initial focus; the error of a refused
 * request is shown in the dialog, which stays open.
 */
export function ActionDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  cancelLabel = 'Back',
  destructive = false,
  typeToConfirm,
  withSchedule = false,
  onConfirm,
}: ActionDialogProps) {
  const ids = useId()
  const [typed, setTyped] = useState('')
  const [mute, setMute] = useState(true)
  const [later, setLater] = useState(false)
  const [at, setAt] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | undefined>(undefined)

  const typedOK = typeToConfirm === undefined || typed.trim().toUpperCase() === typeToConfirm
  const atOK = !later || (at !== '' && !Number.isNaN(new Date(at).getTime()))

  function close(o: boolean) {
    if (!o) {
      setTyped('')
      setError(undefined)
      setLater(false)
      setAt('')
    }
    onOpenChange(o)
  }

  async function confirm() {
    setPending(true)
    setError(undefined)
    try {
      await onConfirm({
        muteAlarms: withSchedule && mute,
        ...(later && { startAt: new Date(at).toISOString() }),
      })
      close(false)
    } catch (e) {
      setError(message(e))
    } finally {
      setPending(false)
    }
  }

  return (
    <AlertDialog.Root open={open} onOpenChange={close}>
      <AlertDialog.Portal>
        <AlertDialog.Overlay className="fixed inset-0 z-40 bg-scrim" />
        <AlertDialog.Content className="fixed top-1/2 left-1/2 z-50 max-h-[calc(100vh-2rem)] w-[min(32rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 overflow-auto rounded-card border border-line bg-raised p-4 text-fg shadow-raised">
          <AlertDialog.Title className="text-title font-semibold">{title}</AlertDialog.Title>
          <AlertDialog.Description asChild>
            <div className="mt-2 text-fg-2">{description}</div>
          </AlertDialog.Description>
          {withSchedule && (
            <div className="mt-3 flex flex-col gap-2">
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  checked={mute}
                  onChange={(e) => {
                    setMute(e.target.checked)
                  }}
                  className="mt-1"
                />
                <span>Mute the alarms of these devices while the job runs (a maintenance window, ended with the job)</span>
              </label>
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  checked={later}
                  onChange={(e) => {
                    setLater(e.target.checked)
                  }}
                  className="mt-1"
                />
                <span>Start later, at a set time (for a maintenance window)</span>
              </label>
              {later && (
                <label className="flex flex-col gap-1 pl-6">
                  <span className="text-data text-fg-2">Start at (your local time)</span>
                  <input
                    type="datetime-local"
                    value={at}
                    onChange={(e) => {
                      setAt(e.target.value)
                    }}
                    className="w-fit rounded-chip border border-line bg-surface px-2 py-1"
                  />
                </label>
              )}
            </div>
          )}
          {typeToConfirm !== undefined && (
            <label className="mt-3 flex flex-col gap-1" htmlFor={`${ids}-typed`}>
              <span>
                Type <strong className="font-mono">{typeToConfirm}</strong> to confirm
              </span>
              <input
                id={`${ids}-typed`}
                value={typed}
                autoComplete="off"
                onChange={(e) => {
                  setTyped(e.target.value)
                }}
                className="rounded-chip border border-line bg-surface px-2 py-1"
              />
            </label>
          )}
          {error !== undefined && (
            <p role="alert" className="mt-3 rounded-chip border border-state-alarm px-2 py-1.5">
              {error}
            </p>
          )}
          <div className="mt-4 flex justify-end gap-2">
            <AlertDialog.Cancel asChild>
              <Button disabled={pending}>{cancelLabel}</Button>
            </AlertDialog.Cancel>
            <Button
              variant={destructive ? 'danger' : 'primary'}
              disabled={pending || !typedOK || !atOK}
              onClick={() => {
                void confirm()
              }}
            >
              {pending ? 'Working…' : confirmLabel}
            </Button>
          </div>
        </AlertDialog.Content>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
