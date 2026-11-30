import * as Dialog from '@radix-ui/react-dialog'
import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'

interface DrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: string
  /** Shown next to the title (a chip, a badge); the dialog's accessible name stays the title. */
  titleExtra?: ReactNode
  children: ReactNode
  footer?: ReactNode
  className?: string
  /**
   * A CSS width such as `54rem`, capped at the viewport. Without it the panel is 32 rem. It is a prop and not a class
   * because `cn` is plain clsx: a width class in `className` would sit beside the default one and the stylesheet order,
   * not the call site, would decide which wins.
   */
  width?: string
  /**
   * Called when the panel has closed and focus is about to move. The dialog has no trigger element, so by default focus is not put
   * back anywhere; a caller that opened it from a button calls `event.preventDefault()` and focuses that button.
   */
  onCloseAutoFocus?: (event: Event) => void
}

/** Right-side panel for incident and alarm detail (§3.6). Esc closes it; focus is trapped and restored. */
export function Drawer({ open, onOpenChange, title, description, titleExtra, children, footer, className, width, onCloseAutoFocus }: DrawerProps) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          className={cn(
            'fixed inset-y-0 right-0 z-50 flex flex-col border-l border-line bg-raised text-fg shadow-raised',
            'data-[state=open]:animate-[slide-in-right_150ms_ease-out]',
            width === undefined && 'w-[min(32rem,100vw)]',
            className,
          )}
          style={width === undefined ? undefined : { width: `min(${width}, 100vw)` }}
          {...(onCloseAutoFocus && { onCloseAutoFocus })}
        >
          <header className="flex items-start gap-3 border-b border-line px-4 py-3">
            <div className="min-w-0 flex-1">
              {titleExtra ? (
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
                  {titleExtra}
                </div>
              ) : (
                <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
              )}
              {description ? (
                <Dialog.Description className="mt-0.5 text-fg-2">{description}</Dialog.Description>
              ) : (
                <Dialog.Description className="sr-only">{title}</Dialog.Description>
              )}
            </div>
            <Dialog.Close
              aria-label="Close"
              className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg"
            >
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">{children}</div>
          {footer && <footer className="flex justify-end gap-2 border-t border-line px-4 py-3">{footer}</footer>}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
