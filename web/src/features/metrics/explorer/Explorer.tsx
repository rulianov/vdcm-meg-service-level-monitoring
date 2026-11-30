import { ChevronRight } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { MetricsSubject } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { Drawer } from '@/components/ui/Drawer'
import { EmptyState } from '@/components/ui/EmptyState'
import { cn } from '@/lib/cn'
import { parseChartId } from '../chartFocus/ids'
import { seriesVar } from '../chartTheme'
import { FOCUS_MS, scrollToElement } from '../focus'
import { HiddenList, entryKey } from './HiddenList'
import { protocolChip, devicesOf, vdcmSlotsOf, type ExplorerSection } from './model'
import { buildOutline, sectionHasAlarm, sectionHealth, type OutlineNode } from './outline'
import { OutlineTree } from './OutlineRail'
import { deriveSection, type SectionDerived, type UnitModel } from './panelData'
import { PrefsDialog } from './PrefsDialog'
import { orderSections } from './relevance'
import { rankItems, runSearch, sectionItems, words, type SearchItem } from './search'
import { SectionView, type ChartView } from './SectionView'
import { useExplorerStored, useExplorerUrl } from './state'
import type { SummaryApi, SummaryChart } from './summary'
import { Toolbar, type ChipOption } from './Toolbar'
import { useScrollSpy } from './useScrollSpy'
import { useSectionsData, type SectionData } from './useSectionsData'
import { effectiveDisabled, hidePanel, hideSection, peekKey, prefsFor, resolveVisibility, unhide, unhideAll, useMetricsPrefs, useOrgDefaultHidden, useStoredVisibility, type HiddenEntry, type HiddenReason } from './visibility'

export interface ExplorerProps {
  sections: readonly ExplorerSection[]
  /** localStorage key of the reader's choices (`storageKey(user, kind, id)`). */
  storage: string
  /** localStorage key of what the reader hid here (`visibilityKey(user, kind, id)`). */
  visibilityStorage: string
  /** localStorage key of the reader's display preferences, for every Metrics page (`prefsKey(user)`). */
  prefsStorage: string
  subject: (section: ExplorerSection) => MetricsSubject
  view: ChartView
  /** Entity ids with an open alarm: their sections open by default and rise to the top. */
  alarmed: ReadonlySet<string>
  /** The block picked in the Path tab: its sections open by default. */
  selectedId?: string | undefined
  /** What the toolbar shows of the time window (the line that states it); it lives in the sticky toolbar. */
  rangeControl: ReactNode
  /** A note right under the toolbar, above the Summary and the sections (the alarm marker and its "Clear marker"). */
  banner?: ReactNode
  /** The first outline item: chain strip, overview, alarm timeline. A function gets what the explorer knows of hidden overview charts. */
  summary: ReactNode | ((api: SummaryApi) => ReactNode)
  /** The overview charts this service has, for the Hidden list and the preferences. */
  summaryCharts?: readonly SummaryChart[] | undefined
  summaryNote?: string
  /** Shown instead of the sections when there are none. */
  empty: ReactNode
  /** Notes above the sections (the store could not be fully checked). */
  notes?: ReactNode
  /** Waiting for the catalogue. */
  loading?: ReactNode
  reveal?: RevealRequest | undefined
}

/** A click on the signal-chain strip that no overview chart answers: show the chart of this metric for this block. */
export interface RevealRequest {
  token: number
  entityId: string
  /** Metric keys the cell is about, best first; none: the block's first section. */
  metrics: string[]
}

interface Target {
  sectionId: string
  panelId?: string | undefined
  token: number
}

const IDLE_DATA: SectionData = { status: 'idle', series: undefined, step: 60, window: { from: 0, to: 0 }, annotations: [], stale: false, general: [], problems: new Map(), refetch: () => undefined }

/** The value after it has stopped changing for `ms`. */
function useDebounced<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setSettled(value)
    }, ms)
    return () => {
      window.clearTimeout(timer)
    }
  }, [value, ms])
  return settled
}

/** Waits for an element that a state change is about to draw (a few frames), then calls back. */
function whenPresent(find: () => Element | null, then: (el: Element) => void): () => void {
  let frames = 0
  let handle = 0
  const tick = () => {
    const el = find()
    if (el) then(el)
    else if (frames++ < 30) handle = requestAnimationFrame(tick)
  }
  tick()
  return () => {
    cancelAnimationFrame(handle)
  }
}

