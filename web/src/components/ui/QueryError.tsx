import { ApiError } from '@/api/client'
import { Button } from './Button'
import { EmptyState } from './EmptyState'

interface QueryErrorProps {
  /** What failed to load, e.g. "the service list". */
  what: string
  error: Error
  onRetry?: () => void
  className?: string
}

/**
 * Error state for a failed read. A 400 means the server rejected the filters in the URL: say so and
 * show its reason. (A 401 never gets here: the query client sends the user to the login page.)
 */
export function QueryError({ what, error, onRetry, className }: QueryErrorProps) {
  const rejected = error instanceof ApiError && error.status === 400
  return (
    <EmptyState
      tone="error"
      title={rejected ? 'The server rejected these filters' : `Could not load ${what}`}
      description={
        rejected ? (
          <>
            {error.message}. Change or clear the filters and try again.
          </>
        ) : (
          error.message
        )
      }
      action={
        onRetry && !rejected ? (
          <Button onClick={onRetry}>Retry</Button>
        ) : undefined
      }
      className={className}
    />
  )
}
