import type { QueryClient, QueryKey } from '@tanstack/react-query'
import { isDevicesPath } from './router'
import { normalizeTag } from './filter'

/*
 * The tags the API client applies, kept outside React so that the transport (api/client.ts) can read them without a
 * hook. The router writes them on every real navigation (app/router.tsx); nothing else does.
 *
 * Cache isolation: query keys do not carry the tags (adding them to every key would touch every API module), so a change
 * of what is applied resets the tag-scoped queries instead. Reset, not invalidate: invalidate would keep showing the old
 * selection's rows until the new ones arrive, and an in-flight request for the old selection must not land in the new one
 * (reset cancels it).
 */

interface Applied {
  /** What is sent: empty when nothing is selected or the page does not apply the filter. */
  tags: readonly string[]
  key: string
}

const NOTHING: Applied = { tags: [], key: '[]' }
let applied: Applied = NOTHING

/** Tags the API client appends as `deviceTag=` right now. */
export const appliedTags = (): readonly string[] => applied.tags

/**
 * Called by the router on a real navigation: `tags` from the URL, `pathname` of the page being opened. Returns whether
 * what is applied changed, in which case the tag-scoped queries were reset.
 */
export function setActiveTags(queryClient: QueryClient, tags: readonly string[], pathname: string): boolean {
  const effective = isDevicesPath(pathname) ? [] : [...tags]
  const key = JSON.stringify(effective.map(normalizeTag).sort())
  if (key === applied.key) return false
  applied = { tags: effective, key }
  void queryClient.resetQueries({ predicate: (q) => isTagScoped(q.queryKey) })
  return true
}

/** Back to "nothing applied" (a new router; tests). */
export function resetActiveTags(): void {
  applied = NOTHING
}

/**
 * The cached answers whose request carries the tags (api/client.ts): the overview, the services list and its channel
 * groups, the alarm and incident lists, the reports and the search. Details, histories and anything with a vdcmId or
 * serviceId are not filtered, so they are left alone.
 */
export function isTagScoped(key: QueryKey): boolean {
  const [root, second] = key
  if (root === 'overview' || root === 'reports' || root === 'search') return true
  if (root === 'services') return second === 'list' || second === 'groups'
  if (root === 'alarms' || root === 'incidents') return second === 'list'
  return false
}
