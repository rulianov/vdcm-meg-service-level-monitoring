import { useQuery } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import { Bell, Globe, ListFilter, Network, Radio, Search, Server, X, type LucideIcon } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { ApiError } from '@/api/client'
import { SEARCH_MIN_CHARS, searchQuery, type SearchGroup, type SearchItem, type SearchKind } from '@/api/search'
import { MatchModeToggles } from '@/components/ui/MatchModeToggles'
import { StateBadge } from '@/components/ui/StateBadge'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { Button } from '@/components/ui/Button'
import { asHealth } from '@/domain/health'
import { asSeverity } from '@/domain/severity'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { describeMode, matchModeKey, matchModeOf, regexIsValid, type MatchMode } from '@/lib/matchMode'
import { SEARCH_INPUT_ID } from '@/app/shortcuts'
import { useTagActions, useTagFilter } from '@/features/deviceTags'
import { Highlight } from './highlight'
import { useMatchCount } from './matchCount'
import { filterTextOf, searchContextOf } from './searchContext'
import { KIND_LABEL, targetOf, type SearchTarget } from './targets'
import { useDebouncedValue } from './useDebouncedValue'

const KIND_ICON: Record<SearchKind, LucideIcon> = { service: Radio, vdcm: Server, address: Network, alarm: Bell }

/** One row of the flat list the arrow keys walk: a hit, or the closing "See all services" row. */
type Option = { id: string; kind: SearchKind; item: SearchItem } | { id: string; kind: 'all' }

interface GlobalSearchProps {
  /** How long typing must pause before the server is asked. */
  debounceMs?: number
  /** How long typing must pause before a list page is filtered by it. */
  filterMs?: number
}

/**
 * The top-bar search. On a list page (alarms, services, vDCMs) it filters that list in place: the text goes into the
 * page's `q` URL parameter, the box shows the number of matches and a clear button, and "Search everywhere" turns it
 * into the global search for one go. Everywhere else it is an ARIA combobox with a grouped listbox popover. Focus
 * stays in the input and the highlighted row is announced through aria-activedescendant. `/` focuses it
 * (app/shortcuts.ts).
 */
