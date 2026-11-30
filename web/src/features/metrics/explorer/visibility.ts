import { useQuery } from '@tanstack/react-query'
import { metricsCatalogueQuery } from '@/api/metrics'
import { useStoredState } from '@/features/alarmTimeline/storage'
import type { ExplorerSection } from './model'

/*
 * Which sections and charts the Metrics tab shows. Three things hide a chart, none of them touches what the monitor
 * collects: the reader hid it (kept per user and per service or vDCM), the reader switched it off for everyone of their
 * pages in "Metrics display preferences" (kept per user), or the section does not fit what the service is (the RTP/FEC
 * section on an ABR2TS input; decided by the server, see relevance.ts there). An explicit "Unhide" beats the last two.
 * A hidden chart is not queried, because the keys of a section come from the charts that are shown.
 */

/* ---- stored: what the reader hid or unhid on this service or vDCM ---- */

export interface StoredVisibility {
  hiddenSections: string[]
  hiddenPanels: string[]
  /** Explicitly unhidden although the display preferences or the relevance rule would hide them. */
  shownSections: string[]
  shownPanels: string[]
}

export const EMPTY_VISIBILITY: StoredVisibility = { hiddenSections: [], hiddenPanels: [], shownSections: [], shownPanels: [] }

const MAX_IDS = 400
const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const ids = (v: unknown): string[] => (Array.isArray(v) ? [...new Set(v.filter((x): x is string => typeof x === 'string' && x !== '' && x.length < 200))].slice(0, MAX_IDS) : [])

export function parseVisibility(raw: unknown): StoredVisibility {
  if (!isRecord(raw)) return EMPTY_VISIBILITY
  const out = { hiddenSections: ids(raw.hiddenSections), hiddenPanels: ids(raw.hiddenPanels), shownSections: ids(raw.shownSections), shownPanels: ids(raw.shownPanels) }
  return out.hiddenSections.length + out.hiddenPanels.length + out.shownSections.length + out.shownPanels.length === 0 ? EMPTY_VISIBILITY : out
}

export const visibilityKey = (user: string, kind: 'service' | 'vdcm', id: string): string => `vdcm.metricsVisibility.v1.${user}.${kind}.${id}`

export function useStoredVisibility(key: string) {
  return useStoredState<StoredVisibility>(key, parseVisibility, EMPTY_VISIBILITY)
}

const without = (list: readonly string[], id: string) => list.filter((x) => x !== id)
const withId = (list: readonly string[], id: string) => (list.includes(id) ? [...list] : [...list, id].slice(-MAX_IDS))

export const hidePanel = (v: StoredVisibility, id: string): StoredVisibility => ({ ...v, hiddenPanels: withId(v.hiddenPanels, id), shownPanels: without(v.shownPanels, id) })
export const hideSection = (v: StoredVisibility, id: string): StoredVisibility => ({ ...v, hiddenSections: withId(v.hiddenSections, id), shownSections: without(v.shownSections, id) })

/** Unhides what `entry` says; an explicit "shown" is only recorded where the preferences or the relevance rule would hide it again. */
export function unhide(v: StoredVisibility, entry: HiddenEntry): StoredVisibility {
  if (entry.kind === 'section') {
    const next = { ...v, hiddenSections: without(v.hiddenSections, entry.id) }
    return entry.pin ? { ...next, shownSections: withId(next.shownSections, entry.id) } : next
  }
  const next = { ...v, hiddenPanels: without(v.hiddenPanels, entry.id) }
  return entry.pin ? { ...next, shownPanels: withId(next.shownPanels, entry.id) } : next
}

export function unhideAll(v: StoredVisibility, entries: readonly HiddenEntry[]): StoredVisibility {
  let next: StoredVisibility = { ...v, hiddenSections: [], hiddenPanels: [] }
  for (const e of entries) {
    if (!e.pin) continue
    if (e.kind === 'section') next = { ...next, shownSections: withId(next.shownSections, e.id) }
    else next = { ...next, shownPanels: withId(next.shownPanels, e.id) }
  }
  return next.hiddenSections.length + next.hiddenPanels.length + next.shownSections.length + next.shownPanels.length === 0 ? EMPTY_VISIBILITY : next
}

