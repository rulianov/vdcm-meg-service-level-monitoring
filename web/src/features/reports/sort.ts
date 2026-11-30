import { useState } from 'react'

export interface SortState<K extends string> {
  key: K
  dir: 'asc' | 'desc'
}

/** Client-side sort state for the small report tables. */
export function useSort<K extends string>(initial: SortState<K>) {
  const [sort, setSort] = useState<SortState<K>>(initial)
  const toggle = (key: K, firstDir: 'asc' | 'desc' = 'desc') => {
    setSort((s) => (s.key === key ? { key, dir: s.dir === 'asc' ? 'desc' : 'asc' } : { key, dir: firstDir }))
  }
  return { sort, toggle }
}

/**
 * Sorts by a number or string; a missing value (null) always goes last, in either direction, so that
 * subjects without data are not mixed in with the best or worst ones.
 */
export function sortRows<T, K extends string>(
  rows: readonly T[],
  sort: SortState<K>,
  value: (row: T, key: K) => number | string | null,
): T[] {
  const sign = sort.dir === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    const x = value(a, sort.key)
    const y = value(b, sort.key)
    if (x === null && y === null) return 0
    if (x === null) return 1
    if (y === null) return -1
    if (typeof x === 'string' || typeof y === 'string') return sign * String(x).localeCompare(String(y))
    return sign * (x - y)
  })
}
