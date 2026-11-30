import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ackAlarm, alarmKeys, commentAlarm, unackAlarm } from '@/api/alarms'
import { ApiError } from '@/api/client'
import { ackIncident, commentIncident, incidentKeys, unackIncident } from '@/api/incidents'
import { useSession } from '@/api/session'
import { hasRole } from '@/domain/roles'

/** Text of a failed acknowledge or comment request, for the form that made it. */
export function actionError(error: unknown): string | undefined {
  if (!error) return undefined
  if (error instanceof ApiError) {
    if (error.status === 409) return error.message
    if (error.status === 403) return 'Your role does not allow this.'
    return error.message
  }
  return 'The request failed. Try again.'
}

/**
 * Acknowledge, un-acknowledge and comment, on an incident or on an alarm. Whatever changed refreshes everywhere
 * the same fact is shown: the incident list and drawer, the alarm list and drawer, and the service issues.
 */
export function useAckActions(kind: 'incident' | 'alarm', id: string | undefined) {
  const session = useSession()
  const client = useQueryClient()
  const refresh = () =>
    Promise.all([
      client.invalidateQueries({ queryKey: incidentKeys.all }),
      client.invalidateQueries({ queryKey: alarmKeys.all }),
      client.invalidateQueries({ queryKey: ['services'] }),
    ])
  const target = id ?? ''
  const ack = useMutation({
    mutationFn: async (comment: string | undefined): Promise<void> => {
      await (kind === 'incident' ? ackIncident(target, comment, session.csrfToken) : ackAlarm(target, comment, session.csrfToken))
    },
    onSuccess: refresh,
  })
  const unack = useMutation({
    mutationFn: async (): Promise<void> => {
      await (kind === 'incident' ? unackIncident(target, session.csrfToken) : unackAlarm(target, session.csrfToken))
    },
    onSuccess: refresh,
  })
  const comment = useMutation({
    mutationFn: async (text: string): Promise<void> => {
      await (kind === 'incident' ? commentIncident(target, text, session.csrfToken) : commentAlarm(target, text, session.csrfToken))
    },
    onSuccess: refresh,
  })
  return { ack, unack, comment, canAct: hasRole(session.role, 'operator') }
}
