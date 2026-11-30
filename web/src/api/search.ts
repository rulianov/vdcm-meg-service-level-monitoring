import { queryOptions } from '@tanstack/react-query'
import { matchModeKey, matchModeParams, type MatchMode } from '@/lib/matchMode'
import { apiFetch } from './client'
import { queryString } from './readApi'

/** Top-bar search (`GET /search`, API_SPEC §3.2a; internal/search). */

export const SEARCH_KINDS = ['service', 'vdcm', 'address', 'alarm'] as const
export type SearchKind = (typeof SEARCH_KINDS)[number]

/** Fewer characters than this return nothing: the server and the UI agree. */
export const SEARCH_MIN_CHARS = 2

/** [start, end) in UTF-16 code units, which is what JavaScript string indexes count. */
export type MarkRange = readonly [number, number]

/** What to highlight in a hit of a whole-word or regular-expression search: the server decides, since its pattern syntax is not the browser's. */
export interface SearchMarks {
  title?: MarkRange[]
  subtitle?: MarkRange[]
  matched?: MarkRange[]
}

export interface SearchItem {
  id: string
  title: string
  subtitle?: string
  /** The field that matched ("name", "TS address", "tag", …). */
  matchedOn: string
  /** The text of that field (shortened around the match). */
  matched?: string
  /** Only in a whole-word or regular-expression search. */
  marks?: SearchMarks
  /** Services and vDCMs. */
  health?: string
  /** Alarms. */
  severity?: string
  /** The ids needed to open the hit. */
  serviceId?: string
  vdcmId?: string
  entityId?: string
}

export interface SearchGroup {
  kind: SearchKind
  /** The true number of hits; `items` holds the best few. */
  total: number
  items: SearchItem[]
}

export interface SearchResponse {
  query: string
  groups: SearchGroup[]
  /** The answer was narrowed by the device-tag filter; `deviceTags` are the tags asked for. */
  filtered?: boolean
  deviceTags?: string[]
  /** How the text was matched, when not as a substring. */
  mode?: 'word' | 'regex'
}

export const SEARCH_LIMIT = 8

export const searchQuery = (q: string, mode: MatchMode = {}) =>
  queryOptions({
    queryKey: ['search', q, matchModeKey(mode)] as const,
    queryFn: ({ signal }) => apiFetch<SearchResponse>(`/search${queryString({ q, ...matchModeParams(mode), limit: String(SEARCH_LIMIT) })}`, { signal }),
    enabled: q.length >= SEARCH_MIN_CHARS,
    staleTime: 15_000,
    retry: false,
  })
