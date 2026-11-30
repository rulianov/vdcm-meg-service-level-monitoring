import { useQuery } from '@tanstack/react-query'
import { useId, useState, type KeyboardEvent, type ReactNode } from 'react'
import { serviceTagsQuery, type ServiceTagCount } from '@/api/serviceTags'
import { cn } from '@/lib/cn'
import { tagKey } from '@/lib/serviceTags'

/** The most suggestions listed at once. */
export const MAX_SUGGESTIONS = 8

/**
 * The known service tags that contain what is typed (case-insensitively), without those already chosen, the most used
 * first (then alphabetically). With nothing typed it is every known tag, so the list can be opened with the arrow keys.
 */
export function suggestTags(known: readonly ServiceTagCount[], taken: readonly string[], typed: string, max = MAX_SUGGESTIONS): ServiceTagCount[] {
  const word = tagKey(typed)
  const chosen = new Set(taken.map(tagKey))
  return known
    .filter((t) => !chosen.has(tagKey(t.tag)) && (word === '' || tagKey(t.tag).includes(word)))
    .sort((a, b) => b.services - a.services || tagKey(a.tag).localeCompare(tagKey(b.tag)))
    .slice(0, max)
}

interface Options {
  /** What is typed in the field. */
  draft: string
  /** The tags already chosen: they are not offered again. */
  taken: readonly string[]
  /** An option was chosen (Enter on the highlighted one, or a click). */
  onPick: (tag: string) => void
  /** Ask the server for the known tags only while this is true (default). */
  enabled?: boolean
}

interface Suggest {
  /** Spread on the text input: the combobox attributes. */
  inputProps: {
    role: 'combobox'
    'aria-autocomplete': 'list'
    'aria-expanded': boolean
    'aria-controls'?: string
    'aria-activedescendant'?: string
  }
  /** Put it right after the input, inside a `relative` wrapper. */
  listbox: ReactNode
  /** Call first in the input's keydown: true when the key was used (arrows, Enter on a highlighted option, Escape on an open list). */
  onKeyDown: (e: KeyboardEvent<HTMLInputElement>) => boolean
  /** Call when the text changes, so the highlight and a closed list start over. */
  typed: () => void
  open: boolean
}

/**
 * Suggestions of the known service tags (`GET /service-tags`) under a text input, as an ARIA combobox: arrow keys move
 * the highlight, Enter picks it, Escape closes the list (and is not used again until it is closed). Free text is never
 * blocked: with nothing highlighted Enter belongs to the caller.
 */
export function useTagSuggest({ draft, taken, onPick, enabled = true }: Options): Suggest {
  const known = useQuery({ ...serviceTagsQuery(), enabled })
  const listId = useId()
  const [active, setActive] = useState(-1)
  const [shut, setShut] = useState(false)
  const [forced, setForced] = useState(false)
  const options = suggestTags(known.data ?? [], taken, draft)
  const open = enabled && !shut && options.length > 0 && (draft.trim() !== '' || forced)
  const current = open && active >= 0 && active < options.length ? options[active] : undefined
  const optionId = (i: number) => `${listId}-${String(i)}`

  const reset = () => {
    setActive(-1)
    setShut(false)
    setForced(false)
  }

  function pick(tag: string) {
    reset()
    onPick(tag)
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>): boolean {
    if (!enabled) return false
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      if (options.length === 0) return false
      e.preventDefault()
      const down = e.key === 'ArrowDown'
      if (!open) {
        setShut(false)
        setForced(true)
        setActive(down ? 0 : options.length - 1)
      } else {
        setActive(down ? (active + 1) % options.length : active <= 0 ? options.length - 1 : active - 1)
      }
      return true
    }
    if (e.key === 'Enter' && current) {
      e.preventDefault()
      pick(current.tag)
      return true
    }
    if (e.key === 'Escape' && open) {
      e.preventDefault()
      e.stopPropagation()
      setShut(true)
      setActive(-1)
      return true
    }
    return false
  }

  const listbox = open ? (
    <ul
      id={listId}
      role="listbox"
      aria-label="Tags other services carry"
      className="absolute left-0 right-0 top-full z-40 mt-1 max-h-60 min-w-48 overflow-auto rounded-card border border-line bg-raised py-1 shadow-raised"
    >
      {options.map((o, i) => (
        <li
          key={o.tag}
          id={optionId(i)}
          role="option"
          aria-selected={i === active}
          className={cn('flex cursor-pointer items-center justify-between gap-3 px-2 py-1 text-data', i === active && 'bg-surface')}
          onMouseEnter={() => {
            setActive(i)
          }}
          // Before the input loses focus: a click on an option must land.
          onMouseDown={(e) => {
            e.preventDefault()
            pick(o.tag)
          }}
        >
          <span className="truncate">{o.tag}</span>
          <span className="num shrink-0 text-fg-2">
            {o.services} {o.services === 1 ? 'service' : 'services'}
          </span>
        </li>
      ))}
    </ul>
  ) : null

  return {
    inputProps: {
      role: 'combobox',
      'aria-autocomplete': 'list',
      'aria-expanded': open,
      ...(open && { 'aria-controls': listId }),
      ...(current && { 'aria-activedescendant': optionId(active) }),
    },
    listbox,
    onKeyDown,
    typed: reset,
    open,
  }
}
