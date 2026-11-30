import { useLocation, useNavigate, useSearch } from '@tanstack/react-router'
import { useCallback } from 'react'
import { useStoredState } from '@/features/alarmTimeline/storage'

/*
 * What the reader chose on the Metrics tab is kept in the browser, per user and per service (or vDCM): which sections
 * are open or folded, and which connection each section is filtered to. Storage can be missing, full or hold anything:
 * reads and writes are guarded in `useStoredState`, and every field is validated here. What belongs in a link (the
 * search text, a chart to open) lives in the URL instead.
 */

export interface ExplorerStored {
  /** Section id -> the reader's choice. A section without an entry follows the default (first, alarmed, picked in Path). */
  open: Record<string, boolean>
  /** Section id -> connection key its charts are filtered to. */
  filter: Record<string, string>
}

export const EMPTY_STORED: ExplorerStored = { open: {}, filter: {} }

const MAX_ENTRIES = 300
const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

export function parseStored(raw: unknown): ExplorerStored {
  if (!isRecord(raw)) return EMPTY_STORED
  const open: Record<string, boolean> = {}
  const filter: Record<string, string> = {}
  if (isRecord(raw.open)) for (const [k, v] of Object.entries(raw.open).slice(0, MAX_ENTRIES)) if (typeof v === 'boolean') open[k] = v
  if (isRecord(raw.filter)) for (const [k, v] of Object.entries(raw.filter).slice(0, MAX_ENTRIES)) if (typeof v === 'string' && v !== '' && v.length < 500) filter[k] = v
  return { open, filter }
}

export const storageKey = (user: string, kind: 'service' | 'vdcm', id: string): string => `vdcm.metricsExplorer.v1.${user}.${kind}.${id}`

export function useExplorerStored(key: string) {
  return useStoredState<ExplorerStored>(key, parseStored, EMPTY_STORED)
}

/** The parts of the address the Metrics tab reads and writes (`?m=&dev=&q=&sec=` and `#section`). */
export interface ExplorerUrl {
  m: string | undefined
  dev: string | undefined
  q: string
  /** Section of a deep link: `?sec=` or `#section`. */
  sec: string | undefined
  /** The chart the address asks to show in the focus view (`?focus=`, features/metrics/chartFocus). */
  focus: string | undefined
  setQuery: (q: string) => void
}

const text = (v: unknown): string | undefined => (typeof v === 'string' && v !== '' ? v : undefined)

export function useExplorerUrl(): ExplorerUrl {
  const search = useSearch({ strict: false })
  const hash = useLocation({ select: (l) => l.hash })
  const navigate = useNavigate()
  const setQuery = useCallback(
    (q: string) => {
      void navigate({ search: ((prev: Record<string, unknown>) => ({ ...prev, q: q === '' ? undefined : q })) as never, replace: true })
    },
    [navigate],
  )
  return { m: text(search.m), dev: text(search.dev), q: text(search.q) ?? '', sec: text(search.sec) ?? text(hash.replace(/^#/, '')), focus: text(search.focus), setQuery }
}