/* ---- stored: the display preferences, for every Metrics page of the user ---- */

export interface MetricsPrefs {
  /** Panel ids the reader switched off: they are not drawn (and so not fetched) on any Metrics page. The data is still collected. */
  disabled: string[]
  /** Panel ids the reader switched on although the administrator hides them by default: the reader's choice wins. */
  enabled?: string[]
}

export const DEFAULT_PREFS: MetricsPrefs = { disabled: [] }

const prefsOf = (disabled: string[], enabled: string[]): MetricsPrefs =>
  disabled.length + enabled.length === 0 ? DEFAULT_PREFS : { disabled, ...(enabled.length > 0 && { enabled }) }

export function parsePrefs(raw: unknown): MetricsPrefs {
  if (!isRecord(raw)) return DEFAULT_PREFS
  const disabled = ids(raw.disabled)
  const enabled = ids(raw.enabled)
  return prefsOf(disabled, enabled)
}

/*
 * The charts switched off for a reader: what he switched off himself, plus what the administrator hides by default
 * (Admin > Metrics > "Charts hidden by default") unless he switched it on. A choice of the reader's own wins over the
 * default; where he made none, the default applies; with no default, nothing is hidden. An id of the default that matches
 * no chart is harmless: it hides nothing.
 */
export function effectiveDisabled(prefs: MetricsPrefs, orgDefault: readonly string[]): string[] {
  const on = new Set(prefs.enabled ?? [])
  const out = new Set<string>(orgDefault.filter((id) => !on.has(id)))
  for (const id of prefs.disabled) out.add(id)
  return [...out]
}

/** The stored choices that give `effective` on top of the default: only the differences from it are kept, so "reset" is the default itself. */
export function prefsFor(effective: readonly string[], orgDefault: readonly string[]): MetricsPrefs {
  const eff = new Set(effective)
  const org = new Set(orgDefault)
  const disabled = [...eff].filter((id) => !org.has(id))
  const enabled = [...org].filter((id) => !eff.has(id))
  return prefsOf(disabled, enabled)
}

const NO_IDS: readonly string[] = []

/** What the administrator hides for everyone who has not chosen (the catalogue answer; every signed-in user reads it). */
export function useOrgDefaultHidden(): readonly string[] {
  const { data } = useQuery({ ...metricsCatalogueQuery(), select: (c) => c.defaultHidden ?? NO_IDS })
  return data ?? NO_IDS
}

export const prefsKey = (user: string): string => `vdcm.metrics.prefs.v1.${user}`

export function useMetricsPrefs(key: string) {
  return useStoredState<MetricsPrefs>(key, parsePrefs, DEFAULT_PREFS)
}

/* ---- resolving ---- */

/** Why something is not on the page: the reader hid it, the display preferences switched it off, the section does not fit the service, no chart of it is left. */
export type HiddenReason = 'user' | 'preference' | 'irrelevant'

export interface HiddenEntry {
  kind: 'section' | 'panel'
  id: string
  title: string
  sectionId: string
  sectionTitle: string
  reason: HiddenReason
  /** Unhiding must be remembered as an explicit "show" because the preferences or the relevance rule would hide it again. */
  pin: boolean
}

export interface VisibilityInput {
  sections: readonly ExplorerSection[]
  stored: StoredVisibility
  /** Panel ids switched off in the display preferences. */
  disabled: ReadonlySet<string>
  /** "Show all sections": sections that do not fit the service are listed too. */
  showAll: boolean
  /** Shown for now only (a search hit, a deep link): `section:<id>` and `panel:<id>`. */
  peek: ReadonlySet<string>
}

export interface Resolved {
  /** The sections to draw, in the given order, each with the charts that are shown. */
  visible: ExplorerSection[]
  /** Everything that is not on the page by default, for the hidden list. */
  hidden: HiddenEntry[]
  /** Entries that are on the page only because of `peek`. */
  peeked: HiddenEntry[]
  /** Why a chart (`<section>|<panel>`) is hidden, for the search palette; peeked ones included. */
  panelReasons: ReadonlyMap<string, HiddenReason>
  /** Why a section is hidden. */
  sectionReasons: ReadonlyMap<string, HiddenReason>
}

