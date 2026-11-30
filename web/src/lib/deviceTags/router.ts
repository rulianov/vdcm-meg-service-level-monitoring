import { TAGS_KEY, formatTags, parseTags } from './filter'
import { loadStoredTags } from './storage'

/*
 * What the router needs: the one-time restore of the stored tags, and the route-level knowledge of where the filter is not
 * applied.
 */

/** Restores on the first page load of a tab, like createWindowRestorer: a URL that has tags wins, and later navigation never restores. */
export function createTagsRestorer() {
  let done = false
  return (user: string, search: Record<string, unknown>): Record<string, unknown> | undefined => {
    if (done) return undefined
    done = true
    if (parseTags(search[TAGS_KEY]).length > 0) return undefined
    const stored = loadStoredTags(user)
    if (stored === undefined || stored.length === 0) return undefined
    return { ...search, [TAGS_KEY]: formatTags(stored) }
  }
}

/**
 * The Devices pages (and the old /vdcms paths, which redirect) list every device whatever the filter says. The filter
 * stays in the URL through them so that the next page restores it.
 */
export function isDevicesPath(pathname: string): boolean {
  return /^\/(devices|vdcms)(\/|$)/.test(pathname)
}
