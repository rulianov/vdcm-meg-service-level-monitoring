import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import type { SortState } from './sort'

interface SortHeaderProps<K extends string> {
  label: string
  sortKey: K
  sort: SortState<K>
  onSort: (key: K) => void
  align?: 'left' | 'right'
  /** Sorts by this column first in this direction. */
  title?: string
}

/** Column header that sorts the table: a button inside the th, with aria-sort on the th. */
export function SortHeader<K extends string>({ label, sortKey, sort, onSort, align = 'left', title }: SortHeaderProps<K>) {
  const active = sort.key === sortKey
  const Icon = !active ? ChevronsUpDown : sort.dir === 'asc' ? ArrowUp : ArrowDown
  return (
    <th
      scope="col"
      aria-sort={active ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none'}
      className={`section-label px-2 py-1.5 font-medium ${align === 'right' ? 'text-right' : 'text-left'}`}
    >
      <button
        type="button"
        title={title}
        onClick={() => {
          onSort(sortKey)
        }}
        className="inline-flex items-center gap-1 uppercase hover:text-fg"
      >
        {label}
        <Icon className="size-3 print:hidden" aria-hidden="true" />
      </button>
    </th>
  )
}
