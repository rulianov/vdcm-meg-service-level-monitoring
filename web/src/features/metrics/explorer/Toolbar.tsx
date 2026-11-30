import { EyeOff, ListTree, Search, Settings2, SlidersHorizontal, X } from 'lucide-react'
import { useState, type ReactNode, type RefObject } from 'react'
import { cn } from '@/lib/cn'
import type { SearchItem } from './search'
import { DirectionGlyph } from './parts'

export interface ChipOption {
  id: string
  label: string
  count?: number
  /** CSS colour of the dot (devices). */
  colour?: string
  title?: string
}

export interface ToolbarProps {
  rangeControl: ReactNode
  query: string
  onQuery: (q: string) => void
  searchRef: RefObject<HTMLInputElement | null>
  /** Palette entries for the query, best first. */
  results: readonly SearchItem[]
  onPick: (item: SearchItem) => void
  /** "Unhide" on a palette entry of a hidden chart. */
  onUnhideItem?: (item: SearchItem) => void
  protocols: readonly ChipOption[]
  selectedProtocols: ReadonlySet<string>
  onProtocol: (id: string) => void
  showDirections: boolean
  selectedDirections: ReadonlySet<string>
  onDirection: (id: 'in' | 'out') => void
  devices: readonly ChipOption[]
  selectedDevices: ReadonlySet<string>
  onDevice: (id: string) => void
  problemsOnly: boolean
  onProblemsOnly: () => void
  /** Chips and the toggle that are on. */
  activeFilters: number
  onClearFilters: () => void
  /** Opens the sheet with the outline (below 1280 px, where the rail is not shown). */
  onJump: () => void
  /** Charts and sections that are not on the page; the button jumps to the Hidden list. */
  hiddenCount: number
  onHidden: () => void
  /** Sections that do not fit the service exist: "Show all sections" brings them back. */
  hasIrrelevant: boolean
  showAll: boolean
  onShowAll: () => void
  /** Opens "Metrics display preferences". */
  onPrefs: () => void
  elementRef: RefObject<HTMLDivElement | null>
  searchLabel?: string
}

const chip = 'inline-flex min-h-7 items-center gap-1.5 rounded-chip border px-2 text-data hover:bg-raised focus-visible:outline-2'
const chipState = (on: boolean) => (on ? 'border-accent bg-raised font-semibold' : 'border-line')

function Chips({ label, options, selected, onToggle }: { label: string; options: readonly ChipOption[]; selected: ReadonlySet<string>; onToggle: (id: string) => void }) {
  if (options.length === 0) return null
  return (
    <div role="group" aria-label={label} className="flex flex-wrap items-center gap-1">
      {options.map((o) => (
        <button key={o.id} type="button" aria-pressed={selected.has(o.id)} title={o.title} onClick={() => { onToggle(o.id) }} className={cn(chip, chipState(selected.has(o.id)))}>
          {o.colour && <span aria-hidden="true" className="inline-block size-2 rounded-full" style={{ background: o.colour }} />}
          {o.label}
          {o.count !== undefined && <span className="num text-fg-2">{o.count}</span>}
        </button>
      ))}
    </div>
  )
}

/**
 * The sticky toolbar of the Metrics tab: search (with the palette of matching charts under it), the time range, and the
 * chips that narrow the page: protocol with counts, direction, device, "Problems only". Below 768 px the range and the
 * chips fold behind a "Filters" button, so the bar that stays on screen is one row.
 */
