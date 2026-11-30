import { ApiError } from '@/api/client'
import { errorText } from '@/features/admin/adminErrors'

/**
 * The reason the monitor gave for a refused write. A 422 whose detail is only "invalid …" carries the real reason in
 * `errors[]` (for example "must not contain control characters"), so that is what the user needs to read; any other
 * detail already says what happened.
 */
export function serverMessage(error: unknown, what: string): string {
  if (error instanceof ApiError && error.status === 422) {
    const reasons = (error.problem?.errors ?? []).map((e) => e.message).filter((m) => m !== '')
    if (reasons.length > 0 && (error.problem?.detail ?? 'invalid').startsWith('invalid')) return reasons.join(' ')
  }
  return errorText(error, what)
}
