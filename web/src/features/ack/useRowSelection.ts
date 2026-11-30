import { useCallback, useMemo, useState } from 'react'

export interface RowSelectionState {
  /** The selected ids that are still in the list. */
  selected: ReadonlySet<string>
  count: number
  toggle: (id: string, options: { range: boolean }) => void
  toggleAll: (ids: readonly string[], checked: boolean) => void
  clear: () => void
  /** Drop these ids from the selection (what was acknowledged). */
  remove: (ids: readonly string[]) => void
}

/**
 * Which rows of a list are selected. `ids` are the ids of the rows shown, in order; a selected row that leaves
 * the list (it resolved, a filter hid it) stops counting, and a change of `resetKey` (the filters) clears the
 * selection, so "N selected" is always N things the operator can see.
 */
export function useRowSelection(ids: readonly string[], resetKey: string): RowSelectionState {
  const [chosen, setChosen] = useState<ReadonlySet<string>>(new Set())
  const [anchor, setAnchor] = useState<string | null>(null)
  const [key, setKey] = useState(resetKey)
  if (key !== resetKey) {
    setKey(resetKey)
    setChosen(new Set())
    setAnchor(null)
  }

  const selected = useMemo(() => new Set(ids.filter((id) => chosen.has(id))), [ids, chosen])

  const toggle = useCallback(
    (id: string, { range }: { range: boolean }) => {
      const next = new Set(selected)
      const on = !next.has(id)
      const from = range && anchor !== null ? ids.indexOf(anchor) : -1
      const to = ids.indexOf(id)
      if (from >= 0 && to >= 0) {
        // Shift: everything between the last row toggled and this one takes this row's new state.
        for (const rangeId of ids.slice(Math.min(from, to), Math.max(from, to) + 1)) {
          if (on) next.add(rangeId)
          else next.delete(rangeId)
        }
      } else if (on) next.add(id)
      else next.delete(id)
      setChosen(next)
      setAnchor(id)
    },
    [ids, selected, anchor],
  )
  const toggleAll = useCallback((all: readonly string[], checked: boolean) => {
    setChosen(checked ? new Set(all) : new Set())
    setAnchor(null)
  }, [])
  const clear = useCallback(() => {
    setChosen(new Set())
    setAnchor(null)
  }, [])
  const remove = useCallback((gone: readonly string[]) => {
    setChosen((prev) => new Set([...prev].filter((id) => !gone.includes(id))))
  }, [])

  return { selected, count: selected.size, toggle, toggleAll, clear, remove }
}
