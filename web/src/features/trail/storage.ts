import type { Role } from '@/domain/roles'
import { parseEntries, type TrailEntry } from './store'

/*
 * The trail, remembered per user in localStorage: it survives a reload and is shared by the tabs of a browser. Every access
 * is guarded, because storage can be blocked, full or hold anything.
 */

const KEY_PREFIX = 'vdcm.trail.v1.'

export const storageKey = (user: string) => KEY_PREFIX + user

/**
 * The stored trail; an empty one when nothing (usable) is stored. Undefined when storage itself cannot be read, so that the
 * caller keeps what it has in memory.
 */
export function readTrail(user: string, role: Role): readonly TrailEntry[] | undefined {
  let raw: string | null
  try {
    raw = localStorage.getItem(storageKey(user))
  } catch {
    return undefined
  }
  if (raw === null) return []
  try {
    return parseEntries(JSON.parse(raw), role)
  } catch {
    return [] // corrupt: start again; the next visit overwrites it
  }
}

export function writeTrail(user: string, entries: readonly TrailEntry[]): void {
  try {
    localStorage.setItem(storageKey(user), JSON.stringify({ entries }))
  } catch {
    // Private mode or a full quota: the trail lives on in memory for this tab.
  }
}
