import type { ComponentPropsWithRef } from 'react'
import { cn } from '@/lib/cn'

type Variant = 'primary' | 'secondary' | 'danger' | 'ghost'

interface ButtonProps extends ComponentPropsWithRef<'button'> {
  variant?: Variant
}

const VARIANTS: Record<Variant, string> = {
  primary: 'bg-accent text-on-state border-transparent hover:brightness-110',
  secondary: 'bg-surface text-fg border-line hover:bg-raised',
  danger: 'bg-state-alarm text-on-state border-transparent hover:brightness-110',
  ghost: 'bg-transparent text-fg-2 border-transparent hover:bg-surface hover:text-fg',
}

export function Button({ variant = 'secondary', className, type = 'button', ...props }: ButtonProps) {
  return (
    <button
      type={type}
      className={cn(
        'inline-flex items-center justify-center gap-1.5 rounded-chip border px-3 font-medium whitespace-nowrap disabled:opacity-50',
        VARIANTS[variant],
        className,
      )}
      style={{ minHeight: 'calc(var(--row-h) - 4px)' }}
      {...props}
    />
  )
}
