import { parseTags } from './filter'

/*
 * The chosen tags, remembered per user in localStorage. Unlike the time window (sessionStorage, per tab) this is a
 * standing preference: a new tab or a new day starts where you left off. Only a choice made in the UI is stored; a link
 * with `tags=` in it applies to that tab alone. Every access is guarded: storage can be blocked or full.
 *
 * The filter used to be a single location, kept under `vdcm.location.v1.<user>`. When the new key is absent that value is
 * read once, as one tag, and written under the new key.
 */

const KEY_PREFIX = 'vdcm.tags.v1.'
const LEGACY_KEY_PREFIX = 'vdcm.location.v1.'

export const storageKey = (user: string) => KEY_PREFIX + user
export const legacyStorageKey = (user: string) => LEGACY_KEY_PREFIX + user

function read(key: string, member: 'tags' | 'names'): string[] | undefined {
  const raw = localStorage.getItem(key)
  if (raw === null) return undefined
  const data: unknown = JSON.parse(raw)
  if (typeof data !== 'object' || data === null) return undefined
  const list = (data as Record<string, unknown>)[member]
  if (!Array.isArray(list)) return undefined
  return parseTags(list.filter((n): n is string => typeof n === 'string'))
}

/** The stored tags, or undefined when nothing is stored (a stored "All" is an empty list). */
export function loadStoredTags(user: string): string[] | undefined {
  try {
    const current = read(storageKey(user), 'tags')
    if (current !== undefined) return current
    if (localStorage.getItem(storageKey(user)) !== null) return undefined // present but unreadable: not the old key's business
    const old = read(legacyStorageKey(user), 'names')
    if (old === undefined) return undefined
    // The old filter held one location name; as a tag it is the first (`none`, unassigned, is Untagged).
    const migrated = old.slice(0, 1)
    saveStoredTags(user, migrated)
    return migrated
  } catch {
    return undefined // blocked or corrupt: behave as if nothing was stored
  }
}

export function saveStoredTags(user: string, tags: readonly string[]): void {
  try {
    localStorage.setItem(storageKey(user), JSON.stringify({ tags: parseTags([...tags]) }))
  } catch {
    // Private mode or a full quota: the URL still carries the choice.
  }
}
