/*
 * Minimal typed fetch wrapper for /api/v1.
 *
 * TODO(M1-12 follow-up): api/openapi.yaml does not exist yet. Once it does, replace this
 * file with the generated client (openapi-typescript + openapi-fetch, TECH_DECISIONS §4.2)
 * and delete the hand-written types in api/session.ts.
 */

import { withDeviceTags, withDeviceTagsInBody } from '@/lib/deviceTags/transport'

export const API_BASE = '/api/v1'

/** RFC 9457 problem document (API_SPEC §1). */
export interface Problem {
  type?: string
  title?: string
  status?: number
  detail?: string
  instance?: string
  errors?: { field: string; code: string; message: string }[]
}

export class ApiError extends Error {
  readonly status: number
  readonly problem: Problem | undefined

  constructor(status: number, problem?: Problem) {
    super(problem?.detail ?? problem?.title ?? `Request failed with status ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.problem = problem
  }
}

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'
  body?: unknown
  /** Required for mutating requests with cookie auth (API_SPEC §1). */
  csrfToken?: string
  /** ETag of the document being replaced (PUT with optimistic concurrency, API_SPEC §1). */
  ifMatch?: string
  signal?: AbortSignal
}

async function readProblem(response: Response): Promise<Problem | undefined> {
  try {
    const parsed: unknown = await response.json()
    return typeof parsed === 'object' && parsed !== null ? parsed : undefined
  } catch {
    return undefined
  }
}

/** Fetch JSON from the monitor API. Throws ApiError for any non-2xx response. */
export async function apiFetch<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { method = 'GET', body, csrfToken, ifMatch, signal } = options
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (csrfToken !== undefined && method !== 'GET') headers['X-CSRF-Token'] = csrfToken
  if (ifMatch !== undefined) headers['If-Match'] = ifMatch

  // The device-tag filter is applied here, for a short allowlist of endpoints (lib/deviceTags/transport.ts).
  const sent = withDeviceTagsInBody(path, method, body)
  const response = await fetch(API_BASE + withDeviceTags(path, method), {
    method,
    headers,
    body: sent === undefined ? undefined : JSON.stringify(sent),
    credentials: 'same-origin',
    signal,
  })

  if (!response.ok) {
    const problem = await readProblem(response)
    throw new ApiError(response.status, problem)
  }
  if (response.status === 204) return undefined as T
  const data: unknown = await response.json()
  return data as T
}

export function isUnauthorized(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401
}
