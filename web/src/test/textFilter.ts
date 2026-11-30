/*
 * The text filter of the fake backends, like the server's (internal/textmatch): a case-insensitive substring by default,
 * `qWord=true` finds whole words, `qRegex=true` reads the text as one pattern.
 */

export interface TextFilter {
  /** A problem for the user ("q is not a valid regular expression: …"), or undefined. */
  problem: string | undefined
  /** `all`: every word of q has to be in the text (alarms, incidents). A quoted name is not a word: see matchesNames. */
  matchesAll: (text: string) => boolean
  /** Alarms and incidents: every quoted name ("Service Loss") has to be exactly one of the candidates, whatever the case. */
  matchesNames: (...candidates: string[]) => boolean
  /** `phrase`: the whole trimmed q is one phrase (services, devices). */
  matchesPhrase: (text: string) => boolean
}

const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
const wordRe = (w: string) => new RegExp(`(^|[^A-Za-z0-9_])${escape(w)}($|[^A-Za-z0-9_])`, 'i')

export function textFilter(query: URLSearchParams): TextFilter {
  const raw = (query.get('q') ?? '').trim()
  const regex = query.get('qRegex') === 'true'
  const word = !regex && query.get('qWord') === 'true'
  let pattern: RegExp | undefined
  let problem: string | undefined
  if (regex && raw !== '') {
    try {
      pattern = new RegExp(raw, 'i')
    } catch (e) {
      problem = `q is not a valid regular expression: ${e instanceof Error ? e.message : 'invalid'}`
    }
  }
  // Quoted names: "Service Loss" is that alarm name, not two words. A regular expression keeps its quotes; a quote never closed is plain.
  const names: string[] = []
  const rest = regex
    ? raw
    : raw.replace(/"([^"]*)"/g, (_m, n: string) => {
        const name = n.trim().replace(/\s+/g, ' ').toLowerCase()
        if (name !== '') names.push(name)
        return ' '
      })
  const words = rest.toLowerCase().split(/\s+/).filter(Boolean)
  return {
    problem,
    matchesNames: (...candidates) => names.every((n) => candidates.some((c) => c.trim().replace(/\s+/g, ' ').toLowerCase() === n)),
    matchesAll: (text) => {
      if (rest.trim() === '') return true
      if (regex) return pattern?.test(text) ?? false
      if (word) return words.every((w) => wordRe(w).test(text))
      const t = text.toLowerCase()
      return words.every((w) => t.includes(w))
    },
    matchesPhrase: (text) => {
      if (raw === '') return true
      if (regex) return pattern?.test(text) ?? false
      if (word) return wordRe(raw).test(text)
      return text.toLowerCase().includes(raw.toLowerCase())
    },
  }
}