export function Toolbar(props: ToolbarProps) {
  const { searchRef, elementRef, ...p } = props
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [active, setActive] = useState(0)
  const [listOpen, setListOpen] = useState(false)
  const showList = listOpen && p.query.trim() !== '' && p.results.length > 0
  const index = Math.min(active, Math.max(p.results.length - 1, 0))
  const optionId = (i: number) => `metrics-palette-${String(i)}`

  return (
    <div ref={elementRef} data-explorer-toolbar className="sticky -top-4 z-30 -mx-4 flex flex-col gap-2 border-b border-line bg-canvas px-4 pb-2 pt-2">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-0 basis-full md:basis-auto md:flex-1 md:max-w-md">
          <Search aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 size-4 -translate-y-1/2 text-fg-2" />
          <input
            ref={searchRef}
            type="search"
            role="combobox"
            aria-label={p.searchLabel ?? 'Search charts, devices and connections'}
            aria-expanded={showList}
            aria-controls="metrics-palette"
            aria-autocomplete="list"
            {...(showList && { 'aria-activedescendant': optionId(index) })}
            placeholder="Search metrics, devices, connections   ( / )"
            value={p.query}
            onChange={(e) => {
              p.onQuery(e.target.value)
              setActive(0)
              setListOpen(true)
            }}
            onFocus={() => {
              setListOpen(true)
            }}
            onBlur={() => {
              // A click on an entry must land before the list goes.
              window.setTimeout(() => {
                setListOpen(false)
              }, 150)
            }}
            onKeyDown={(e) => {
              if (e.key === 'ArrowDown' && p.results.length > 0) {
                e.preventDefault()
                setListOpen(true)
                setActive((index + 1) % p.results.length)
              } else if (e.key === 'ArrowUp' && p.results.length > 0) {
                e.preventDefault()
                setActive((index - 1 + p.results.length) % p.results.length)
              } else if (e.key === 'Enter') {
                const item = p.results[index]
                if (item && p.query.trim() !== '') {
                  e.preventDefault()
                  p.onPick(item)
                  setListOpen(false)
                  e.currentTarget.blur()
                }
              } else if (e.key === 'Escape') {
                if (showList) setListOpen(false)
                else if (p.query !== '') p.onQuery('')
                else e.currentTarget.blur()
              }
            }}
            className="h-8 w-full rounded-chip border border-line bg-surface pl-8 pr-8 text-fg placeholder:text-fg-muted"
          />
          {p.query !== '' && (
            <button
              type="button"
              aria-label="Clear search"
              className="absolute right-1 top-1/2 inline-flex size-6 -translate-y-1/2 items-center justify-center rounded-chip text-fg-2 hover:bg-raised"
              onClick={() => {
                p.onQuery('')
                searchRef.current?.focus()
              }}
            >
              <X aria-hidden="true" className="size-3.5" />
            </button>
          )}
          {showList && (
            <ul id="metrics-palette" role="listbox" aria-label="Matching charts" className="absolute left-0 right-0 top-full z-40 mt-1 max-h-80 overflow-auto rounded-card border border-line bg-raised py-1 shadow-raised">
              {p.results.map((item, i) => (
                <li
                  key={`${item.sectionId}|${item.panelId}|${item.entityId ?? ''}|${item.connectionKey ?? ''}`}
                  id={optionId(i)}
                  role="option"
                  aria-selected={i === index}
                  className={cn('flex cursor-pointer items-center justify-between px-2 py-1 text-data', i === index && 'bg-surface', item.hidden && 'text-fg-2')}
                  onMouseEnter={() => {
                    setActive(i)
                  }}
                  onMouseDown={(e) => {
                    e.preventDefault()
                    p.onPick(item)
                    setListOpen(false)
                  }}
                >
                  <span className="truncate">{item.label}</span>
                  {item.hidden && p.onUnhideItem && (
                    <button
                      type="button"
                      aria-label={`Unhide ${item.label}`}
                      className="ml-2 shrink-0 rounded-chip border border-line px-1.5 text-fg hover:bg-surface"
                      onMouseDown={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        p.onUnhideItem?.(item)
                        setListOpen(false)
                      }}
                    >
                      Unhide
                    </button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
        <button type="button" className={cn(chip, 'border-line')} onClick={p.onPrefs} title="Choose which charts the Metrics pages show for you. Data is still collected and stored.">
          <Settings2 aria-hidden="true" className="size-4" />
          Display preferences
        </button>
        <button type="button" className={cn(chip, 'border-line xl:hidden')} onClick={p.onJump}>
          <ListTree aria-hidden="true" className="size-4" />
          Jump to
        </button>
        <button type="button" aria-expanded={filtersOpen} aria-controls="metrics-filters" className={cn(chip, 'border-line md:hidden')} onClick={() => { setFiltersOpen((v) => !v) }}>
          <SlidersHorizontal aria-hidden="true" className="size-4" />
          Filters{p.activeFilters > 0 ? ` (${String(p.activeFilters)})` : ''}
        </button>
      </div>
      <div id="metrics-filters" className={cn('flex-col gap-2 md:flex md:flex-row md:flex-wrap md:items-center md:gap-x-5', filtersOpen ? 'flex' : 'hidden')}>
        {p.rangeControl}
        <div className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-1.5">
          <Chips label="Protocol" options={p.protocols} selected={p.selectedProtocols} onToggle={p.onProtocol} />
          {p.showDirections && (
            <div role="group" aria-label="Direction" className="flex items-center gap-1">
              {(['in', 'out'] as const).map((d) => (
                <button key={d} type="button" aria-pressed={p.selectedDirections.has(d)} onClick={() => { p.onDirection(d) }} className={cn(chip, chipState(p.selectedDirections.has(d)))}>
                  <DirectionGlyph direction={d} />
                  {d === 'in' ? 'In' : 'Out'}
                </button>
              ))}
            </div>
          )}
          {p.devices.length > 1 && <Chips label="Device" options={p.devices} selected={p.selectedDevices} onToggle={p.onDevice} />}
          {p.hiddenCount > 0 && (
            <button type="button" aria-label={`Hidden (${String(p.hiddenCount)}), show the list`} className={cn(chip, 'border-line')} title="Charts and sections that are not shown, with Unhide" onClick={p.onHidden}>
              <EyeOff aria-hidden="true" className="size-3.5" />
              Hidden ({p.hiddenCount})
            </button>
          )}
          {p.hasIrrelevant && (
            <button type="button" aria-pressed={p.showAll} className={cn(chip, chipState(p.showAll))} title="Also list the sections that do not fit this service (for example RTP/FEC on an ABR2TS input)" onClick={p.onShowAll}>
              Show all sections
            </button>
          )}
          <button type="button" aria-pressed={p.problemsOnly} title="Hide charts and sections with no events in the range (from the data already loaded)" onClick={p.onProblemsOnly} className={cn(chip, chipState(p.problemsOnly))}>
            Problems only
          </button>
          {p.activeFilters > 0 && (
            <button type="button" className="text-data text-accent underline-offset-2 hover:underline" onClick={p.onClearFilters}>
              Clear filters
            </button>
          )}
        </div>
      </div>
    </div>
  )
}
