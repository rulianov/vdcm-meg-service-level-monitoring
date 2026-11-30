import { Radio, Snowflake } from 'lucide-react'
import { cn } from '@/lib/cn'
import type { PageRange } from './usePageRange'

interface PageRangeLineProps {
  range: PageRange
  className?: string
}

/** The line under a page title that says which time window the page shows, in words and zone. */
export function PageRangeLine({ range, className }: PageRangeLineProps) {
  const Icon = range.source === 'window' ? (range.live ? Radio : Snowflake) : null
  return (
    <p data-testid="page-range" className={cn('flex items-start gap-1.5 text-data text-fg-2', className)}>
      {Icon && <Icon className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />}
      <span>{range.text}</span>
    </p>
  )
}
