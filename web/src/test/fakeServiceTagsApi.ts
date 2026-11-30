import type { ServiceSummary } from '@/api/services'
import { SERVICE_TAG_LIMITS, cleanTag, normaliseTags, tagKey, tagLength } from '@/lib/serviceTags'

/*
 * In-memory stand-in for the service tags (API_SPEC: `GET /service-tags`, `PATCH /services/{id}` with `{ tags }`). A tag
 * exists when a service carries it, so the list is derived from the services (a merged service counts once). Like the
 * server, the PATCH replaces the list (`[]` clears), trims and collapses spaces, drops repeats in any case (the first
 * spelling stays), refuses more than 20 tags or one over 40 characters with a 400 whose `errors[0].field` is `tags`, and
 * answers 403 to a viewer. The id may be any member's id of a merged service; the tags go on the merged service as a whole.
 */

interface Problem {
  status: number
  detail: string
  errors?: { field: string; code: string; message: string }[]
}

const problem = (status: number, detail: string, errors?: Problem['errors']) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(errors && { errors }) }), { status, headers: { 'Content-Type': 'application/problem+json' } })

/** `GET /service-tags` over these services: grouped without regard to case (the first spelling shown), most used first. */
export function listServiceTags(services: readonly ServiceSummary[]): { tag: string; services: number }[] {
  const groups = new Map<string, { tag: string; services: number }>()
  for (const s of services) {
    for (const t of normaliseTags(s.tags)) {
      const g = groups.get(tagKey(t))
      if (g) g.services++
      else groups.set(tagKey(t), { tag: t, services: 1 })
    }
  }
  return [...groups.values()].sort((a, b) => b.services - a.services || tagKey(a.tag).localeCompare(tagKey(b.tag)))
}

/** The `tag` filter of `GET /services`: the service carries it, without regard to case. */
export const hasServiceTag = (s: ServiceSummary, wanted: string | null): boolean => !wanted || s.tags.some((t) => tagKey(t) === tagKey(wanted))

export function createServiceTagsApi(deps: { services: () => ServiceSummary[]; role: string; unauthorized: () => boolean }) {
  /** While set, a PATCH is answered only when this resolves (see `hold`). */
  let gate: Promise<void> | null = null
  const api = {
    /** Answer the next PATCH with this problem instead of saving (once). */
    failNext: null as Problem | null,
    /** Answer every PATCH with this problem. */
    failAll: null as Problem | null,
    /** Hold the answer to PATCHes until the returned function is called: the state in between is what the user sees while it saves. */
    hold(): () => void {
      let release = () => {}
      gate = new Promise<void>((resolve) => {
        release = resolve
      })
      return () => {
        release()
        gate = null
      }
    },
    gate: (): Promise<void> | null => gate,
    handle(method: string, path: string, body: unknown): Response | null {
      if (path === '/service-tags') {
        if (deps.unauthorized()) return problem(401, 'sign in')
        if (method !== 'GET') return problem(405, 'read only')
        return Response.json({ tags: listServiceTags(deps.services()) })
      }
      const seg = path.split('/').filter(Boolean)
      if (seg[0] !== 'services' || seg.length !== 2 || method !== 'PATCH') return null
      if (deps.unauthorized()) return problem(401, 'sign in')
      if (deps.role !== 'engineer' && deps.role !== 'admin') return problem(403, 'requires the engineer role')
      const id = decodeURIComponent(seg[1] ?? '')
      const svc = deps.services().find((s) => s.id === id || s.members.some((m) => m.id === id))
      if (!svc) return problem(404, 'no such service')
      const failure = api.failNext ?? api.failAll
      api.failNext = null
      if (failure) return problem(failure.status, failure.detail, failure.errors)
      const tags = (body as { tags?: unknown }).tags
      if (!Array.isArray(tags) || tags.some((t) => typeof t !== 'string')) return problem(400, 'tags must be a list of strings', [{ field: 'tags', code: 'invalid', message: 'must be a list of strings' }])
      const clean = normaliseTags(tags as string[])
      if (clean.length > SERVICE_TAG_LIMITS.perService) {
        const message = `at most ${String(SERVICE_TAG_LIMITS.perService)} tags per service`
        return problem(400, message, [{ field: 'tags', code: 'invalid', message }])
      }
      const long = clean.find((t) => tagLength(cleanTag(t)) > SERVICE_TAG_LIMITS.length)
      if (long !== undefined) {
        const message = `a tag is at most ${String(SERVICE_TAG_LIMITS.length)} characters: “${long}”`
        return problem(400, message, [{ field: 'tags', code: 'invalid', message }])
      }
      svc.tags = clean
      return Response.json({ id: svc.id, tags: clean })
    },
  }
  return api
}

export type FakeServiceTagsApi = ReturnType<typeof createServiceTagsApi>