export const peekKey = (kind: 'section' | 'panel', id: string): string => `${kind}:${id}`

/** The same section with fewer charts (its keys follow, so what is hidden is not asked for). The same object when nothing is left out. */
export function narrowSection(section: ExplorerSection, keep: ReadonlySet<string>): ExplorerSection {
  const panels = section.panels.filter((p) => keep.has(p.id))
  if (panels.length === section.panels.length) return section
  return { ...section, panels, keys: [...new Set(panels.flatMap((p) => p.parts))] }
}

export function resolveVisibility(input: VisibilityInput): Resolved {
  const { stored, disabled, peek } = input
  const hiddenSections = new Set(stored.hiddenSections)
  const hiddenPanels = new Set(stored.hiddenPanels)
  const shownSections = new Set(stored.shownSections)
  const shownPanels = new Set(stored.shownPanels)
  const visible: ExplorerSection[] = []
  const hidden: HiddenEntry[] = []
  const peeked: HiddenEntry[] = []
  const panelReasons = new Map<string, HiddenReason>()
  const sectionReasons = new Map<string, HiddenReason>()

  for (const section of input.sections) {
    const byUser = hiddenSections.has(section.id)
    const sectionReason: HiddenReason | undefined = byUser ? 'user' : shownSections.has(section.id) ? undefined : !section.relevant && !input.showAll ? 'irrelevant' : undefined
    // Reasons of the charts, whatever the section says (a hidden section's charts can still be found by search).
    const reasons = new Map<string, HiddenReason>()
    for (const p of section.panels) {
      const r: HiddenReason | undefined = hiddenPanels.has(p.id) ? 'user' : shownPanels.has(p.id) ? undefined : disabled.has(p.id) ? 'preference' : undefined
      if (r) reasons.set(p.id, r)
    }
    for (const [id, r] of reasons) panelReasons.set(`${section.id}|${id}`, r)
    if (sectionReason) {
      sectionReasons.set(section.id, sectionReason)
      for (const p of section.panels) if (!reasons.has(p.id)) panelReasons.set(`${section.id}|${p.id}`, sectionReason)
      const entry: HiddenEntry = {
        kind: 'section',
        id: section.id,
        title: section.title,
        sectionId: section.id,
        sectionTitle: section.title,
        reason: sectionReason,
        pin: !section.relevant && !input.showAll,
      }
      hidden.push(entry)
      if (peek.has(peekKey('section', section.id))) peeked.push(entry)
    }

    // Charts: a donut follows the chart it totals; a chart left out by its own flag is listed unless the section is hidden anyway.
    const parentHidden = (id: string): boolean => {
      const panel = section.panels.find((p) => p.id === id)
      return reasons.has(id) && !peek.has(peekKey('panel', id)) && panel !== undefined
    }
    const shown = new Set<string>()
    for (const p of section.panels) {
      const own = reasons.has(p.id) && !peek.has(peekKey('panel', p.id))
      const viaParent = p.view === 'share' && p.of !== undefined && section.panels.some((q) => q.id === p.of) && parentHidden(p.of)
      if (!own && !viaParent) shown.add(p.id)
    }
    for (const p of section.panels) {
      const r = reasons.get(p.id)
      if (!r) continue
      const parentAlsoOut = p.view === 'share' && p.of !== undefined && reasons.has(p.of) && section.panels.some((q) => q.id === p.of)
      if (sectionReason || parentAlsoOut) continue
      const entry: HiddenEntry = { kind: 'panel', id: p.id, title: p.title, sectionId: section.id, sectionTitle: section.title, reason: r, pin: disabled.has(p.id) }
      hidden.push(entry)
      if (peek.has(peekKey('panel', p.id))) peeked.push(entry)
    }

    const sectionShown = !sectionReason || peek.has(peekKey('section', section.id))
    if (sectionShown && shown.size > 0) visible.push(narrowSection(section, shown))
  }
  return { visible, hidden, peeked, panelReasons, sectionReasons }
}
