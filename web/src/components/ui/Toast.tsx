import { AlertTriangle, CheckCircle2, X } from 'lucide-react'
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { cn } from '@/lib/cn'

export type ToastTone = 'success' | 'error'

interface ToastItem {
  id: number
  tone: ToastTone
  message: string
}

interface ToastApi {
  /** Short confirmation, announced politely and removed after a few seconds. */
  success: (message: string) => void
  /** Failure that the user must read: announced assertively, stays longer. */
  error: (message: string) => void
}

const ToastContext = createContext<ToastApi | null>(null)

let nextId = 0

const LIFETIME_MS: Record<ToastTone, number> = { success: 6_000, error: 12_000 }

function ToastView({ item, onDismiss }: { item: ToastItem; onDismiss: (id: number) => void }) {
  useEffect(() => {
    const timer = window.setTimeout(() => {
      onDismiss(item.id)
    }, LIFETIME_MS[item.tone])
    return () => {
      window.clearTimeout(timer)
    }
  }, [item.id, item.tone, onDismiss])

  const Icon = item.tone === 'error' ? AlertTriangle : CheckCircle2
  return (
    <div
      role={item.tone === 'error' ? 'alert' : 'status'}
      className={cn(
        'pointer-events-auto flex w-80 max-w-full items-start gap-2 rounded-card border bg-raised p-3 text-fg shadow-raised',
        item.tone === 'error' ? 'border-state-alarm' : 'border-state-ok',
      )}
    >
      <Icon
        className={cn('mt-px size-4 shrink-0', item.tone === 'error' ? 'text-state-alarm' : 'text-state-ok')}
        aria-hidden="true"
      />
      <p className="min-w-0 flex-1 break-words">{item.message}</p>
      <button
        type="button"
        aria-label="Dismiss notification"
        className="rounded-chip p-0.5 text-fg-2 hover:bg-surface hover:text-fg"
        onClick={() => {
          onDismiss(item.id)
        }}
      >
        <X className="size-4" aria-hidden="true" />
      </button>
    </div>
  )
}

/** Toast host. Mounted once in the application shell. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([])

  const dismiss = useCallback((id: number) => {
    setItems((list) => list.filter((t) => t.id !== id))
  }, [])
  const push = useCallback((tone: ToastTone, message: string) => {
    setItems((list) => [...list.slice(-3), { id: ++nextId, tone, message }])
  }, [])

  const api = useMemo<ToastApi>(
    () => ({ success: (m) => { push('success', m) }, error: (m) => { push('error', m) } }),
    [push],
  )

  return (
    <ToastContext value={api}>
      {children}
      <div className="pointer-events-none fixed right-4 bottom-4 z-[60] flex flex-col gap-2">
        {items.map((item) => (
          <ToastView key={item.id} item={item} onDismiss={dismiss} />
        ))}
      </div>
    </ToastContext>
  )
}

export function useToast(): ToastApi {
  const ctx = useContext(ToastContext)
  if (!ctx) throw new Error('useToast must be used inside <ToastProvider>')
  return ctx
}
