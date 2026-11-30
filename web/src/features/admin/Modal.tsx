import * as Dialog from '@radix-ui/react-dialog'
import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'

interface ModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description: ReactNode
  /** While a write is in flight the dialog cannot be dismissed. */
  busy?: boolean
  /** `wide` for dialogs with a table. */
  size?: 'default' | 'wide'
  children: ReactNode
}

/** Centered dialog for the Admin forms: Esc and the close button dismiss it, focus is trapped and restored. */
export function Modal({ open, onOpenChange, title, description, busy = false, size = 'default', children }: ModalProps) {
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!busy) onOpenChange(next)
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          onInteractOutside={(event) => {
            event.preventDefault() // a half-typed form must not vanish on a stray click
          }}
          className={cn(
            'fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]',
            size === 'wide' ? 'w-[min(60rem,calc(100vw-2rem))]' : 'w-[min(30rem,calc(100vw-2rem))]',
          )}
        >
          <header className="flex items-start gap-3 border-b border-line px-4 py-3">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
              <Dialog.Description asChild>
                <div className="mt-0.5 text-fg-2">{description}</div>
              </Dialog.Description>
            </div>
            <Dialog.Close
              aria-label="Close"
              disabled={busy}
              className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg disabled:opacity-50"
            >
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">{children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
