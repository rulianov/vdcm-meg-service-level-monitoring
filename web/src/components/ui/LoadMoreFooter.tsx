import { Loader2 } from 'lucide-react'
import { useState } from 'react'
import { formatCount } from '@/lib/format'
import { Button } from './Button'

interface LoadMoreFooterProps {
  /** What the rows are, plural: "alarms". */
  noun: string
  shown: number
  total: number | undefined
  hasMore: boolean
  /** The next page is being fetched. */
  loading: boolean
  /** The fetch of the next page failed. */
  failed?: boolean
  /** Automatic loading is on (the scroll sentinel is watching); false when it has stopped and the button is the only way. */
  auto: boolean
  onLoadMore: () => void
  /** Shown when polling is paused because many pages are loaded: reloads the list from its first page. */
  onReload?: () => void
}

/**
 * Under a list that loads more rows while it is scrolled: "Showing N of M", the Load more button (a fallback for the
 * keyboard, for assistive technology and for when automatic loading has stopped) and a polite announcement after each
 * page. The spinner does not turn for people who asked for reduced motion.
 */
export function LoadMoreFooter({ noun, shown, total, hasMore, loading, failed = false, auto, onLoadMore, onReload }: LoadMoreFooterProps) {
  // Announce a page that arrived (shown grew) but not the first load, using the "previous value" pattern instead of an effect.
  const [seen, setSeen] = useState(shown)
  const [announcement, setAnnouncement] = useState('')
  if (shown !== seen) {
    setSeen(shown)
    setAnnouncement(shown > seen && seen > 0 ? `Loaded ${formatCount(shown - seen)} more ${noun}. Showing ${formatCount(shown)} of ${formatCount(total ?? shown)}.` : '')
  }
  if (shown === 0) return null
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span className="text-fg-2">
        Showing {formatCount(shown)} of {formatCount(total ?? shown)}
      </span>
      {hasMore && (
        <Button onClick={onLoadMore} disabled={loading}>
          {loading ? (
            <>
              <Loader2 className="size-3.5 motion-safe:animate-spin" aria-hidden="true" />
              Loading…
            </>
          ) : (
            'Load more'
          )}
        </Button>
      )}
      {hasMore && !loading && !failed && !auto && <span className="text-data text-fg-2">Automatic loading has stopped: use Load more.</span>}
      {failed && (
        <span role="alert" className="text-state-alarm">
          Could not load more {noun}.
        </span>
      )}
      {onReload && (
        <span className="text-data text-fg-2">
          Live refresh is paused while many pages are loaded.{' '}
          <button type="button" onClick={onReload} className="text-accent underline-offset-2 hover:underline">
            Reload from the top
          </button>
        </span>
      )}
      <span role="status" aria-live="polite" className="sr-only">
        {announcement}
      </span>
    </div>
  )
}
