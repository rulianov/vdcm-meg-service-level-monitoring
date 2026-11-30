import { queryOptions, useSuspenseQuery, type QueryClient } from '@tanstack/react-query'
import type { Role } from '@/domain/roles'
import { apiFetch } from './client'

/**
 * Shape of GET /auth/session. API_SPEC §3.1 only says "current user, role, CSRF token,
 * preferences"; the field names below are an assumption to be replaced by the generated types.
 */
export interface Session {
  user: { id: string; username: string; displayName?: string }
  role: Role
  csrfToken: string
}

export interface LoginRequest {
  username: string
  password: string
}

export const sessionQuery = queryOptions({
  queryKey: ['auth', 'session'],
  queryFn: ({ signal }) => apiFetch<Session>('/auth/session', { signal }),
  retry: false,
  staleTime: 60_000,
})

/** The signed-in session. Only valid below the authenticated layout route, which loads it first. */
export function useSession(): Session {
  return useSuspenseQuery(sessionQuery).data
}

export async function login(credentials: LoginRequest): Promise<void> {
  await apiFetch<unknown>('/auth/login', { method: 'POST', body: credentials })
}

export async function logout(queryClient: QueryClient, csrfToken: string): Promise<void> {
  try {
    await apiFetch<unknown>('/auth/logout', { method: 'POST', csrfToken })
  } finally {
    // Whatever the server said, this browser no longer trusts the session or its cached data.
    queryClient.clear()
  }
}

/** Only same-origin paths may be used as post-login targets (prevents open redirects). */
export function safeRedirect(target: string | undefined): string {
  return target !== undefined && target.startsWith('/') && !target.startsWith('//') && !target.startsWith('/\\')
    ? target
    : '/'
}
