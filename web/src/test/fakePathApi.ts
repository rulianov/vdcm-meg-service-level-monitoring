import type { ServicePath, SharedPath } from '@/api/path'

/*
 * Path part of the fake monitor API (tests only): `GET /services/{id}/path`. It mirrors
 * internal/path/http.go: 404 for an unknown service, `?version=` and `?at=` for history.
 */

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakePathOptions {
  /** Current path by service id. A service that is not listed here answers 404. */
  paths?: Record<string, ServicePath>
  /** Older versions by service id, for `?version=` and `?at=`. */
  history?: Record<string, ServicePath[]>
  /** Answer the path route with this status (a server error, say) instead of the path. */
  failWith?: number
  /** `GET /services/{id}/shared-path` by service id (the whole-input path). A service that is not listed here answers 404. */
  shared?: Record<string, SharedPath>
  /** Answer the whole-input route with this status instead. */
  sharedFailWith?: number
}

export function createPathApi(options: FakePathOptions = {}, env: { unauthorized: () => boolean } = { unauthorized: () => false }) {
  return {
    handle(method: string, path: string, query: URLSearchParams): Response | null {
      const seg = path.split('/').filter(Boolean)
      if (method === 'GET' && seg[0] === 'services' && seg.length === 3 && seg[2] === 'shared-path') {
        if (env.unauthorized()) return problem(401, 'sign in')
        if (options.sharedFailWith !== undefined) return problem(options.sharedFailWith, 'the whole-input path could not be built')
        const shared = options.shared?.[seg[1] ?? '']
        return shared ? Response.json(shared) : problem(404, 'no such service')
      }
      if (method !== 'GET' || seg[0] !== 'services' || seg.length !== 3 || seg[2] !== 'path') return null
      if (env.unauthorized()) return problem(401, 'sign in')
      if (options.failWith !== undefined) return problem(options.failWith, 'the path could not be read')
      const id = seg[1] ?? ''
      const current = options.paths?.[id]
      if (!current) return problem(404, 'no such service')
      const version = query.get('version')
      if (version !== null) {
        const found = [...(options.history?.[id] ?? []), current].find((p) => p.version === Number(version))
        return found ? Response.json(found) : problem(404, 'the service has no path version that matches')
      }
      const at = query.get('at')
      if (at !== null) {
        const t = Date.parse(at)
        if (Number.isNaN(t)) return problem(400, 'at must be an RFC 3339 time')
        const found = [...(options.history?.[id] ?? []), current]
          .filter((p) => Date.parse(p.computedAt) <= t)
          .sort((a, b) => b.version - a.version)[0]
        return found ? Response.json(found) : problem(404, 'the service has no path version that matches')
      }
      return Response.json(current)
    },
  }
}
