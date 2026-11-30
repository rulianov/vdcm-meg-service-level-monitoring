import type { MarkRange, SearchGroup, SearchItem, SearchKind } from '@/api/search'
import { textFilter } from './textFilter'

/*
 * Search part of the fake monitor API (tests only). It mirrors internal/search: viewer read of
 * `GET /search?q&limit`, nothing for a query under two characters, a case-insensitive substring match,
 * groups in the order service, vdcm, address, alarm, each cut to `limit` with the true total, and 400
 * for a limit outside 1..20.
 */

export interface FakeSearchOptions {
  /** The hits the fake searches in, per kind. */
  items?: Partial<Record<SearchKind, SearchItem[]>>
  /** Answer every search with this status (500 for a server error). */
  failWith?: number
}

const KINDS: SearchKind[] = ['service', 'vdcm', 'address', 'alarm']

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export function searchItem(patch: Partial<SearchItem> & { id: string; title: string }): SearchItem {
  return { matchedOn: 'name', ...patch }
}

export function createSearchApi(options: FakeSearchOptions = {}, ctx: { unauthorized: () => boolean }) {
  const state = { failWith: options.failWith }
  return {
    /** Change the failure at run time (a retry after an error). */
    setFailWith(status: number | undefined) {
      state.failWith = status
    },
    handle(method: string, path: string, query: URLSearchParams): Response | null {
      if (method !== 'GET' || path !== '/search') return null
      if (ctx.unauthorized()) return problem(401, 'sign in')
      if (state.failWith !== undefined) return problem(state.failWith, 'search is unavailable')
      const limit = query.get('limit') === null ? 8 : Number(query.get('limit'))
      if (!Number.isInteger(limit) || limit < 1 || limit > 20) return problem(400, 'limit must be between 1 and 20')
      const q = (query.get('q') ?? '').trim().replace(/\s+/g, ' ')
      const groups: SearchGroup[] = []
      const regex = query.get('qRegex') === 'true'
      const word = !regex && query.get('qWord') === 'true'
      const mode = regex ? ('regex' as const) : word ? ('word' as const) : undefined
      if (Array.from(q).length >= 2) {
        // The server's rules for a pattern: it has to parse and must not match everything.
        const text = textFilter(new URLSearchParams({ q, ...(regex && { qRegex: 'true' }), ...(word && { qWord: 'true' }) }))
        if (text.problem) return problem(400, text.problem)
        if (regex && text.matchesPhrase('')) return problem(400, 'q is a pattern that matches every text: say what to look for')
        const needle = q.toLowerCase()
        // Like the server: marks come with a whole-word or regular-expression search, as UTF-16 ranges.
        const marksOf = (t: string | undefined): MarkRange[] | undefined => {
          if (t === undefined || mode === undefined) return undefined
          const re = regex ? new RegExp(q, 'gi') : new RegExp(`(?<![A-Za-z0-9_])${q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}(?![A-Za-z0-9_])`, 'gi')
          return [...t.matchAll(re)].filter((m) => m[0] !== '').map((m): MarkRange => [m.index, m.index + m[0].length])
        }
        for (const kind of KINDS) {
          const hits = (options.items?.[kind] ?? [])
            .filter((i) =>
              [i.title, i.subtitle ?? '', i.matched ?? ''].some((t) => (mode === undefined ? t.toLowerCase().includes(needle) : text.matchesPhrase(t))),
            )
            .map((i): SearchItem =>
              mode === undefined ? i : { ...i, marks: { title: marksOf(i.title) ?? [], subtitle: marksOf(i.subtitle) ?? [], matched: marksOf(i.matched) ?? [] } },
            )
          if (hits.length > 0) groups.push({ kind, total: hits.length, items: hits.slice(0, limit) })
        }
      }
      return Response.json({ query: q, groups, ...(mode && { mode }) })
    },
  }
}
