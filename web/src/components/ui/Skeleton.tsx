import { cn } from '@/lib/cn'

/** Static placeholder block. No shimmer: motion never loops (§3.4). */
export function Skeleton({ className }: { className?: string }) {
  return <span aria-hidden="true" data-skeleton className={cn('block rounded-chip bg-line', className)} />
}

interface SkeletonRowsProps {
  rows?: number
  /** Row height in px; defaults to the density token. */
  className?: string
  label?: string
}

/** Loading placeholder for lists and tables (first load, §5). */
export function SkeletonRows({ rows = 6, label = 'Loading', className }: SkeletonRowsProps) {
  return (
    <div role="status" aria-busy="true" className={cn('flex flex-col gap-px', className)}>
      <span className="sr-only">{label}…</span>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex items-center gap-3 px-3" style={{ height: 'var(--row-h)' }}>
          <Skeleton className="size-4" />
          <Skeleton className="h-3 w-1/4" />
          <Skeleton className="h-3 flex-1" />
          <Skeleton className="h-3 w-16" />
        </div>
      ))}
    </div>
  )
}
