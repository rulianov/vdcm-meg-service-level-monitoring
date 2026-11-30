/*
 * What the top-bar search does depends on the page. On a list page it filters that list in place (the text goes into
 * the `q` parameter of the page's URL, which the page sends to the server); anywhere else it opens the dropdown of
 * results from every kind of entity. "Search everywhere" switches a list page to the dropdown for one search.
 */

export interface SearchContext {
  /** The route whose list the search filters. */
  to: '/alarms' | '/services' | '/devices'
  /** Accessible name of the box while it filters, and the start of its placeholder. */
  label: string
  /** What the rows are, plural. */
  noun: string
  /** A name in quotes means exactly that name (alarms and incidents): the box says so in its placeholder and tooltip. */
  exactNames?: boolean
}

/** The context of a page, or null when the search there is the global one. `search` is the page's current URL search. */
export function searchContextOf(pathname: string, search: Record<string, unknown>): SearchContext | null {
  switch (pathname.replace(/\/+$/, '')) {
    case '/alarms':
      return search.view === 'incidents'
        ? { to: '/alarms', label: 'Filter incidents', noun: 'incidents', exactNames: true }
        : { to: '/alarms', label: 'Filter alarms', noun: 'alarms', exactNames: true }
    case '/services':
      return { to: '/services', label: 'Filter services', noun: 'channels' }
    case '/devices':
      return { to: '/devices', label: 'Filter devices', noun: 'devices' }
    default:
      return null
  }
}

/** The text filter in a page's URL search. */
export function filterTextOf(search: Record<string, unknown>): string {
  const q = search.q
  return typeof q === 'string' ? q : typeof q === 'number' ? String(q) : ''
}
