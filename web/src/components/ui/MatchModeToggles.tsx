import { Regex, WholeWord } from 'lucide-react'
import { cn } from '@/lib/cn'
import type { MatchMode } from '@/lib/matchMode'

interface MatchModeTogglesProps {
  mode: MatchMode
  onChange: (next: MatchMode) => void
  className?: string
}

const base =
  'inline-flex size-5 items-center justify-center rounded-chip border border-transparent text-fg-2 hover:bg-raised hover:text-fg aria-pressed:border-accent aria-pressed:bg-raised aria-pressed:text-fg'

/**
 * Two switches for a text filter: "whole word" and "regular expression" (lib/matchMode.ts). Neither on is a plain
 * substring search; case never matters. A regular expression writes its own boundaries, so it takes over from whole word.
 */
export function MatchModeToggles({ mode, onChange, className }: MatchModeTogglesProps) {
  return (
    <span role="group" aria-label="How the text is matched" className={cn('inline-flex items-center gap-0.5', className)}>
      <button
        type="button"
        aria-pressed={mode.qWord === true}
        aria-label="Match whole words"
        title="Match whole words only: “ts” finds “TS 233.1.1.1” but not “events”. Case is ignored."
        disabled={mode.qRegex === true}
        onClick={() => {
          onChange(mode.qWord ? {} : { qWord: true })
        }}
        className={cn(base, 'disabled:opacity-40')}
      >
        <WholeWord className="size-4" aria-hidden="true" />
      </button>
      <button
        type="button"
        aria-pressed={mode.qRegex === true}
        aria-label="Use regular expression"
        title="Use a regular expression, for example ^ESPORT|loss$ or \bts\b (\b is a word boundary). Case is ignored."
        onClick={() => {
          onChange(mode.qRegex ? {} : { qRegex: true })
        }}
        className={base}
      >
        <Regex className="size-4" aria-hidden="true" />
      </button>
    </span>
  )
}
