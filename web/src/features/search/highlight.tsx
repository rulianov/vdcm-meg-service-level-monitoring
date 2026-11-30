import type { ReactNode } from 'react'
import type { MarkRange } from '@/api/search'

const markClass = 'rounded-chip bg-accent/25 px-px text-inherit'

/**
 * Text with the matches wrapped in <mark>.
 *
 * With `ranges` (a whole-word or regular-expression search) the server has said what matched, as UTF-16 offsets into
 * `text`; nothing else is marked, and an empty list marks nothing. Without them every case-insensitive occurrence of
 * `query` is marked, and no regular expression is built from it: the query is user text.
 */
export function Highlight({ text, query, ranges }: { text: string; query: string; ranges?: readonly MarkRange[] | undefined }): ReactNode {
  if (ranges !== undefined) {
    const parts: ReactNode[] = []
    let from = 0
    for (const [start, end] of [...ranges].sort((a, b) => a[0] - b[0])) {
      if (start < from || end <= start || end > text.length) continue // overlapping or out of range: skipped
      if (start > from) parts.push(text.slice(from, start))
      parts.push(
        <mark key={start} className={markClass}>
          {text.slice(start, end)}
        </mark>,
      )
      from = end
    }
    if (parts.length === 0) return text
    if (from < text.length) parts.push(text.slice(from))
    return <>{parts}</>
  }
  const q = query.trim().toLowerCase()
  if (q === '') return text
  const lower = text.toLowerCase()
  // Lower-casing can change the length of unusual text: then the offsets do not line up and nothing is marked.
  if (lower.length !== text.length) return text
  const parts: ReactNode[] = []
  let from = 0
  for (let at = lower.indexOf(q); at !== -1; at = lower.indexOf(q, from)) {
    if (at > from) parts.push(text.slice(from, at))
    parts.push(
      <mark key={at} className={markClass}>
        {text.slice(at, at + q.length)}
      </mark>,
    )
    from = at + q.length
  }
  if (parts.length === 0) return text
  if (from < text.length) parts.push(text.slice(from))
  return <>{parts}</>
}
