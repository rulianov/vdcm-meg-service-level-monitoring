/*
 * The device-tag filter as the UI keeps it: a list of TAGS (the API filters by tag, case-insensitively, values ORed),
 * with `none` for the devices that carry no tag at all. An empty list is "All tags". In the URL it is one comma-separated
 * value, `tags=lab,dallas`; tags are free-form text typed on the device form, which splits its own input at commas, so a
 * tag never contains one.
 */

/** `deviceTag=none` in the API: the devices without any tag. Also the value of `tags` for "Untagged". */
export const UNTAGGED = 'none'

/** The URL key. */
export const TAGS_KEY = 'tags'

export interface TagsSearch {
  tags?: string
}

/** Tags are compared the way the server compares them: without regard to case or surrounding spaces. */
export const normalizeTag = (tag: string): string => tag.trim().toLowerCase()

export const sameTag = (a: string, b: string): boolean => normalizeTag(a) === normalizeTag(b)

/** `tags` as written in a URL or stored: one comma-separated string, a list of them, or what the router made of a tag that looks like JSON. */
function pieces(value: unknown): string[] {
  const raw: unknown[] = Array.isArray(value) ? value : [value]
  const out: string[] = []
  for (const item of raw) {
    if (typeof item !== 'string' && typeof item !== 'number' && typeof item !== 'boolean') continue
    out.push(...String(item).split(','))
  }
  return out
}

/**
 * The tags in a `tags` value. The router parses what looks like JSON, so a hand-typed `tags=2026` arrives as a number and
 * `tags=true` as a boolean; both are read, anything else is dropped. Tags are trimmed, repeats (in any case) and empties
 * removed, the first spelling is kept.
 */
export function parseTags(value: unknown): string[] {
  const out: string[] = []
  for (const piece of pieces(value)) {
    const tag = piece.trim()
    if (tag !== '' && !out.some((o) => sameTag(o, tag))) out.push(tag)
  }
  return out
}

/** The value for the URL: absent for "All tags", otherwise the tags joined by commas. */
export function formatTags(tags: readonly string[]): string | undefined {
  const list = parseTags([...tags])
  return list.length === 0 ? undefined : list.join(',')
}

/** Route validation: keeps a usable `tags`, drops the rest. */
export function validateTagsSearch(search: Record<string, unknown>): TagsSearch {
  return { tags: formatTags(parseTags(search[TAGS_KEY])) }
}

/** What the user reads for one tag. */
export const displayTag = (tag: string): string => (tag === UNTAGGED ? 'Untagged' : tag)

/** "All tags", the tag itself, or the first tag and how many more: "lab +1". Fits the pill. */
export function describeSelection(tags: readonly string[]): string {
  const [first] = tags
  if (first === undefined) return 'All tags'
  return tags.length === 1 ? displayTag(first) : `${displayTag(first)} +${tags.length - 1}`
}

/** Every selected tag, for a tooltip: "Lab, Dallas, Untagged". */
export const listSelection = (tags: readonly string[]): string => tags.map(displayTag).join(', ')

/** For titles: up to two tags, then how many more: "Lab, Dallas +1". */
export function titleScope(tags: readonly string[], max = 2): string {
  const shown = tags.slice(0, max).map(displayTag).join(', ')
  return tags.length > max ? `${shown} +${tags.length - max}` : shown
}

/**
 * Whether an object whose devices carry `objectTags` falls inside the selection. Something with no tags is inside only
 * when "Untagged" is selected.
 */
export function isInside(selection: readonly string[], objectTags: readonly string[]): boolean {
  if (selection.length === 0) return true
  if (objectTags.length === 0) return selection.includes(UNTAGGED)
  return objectTags.some((t) => selection.some((s) => sameTag(s, t)))
}

/** The tag as the server spells it (the display spelling of `device-tags`), or the tag as given when it has none. */
export function canonicalTag(tag: string, known: readonly string[]): string {
  return known.find((k) => sameTag(k, tag)) ?? tag
}
