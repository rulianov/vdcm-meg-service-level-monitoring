import { AlertTriangle, CheckCircle2, Inbox } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'

type Tone = 'neutral' | 'ok' | 'error'

interface EmptyStateProps {
  title: string
  description?: ReactNode
  /** neutral: nothing here yet. ok: good news (e.g. all services OK). error: something failed. */
  tone?: Tone
  /** Optional action, e.g. a retry button. */
  action?: ReactNode
  className?: string
}

const TONE_ICON = {
  neutral: { Icon: Inbox, className: 'text-fg-2', name: 'inbox' },
  ok: { Icon: CheckCircle2, className: 'text-state-ok', name: 'circle-check' },
  error: { Icon: AlertTriangle, className: 'text-state-alarm', name: 'triangle-alert' },
} as const

/** Empty, success or error placeholder: always icon + title + text (§5). */
export function EmptyState({ title, description, tone = 'neutral', action, className }: EmptyStateProps) {
  const { Icon, className: iconClass, name } = TONE_ICON[tone]
  return (
    <div
      role={tone === 'error' ? 'alert' : 'status'}
      data-tone={tone}
      className={cn('flex flex-col items-center justify-center gap-2 px-6 py-12 text-center', className)}
    >
      <Icon className={cn('size-10', iconClass)} aria-hidden="true" data-icon={name} strokeWidth={1.5} />
      <h2 className="text-title font-semibold text-fg">{title}</h2>
      {description && <p className="max-w-prose text-fg-2">{description}</p>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  )
}
