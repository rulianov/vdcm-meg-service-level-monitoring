import { ApiError } from '@/api/client'

/** The server's reason for a failed write, or a network message when it never answered. */
export function errorText(error: unknown, what: string): string {
  if (error instanceof ApiError) return error.message
  return `Could not reach the monitor to ${what}. Check your network connection and try again.`
}

/** The message of a 422 for one field, if the server named it. */
export function fieldMessage(error: unknown, field: string): string | undefined {
  if (!(error instanceof ApiError) || error.status !== 422) return undefined
  return error.problem?.errors?.find((e) => e.field === field)?.message
}

/**
 * The message for the box under a form: the server's reason, unless it was a 422 whose every problem is
 * already shown under its own field.
 */
export function generalError(error: unknown, shown: readonly string[], what: string): string | null {
  if (error === null || error === undefined) return null
  if (error instanceof ApiError && error.status === 422) {
    const fields = error.problem?.errors ?? []
    if (fields.length > 0 && fields.every((e) => shown.includes(e.field))) return null
  }
  return errorText(error, what)
}