/** Does `link` (`?m=&dev=&sec=`) name something on the page? A metric key or panel id, the block, the section. */
export function resolveLink(sections: readonly ExplorerSection[], link: { m?: string | undefined; dev?: string | undefined; sec?: string | undefined }): { sectionId: string; panelId?: string } | undefined {
  const pool = link.sec ? sections.filter((s) => s.id === link.sec) : sections
  if (link.m) {
    for (const s of pool) {
      if (link.dev && !s.blockIds.has(link.dev)) continue
      const panel = s.panels.find((p) => p.id === link.m) ?? s.panels.find((p) => p.view !== 'share' && p.parts.includes(link.m ?? ''))
      if (panel) return { sectionId: s.id, panelId: panel.id }
    }
  }
  const first = pool[0]
  return link.sec && first ? { sectionId: first.id } : undefined
}

/**
 * The Metrics tab, rebuilt for finding things (docs/UI_DESIGN.md §4.3): a sticky toolbar (range, search, chips), an outline
 * of the page (a rail from 1280 px, a "Jump to" sheet below), a Summary, and one fold-out section for each protocol and
 * direction with a connection roster and charts that each say what they are. State of the sections and the connection
 * filters is remembered per user; a link can open a chart; closed sections ask the store for nothing.
 */
export function Explorer(props: ExplorerProps) {
  const { sections: all, view, alarmed, selectedId } = props
  const url = useExplorerUrl()
  const [stored, setStored] = useExplorerStored(props.storage)
  // What is on the page: the sections the server built, less what the reader hid, switched off in the preferences, or what does not fit.
  const [vis, setVis] = useStoredVisibility(props.visibilityStorage)
  const [prefs, setPrefs] = useMetricsPrefs(props.prefsStorage)
  const [showAll, setShowAll] = useState(false)
  const [peek, setPeek] = useState<ReadonlySet<string>>(new Set())
  const [prefsOpen, setPrefsOpen] = useState(false)
  const orgHidden = useOrgDefaultHidden()
  const disabledList = useMemo(() => effectiveDisabled(prefs, orgHidden), [prefs, orgHidden])
  const disabled = useMemo(() => new Set(disabledList), [disabledList])
  const resolved = useMemo(() => resolveVisibility({ sections: all, stored: vis, disabled, showAll, peek }), [all, vis, disabled, showAll, peek])
  const sections = resolved.visible
  const visiblePanels = useMemo(() => new Set(sections.flatMap((s) => s.panels.map((p) => `${s.id}|${p.id}`))), [sections])
  // Overview charts have no section: hidden the same way, by `overview:<family>`.
  const summaryCharts = props.summaryCharts
  const overviewReasons = useMemo(() => {
    const out = new Map<string, HiddenReason>()
    for (const c of summaryCharts ?? []) {
      if (vis.hiddenPanels.includes(c.id)) out.set(c.id, 'user')
      else if (!vis.shownPanels.includes(c.id) && disabled.has(c.id)) out.set(c.id, 'preference')
    }
    return out
  }, [summaryCharts, vis, disabled])
  const hiddenEntries = useMemo<HiddenEntry[]>(
    () => [
      ...resolved.hidden,
      ...(summaryCharts ?? []).flatMap((c): HiddenEntry[] => {
        const reason = overviewReasons.get(c.id)
        return reason ? [{ kind: 'panel', id: c.id, title: c.title, sectionId: 'summary', sectionTitle: 'Service overview', reason, pin: disabled.has(c.id) }] : []
      }),
    ],
    [resolved.hidden, summaryCharts, overviewReasons, disabled],
  )
  const peekedKeys = useMemo(() => new Set(resolved.peeked.map(entryKey)), [resolved.peeked])
  const hasIrrelevant = all.some((s) => !s.relevant)
  const hiddenCount = hiddenEntries.length
  const [draft, setDraft] = useState(url.q)
  const [protocols, setProtocols] = useState<ReadonlySet<string>>(new Set())
  const [directions, setDirections] = useState<ReadonlySet<string>>(new Set())
  const [devices, setDevices] = useState<ReadonlySet<string>>(new Set())
  const [problemsOnly, setProblemsOnly] = useState(false)
  // The reader asked to look for connections in every section, which loads them all.
  const [searchAll, setSearchAll] = useState(false)
  const [moreOpen, setMoreOpen] = useState<ReadonlySet<string>>(new Set())
  const [target, setTarget] = useState<Target | undefined>(undefined)
  const [highlight, setHighlight] = useState<{ panelId: string; token: number } | undefined>(undefined)
  const [jumpOpen, setJumpOpen] = useState(false)
  const [toolbarPx, setToolbarPx] = useState(0)
  const rootRef = useRef<HTMLDivElement>(null)
  const toolbarRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)

  // ---- toolbar height: the pinned section headers sit under it
  useEffect(() => {
    const el = toolbarRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const measure = () => {
      setToolbarPx(el.offsetHeight)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => {
      observer.disconnect()
    }
  }, [sections.length])

  // ---- search text -> URL, a moment after typing stops
  const urlQuery = url.q
  const setUrlQuery = url.setQuery
  useEffect(() => {
    if (draft === urlQuery) return
    const timer = window.setTimeout(() => {
      setUrlQuery(draft)
    }, 300)
    return () => {
      window.clearTimeout(timer)
    }
  }, [draft, urlQuery, setUrlQuery])

  const searching = words(draft).length > 0
  if (!searching && searchAll) setSearchAll(false)
  const vdcmSlots = useMemo(() => vdcmSlotsOf(sections), [sections])

  // ---- order: the service's real input first, then the generic input sections, the outputs and the rest (relevance.ts);
  // within a rank an open alarm comes first, then the server's (Grafana) order. Sections that do not fit come last.
  const ordered = useMemo(() => orderSections(sections, (s) => sectionHasAlarm(s, alarmed)), [sections, alarmed])
  const chipVisible = useCallback(
    (s: ExplorerSection) =>
      (protocols.size === 0 || protocols.has(s.protocol)) &&
      (directions.size === 0 || !s.direction || s.direction === 'both' || directions.has(s.direction)) &&
      (devices.size === 0 || s.scope === 'vdcm' || s.blocks.some((b) => devices.has(b.vdcmId))),
    [protocols, directions, devices],
  )
  const shown = useMemo(() => ordered.filter(chipVisible), [ordered, chipVisible])

  // ---- which sections are open
  const defaultOpen = useCallback(
    (s: ExplorerSection) => s.id === ordered[0]?.id || sectionHasAlarm(s, alarmed) || (selectedId !== undefined && s.blockIds.has(selectedId)),
    [ordered, alarmed, selectedId],
  )
  const storedOpen = useCallback((s: ExplorerSection) => stored.open[s.id] ?? defaultOpen(s), [stored.open, defaultOpen])
  // What the search asks the store for follows the text a moment after typing stops, not every key ("c" matches everything).
  const settledDraft = useDebounced(draft, 400)
  const settledSearching = words(settledDraft).length > 0
  const catalogueHits = useMemo(() => runSearch(ordered.flatMap((s) => sectionItems(s, undefined)), settledDraft), [ordered, settledDraft])
  const fetchOpen = useMemo(
    () => new Set(shown.filter((s) => storedOpen(s) || (settledSearching && searching && (searchAll || catalogueHits.sections.has(s.id))) || target?.sectionId === s.id).map((s) => s.id)),
    [shown, storedOpen, settledSearching, searching, searchAll, catalogueHits, target],
  )

  // ---- data of the open sections, and what the charts draw from it
  const data = useSectionsData(sections, fetchOpen, props.subject, view.range)
  const derived = useMemo(() => {
    const out = new Map<string, SectionDerived>()
    for (const s of sections) {
      const d = data.get(s.id) ?? IDLE_DATA
      if (d.status === 'idle') continue
      const options = { vdcmSlots, step: d.step }
      const asked = stored.filter[s.id] ?? null
      let result = deriveSection(s, d.series, { connection: asked, devices }, options)
      // A connection that is gone (the device was reconfigured) filters nothing.
      if (asked !== null && d.status === 'ready' && !result.rows.some((r) => r.key === asked)) result = deriveSection(s, d.series, { connection: null, devices }, options)
      out.set(s.id, result)
    }
    return out
  }, [sections, data, stored.filter, devices, vdcmSlots])
  const filterOf = (s: ExplorerSection): string | null => {
    const key = stored.filter[s.id]
    return key !== undefined && derived.get(s.id)?.rows.some((r) => r.key === key) ? key : null
  }
  const loaded = (s: ExplorerSection): SectionDerived | undefined => (data.get(s.id)?.status === 'ready' ? derived.get(s.id) : undefined)

  // ---- search over the catalogue and the connections that have loaded
  const items = useMemo(() => ordered.flatMap((s) => sectionItems(s, derived.get(s.id)?.rows)), [ordered, derived])
  const hits = useMemo(() => runSearch(items, draft), [items, draft])
  // Search also finds what is hidden: those entries say why and offer "Unhide"; picking one shows it for now.
  const hiddenHits = useMemo(() => {
    if (!searching) return []
    const items = all
      .flatMap((s) => sectionItems(s, undefined))
      .filter((it) => !visiblePanels.has(`${it.sectionId}|${it.panelId}`))
      .map((it): SearchItem => {
        const reason = resolved.panelReasons.get(`${it.sectionId}|${it.panelId}`) ?? 'user'
        return { ...it, hidden: reason, label: `${it.label} (hidden)` }
      })
    return runSearch(items, draft).items
  }, [searching, all, visiblePanels, resolved.panelReasons, draft])
  const palette = useMemo(() => (searching ? rankItems([...hits.items, ...hiddenHits], draft) : []), [searching, hits, hiddenHits, draft])

  // ---- problems only: the sections known to be quiet go; sections nobody opened stay (nothing is known about them)
  const quiet = useCallback(
    (s: ExplorerSection) => {
      const d = loaded(s)
      return d !== undefined && !sectionHasAlarm(s, alarmed) && (d.eventsTotal ?? 0) === 0
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `loaded` reads `data` and `derived`
    [data, derived, alarmed],
  )
  const listed = useMemo(() => (problemsOnly ? shown.filter((s) => !quiet(s)) : shown), [problemsOnly, shown, quiet])
  const hiddenQuiet = shown.length - listed.length

  const isOpen = (s: ExplorerSection) => (searching ? hits.sections.has(s.id) : storedOpen(s))

  // ---- outline
  const outline = useMemo(
    () =>
      buildOutline({
        sections: listed,
        derived: new Map(listed.flatMap((s) => { const d = loaded(s); return d ? [[s.id, d] as const] : [] })),
        alarmed,
        matches: searching ? hits.targets : undefined,
        hasSummary: true,
        hiddenCount,
      }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `loaded` reads `data` and `derived`
    [listed, data, derived, alarmed, searching, hits, hiddenCount],
  )
  const spyIds = useMemo(() => ['summary', ...listed.map((s) => s.id), ...(hiddenCount > 0 ? ['hidden'] : [])], [listed, hiddenCount])
  const spied = useScrollSpy(rootRef, spyIds, toolbarPx + 8)
  const activeId = spied ?? 'summary'
  const dimmed = useMemo(() => (searching ? new Set(listed.filter((s) => !hits.sections.has(s.id)).map((s) => s.id)) : undefined), [searching, listed, hits])

  // ---- moving around
  const open = useCallback(
    (id: string, value: boolean) => {
      setStored((prev) => ({ ...prev, open: { ...prev.open, [id]: value } }))
    },
    [setStored],
  )
  const setFilter = useCallback(
    (id: string, key: string | null) => {
      setStored((prev) => {
        const rest = Object.fromEntries(Object.entries(prev.filter).filter(([k]) => k !== id))
        return { ...prev, filter: key === null ? rest : { ...rest, [id]: key } }
      })
    },
    [setStored],
  )
  const goTo = useCallback(
    (sectionId: string, panelId?: string, opens = true) => {
      if (sectionId !== 'summary' && opens) {
        open(sectionId, true)
        const section = all.find((s) => s.id === sectionId)
        if (panelId && section?.panels.find((p) => p.id === panelId)?.tier === 'more') setMoreOpen((prev) => new Set(prev).add(sectionId))
      }
      setTarget((prev) => ({ sectionId, panelId, token: (prev?.token ?? 0) + 1 }))
    },
    [open, all],
  )
  // A chart that is hidden (a link names it, a search hit) is shown for now: the page asks the store for it and draws it.
  const showForNow = useCallback((sectionId: string, panelId?: string) => {
    const keys = [...(panelId ? [peekKey('panel', panelId)] : []), peekKey('section', sectionId)]
    setPeek((prev) => (keys.every((k) => prev.has(k)) ? prev : new Set([...prev, ...keys])))
  }, [])
  const targetToken = target?.token
  useEffect(() => {
    if (!target) return
    const root = rootRef.current
    if (!root) return
    const find = () =>
      target.panelId ? root.querySelector(`[data-panel="${CSS.escape(target.panelId)}"]`) : root.querySelector(`[data-spy-id="${CSS.escape(target.sectionId)}"]`)
    let timer: number | undefined
    let again: number | undefined
    const stop = whenPresent(find, (el) => {
      scrollToElement(el)
      // The charts above were still loading and have changed height: if it ended up far from the top, go once more.
      again = window.setTimeout(() => {
        const top = el.getBoundingClientRect().top
        if (el.isConnected && (top > window.innerHeight * 0.5 || top < 0)) scrollToElement(el)
      }, 700)
      if (target.panelId) {
        setHighlight({ panelId: target.panelId, token: target.token })
        timer = window.setTimeout(() => { setHighlight(undefined) }, FOCUS_MS)
      }
    })
    return () => {
      stop()
      window.clearTimeout(timer)
      window.clearTimeout(again)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a new token is a new request
  }, [targetToken])

  // A link (`?m=&dev=&sec=`) opens and shows its chart, once (state adjusted while rendering, not in an effect).
  const linkId = `${url.m ?? ''}|${url.dev ?? ''}|${url.sec ?? ''}`
  const [linked, setLinked] = useState('||')
  if (linkId !== linked && all.length > 0) {
    setLinked(linkId)
    const hit = linkId === '||' ? undefined : resolveLink(all, { m: url.m, dev: url.dev, sec: url.sec })
    if (hit) {
      if (!hit.panelId || !visiblePanels.has(`${hit.sectionId}|${hit.panelId}`)) showForNow(hit.sectionId, hit.panelId)
      goTo(hit.sectionId, hit.panelId)
    }
  }

  // An address that names a chart for the focus view (`?focus=panel:<id>`, a reload or a shared link) must have that chart on the page: its
  // section opens, once. Opening the view from a chart already on the page changes the address too, and moves nothing here.
  const [focusSeen, setFocusSeen] = useState(false)
  if (!focusSeen && all.length > 0) {
    setFocusSeen(true)
    const parsed = url.focus === undefined ? undefined : parseChartId(url.focus)
    const hit = parsed?.kind === 'panel' ? resolveLink(all, { m: parsed.panelId }) : undefined
    if (hit) {
      if (!hit.panelId || !visiblePanels.has(`${hit.sectionId}|${hit.panelId}`)) showForNow(hit.sectionId, hit.panelId)
      open(hit.sectionId, true)
      if (hit.panelId && all.find((s) => s.id === hit.sectionId)?.panels.find((p) => p.id === hit.panelId)?.tier === 'more') setMoreOpen((prev) => new Set(prev).add(hit.sectionId))
    }
  }

  // A click on the strip that no overview chart answers.
  const [revealed, setRevealed] = useState<number | undefined>(undefined)
  if (props.reveal && props.reveal.token !== revealed) {
    setRevealed(props.reveal.token)
    const r = props.reveal
    const hit = r.metrics.map((m) => resolveLink(all, { m, dev: r.entityId })).find((h) => h !== undefined)
    const fallback = sections.find((x) => x.blockIds.has(r.entityId))
    if (hit) {
      if (!hit.panelId || !visiblePanels.has(`${hit.sectionId}|${hit.panelId}`)) showForNow(hit.sectionId, hit.panelId)
      goTo(hit.sectionId, hit.panelId)
    } else if (fallback) goTo(fallback.id)
  }

  const pick = (item: SearchItem) => {
    setDraft('')
    url.setQuery('')
    if (item.hidden) showForNow(item.sectionId, item.panelId)
    if (item.connectionKey) setFilter(item.sectionId, item.connectionKey)
    goTo(item.sectionId, item.panelId)
  }

  // ---- hiding and unhiding (kept per user and service; the display preferences are kept per user)
  const hideChart = useCallback(
    (panelId: string) => {
      setVis((v) => hidePanel(v, panelId))
      setPeek((prev) => new Set([...prev].filter((k) => k !== peekKey('panel', panelId))))
    },
    [setVis],
  )
  const hideWholeSection = useCallback(
    (sectionId: string) => {
      setVis((v) => hideSection(v, sectionId))
      setPeek((prev) => new Set([...prev].filter((k) => k !== peekKey('section', sectionId))))
    },
    [setVis],
  )
  const unhideEntry = useCallback(
    (entry: HiddenEntry) => {
      setVis((v) => unhide(v, entry))
      setPeek((prev) => new Set([...prev].filter((k) => k !== entryKey(entry))))
    },
    [setVis],
  )
  const unhideItem = (item: SearchItem) => {
    const entry = hiddenEntries.find((e) => (e.kind === 'panel' ? e.id === item.panelId : e.id === item.sectionId))
      ?? hiddenEntries.find((e) => e.kind === 'section' && e.id === item.sectionId)
    if (entry) unhideEntry(entry)
  }
  const unhideEverything = () => {
    setVis((v) => unhideAll(v, hiddenEntries))
    setPeek(new Set())
  }
  const hiddenOpen = stored.open.hidden ?? false
  const showHidden = () => {
    open('hidden', true)
    goTo('hidden', undefined, false)
  }
  const summaryApi: SummaryApi = {
    hidden: new Set(overviewReasons.keys()),
    hide: hideChart,
    overviewOpen: stored.open.overview ?? true,
    setOverviewOpen: (v) => {
      open('overview', v)
    },
  }
  const select = (node: OutlineNode) => {
    setJumpOpen(false)
    if (node.kind === 'summary') goTo('summary', undefined, false)
    else if (node.kind === 'hidden') showHidden()
    else if (node.kind === 'protocol') {
      const first = node.children[0]
      if (first?.sectionId) goTo(first.sectionId, undefined, false)
    } else if (node.sectionId) {
      // A section row opens the section (the reader asked to go there); a connection row also filters it.
      if (node.kind === 'connection' && node.connectionKey) setFilter(node.sectionId, node.connectionKey)
      goTo(node.sectionId)
    }
  }

  // ---- keys: / and Ctrl+K search, [ and ] walk the sections. The shell's own "/" (global search) is overridden on this tab.
  useEffect(() => {
    const typing = (t: EventTarget | null) => t instanceof HTMLElement && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName) || t.closest('[role="dialog"]') !== null)
    const onKey = (e: KeyboardEvent) => {
      const focusSearch = () => {
        e.preventDefault()
        e.stopImmediatePropagation()
        searchRef.current?.focus()
        searchRef.current?.select()
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        focusSearch()
        return
      }
      if (e.ctrlKey || e.metaKey || e.altKey || typing(e.target)) return
      if (e.key === '/') {
        focusSearch()
        return
      }
      if (e.key === '[' || e.key === ']') {
        const at = spyIds.indexOf(activeId)
        const next = spyIds[Math.min(Math.max(at + (e.key === ']' ? 1 : -1), 0), spyIds.length - 1)]
        if (next !== undefined && next !== activeId) {
          e.preventDefault()
          goTo(next, undefined, false)
        }
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => {
      window.removeEventListener('keydown', onKey, true)
    }
  }, [spyIds, activeId, goTo])

  // ---- toolbar content
  const protocolOptions: ChipOption[] = useMemo(() => {
    const out: ChipOption[] = []
    for (const s of ordered) {
      if (out.some((o) => o.id === s.protocol)) continue
      const blocks = new Set(ordered.filter((o) => o.protocol === s.protocol).flatMap((o) => [...o.blockIds]))
      out.push({ id: s.protocol, label: protocolChip(s.protocol), ...(blocks.size > 0 && { count: blocks.size, title: `${String(blocks.size)} ${blocks.size === 1 ? 'block' : 'blocks'}` }) })
    }
    return out
  }, [ordered])
  const deviceOptions: ChipOption[] = useMemo(
    () => devicesOf(sections).map((d) => ({ id: d.id, label: d.name, colour: seriesVar(vdcmSlots.get(d.id) ?? 0) })),
    [sections, vdcmSlots],
  )
  const toggle = (set: ReadonlySet<string>, id: string, write: (s: ReadonlySet<string>) => void) => {
    const next = new Set(set)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    write(next)
  }
  const activeFilters = protocols.size + directions.size + devices.size + (problemsOnly ? 1 : 0)
  const clearFilters = () => {
    setProtocols(new Set())
    setDirections(new Set())
    setDevices(new Set())
    setProblemsOnly(false)
  }

  const unitsOf = (s: ExplorerSection): { key: UnitModel[]; more: UnitModel[] } => {
    const d = derived.get(s.id)
    if (!d) return { key: [], more: [] }
    const matched = searching ? hits.sections.get(s.id) : undefined
    const wanted = d.units.filter((u) => (matched === undefined || matched.has(u.main.panel.id)) && (!problemsOnly || (u.main.events ?? 0) > 0))
    // A chart found by search is shown, wherever the server filed it.
    return searching ? { key: wanted, more: [] } : { key: wanted.filter((u) => u.main.panel.tier === 'key'), more: wanted.filter((u) => u.main.panel.tier === 'more') }
  }

  const unloaded = sections.filter((s) => data.get(s.id)?.status === 'idle').length
  const offerAll = searching && !searchAll && unloaded > 0
  const nothing = !props.loading && sections.length > 0 && (searching ? hits.sections.size === 0 : listed.length === 0)
  const rail = (
    <OutlineTree nodes={outline} activeId={activeId} {...(dimmed && { dimmed })} onSelect={select} />
  )
  // The Summary is tall: while a search is on it gives way to the results.
  const summaryOpen = (stored.open.summary ?? true) && !searching
  const setSummaryOpen = (v: boolean) => {
    open('summary', v)
  }

  return (
    <div ref={rootRef} className="relative flex flex-col gap-3" style={{ ['--explorer-top' as string]: `${String(toolbarPx)}px` }}>
      {all.length > 0 && (
        <Toolbar
          elementRef={toolbarRef}
          rangeControl={props.rangeControl}
          query={draft}
          onQuery={setDraft}
          searchRef={searchRef}
          results={palette}
          onPick={pick}
          onUnhideItem={unhideItem}
          protocols={protocolOptions}
          selectedProtocols={protocols}
          onProtocol={(id) => { toggle(protocols, id, setProtocols) }}
          showDirections={sections.some((s) => s.direction === 'in' || s.direction === 'out')}
          selectedDirections={directions}
          onDirection={(id) => { toggle(directions, id, setDirections) }}
          devices={deviceOptions}
          selectedDevices={devices}
          onDevice={(id) => { toggle(devices, id, setDevices) }}
          problemsOnly={problemsOnly}
          onProblemsOnly={() => { setProblemsOnly((v) => !v) }}
          activeFilters={activeFilters}
          onClearFilters={clearFilters}
          onJump={() => { setJumpOpen(true) }}
          hiddenCount={hiddenCount}
          onHidden={showHidden}
          hasIrrelevant={hasIrrelevant}
          showAll={showAll}
          onShowAll={() => { setShowAll((v) => !v) }}
          onPrefs={() => { setPrefsOpen(true) }}
        />
      )}
      {all.length === 0 && props.rangeControl}
      {props.banner}
      <div className="xl:grid xl:grid-cols-[16rem_minmax(0,1fr)] xl:items-start xl:gap-5">
        {all.length > 0 && (
          <nav aria-label="Metrics outline" className="sticky top-[calc(var(--explorer-top,0px)-0.5rem)] hidden max-h-[calc(100dvh-var(--explorer-top,0px)-7rem)] overflow-auto xl:block" data-testid="outline-rail">
            {rail}
          </nav>
        )}
        <div className="flex min-w-0 flex-col gap-4">
          <section id="sec-summary" data-spy-id="summary" aria-labelledby="sec-summary-title" className="flex scroll-mt-[calc(var(--explorer-top,0px)+0.5rem)] flex-col gap-3">
            <div className={cn('z-20 flex flex-wrap items-baseline gap-x-3 border-b border-line bg-canvas py-1.5', summaryOpen && 'sticky top-[calc(var(--explorer-top,0px)-1rem)]')}>
              <h2 id="sec-summary-title" className="font-semibold">
                <button type="button" aria-expanded={summaryOpen} aria-controls="sec-summary-body" onClick={() => { setSummaryOpen(!(stored.open.summary ?? true)) }} className="inline-flex min-h-7 items-center gap-1.5 rounded-chip pr-2 hover:bg-raised focus-visible:outline-2">
                  <ChevronRight aria-hidden="true" className={cn('size-4 shrink-0 text-fg-2 transition-transform motion-reduce:transition-none', summaryOpen && 'rotate-90')} />
                  Summary
                </button>
              </h2>
              <span className="text-fg-2">{searching ? 'Folded while you search' : (props.summaryNote ?? 'Signal chain, overview and alarms of the whole range')}</span>
            </div>
            <div id="sec-summary-body" hidden={!summaryOpen} className="flex flex-col gap-4">
              {typeof props.summary === 'function' ? props.summary(summaryApi) : props.summary}
            </div>
          </section>

          {props.notes}
          {props.loading}
          {all.length === 0 && !props.loading && props.empty}
          {all.length > 0 && sections.length === 0 && (
            <EmptyState
              title="Every section is hidden"
              description="What you hid, switched off in the display preferences, or the sections that do not fit this service. Unhide from the list at the end of the page. The data is still collected and stored."
              action={<Button onClick={showHidden}>Show the Hidden list</Button>}
            />
          )}
          {resolved.peeked.length > 0 && (
            <p role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-chip border border-line px-2 py-1 text-data text-fg-2">
              Shown for now, because you asked for {resolved.peeked.length === 1 ? 'it' : 'them'}: {resolved.peeked.map((e) => e.title).join(', ')}.
              <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { resolved.peeked.forEach(unhideEntry) }}>
                Unhide
              </button>
              <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { setPeek(new Set()) }}>
                Hide again
              </button>
            </p>
          )}
          {activeFilters > 0 && sections.length > 0 && hiddenQuiet > 0 && (
            <p role="status" className="text-data text-fg-2">
              Problems only: {hiddenQuiet} quiet {hiddenQuiet === 1 ? 'section is' : 'sections are'} hidden. Sections not opened yet are listed folded, because nothing is known about them.
            </p>
          )}
          {searching && !nothing && offerAll && (
            <p role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-data text-fg-2">
              Connections (callers, clients, addresses) are searched in the sections that have loaded.
              <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { setSearchAll(true) }}>
                Also search the {unloaded} unopened {unloaded === 1 ? 'section' : 'sections'}
              </button>
            </p>
          )}
          {nothing && (
            <EmptyState
              title={searching ? `Nothing matches “${draft.trim()}”` : 'No section matches the filters'}
              description={searching ? 'Search looks at chart titles, protocols, devices and blocks, and at the connections (callers, clients, addresses) of the sections that have loaded.' : 'Clear the chips or the Problems only toggle to see the sections again.'}
              action={
                <div className="flex flex-wrap justify-center gap-2">
                  {offerAll && <Button onClick={() => { setSearchAll(true) }}>Also search the connections of {unloaded} unopened {unloaded === 1 ? 'section' : 'sections'}</Button>}
                <Button
                  onClick={() => {
                    if (searching) {
                      setDraft('')
                      url.setQuery('')
                    } else clearFilters()
                  }}
                >
                  {searching ? 'Clear search' : 'Clear filters'}
                </Button>
                </div>
              }
            />
          )}
          {!nothing &&
            listed.map((s) => {
              const d = data.get(s.id) ?? IDLE_DATA
              const units = unitsOf(s)
              const matchedHere = !searching || hits.sections.has(s.id)
              return (
                <SectionView
                  key={s.id}
                  section={s}
                  open={isOpen(s) && matchedHere}
                  dimmed={!matchedHere}
                  health={sectionHealth(sectionHasAlarm(s, alarmed), loaded(s))}
                  data={d}
                  derived={derived.get(s.id)}
                  filterKey={filterOf(s)}
                  keyUnits={units.key}
                  moreUnits={units.more}
                  moreOpen={moreOpen.has(s.id)}
                  onMore={(v) => {
                    setMoreOpen((prev) => {
                      const next = new Set(prev)
                      if (v) next.add(s.id)
                      else next.delete(s.id)
                      return next
                    })
                  }}
                  onToggle={() => {
                    // While a search is on, the sections it matches stay open; the click is remembered for when it ends.
                    open(s.id, !isOpen(s))
                  }}
                  onFilter={(key) => { setFilter(s.id, key) }}
                  view={view}
                  highlight={highlight && units.key.concat(units.more).some((u) => u.main.panel.id === highlight.panelId) ? highlight.panelId : undefined}
                  problemsOnly={problemsOnly}
                  blocks={s.blocks.length}
                  onHidePanel={hideChart}
                  onHideSection={() => { hideWholeSection(s.id) }}
                />
              )
            })}
          {hiddenCount > 0 && (
            <HiddenList
              entries={hiddenEntries}
              peeked={peekedKeys}
              open={hiddenOpen}
              onToggle={() => { open('hidden', !hiddenOpen) }}
              onUnhide={unhideEntry}
              onUnhideAll={unhideEverything}
              onOpenPrefs={() => { setPrefsOpen(true) }}
              showAll={showAll}
              onShowAll={setShowAll}
              hasIrrelevant={hasIrrelevant}
            />
          )}
        </div>
      </div>
      <PrefsDialog
        open={prefsOpen}
        onOpenChange={setPrefsOpen}
        disabled={disabledList}
        defaults={orgHidden}
        onChange={(next) => {
          setPrefs(prefsFor(next, orgHidden))
        }}
      />
      <Drawer open={jumpOpen} onOpenChange={setJumpOpen} title="Jump to" description="Sections of this tab; pick a connection to filter its section to it.">
        {rail}
      </Drawer>
    </div>
  )
}
