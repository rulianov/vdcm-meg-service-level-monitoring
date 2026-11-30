import { useCallback, useEffect, useRef, useState } from 'react'
import { DEFAULT_SELECTION, GROUP_BYS, type GroupBy, type Selection } from './model'

/*
 * What a user chose on the alarm graphs is remembered in the browser (localStorage), per user and per
 * subject. Storage can be missing or throw (private windows, blocked site data, a full quota) and can hold
 * anything: every read and write is guarded, a stored value is validated field by field, and the graphs work
 * the same without it.
 */

export type LaneMode = 'alarm' | 'group'

/** The alarm timeline view: how lanes are grouped, one lane per alarm or per group, and the picked alarms and groups. */
export interface TimelineView {
  groupBy: GroupBy
  laneMode: LaneMode
  selection: Selection
}

export const DEFAULT_VIEW: TimelineView = { groupBy: 'category', laneMode: 'alarm', selection: DEFAULT_SELECTION }

/** The P1/P2/P3 graph view: alarms left out of the graph, by chip key (see etr.ts). */
export interface EtrView {
  hidden: string[]
}

export const DEFAULT_ETR_VIEW: EtrView = { hidden: [] }

const PREFIX = 'vdcm.alarmTimeline.v1.'

export const storageKeyFor = (user: string, kind: string, subject: string, part: string): string =>
  `${PREFIX}${user}.${kind}.${subject}.${part}`

const isString = (v: unknown): v is string => typeof v === 'string'
const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

/** At most this many picked entries are read back: storage is not trusted to be small. */
const MAX_PICKS = 500

export function parseView(raw: unknown): TimelineView {
  if (!isRecord(raw)) return DEFAULT_VIEW
  const groupBy = GROUP_BYS.find((g) => g.id === raw.groupBy)?.id ?? DEFAULT_VIEW.groupBy
  const laneMode: LaneMode = raw.laneMode === 'group' ? 'group' : 'alarm'
  const sel = isRecord(raw.selection) ? raw.selection : {}
  const alarms = (Array.isArray(sel.alarms) ? sel.alarms : [])
    .filter(isRecord)
    .filter((a): a is Record<string, unknown> & { key: string; label: string } => isString(a.key) && isString(a.label))
    .slice(0, MAX_PICKS)
    .map((a) => ({ key: a.key, label: a.label }))
  const groups = (Array.isArray(sel.groups) ? sel.groups : [])
    .filter(isRecord)
    .flatMap((g) => {
      const by = GROUP_BYS.find((x) => x.id === g.by)?.id
      return by && isString(g.key) && isString(g.label) ? [{ by, key: g.key, label: g.label }] : []
    })
    .slice(0, MAX_PICKS)
  return { groupBy, laneMode, selection: { custom: sel.custom === true, alarms, groups } }
}

export function parseEtrView(raw: unknown): EtrView {
  if (!isRecord(raw) || !Array.isArray(raw.hidden)) return DEFAULT_ETR_VIEW
  return { hidden: raw.hidden.filter(isString).slice(0, MAX_PICKS) }
}

export function readStored<T>(key: string, parse: (raw: unknown) => T, fallback: T): T {
  try {
    const text = localStorage.getItem(key)
    if (text === null) return fallback
    return parse(JSON.parse(text))
  } catch {
    return fallback
  }
}

export function writeStored(key: string, value: unknown): void {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {
    /* storage unavailable or full: the choice holds for this visit only */
  }
}

/**
 * State that is remembered under `key`. A new key (another user or subject) loads that key's value; changes
 * are written after the render. The first value is the stored one, so there is no flash of the default view.
 */
export function useStoredState<T>(key: string, parse: (raw: unknown) => T, fallback: T): [T, (next: T | ((prev: T) => T)) => void] {
  const [state, setState] = useState(() => ({ key, value: readStored(key, parse, fallback) }))
  let current = state
  if (state.key !== key) {
    current = { key, value: readStored(key, parse, fallback) }
    setState(current)
  }
  const dirty = useRef(false)
  useEffect(() => {
    if (dirty.current) writeStored(current.key, current.value)
    dirty.current = false
  }, [current.key, current.value])
  const set = useCallback((next: T | ((prev: T) => T)) => {
    dirty.current = true
    setState((s) => ({ key: s.key, value: typeof next === 'function' ? (next as (prev: T) => T)(s.value) : next }))
  }, [])
  return [current.value, set]
}
