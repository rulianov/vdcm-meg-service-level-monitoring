/*
 * Service tags as the server keeps them (PATCH /services/{id} `tags`): each tag is trimmed with its inner runs of spaces
 * collapsed to one, empties are dropped, repeats in any case are dropped (the first spelling stays), and a service has at
 * most 20 tags of at most 40 characters. The editor applies the same rules before it sends, so what is shown is what is
 * stored, and the limits are said inline instead of by a 400.
 */

export const SERVICE_TAG_LIMITS = { perService: 20, length: 40 } as const

/** The tag as stored: trimmed, inner whitespace collapsed to single spaces. */
export const cleanTag = (tag: string): string => tag.trim().replace(/\s+/g, ' ')

/** Tags are the same tag without regard to case. */
export const tagKey = (tag: string): string => cleanTag(tag).toLowerCase()

/** Characters as a person counts them (a code point is one), as the server does. */
export const tagLength = (tag: string): number => Array.from(tag).length

export const sameServiceTag = (a: string, b: string): boolean => tagKey(a) === tagKey(b)

/** Clean, drop empties and repeats in any case; the first spelling is kept. */
export function normaliseTags(tags: readonly string[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of tags) {
    const tag = cleanTag(raw)
    if (tag === '' || seen.has(tagKey(tag))) continue
    seen.add(tagKey(tag))
    out.push(tag)
  }
  return out
}

export const tooLongText = (tag: string): string =>
  `A tag is at most ${String(SERVICE_TAG_LIMITS.length)} characters; “${tag.length > 24 ? `${tag.slice(0, 24)}…` : tag}” has ${String(tagLength(tag))}.`

export const tooManyText = `A service has at most ${String(SERVICE_TAG_LIMITS.perService)} tags. Remove one to add another.`

/** Why this list cannot be saved, or null. */
export function tagsProblem(tags: readonly string[]): string | null {
  const clean = normaliseTags(tags)
  if (clean.length > SERVICE_TAG_LIMITS.perService) return tooManyText
  const long = clean.find((t) => tagLength(t) > SERVICE_TAG_LIMITS.length)
  return long === undefined ? null : tooLongText(long)
}

export type AddResult = { tags: string[] } | { problem: string }

/** `current` plus the typed `raw`: unchanged when it is empty or already there, a problem when it breaks a limit. */
export function addTag(current: readonly string[], raw: string): AddResult {
  const tag = cleanTag(raw)
  if (tag === '' || current.some((t) => sameServiceTag(t, tag))) return { tags: [...current] }
  if (tagLength(tag) > SERVICE_TAG_LIMITS.length) return { problem: tooLongText(tag) }
  if (current.length >= SERVICE_TAG_LIMITS.perService) return { problem: tooManyText }
  return { tags: [...current, tag] }
}

/** The same two lists, in the same order and spelling. */
export const sameTagList = (a: readonly string[], b: readonly string[]): boolean => a.length === b.length && a.every((t, i) => t === b[i])
