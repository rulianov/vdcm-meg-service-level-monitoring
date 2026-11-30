import { useEffect, useId, useRef, useState } from 'react'
import { matchModeKey, type MatchMode } from '@/lib/matchMode'
import { MatchModeToggles } from './MatchModeToggles'

interface SearchBoxProps {
  /** The committed value (from the URL). */
  value: string
  onCommit: (q: string, mode: MatchMode) => void
  label: string
  placeholder?: string
  /** Values to offer while typing (a native list; anything else can still be typed). */
  suggestions?: readonly string[]
  /** The mode in the page's URL. When it is given, the "whole word" and "regular expression" switches (lib/matchMode.ts) show inside the box, and onCommit hears which are on. */
  mode?: MatchMode
}

/** Free-text search. Commits shortly after typing stops (or on Enter), so each key does not hit the server. */
export function SearchBox({ value, onCommit, label, placeholder, suggestions, mode }: SearchBoxProps) {
  const listId = useId()
  const [draft, setDraft] = useState(value)
  const [seen, setSeen] = useState(value)
  if (value !== seen) {
    // The URL changed from outside (back button, "Clear filters"): follow it.
    setSeen(value)
    setDraft(value)
  }
  // The switches are kept here as well as in the URL, which carries them only together with a text: a switch pressed in an
  // empty box stays pressed for the text that comes next.
  const [local, setLocal] = useState<MatchMode>(mode ?? {})
  const [seenMode, setSeenMode] = useState(matchModeKey(mode ?? {}))
  if (matchModeKey(mode ?? {}) !== seenMode) {
    setSeenMode(matchModeKey(mode ?? {}))
    setLocal(mode ?? {})
  }
  const timer = useRef<number | undefined>(undefined)
  useEffect(
    () => () => {
      window.clearTimeout(timer.current)
    },
    [],
  )

  function schedule(next: string) {
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      onCommit(next.trim(), local)
    }, 300)
  }

  const toggles = mode !== undefined
  const input = (
    <input
      type="search"
      aria-label={label}
      placeholder={placeholder}
      {...(suggestions && suggestions.length > 0 && { list: listId })}
      value={draft}
      onChange={(e) => {
        setDraft(e.target.value)
        schedule(e.target.value)
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          window.clearTimeout(timer.current)
          onCommit(draft.trim(), local)
        }
      }}
      className={`rounded-chip border border-line bg-canvas py-1 pl-2 text-fg placeholder:text-fg-muted ${toggles ? 'w-72 pr-14' : 'w-64 pr-2'}`}
    />
  )

  return (
    <>
      {toggles ? (
        <span className="relative inline-flex">
          {input}
          <MatchModeToggles
            mode={local}
            onChange={(next) => {
              setLocal(next)
              window.clearTimeout(timer.current)
              onCommit(draft.trim(), next)
            }}
            className="absolute top-1/2 right-1 -translate-y-1/2"
          />
        </span>
      ) : (
        input
      )}
      {suggestions && suggestions.length > 0 && (
        <datalist id={listId}>
          {suggestions.map((v) => (
            <option key={v} value={v} />
          ))}
        </datalist>
      )}
    </>
  )
}
