import {
  columnSizingFeature,
  createColumnHelper,
  rowSortingFeature,
  tableFeatures,
  useTable,
  type ColumnDef,
  type RowData,
  type SortingState,
} from '@tanstack/react-table'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDown, ArrowUp, ChevronsUpDown } from 'lucide-react'
import { useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import { cn } from '@/lib/cn'
import { EmptyState } from './EmptyState'
import { SkeletonRows } from './Skeleton'

const features = tableFeatures({ rowSortingFeature, columnSizingFeature })

export type DataTableColumn<T extends RowData> = ColumnDef<typeof features, T>
/** Typed column builder: `const col = dataTableColumns<Row>()`, then `col.accessor('name', {...})`. */
export const dataTableColumns = <T extends RowData>() => createColumnHelper<typeof features, T>()
export type { SortingState }

/**
 * Multi-select for a table: a checkbox column, select-all-visible, and the keyboard (Space toggles the current
 * row, Shift+Space or Shift+click extends from the last one toggled, Ctrl/Cmd+A selects every row shown, Escape
 * clears). The caller owns the state (see `useRowSelection`).
 */
export interface RowSelection<T> {
  selected: ReadonlySet<string>
  /** `range`: extend from the row toggled last (Shift held). */
  onToggle: (id: string, options: { range: boolean }) => void
  /** Select (true) or deselect (false) every row shown. */
  onToggleAll: (ids: readonly string[], checked: boolean) => void
  onClear: () => void
  /** Accessible name of a row's checkbox, for example `Select TS Loss`. */
  rowLabel: (row: T) => string
}

interface DataTableProps<T extends RowData> {
  /** Accessible name of the grid. */
  label: string
  /** Define outside the component or memoise: a new array on every render resets the table. */
  columns: DataTableColumn<T>[]
  data: readonly T[]
  getRowId: (row: T) => string
  /** Row height in px; use ROW_HEIGHT_PX[density]. */
  rowHeight: number
  isLoading?: boolean
  /** Shown when there are no rows and nothing is loading. */
  empty?: ReactNode
  /** Sorting is owned by the caller (server-side `?sort=`); the table only shows and requests it. */
  sorting?: SortingState
  onSortingChange?: (next: SortingState) => void
  /** Enter or double-click on a row. */
  onRowOpen?: (row: T) => void
  /** Also open on a single click. Rows then should contain a real link for keyboard and assistive technology users. */
  openOnClick?: boolean
  /** Adds the checkbox column and the selection keys. Without it the table has no selection. */
  selection?: RowSelection<T>
  /** For rows that open into more rows: true or false sets `aria-expanded` on the row, undefined leaves it off. */
  rowExpanded?: (row: T) => boolean | undefined
  /** Rendered after the last row inside the scroll area: the sentinel of `useLoadMoreOnScroll`. */
  scrollEnd?: ReactNode
  /**
   * Ids of the columns to drop when the table is too narrow for all of them, the first one first, until the rest fit at
   * their `minSize`. A column not listed is never dropped: when even those do not fit, the table scrolls sideways.
   * Define it outside the component or memoise it.
   */
  hideOrder?: readonly string[]
  className?: string
}

const EMPTY_SORTING: SortingState = []

/** Width of the checkbox column. */
const SELECT_COLUMN = '1.75rem'
/** Horizontal padding of a row (`px-3`), in px at a 16 px root. */
const ROW_PADDING_PX = 24
const SELECT_COLUMN_PX = 28

/**
 * Narrowest a column may get, in px at the default type size (the grid uses rem). `size` is the column's share of the free width (an
 * `fr` weight, see the template below), not a width, so a column has to say what it needs to stay readable: its `minSize`. Without
 * one it keeps 60 % of its size, at least 56 px.
 */
export function minWidthOf(size: number, minSize?: number): number {
  return minSize ?? Math.max(56, Math.round(size * 0.6))
}

/**
 * The columns to leave out so that the rest fit into `available` px: they are dropped in `order` until the sum of the
 * remaining minimum widths fits. `available` 0 or less means the width is not known: nothing is dropped.
 */
export function columnsToHide(columns: readonly { id: string; min: number }[], order: readonly string[], available: number, fixed: number): ReadonlySet<string> {
  const hidden = new Set<string>()
  if (available <= 0) return hidden
  let total = fixed + columns.reduce((sum, c) => sum + c.min, 0)
  for (const id of order) {
    if (total <= available) break
    const column = columns.find((c) => c.id === id)
    if (!column) continue
    hidden.add(id)
    total -= column.min
  }
  return hidden
}

/**
 * A cell clips what does not fit with an ellipsis. Give it a native tooltip with the full text when it does, and take it away
 * again when it does not (the width changes). A cell whose content brings a `title` of its own keeps that one.
 */
function titleIfClipped(event: MouseEvent<HTMLElement>) {
  const el = event.currentTarget
  const auto = el.dataset.autoTitle !== undefined
  if (el.hasAttribute('title') && !auto) return
  const clipped = el.scrollWidth > el.clientWidth + 1 || Array.from(el.querySelectorAll<HTMLElement>('.truncate')).some((c) => c.scrollWidth > c.clientWidth + 1)
  const text = el.textContent.replace(/\s+/g, ' ').trim()
  if (clipped && text !== '') {
    el.title = text
    el.dataset.autoTitle = ''
  } else if (auto) {
    el.removeAttribute('title')
    delete el.dataset.autoTitle
  }
}

/** The select-all checkbox of the header: checked when every row shown is selected, mixed when some are. */
function SelectAllBox({ total, selectedCount, onChange }: { total: number; selectedCount: number; onChange: (checked: boolean) => void }) {
  const all = total > 0 && selectedCount === total
  return (
    <input
      type="checkbox"
      aria-label={`Select all ${total} rows shown`}
      checked={all}
      disabled={total === 0}
      ref={(el) => {
        if (el) el.indeterminate = selectedCount > 0 && !all
      }}
      onChange={(event) => {
        onChange(event.target.checked)
      }}
      className="size-4 cursor-pointer"
    />
  )
}

/**
 * Virtualised grid for thousands of rows (TanStack Table + Virtual).
 * Keyboard: Arrow/j/k move, Home/End, PageUp/PageDown, Enter opens.
 */
export function DataTable<T extends RowData>({
  label,
  columns,
  data,
  getRowId,
  rowHeight,
  isLoading = false,
  empty,
  sorting,
  onSortingChange,
  onRowOpen,
  openOnClick = false,
  selection,
  rowExpanded,
  scrollEnd,
  hideOrder,
  className,
}: DataTableProps<T>) {
  const baseId = useId()
  const scrollRef = useRef<HTMLDivElement>(null)
  const [activeIndex, setActiveIndex] = useState(0)
  const sortable = onSortingChange !== undefined

  const table = useTable({
    features,
    columns,
    data,
    getRowId,
    manualSorting: true,
    enableSorting: sortable,
    state: { sorting: sorting ?? EMPTY_SORTING },
    onSortingChange: (updater) => {
      const prev = sorting ?? EMPTY_SORTING
      onSortingChange?.(typeof updater === 'function' ? updater(prev) : updater)
    },
  })

  const rows = table.getRowModel().rows
  // eslint-disable-next-line react-hooks/incompatible-library -- known React Compiler limitation of TanStack Virtual; the virtualizer stays local to this component
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => rowHeight,
    scrollMargin: rowHeight, // the sticky header row sits above the first data row
    overscan: 8,
    getItemKey: (index) => rows[index]?.id ?? index,
  })

  // Width of the scroll area, for the columns that do not fit: 0 while unknown (no layout yet, or none at all in a test). `scale` is
  // the root font size over 16 px: the minimum widths are in rem so that the wall density (larger type) gets wider columns too.
  const [{ available, scale }, setMetrics] = useState({ available: 0, scale: 1 })
  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el) return
    const measure = () => {
      const root = parseFloat(getComputedStyle(document.documentElement).fontSize)
      setMetrics({ available: el.getBoundingClientRect().width > 0 ? el.clientWidth : 0, scale: root > 0 ? root / 16 : 1 })
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => {
      observer.disconnect()
    }
  }, [])

  const allHeaders = table.getHeaderGroups()[0]?.headers
  const hidden = useMemo(
    () =>
      hideOrder === undefined || !allHeaders
        ? new Set<string>()
        : columnsToHide(
            allHeaders.map((h) => ({ id: h.column.id, min: minWidthOf(h.column.getSize(), h.column.columnDef.minSize) * scale })),
            hideOrder,
            available - ROW_PADDING_PX * scale,
            selection ? SELECT_COLUMN_PX * scale : 0,
          ),
    [allHeaders, hideOrder, available, scale, selection],
  )
  const headers = (allHeaders ?? []).filter((h) => !hidden.has(h.column.id))
  // Each column is at least its minimum and shares the free width by its size; the rows are at least as wide as the minimums
  // add up to, so a table that cannot fit scrolls sideways instead of overlapping its cells.
  const minRem = (h: (typeof headers)[number]) => minWidthOf(h.column.getSize(), h.column.columnDef.minSize) / 16
  const template = (selection ? `${SELECT_COLUMN} ` : '') + headers.map((h) => `minmax(${String(minRem(h))}rem, ${String(h.column.getSize())}fr)`).join(' ')
  const rowMinWidth = `calc(${String(headers.reduce((sum, h) => sum + minRem(h), 0))}rem + ${selection ? `${SELECT_COLUMN} + ` : ''}${String(ROW_PADDING_PX / 16)}rem)`
  const lastIndex = rows.length - 1
  const clampedActive = Math.min(activeIndex, Math.max(lastIndex, 0))

  function move(next: number) {
    const index = Math.max(0, Math.min(lastIndex, next))
    setActiveIndex(index)
    virtualizer.scrollToIndex(index)
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    // Keys typed in a checkbox or a link inside the grid belong to that control.
    const own = event.target === event.currentTarget
    if (selection && own && !event.altKey && (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'a') {
      selection.onToggleAll(rows.map((r) => r.id), true)
      event.preventDefault()
      return
    }
    if (event.altKey || event.ctrlKey || event.metaKey) return
    const page = Math.max(1, Math.floor((scrollRef.current?.clientHeight ?? rowHeight * 10) / rowHeight) - 1)
    switch (event.key) {
      case 'ArrowDown':
      case 'j':
        move(clampedActive + 1)
        break
      case 'ArrowUp':
      case 'k':
        move(clampedActive - 1)
        break
      case 'PageDown':
        move(clampedActive + page)
        break
      case 'PageUp':
        move(clampedActive - page)
        break
      case 'Home':
        move(0)
        break
      case 'End':
        move(lastIndex)
        break
      case 'Enter': {
        const row = rows[clampedActive]
        if (row && onRowOpen) onRowOpen(row.original)
        break
      }
      case ' ': {
        const row = rows[clampedActive]
        if (!selection || !row || !own) return
        selection.onToggle(row.id, { range: event.shiftKey })
        break
      }
      case 'Escape':
        if (!selection || !own || selection.selected.size === 0) return
        selection.onClear()
        break
      default:
        return
    }
    event.preventDefault()
  }

  const rowId = (index: number) => `${baseId}-row-${index}`

  return (
    <div
      ref={scrollRef}
      role="grid"
      aria-label={label}
      aria-rowcount={rows.length + 1}
      aria-busy={isLoading}
      aria-multiselectable={selection ? true : undefined}
      aria-activedescendant={rows.length > 0 ? rowId(clampedActive) : undefined}
      tabIndex={0}
      onKeyDown={onKeyDown}
      className={cn('relative overflow-auto rounded-card border border-line bg-surface', className)}
    >
      <div
        role="row"
        aria-rowindex={1}
        className="sticky top-0 z-10 grid items-center border-b border-line bg-surface px-3"
        style={{ gridTemplateColumns: template, height: rowHeight, minWidth: rowMinWidth }}
      >
        {selection && (
          <div role="columnheader" className="flex items-center">
            <SelectAllBox
              total={rows.length}
              selectedCount={rows.filter((r) => selection.selected.has(r.id)).length}
              onChange={(checked) => {
                selection.onToggleAll(rows.map((r) => r.id), checked)
              }}
            />
          </div>
        )}
        {headers.map((header) => {
          const sorted = header.column.getIsSorted()
          const canSort = header.column.getCanSort()
          const content = header.isPlaceholder ? null : <table.FlexRender header={header} />
          return (
            // eslint-disable-next-line jsx-a11y/interactive-supports-focus -- the hover only adds a native tooltip for clipped text; the grid has the keyboard
            <div
              key={header.id}
              role="columnheader"
              aria-sort={sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : canSort ? 'none' : undefined}
              onMouseEnter={titleIfClipped}
              className="section-label min-w-0 truncate pr-2"
            >
              {canSort ? (
                <button
                  type="button"
                  onClick={header.column.getToggleSortingHandler()}
                  className="inline-flex items-center gap-1 uppercase hover:text-fg"
                >
                  {content}
                  {sorted === 'asc' ? (
                    <ArrowUp className="size-3" aria-hidden="true" />
                  ) : sorted === 'desc' ? (
                    <ArrowDown className="size-3" aria-hidden="true" />
                  ) : (
                    <ChevronsUpDown className="size-3 opacity-60" aria-hidden="true" />
                  )}
                </button>
              ) : (
                content
              )}
            </div>
          )
        })}
      </div>

      {isLoading ? (
        <SkeletonRows rows={8} label="Loading rows" />
      ) : rows.length === 0 ? (
        (empty ?? <EmptyState title="Nothing to show" />)
      ) : (
        <div role="rowgroup" className="relative w-full" style={{ height: virtualizer.getTotalSize(), minWidth: rowMinWidth }}>
          {virtualizer.getVirtualItems().map((item) => {
            const row = rows[item.index]
            if (!row) return null
            const active = item.index === clampedActive
            return (
              // eslint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/interactive-supports-focus -- keyboard is handled by the grid (aria-activedescendant pattern)
              <div
                key={row.id}
                id={rowId(item.index)}
                role="row"
                aria-rowindex={item.index + 2}
                aria-selected={selection ? selection.selected.has(row.id) : active}
                aria-expanded={rowExpanded?.(row.original)}
                data-index={item.index}
                onClick={() => {
                  setActiveIndex(item.index)
                  if (openOnClick) onRowOpen?.(row.original)
                }}
                onDoubleClick={() => {
                  if (!openOnClick) onRowOpen?.(row.original) // already opened by the first click
                }}
                className={cn(
                  'absolute top-0 left-0 grid w-full items-center border-b border-line px-3 hover:bg-raised',
                  selection?.selected.has(row.id) && 'bg-accent/15',
                  active && 'bg-raised outline-2 -outline-offset-2 outline-accent',
                )}
                style={{
                  gridTemplateColumns: template,
                  height: rowHeight,
                  minWidth: rowMinWidth,
                  transform: `translateY(${item.start - rowHeight}px)`,
                }}
              >
                {selection && (
                  <div role="gridcell" className="flex items-center">
                    <input
                      type="checkbox"
                      // The grid is one tab stop and moves with the arrow keys; Space selects the current row.
                      tabIndex={-1}
                      aria-label={selection.rowLabel(row.original)}
                      checked={selection.selected.has(row.id)}
                      onChange={() => undefined}
                      onClick={(event) => {
                        event.stopPropagation() // selecting must not open the row
                        setActiveIndex(item.index)
                        selection.onToggle(row.id, { range: event.shiftKey })
                      }}
                      className="size-4 cursor-pointer"
                    />
                  </div>
                )}
                {row.getAllCells().filter((cell) => !hidden.has(cell.column.id)).map((cell) => (
                  // eslint-disable-next-line jsx-a11y/interactive-supports-focus -- the hover only adds a native tooltip for clipped text; the grid has the keyboard
                  <div key={cell.id} role="gridcell" onMouseEnter={titleIfClipped} className="min-w-0 truncate pr-2">
                    <table.FlexRender cell={cell} />
                  </div>
                ))}
              </div>
            )
          })}
        </div>
      )}
      {scrollEnd}
    </div>
  )
}
