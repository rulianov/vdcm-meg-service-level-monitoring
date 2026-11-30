/*
 * How the text filter of a list page matches (alarms, incidents, services, devices). The text itself is the page's `q`;
 * these two switches sit beside it in the top-bar box and live in the page's URL as well, so a link carries them:
 *
 *   - neither: a substring, anywhere ("ts" is found in "events");
 *   - `qWord`: whole words only, delimited by anything that is not a letter, digit or "_" ("ts" is not found in "events");
 *   - `qRegex`: the text is a regular expression (it wins over `qWord`).
 *
 * Case never matters. The server does the matching (internal/textmatch).
 */

export interface MatchMode {
  qWord?: true
  qRegex?: true
}

const on = (v: unknown): boolean => v === true || v === 'true' || v === '1' || v === 1

/** The mode in a page's URL search (anything that is not on is off; a regular expression wins over whole words). */
export function matchModeOf(search: { qWord?: unknown; qRegex?: unknown }): MatchMode {
  if (on(search.qRegex)) return { qRegex: true }
  return on(search.qWord) ? { qWord: true } : {}
}

/** A short key of the mode, to notice a change. */
export const matchModeKey = (mode: MatchMode): string => (mode.qRegex ? 'regex' : mode.qWord ? 'word' : '')

/** What a list API sends for the mode: the parameters, or nothing when it is a plain substring search. */
export function matchModeParams(mode: MatchMode): { qWord?: string; qRegex?: string } {
  return { ...(mode.qRegex && { qRegex: 'true' }), ...(mode.qWord && !mode.qRegex && { qWord: 'true' }) }
}

/** The same for a filter that is a map of parameter to values (the bulk acknowledge and delete take the list's filter this way). */
export function matchModeArrays(mode: MatchMode): { qWord?: string[]; qRegex?: string[] } {
  return { ...(mode.qRegex && { qRegex: ['true'] }), ...(mode.qWord && !mode.qRegex && { qWord: ['true'] }) }
}

/** The words after the text in a filter summary: `matching “ts”` + this. */
export function describeMode(mode: MatchMode): string {
  return mode.qRegex ? ' as a regular expression' : mode.qWord ? ' as whole words' : ''
}

/**
 * Whether a regular expression is worth sending. The server has the last word (it uses a stricter syntax: no
 * backreferences, no lookaround) and answers a 400 with the reason; this only keeps a half-typed pattern such as
 * `(ab` from being sent on every pause.
 */
export function regexIsValid(text: string): boolean {
  try {
    new RegExp(text, 'i')
    return true
  } catch {
    return false
  }
}
