import * as Dialog from '@radix-ui/react-dialog'
import { X } from 'lucide-react'
import type { ReactNode, SubmitEvent } from 'react'
import { Button } from '@/components/ui/Button'

interface FormDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: ReactNode
  children: ReactNode
  submitLabel: string
  pending?: boolean
  /** Failure of the last submit, shown above the buttons. */
  error?: string | null
  onSubmit: () => void
  /** Wider layout for the rule editor. */
  wide?: boolean
}

/** Modal form: Esc and the Cancel button close it, Enter submits; a write in flight cannot be walked away from. */
export function FormDialog({ open, onOpenChange, title, description, children, submitLabel, pending = false, error, onSubmit, wide }: FormDialogProps) {
  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!pending) onSubmit()
  }
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!pending) onOpenChange(next)
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          onInteractOutside={(event) => {
            event.preventDefault() // a half-filled form is not closed by a stray click
          }}
          className={`fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] ${wide === true ? 'w-[min(48rem,calc(100vw-2rem))]' : 'w-[min(36rem,calc(100vw-2rem))]'} -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]`}
        >
          <header className="flex items-start gap-3 border-b border-line px-4 py-3">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
              {description !== undefined ? (
                <Dialog.Description asChild>
                  <div className="mt-0.5 text-fg-2">{description}</div>
                </Dialog.Description>
              ) : (
                <Dialog.Description className="sr-only">{title}</Dialog.Description>
              )}
            </div>
            <Dialog.Close aria-label="Close" disabled={pending} className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg disabled:opacity-50">
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          <form onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
            <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 py-3">{children}</div>
            {error !== undefined && error !== null && (
              <p role="alert" className="mx-4 mb-2 rounded-chip border border-state-alarm px-2 py-1.5">
                {error}
              </p>
            )}
            <footer className="flex justify-end gap-2 border-t border-line px-4 py-3">
              <Dialog.Close asChild>
                <Button disabled={pending}>Cancel</Button>
              </Dialog.Close>
              <Button type="submit" variant="primary" disabled={pending}>
                {pending ? 'Saving…' : submitLabel}
              </Button>
            </footer>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
