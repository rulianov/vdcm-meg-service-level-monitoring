import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DataTable, columnsToHide, dataTableColumns, minWidthOf, type SortingState } from './DataTable'

interface Row {
  id: string
  name: string
  since: string
}

const col = dataTableColumns<Row>()
const columns = col.columns([
  col.accessor('name', { header: 'Service', size: 3 }),
  col.accessor('since', { header: 'Since', size: 1, enableSorting: false }),
])

const rows: Row[] = Array.from({ length: 5 }, (_, i) => ({ id: `r${i}`, name: `Service ${i}`, since: `0${i}:00` }))
const base = { label: 'Services', columns, getRowId: (r: Row) => r.id, rowHeight: 28 }

describe('DataTable', () => {
  it('renders a named grid with headers and rows', () => {
    render(<DataTable {...base} data={rows} />)
    const grid = screen.getByRole('grid', { name: 'Services' })
    expect(within(grid).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Service', 'Since'])
    expect(within(grid).getByText('Service 0')).toBeInTheDocument()
    expect(grid).toHaveAttribute('aria-rowcount', '6')
  })

  it('sizes the row area to exactly its rows, so a single row is not clipped away', () => {
    render(<DataTable {...base} data={rows.slice(0, 1)} />)
    expect(within(screen.getByRole('grid')).getByRole('rowgroup')).toHaveStyle({ height: '28px' })
  })

  it('virtualises: thousands of rows render only a window', () => {
    const big = Array.from({ length: 5000 }, (_, i) => ({ id: `r${i}`, name: `Service ${i}`, since: '' }))
    render(<DataTable {...base} data={big} />)
    const rendered = screen.getAllByRole('row').length
    expect(rendered).toBeGreaterThan(1)
    expect(rendered).toBeLessThan(100)
    expect(screen.getByRole('grid')).toHaveAttribute('aria-rowcount', '5001')
  })

  it('shows a loading status instead of rows', () => {
    render(<DataTable {...base} data={[]} isLoading />)
    expect(screen.getByRole('grid')).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByRole('status')).toHaveTextContent('Loading rows')
  })

  it('shows the empty state when there are no rows', () => {
    render(<DataTable {...base} data={[]} empty={<p>No services</p>} />)
    expect(screen.getByText('No services')).toBeInTheDocument()
  })

  it('falls back to a default empty state', () => {
    render(<DataTable {...base} data={[]} />)
    expect(screen.getByRole('heading', { name: 'Nothing to show' })).toBeInTheDocument()
  })

  it('requests sorting from the header button and reports aria-sort', async () => {
    const onSortingChange = vi.fn()
    const sorting: SortingState = [{ id: 'name', desc: false }]
    render(<DataTable {...base} data={rows} sorting={sorting} onSortingChange={onSortingChange} />)
    expect(screen.getByRole('columnheader', { name: 'Service' })).toHaveAttribute('aria-sort', 'ascending')
    await userEvent.click(screen.getByRole('button', { name: 'Service' }))
    expect(onSortingChange).toHaveBeenCalledWith([{ id: 'name', desc: true }])
    expect(screen.queryByRole('button', { name: 'Since' })).not.toBeInTheDocument()
  })

  it('has no sort buttons when sorting is not wired', () => {
    render(<DataTable {...base} data={rows} />)
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('moves with j/k and arrows and opens with Enter', async () => {
    const onRowOpen = vi.fn()
    const user = userEvent.setup()
    render(<DataTable {...base} data={rows} onRowOpen={onRowOpen} />)
    const grid = screen.getByRole('grid')
    grid.focus()
    expect(screen.getByRole('row', { selected: true })).toHaveTextContent('Service 0')
    await user.keyboard('j')
    await user.keyboard('{ArrowDown}')
    expect(screen.getByRole('row', { selected: true })).toHaveTextContent('Service 2')
    await user.keyboard('k')
    expect(screen.getByRole('row', { selected: true })).toHaveTextContent('Service 1')
    await user.keyboard('{Enter}')
    expect(onRowOpen).toHaveBeenCalledWith(rows[1])
    await user.keyboard('{End}')
    expect(screen.getByRole('row', { selected: true })).toHaveTextContent('Service 4')
    await user.keyboard('{ArrowDown}')
    expect(screen.getByRole('row', { selected: true })).toHaveTextContent('Service 4')
    expect(grid.getAttribute('aria-activedescendant')).toBe(screen.getByRole('row', { selected: true }).id)
  })

  it('opens a row on a single click only when openOnClick is set', async () => {
    const onRowOpen = vi.fn()
    const user = userEvent.setup()
    const { rerender } = render(<DataTable {...base} data={rows} onRowOpen={onRowOpen} />)
    await user.click(screen.getByText('Service 2'))
    expect(onRowOpen).not.toHaveBeenCalled()
    rerender(<DataTable {...base} data={rows} onRowOpen={onRowOpen} openOnClick />)
    await user.click(screen.getByText('Service 2'))
    expect(onRowOpen).toHaveBeenCalledWith(rows[2])
  })

  it('applies the row height from the density', () => {
    render(<DataTable {...base} rowHeight={48} data={rows} />)
    expect(screen.getByText('Service 0').closest('[role="row"]')).toHaveStyle({ height: '48px' })
  })
})

describe('column widths', () => {
  it('keeps the size as the share of the free width and gives every column a minimum', () => {
    expect(minWidthOf(300)).toBe(180) // 60 % of the size by default
    expect(minWidthOf(60)).toBe(56) // never below 56 px
    expect(minWidthOf(300, 120)).toBe(120) // what the column asks for wins
  })

  it('drops columns in the given order until the rest fit, and only those listed', () => {
    const cols = [
      { id: 'health', min: 100 },
      { id: 'name', min: 200 },
      { id: 'where', min: 150 },
      { id: 'since', min: 60 },
    ]
    expect([...columnsToHide(cols, ['where', 'since'], 1000, 0)]).toEqual([])
    expect([...columnsToHide(cols, ['where', 'since'], 400, 0)]).toEqual(['where'])
    expect([...columnsToHide(cols, ['where', 'since'], 330, 0)]).toEqual(['where', 'since'])
    // 'name' is not listed: a table that is still too narrow scrolls instead of losing it.
    expect([...columnsToHide(cols, ['where', 'since'], 100, 0)]).toEqual(['where', 'since'])
    expect([...columnsToHide(cols, ['where', 'since'], 400, 28)]).toEqual(['where']) // the checkbox column counts
    // Unknown width (no layout): nothing is dropped.
    expect([...columnsToHide(cols, ['where', 'since'], 0, 0)]).toEqual([])
  })
})

describe('DataTable in a narrow window', () => {
  const wide = dataTableColumns<Row>()
  const cols = wide.columns([
    wide.accessor('name', { header: 'Service', size: 300, minSize: 180 }),
    wide.accessor('since', { header: 'Since', size: 100, minSize: 80 }),
    wide.display({ id: 'extra', header: 'Extra', size: 200, minSize: 150, cell: () => 'extra cell' }),
  ])
  const props = { label: 'Services', columns: cols, getRowId: (r: Row) => r.id, rowHeight: 28, hideOrder: ['extra', 'since'] as const }

  /** The grid is `width` px wide: jsdom has no layout, so the measurements are stubbed. */
  function gridWidth(width: number) {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width, height: 100, top: 0, left: 0, right: width, bottom: 100, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(width)
  }
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const rowAt = (grid: HTMLElement, i: number) => {
    const row = within(grid).getAllByRole('row')[i]
    if (!row) throw new Error(`no row ${String(i)}`)
    return row
  }

  it('shows every column when they fit, and a minimum width per column in the grid template', () => {
    gridWidth(900)
    render(<DataTable {...props} data={rows} />)
    const grid = screen.getByRole('grid')
    expect(within(grid).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Service', 'Since', 'Extra'])
    expect(rowAt(grid, 1).getAttribute('style')).toContain('grid-template-columns: minmax(11.25rem, 300fr) minmax(5rem, 100fr) minmax(9.375rem, 200fr)')
  })

  it('drops the columns of hideOrder that do not fit, in the header and in every row', () => {
    gridWidth(300) // 24 px of padding leave 276: the three minimums need 410, without Extra 260
    render(<DataTable {...props} data={rows} />)
    const grid = screen.getByRole('grid')
    expect(within(grid).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Service', 'Since'])
    expect(within(grid).queryByText('extra cell')).not.toBeInTheDocument()
    expect(rowAt(grid, 1).getAttribute('style')).toContain('grid-template-columns: minmax(11.25rem, 300fr) minmax(5rem, 100fr);')
  })

  it('makes the rows as wide as the minimums add up to, so what cannot fit scrolls sideways', () => {
    gridWidth(200)
    render(<DataTable {...props} data={rows} />)
    const header = rowAt(screen.getByRole('grid'), 0)
    // Service alone (11.25 rem = 180 px) plus the 1.5 rem of padding: Since and Extra were dropped, Service is not listed and stays.
    expect(header.getAttribute('style')).toContain('min-width: calc(12.75rem)')
  })

  it('scales the minimum widths with the type size, so the wall density gets wider columns', () => {
    gridWidth(500)
    const { unmount } = render(<DataTable {...props} data={rows} />)
    expect(within(screen.getByRole('grid')).getAllByRole('columnheader')).toHaveLength(3) // 410 px of minimums fit into 476
    unmount()
    document.documentElement.style.fontSize = '24px' // wall: 1.5 x
    try {
      render(<DataTable {...props} data={rows} />)
      expect(within(screen.getByRole('grid')).getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Service', 'Since']) // 615 px do not
    } finally {
      document.documentElement.style.fontSize = ''
    }
  })

  it('keeps every column when the width is not known', () => {
    render(<DataTable {...props} data={rows} />)
    expect(within(screen.getByRole('grid')).getAllByRole('columnheader')).toHaveLength(3)
  })
})

describe('DataTable tooltips for clipped cells', () => {
  function clip(el: HTMLElement, clipped: boolean) {
    Object.defineProperty(el, 'scrollWidth', { configurable: true, value: clipped ? 300 : 100 })
    Object.defineProperty(el, 'clientWidth', { configurable: true, value: 100 })
  }

  it('puts the full text of a clipped cell in its title on hover, and removes it again when it fits', () => {
    render(<DataTable {...base} data={rows.slice(0, 1)} />)
    const cell = screen.getByText('Service 0').closest<HTMLElement>('[role="gridcell"]')
    if (!cell) throw new Error('no cell')
    expect(cell).not.toHaveAttribute('title')
    clip(cell, true)
    fireEvent.mouseEnter(cell)
    expect(cell).toHaveAttribute('title', 'Service 0')
    clip(cell, false)
    fireEvent.mouseEnter(cell)
    expect(cell).not.toHaveAttribute('title')
  })

  it('gives a clipped header its text as a title', () => {
    render(<DataTable {...base} data={rows} />)
    const header = screen.getByRole('columnheader', { name: 'Since' })
    clip(header, true)
    fireEvent.mouseEnter(header)
    expect(header).toHaveAttribute('title', 'Since')
  })

  it('does not touch a cell that has a title of its own', () => {
    const own = dataTableColumns<Row>()
    render(
      <DataTable
        {...base}
        columns={own.columns([own.display({ id: 'n', header: 'N', size: 1, cell: (c) => c.row.original.name })])}
        data={rows.slice(0, 1)}
      />,
    )
    const cell = screen.getByText('Service 0').closest<HTMLElement>('[role="gridcell"]')
    if (!cell) throw new Error('no cell')
    cell.title = 'Own tooltip'
    clip(cell, true)
    fireEvent.mouseEnter(cell)
    expect(cell).toHaveAttribute('title', 'Own tooltip')
  })

  it('finds a clipped child that truncates on its own', () => {
    const own = dataTableColumns<Row>()
    render(
      <DataTable
        {...base}
        columns={own.columns([own.display({ id: 'n', header: 'N', size: 1, cell: (c) => <span className="truncate">{c.row.original.name}</span> })])}
        data={rows.slice(0, 1)}
      />,
    )
    const cell = screen.getByText('Service 0').closest<HTMLElement>('[role="gridcell"]')
    if (!cell) throw new Error('no cell')
    clip(screen.getByText('Service 0'), true)
    fireEvent.mouseEnter(cell)
    expect(cell).toHaveAttribute('title', 'Service 0')
  })
})
