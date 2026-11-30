import { Check, Trash2, X } from 'lucide-react'
import { Button } from '@/components/ui/Button'

interface SelectionBarProps {
  count: number
  /** "incident" or "alarm", for the labels. */
  what: string
  onAcknowledge: () => void
  /** Offers "Delete" next to Acknowledge; leave it out for roles that may not delete. */
  onDelete?: () => void
  onClear: () => void
}

/**
 * The action bar under a table with a selection: "N selected · Acknowledge · [Delete] · Clear selection". It is a live
 * region, so the count is announced as rows are ticked, and it stays at the bottom of the scrolling page.
 */
export function SelectionBar({ count, what, onAcknowledge, onDelete, onClear }: SelectionBarProps) {
  return (
    <div
      role="region"
      aria-label={`Actions for the selected ${what}s`}
      className="sticky bottom-0 z-10 flex flex-wrap items-center gap-3 rounded-card border border-accent bg-raised px-3 py-2 shadow-raised"
    >
      <span role="status" aria-live="polite" className="font-medium">
        <span className="num">{count}</span> selected
      </span>
      <Button variant="primary" onClick={onAcknowledge}>
        <Check className="size-4" aria-hidden="true" />
        Acknowledge
      </Button>
      {onDelete && (
        <Button
          variant="danger"
          onClick={onDelete}
          disabled={count === 0}
          title={count === 0 ? `Select ${what}s to delete` : undefined}
        >
          <Trash2 className="size-4" aria-hidden="true" />
          Delete
        </Button>
      )}
      <Button variant="ghost" onClick={onClear}>
        <X className="size-4" aria-hidden="true" />
        Clear selection
      </Button>
      <span className="ml-auto hidden text-fg-2 md:inline">Space selects the current row · Shift+click selects a range · Ctrl+A selects all shown</span>
    </div>
  )
}
