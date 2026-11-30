import type { Role } from '@/domain/roles'
import { readTrail, writeTrail } from './storage'
import { removeEntry, sameEntries, upsert, type TrailEntry } from './store'

/**
 * The live trail of one user: the entries in memory, written through to localStorage on every change. Each change starts
 * from what storage holds now, so that two tabs add to one trail instead of overwriting each other.
 */
export interface TrailStore {
  getEntries: () => readonly TrailEntry[]
  subscribe: (listener: () => void) => () => void
  /** A visit. With `add: false` only a place that is in the trail already is refreshed. */
  record: (entry: TrailEntry, options?: { add?: boolean }) => void
  remove: (id: string) => void
  clear: () => void
  /** Re-reads storage (another tab changed it). */
  refresh: () => void
}

export function createTrailStore(user: string, role: Role): TrailStore {
  let entries: readonly TrailEntry[] = readTrail(user, role) ?? []
  const listeners = new Set<() => void>()

  const base = (): readonly TrailEntry[] => readTrail(user, role) ?? entries
  const commit = (next: readonly TrailEntry[]) => {
    if (sameEntries(next, entries)) return
    entries = next
    writeTrail(user, next)
    listeners.forEach((listener) => {
      listener()
    })
  }

  return {
    getEntries: () => entries,
    subscribe: (listener) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    record: (entry, { add = true } = {}) => {
      commit(upsert(base(), entry, undefined, add))
    },
    remove: (id) => {
      commit(removeEntry(base(), id))
    },
    clear: () => {
      commit([])
    },
    refresh: () => {
      const stored = readTrail(user, role)
      if (stored === undefined || sameEntries(stored, entries)) return
      entries = stored
      listeners.forEach((listener) => {
        listener()
      })
    },
  }
}