export function GlobalSearch({ debounceMs = 200, filterMs = 300 }: GlobalSearchProps) {
  const navigate = useNavigate()
  const tagFilter = useTagFilter()
  const showAllDevices = useTagActions().clear
  const location = useRouterState({ select: (state) => state.location })
  const context = searchContextOf(location.pathname, location.search)
  const urlQuery = context ? filterTextOf(location.search) : ''
  const urlMode = matchModeOf(location.search)
  // The switches are kept here as well as in the URL: the URL carries them only together with a text, and a switch pressed
  // in an empty box has to stay pressed for the text that comes next.
  const [mode, setMode] = useState<MatchMode>(urlMode)
  const [seenMode, setSeenMode] = useState(matchModeKey(urlMode))
  if (seenMode !== matchModeKey(urlMode)) {
    setSeenMode(matchModeKey(urlMode))
    setMode(urlMode)
  }
  const matches = useMatchCount()
  const uid = useId()
  const listId = `${uid}-list`
  const optionId = (n: number) => `${uid}-opt-${String(n)}`
  const rootRef = useRef<HTMLDivElement>(null)

  const [draft, setDraft] = useState(urlQuery)
  const [open, setOpen] = useState(false)
  // A list page's search can be turned into the global one for a single search.
  const [everywhere, setEverywhere] = useState(false)
  const filtering = context !== null && !everywhere
  const filterTimer = useRef<number | undefined>(undefined)
  // A filter still waiting for its pause belongs to the page it was typed on: leaving the page (or the app) drops it.
  const filterPage = context?.to
  useEffect(
    () => () => {
      window.clearTimeout(filterTimer.current)
    },
    [filterPage],
  )
  // The box follows the page: another page starts over, and a change of the filter from outside (back button, "Clear
  // filters") is shown. The text being typed is left alone while it is what the URL holds, trimmed.
  const [seen, setSeen] = useState({ to: context?.to ?? '', q: urlQuery })
  if (seen.to !== (context?.to ?? '') || seen.q !== urlQuery) {
    const pageChanged = seen.to !== (context?.to ?? '')
    setSeen({ to: context?.to ?? '', q: urlQuery })
    if (pageChanged) {
      setEverywhere(false)
      setOpen(false)
      setDraft(urlQuery)
      // The URL carries the switches only with a text: without one the box keeps its own.
      if (urlQuery !== '') setMode(urlMode)
    } else if (filtering && urlQuery !== draft.trim()) {
      setDraft(urlQuery)
    }
  }
  // The highlighted row belongs to the results it was picked in: a new term starts without one.
  const [highlight, setHighlight] = useState<{ term: string; index: number }>({ term: '', index: -1 })

  const text = draft.trim()
  const badPattern = mode.qRegex === true && text !== '' && !regexIsValid(text)
  // A pattern costs the database more than a word, so it is asked for after a longer pause.
  const term = useDebouncedValue(filtering ? '' : text, mode.qRegex ? Math.max(debounceMs, 400) : debounceMs)
  const search = useQuery(searchQuery(badPattern ? '' : term, mode))
  const settled = !filtering && !badPattern && text === term && text.length >= SEARCH_MIN_CHARS
  const groups: SearchGroup[] = settled && search.data ? search.data.groups : []

  const options: Option[] = []
  for (const g of groups) for (const item of g.items) options.push({ id: `${g.kind}:${item.id}`, kind: g.kind, item })
  if (settled && search.data) options.push({ id: 'all', kind: 'all' })

  const active = highlight.term === term && highlight.index < options.length ? highlight.index : -1
  const showPopover = !filtering && open && text.length > 0
  const hasListbox = showPopover && settled && search.data !== undefined

  function close(clear: boolean) {
    setOpen(false)
    setHighlight({ term, index: -1 })
    if (clear) setDraft('')
    setEverywhere(false)
  }

  /**
   * Writes the text into the filter of the page on screen, with the way it is matched. A regular expression that does
   * not parse is not sent: the box says so instead, and the list keeps showing the last good filter.
   */
  function applyFilter(value: string, as: MatchMode = mode) {
    window.clearTimeout(filterTimer.current)
    if (!context) return
    const q = value.trim()
    if (as.qRegex && q !== '' && !regexIsValid(q)) return
    void navigate({
      to: context.to,
      search: ((previous: Record<string, unknown>) => ({
        ...previous,
        q: q === '' ? undefined : q,
        qWord: q !== '' && as.qWord ? true : undefined,
        qRegex: q !== '' && as.qRegex ? true : undefined,
      })) as never,
      replace: true,
    })
  }

  function onType(value: string) {
    setDraft(value)
    if (filtering) {
      window.clearTimeout(filterTimer.current)
      filterTimer.current = window.setTimeout(() => {
        applyFilter(value)
      }, filterMs)
    } else {
      setOpen(true)
    }
  }

  /** Back from "Search everywhere" without choosing: the box shows the page's filter again. */
  function leaveEverywhere() {
    setOpen(false)
    setEverywhere(false)
    setDraft(urlQuery)
  }

  function go(target: SearchTarget | 'services') {
    close(true)
    ;document.getElementById(SEARCH_INPUT_ID)?.blur()
    if (target === 'services') void navigate({ to: '/services', search: { q: text, ...mode } })
    else if (target.to === '/alarms') void navigate({ to: '/alarms', search: target.search })
    else if (target.to === '/devices/$id') void navigate({ to: '/devices/$id', params: target.params })
    else void navigate({ to: '/services/$id', params: target.params })
  }

  function choose(option: Option) {
    go(option.kind === 'all' ? 'services' : targetOf(option.kind, option.item))
  }

  function move(step: 1 | -1) {
    if (!open) setOpen(true)
    if (options.length === 0) return
    const from = active === -1 ? (step === 1 ? -1 : options.length) : active
    const next = (from + step + options.length) % options.length
    setHighlight({ term, index: next })
    const el = document.getElementById(optionId(next))
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest' })
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (filtering) {
      if (e.key === 'Enter') {
        e.preventDefault()
        applyFilter(draft)
      } else if (e.key === 'Escape' && draft !== '') {
        e.preventDefault()
        setDraft('')
        applyFilter('')
      }
      return
    }
    if (e.key === 'Escape' && everywhere) {
      e.preventDefault()
      leaveEverywhere()
      return
    }
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        move(1)
        break
      case 'ArrowUp':
        e.preventDefault()
        move(-1)
        break
      case 'Enter': {
        e.preventDefault()
        const option = active >= 0 ? options[active] : undefined
        if (option) choose(option)
        else if (text !== '') go('services')
        break
      }
      case 'Escape':
        // Close and clear in one go; with nothing typed the key goes on to whoever else listens.
        if (open || draft !== '') {
          e.preventDefault()
          close(true)
        }
        break
    }
  }

  // Index of the first option of each group in the flat list.
  const firstOf = groups.map((_, i) => groups.slice(0, i).reduce((n, g) => n + g.items.length, 0))
  return (
    <div
      ref={rootRef}
      className="order-last w-full basis-full md:relative md:order-none md:mx-auto md:max-w-xl md:min-w-0 md:basis-auto"
      onBlur={(e) => {
        if (rootRef.current?.contains(e.relatedTarget)) return
        setOpen(false)
        if (everywhere) leaveEverywhere()
      }}
    >
      <div className="flex items-center gap-2">
        <div className="relative min-w-0 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-2 size-4 -translate-y-1/2 text-fg-2" aria-hidden="true" />
          <input
            id={SEARCH_INPUT_ID}
            type="search"
            {...(filtering
              ? { 'aria-label': context.label, enterKeyHint: 'search' as const }
              : {
                  role: 'combobox',
                  'aria-label': 'Search services, devices, addresses, alarms',
                  'aria-expanded': showPopover,
                  'aria-controls': hasListbox ? listId : undefined,
                  'aria-autocomplete': 'list' as const,
                  'aria-activedescendant': active >= 0 ? optionId(active) : undefined,
                })}
            aria-keyshortcuts="/"
            aria-invalid={badPattern || undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder={filtering ? `${context.label}${context.exactNames ? ' or "exact name"' : ''}…   ( / )` : 'Search services, devices, alarms…   ( / )'}
            title={filtering && context.exactNames ? 'Every word has to match. A name in quotes, for example "Service Loss", matches exactly that name (any case), not names that only contain it.' : undefined}
            maxLength={120}
            value={draft}
            onChange={(e) => {
              onType(e.target.value)
            }}
            onFocus={() => {
              if (!filtering) setOpen(true)
            }}
            onKeyDown={onKeyDown}
            className={cn(
              'w-full min-w-0 rounded-chip border bg-canvas py-1 pl-8 text-fg placeholder:text-fg-2 [&::-webkit-search-cancel-button]:hidden',
              filtering ? 'pr-44' : 'pr-16',
              badPattern ? 'border-state-alarm' : filtering && urlQuery !== '' ? 'border-accent' : 'border-line',
            )}
          />
          <span className="absolute top-1/2 right-1 flex -translate-y-1/2 items-center gap-1">
            {filtering && draft !== '' && (
              <span role="status" aria-live="polite" className={cn('num text-data whitespace-nowrap', badPattern ? 'text-state-alarm' : 'text-fg-2')}>
                {badPattern
                  ? 'Not a valid pattern'
                  : draft.trim() !== urlQuery
                    ? 'Filtering…'
                    : matches?.total === undefined
                      ? ''
                      : `${formatCount(matches.total)} ${matches.noun}`}
              </span>
            )}
            <MatchModeToggles
              mode={mode}
              onChange={(next) => {
                setMode(next)
                if (filtering) applyFilter(draft, next)
                else document.getElementById(SEARCH_INPUT_ID)?.focus() // the results below follow the switch
              }}
            />
            {filtering && draft !== '' && (
              <button
                type="button"
                aria-label={`Clear ${context.label.toLowerCase()}`}
                onClick={() => {
                  setDraft('')
                  applyFilter('')
                  document.getElementById(SEARCH_INPUT_ID)?.focus()
                }}
                className="inline-flex size-5 items-center justify-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg"
              >
                <X className="size-3.5" aria-hidden="true" />
              </button>
            )}
          </span>
        </div>
        {context && (
          <button
            type="button"
            aria-pressed={everywhere}
            title={everywhere ? `Back to filtering ${context.noun}` : 'Search services, devices and alarms, not only this list'}
            onClick={() => {
              if (everywhere) {
                setEverywhere(false)
                setOpen(false)
                applyFilter(draft)
              } else {
                window.clearTimeout(filterTimer.current)
                setEverywhere(true)
                setOpen(true)
                document.getElementById(SEARCH_INPUT_ID)?.focus()
              }
            }}
            className="inline-flex shrink-0 items-center gap-1.5 rounded-chip border border-line bg-surface px-2 py-1 whitespace-nowrap hover:bg-raised aria-pressed:border-accent"
          >
            {everywhere ? <ListFilter className="size-4" aria-hidden="true" /> : <Globe className="size-4" aria-hidden="true" />}
            <span className="max-md:sr-only">{everywhere ? `Filter ${context.noun}` : 'Search everywhere'}</span>
          </button>
        )}
      </div>

      {showPopover && (
        <div
          data-testid="search-popover"
          className="absolute inset-x-2 top-full z-30 mt-1 max-h-[70vh] overflow-auto rounded-card border border-line bg-surface shadow-raised md:inset-x-0"
        >
          {text.length < SEARCH_MIN_CHARS ? (
            <p role="status" className="px-3 py-2 text-fg-2">
              Type at least {SEARCH_MIN_CHARS} characters.
            </p>
          ) : badPattern ? (
            <p role="status" className="px-3 py-2 text-state-alarm">
              Not a valid pattern.
            </p>
          ) : !settled || search.isPending ? (
            <p role="status" className="px-3 py-2 text-fg-2">
              Searching…
            </p>
          ) : search.isError && search.error instanceof ApiError && search.error.status === 400 ? (
            // The text is the problem, not the server: its reason, and no Retry, which would ask the same again.
            <p role="alert" className="px-3 py-2 text-state-alarm">
              {search.error.message}
            </p>
          ) : search.isError ? (
            <div role="alert" className="flex items-center justify-between gap-3 px-3 py-2">
              <span className="min-w-0 text-fg">Search failed: {search.error.message}</span>
              <Button
                className="shrink-0"
                onMouseDown={(e) => {
                  e.preventDefault()
                }}
                onClick={() => void search.refetch()}
              >
                Retry
              </Button>
            </div>
          ) : (
            <>
              {groups.length === 0 && (
                <p role="status" className="px-3 py-2 text-fg-2">
                  No match for “{term}”{describeMode(mode)}{search.data.filtered ? ` in ${tagFilter.scope}` : ''}
                </p>
              )}
              <ul id={listId} role="listbox" aria-label="Search results" className="py-1">
                {groups.map((g, gi) => (
                  <li key={g.kind} role="presentation">
                    <ul role="group" aria-labelledby={`${uid}-g-${g.kind}`}>
                      <li id={`${uid}-g-${g.kind}`} role="presentation" className="px-3 pt-2 pb-1 text-label font-semibold tracking-wide text-fg-2 uppercase">
                        {KIND_LABEL[g.kind]}
                        <span className="num ml-2 font-normal normal-case">
                          {g.total > g.items.length ? `${String(g.items.length)} of ${String(g.total)}` : g.total}
                        </span>
                      </li>
                      {g.items.map((item, ii) => {
                        const n = (firstOf[gi] ?? 0) + ii
                        return (
                          <ResultRow
                            key={item.id}
                            id={optionId(n)}
                            kind={g.kind}
                            item={item}
                            query={term}
                            patternMode={mode.qWord === true || mode.qRegex === true}
                            active={n === active}
                            onHover={() => {
                              setHighlight({ term, index: n })
                            }}
                            onChoose={() => {
                              go(targetOf(g.kind, item))
                            }}
                          />
                        )
                      })}
                    </ul>
                  </li>
                ))}
                {/* eslint-disable-next-line jsx-a11y/click-events-have-key-events -- options are driven from the combobox input (aria-activedescendant) and never take focus */}
                <li
                  id={optionId(options.length - 1)}
                  role="option"
                  aria-selected={active === options.length - 1}
                  onMouseDown={(e) => {
                    e.preventDefault()
                  }}
                  onMouseMove={() => {
                    setHighlight({ term, index: options.length - 1 })
                  }}
                  onClick={() => {
                    go('services')
                  }}
                  className={cn(
                    'cursor-pointer border-t border-line px-3 py-2 text-fg-2',
                    active === options.length - 1 && 'bg-raised text-fg shadow-[inset_2px_0_0_var(--color-accent)]',
                  )}
                >
                  See all services matching “{term}”{describeMode(mode)}
                </li>
              </ul>
              {search.data.filtered && (
                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-3 py-2 text-fg-2">
                  <span>Only {tagFilter.scope} are searched.</span>
                  <Button
                    onMouseDown={(e) => {
                      e.preventDefault() // keep the focus in the box, or the results close
                    }}
                    onClick={showAllDevices}
                  >
                    Search all devices
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  )
}

interface ResultRowProps {
  id: string
  kind: SearchKind
  item: SearchItem
  query: string
  /** A whole-word or regular-expression search: what to mark comes from the server. */
  patternMode: boolean
  active: boolean
  onHover: () => void
  onChoose: () => void
}

function ResultRow({ id, kind, item, query, patternMode, active, onHover, onChoose }: ResultRowProps) {
  const Icon = KIND_ICON[kind]
  const showMatch = item.matchedOn !== 'name' && item.matched !== undefined && item.matched !== item.title
  return (
    // eslint-disable-next-line jsx-a11y/click-events-have-key-events -- options are driven from the combobox input (aria-activedescendant) and never take focus
    <li
      id={id}
      role="option"
      aria-selected={active}
      onMouseDown={(e) => {
        e.preventDefault() // keep the focus in the input
      }}
      onMouseMove={onHover}
      onClick={onChoose}
      className={cn('flex cursor-pointer items-start gap-2 px-3 py-1.5', active && 'bg-raised shadow-[inset_2px_0_0_var(--color-accent)]')}
    >
      <Icon className="mt-0.5 size-4 shrink-0 text-fg-2" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium text-fg">
          <Highlight text={item.title} query={query} ranges={patternMode ? (item.marks?.title ?? []) : undefined} />
        </span>
        {item.subtitle && (
          <span className="block truncate text-data text-fg-2">
            <span className="sr-only">, </span>
            <Highlight text={item.subtitle} query={query} ranges={patternMode ? (item.marks?.subtitle ?? []) : undefined} />
          </span>
        )}
        {showMatch && (
          <span className="block truncate text-data text-fg-2">
            <span className="sr-only">, </span>
            {item.matchedOn}: <Highlight text={item.matched ?? ''} query={query} ranges={patternMode ? (item.marks?.matched ?? []) : undefined} />
          </span>
        )}
      </span>
      {item.health && <StateBadge state={asHealth(item.health)} className="shrink-0" />}
      {item.severity && <SeverityChip severity={asSeverity(item.severity)} className="shrink-0" />}
    </li>
  )
}
