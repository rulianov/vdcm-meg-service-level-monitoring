import type { MetricPanel, MetricsSeries } from '@/api/metrics'
import { seriesVar } from '../chartTheme'
import { connectionColours, connectionOf } from '../connections'
import { deriveContext, type ChartContextInfo } from '../context'
import type { ChartOverlay, ChartThreshold, ChartView } from '../MetricChart'
import { buildRoster, type RosterRow } from '../roster'
import { eventsSummary, toChartSeries, type ChartSeries, type ToChartSeriesOptions } from '../series'
import type { StateBarKind } from '../StateBar'
import { ECMG_PROXY, EMMG_PROXY, PACKAGER_ALARM, RUNNING, SCRAMBLING_SETTING, TIME_SYNC, UP_DOWN, ZIXI_SOURCE, type StateMap } from '../states'
import { addressOfLabel, type ExplorerSection } from './model'

/*
 * From the series a section loaded to what its charts draw: filtered by the section's connection and the toolbar's
 * devices, named and coloured alike in every chart of the section, with the context line each chart carries. Pure, so
 * the colour consistency and the filters are tested without a page.
 */

export interface SectionFilters {
  /** Connection key the section's charts are filtered to. */
  connection: string | null
  /** Devices (vDCM ids) chosen in the toolbar; empty is all of them. */
  devices: ReadonlySet<string>
}

export const NO_FILTERS: SectionFilters = { connection: null, devices: new Set() }

export interface PanelModel {
  panel: MetricPanel
  series: ChartSeries[]
  context: ChartContextInfo
  /** Events in the range for events panels, else null. */
  events: number | null
  view: ChartView
  states?: StateMap
  barKind?: StateBarKind
  yMin?: number
  /** Descriptor fields the chart understands: Grafana's max, thresholds, help text, axis title, second-axis parts and dot drawing. */
  yMax?: number
  thresholds?: ChartThreshold[]
  description?: string
  axisLabel?: string
  overlays?: ChartOverlay[]
  /** Catalogue keys drawn as stacked areas (descriptor `stack`). */
  stack?: string[]
  draw?: 'line' | 'points'
  /** Lines carry connections, so a click on a legend entry can filter the section. */
  connected: boolean
}

/** A chart with the donuts that total it. */
export interface UnitModel {
  main: PanelModel
  shares: PanelModel[]
}

export interface SectionDerived {
  /** Every connection of the section (not narrowed by the connection filter, so the roster keeps all its rows). */
  rows: RosterRow[]
  colours: ReadonlyMap<string, string>
  units: UnitModel[]
  /** Events over all events charts of the section (devices filter applied), null while there is no data. */
  eventsTotal: number | null
  /** Blocks and devices that have lines in the section. */
  blocks: number
  devices: number
}

/** Legend names Grafana gives to the parts of a multi-part chart where the catalogue title would be longer (the codec limiter: `processing.*` on a service, `codec.*` on a vDCM). */
const PART_LABELS: Readonly<Record<string, string>> = {
  throttle: 'EncLimiter',
  lt_delay: 'ltdelay',
  // The CPU charts: the bands are named by their mode alone, the total and the core count by what they are.
  cpu_active: '',
  cpu_busy: 'Total in use',
  cpu_cores: 'Cores of the device',
  load_cores: 'CPU cores',
}
const partLabel = (key: string, title: string | undefined): string => PART_LABELS[key.slice(key.lastIndexOf('.') + 1)] ?? title ?? key

const SECONDS = new Set(['s', 'ms', 'us', 'min', 'h'])

/**
 * The CPU modes from the bottom of a stack to its top: what the machine does for the applications first (user, system),
 * then what waits or serves hardware (nice, iowait, irq, softirq), steal (time the hypervisor took) on top.
 */
export const CPU_MODE_ORDER = ['user', 'system', 'nice', 'iowait', 'irq', 'softirq', 'steal']

/** The line of a reference (the number of cores): thin, dashed, neutral, so it reads as a limit and not as data. */
export const REFERENCE_STYLE = { colour: 'var(--text-secondary)', style: { dash: [6, 4], width: 1.5 } } as const

/** The total line over a stack: the neutral strong colour, so it is not mistaken for one of the bands. */
export const TOTAL_COLOUR = 'var(--text-primary)'

/**
 * Lines of a panel with a `stack` and a `reference`, in the order the chart wants: first what is no stack (the total), then
 * the reference lines, then the bands from the top of the stack down (the chart stacks in series order, the first line on
 * top); a band of a mode takes the colour of its place in `CPU_MODE_ORDER`, so a mode keeps its colour whatever else is shown.
 * Reference and total lines get their look here. Pure; the lines are changed in place.
 */
export function arrangeLines(lines: ChartSeries[], panel: Pick<MetricPanel, 'stack' | 'reference'>): ChartSeries[] {
  const stack = new Set(panel.stack ?? [])
  const reference = new Set(panel.reference ?? [])
  if (stack.size === 0 && reference.size === 0) return lines
  const isStack = (l: ChartSeries) => l.metric !== undefined && stack.has(l.metric)
  const isRef = (l: ChartSeries) => l.metric !== undefined && reference.has(l.metric)
  const rank = (l: ChartSeries) => {
    const i = CPU_MODE_ORDER.indexOf(l.labels?.mode ?? '')
    return i < 0 ? CPU_MODE_ORDER.length : i
  }
  for (const l of lines) {
    if (isRef(l)) Object.assign(l, { colour: REFERENCE_STYLE.colour, style: { ...REFERENCE_STYLE.style } })
    else if (isStack(l)) Object.assign(l, { colour: seriesVar(rank(l)), style: { width: 1 } })
    else if (stack.size > 0) Object.assign(l, { colour: TOTAL_COLOUR, style: { width: 2.5 } })
  }
  const plain = lines.filter((l) => !isStack(l) && !isRef(l))
  const refs = lines.filter(isRef)
  const bands = lines.filter(isStack).sort((a, b) => rank(b) - rank(a) || a.label.localeCompare(b.label))
  return [...plain, ...refs, ...bands]
}

/**
 * The chart lines of one panel from the series of its parts: named (several parts: by part and series), arranged (stack, references)
 * and coloured as the descriptor says. `titleOf` gives the catalogue title of a part. Shared by the explorer and by the compact
 * CPU charts of the device pages, so a panel reads alike wherever it is drawn.
 */
export function panelLines(
  panel: MetricPanel,
  series: readonly MetricsSeries[],
  titleOf: (key: string) => string | undefined,
  scopeLabel?: string,
  options: Pick<ToChartSeriesOptions, 'colours'> = {},
): ChartSeries[] {
  const parts = new Set(panel.parts)
  const raw = series.filter((s) => parts.has(s.metric))
  const partLabels = panel.parts.length > 1 ? Object.fromEntries(panel.parts.map((k) => [k, partLabel(k, titleOf(k))])) : undefined
  const lines = toChartSeries(raw, panel.title, scopeLabel, { ...options, ...(partLabels && { partLabels }) })
  // A part with no label of its own would read "EncLimiter · <chart title>": the part name says enough.
  for (const l of lines) if (partLabels && l.label.endsWith(` · ${panel.title}`)) l.label = l.label.slice(0, -(panel.title.length + 3))
  return arrangeLines(lines, panel)
}

/** The descriptor fields a chart understands, as MetricChart props: Grafana's min, max, thresholds, help text, axis title, second-axis parts, stack and dot drawing. */
export function descriptorProps(panel: MetricPanel): Pick<PanelModel, 'yMin' | 'yMax' | 'thresholds' | 'description' | 'axisLabel' | 'overlays' | 'stack' | 'draw'> {
  return {
    ...(panel.min !== undefined && { yMin: panel.min }),
    ...(panel.max !== undefined && { yMax: panel.max }),
    ...(panel.thresholds && panel.thresholds.length > 0 && { thresholds: panel.thresholds }),
    ...(panel.description && { description: panel.description }),
    ...(panel.axisLabel && { axisLabel: panel.axisLabel }),
    ...(panel.overlays && panel.overlays.length > 0 && { overlays: panel.overlays.map((o): ChartOverlay => ({ metric: o.part, draw: o.draw, unit: o.unit, axisLabel: o.axisLabel })) }),
    ...(panel.stack && panel.stack.length > 0 && { stack: panel.stack }),
    ...(panel.draw === 'points' && { draw: 'points' as const }),
  }
}

/** Up/down for a connection flag, main/backup for a source selection. */
/** The state words of a panel: its own where 0 and 1 do not mean Down and Up, Up/Down for a connection or interface. */
const STATES_OF_PART: Readonly<Record<string, StateMap>> = {
  'packager.alarmed': PACKAGER_ALARM,
  'host.time_sync': TIME_SYNC,
  'app.heartbeat': RUNNING,
  'scramble.ecmg_status': ECMG_PROXY,
  'scramble.emmg_status': EMMG_PROXY,
  'output.scrambling': SCRAMBLING_SETTING,
  'zixi.source_selection': ZIXI_SOURCE,
}

export const statesFor = (panel: MetricPanel): StateMap => {
  for (const p of panel.parts) {
    const own = STATES_OF_PART[p]
    if (own) return own
  }
  return UP_DOWN
}
/** A bar of a time ("Up Time") or of a state ("Connection Up"). */
export const barKindFor = (panel: MetricPanel): StateBarKind => (SECONDS.has(panel.unit) ? 'duration' : 'state')

/** Sums the series that share the slice key `by` (entity and/or labels): the Grafana "X / TS" pies total a counter by block, TS, PID. */
export function mergeShare(series: readonly MetricsSeries[], by: readonly string[]): MetricsSeries[] {
  const groups = new Map<string, { first: MetricsSeries; labels: Record<string, string>; sums: Map<number, number> }>()
  const labelBys = by.filter((b) => b !== 'entity')
  for (const s of series) {
    const labels: Record<string, string> = {}
    for (const b of labelBys) {
      const v = s.labels[b]
      if (v !== undefined && v !== '') labels[b] = v
    }
    const key = [by.includes('entity') ? (s.entity?.entityId ?? '') : '', ...labelBys.map((b) => labels[b] ?? '')].join('|')
    let g = groups.get(key)
    if (!g) {
      g = { first: s, labels, sums: new Map() }
      groups.set(key, g)
    }
    for (const [t, v] of s.points) if (v !== null && Number.isFinite(v)) g.sums.set(t, (g.sums.get(t) ?? 0) + v)
  }
  return [...groups.values()].map((g) => ({
    ...g.first,
    labels: g.labels,
    points: [...g.sums].sort((a, b) => a[0] - b[0]).map(([t, v]): [number, number] => [t, v]),
  }))
}

/** The series of a section narrowed by the toolbar's devices. */
const byDevice = (series: readonly MetricsSeries[], devices: ReadonlySet<string>) =>
  devices.size === 0 ? series : series.filter((s) => !s.entity || devices.has(s.entity.vdcmId))

/** `device › block` for lines that have no connection name, when a chart holds several blocks. */
function blockLabel(line: ChartSeries, title: string): string {
  const src = line.source
  if (!src?.entityLabel || line.connection) return line.label
  const place = `${src.vdcmName} › ${src.entityLabel}`
  return line.label === title ? place : `${place} · ${line.label}`
}

export interface DeriveOptions {
  /** Colour slot of each vDCM (`vdcmSlotsOf`). */
  vdcmSlots: ReadonlyMap<string, number>
  step: number
}

export function deriveSection(section: ExplorerSection, series: readonly MetricsSeries[] | undefined, filters: SectionFilters, options: DeriveOptions): SectionDerived {
  const all = byDevice(series ?? [], filters.devices)
  // Colours from every connection of the section, so a filter does not move them.
  const colours = connectionColours((series ?? []).flatMap((s) => connectionOf(s)?.key ?? []))
  const rows = buildRoster(all, {
    colours,
    step: options.step,
    addressOf: (_id, c) => addressOfLabel(c.block),
  })
  const narrowed = filters.connection === null ? all : all.filter((s) => {
    const c = connectionOf(s)
    return !c || c.key === filters.connection
  })
  const scopeLabel = section.scope === 'vdcm' ? section.title : undefined
  const slotOf = (vdcmId: string | undefined) => (vdcmId === undefined ? undefined : seriesVar(options.vdcmSlots.get(vdcmId) ?? 0))

  const build = (panel: MetricPanel, mergedBy?: readonly string[]): PanelModel => {
    const parts = new Set(panel.parts)
    let raw = narrowed.filter((s) => parts.has(s.metric))
    if (mergedBy) raw = mergeShare(raw, mergedBy)
    const lines = panelLines(panel, raw, (k) => section.entries.get(k)?.title, scopeLabel, { colours })
    const blocks = new Set(lines.map((l) => l.source?.entityLabel ?? ''))
    const many = blocks.size > 1
    for (const l of lines) if (mergedBy || many) l.label = blockLabel(l, panel.title)
    const info: ChartContextInfo = deriveContext(lines)
    info.protocol = section.protocol
    if (section.direction === 'in' || section.direction === 'out') info.direction = section.direction
    const vdcmId = lines.find((l) => l.source)?.source?.vdcmId
    const colour = info.device !== undefined ? slotOf(vdcmId) : undefined
    if (colour) info.deviceColour = colour
    const events = panel.view === 'events' ? lines.reduce((sum, l) => sum + eventsSummary(l.points).total, 0) : null
    return {
      panel,
      series: lines,
      context: info,
      events,
      view: panel.view,
      ...(panel.view === 'state' && { states: statesFor(panel) }),
      ...(panel.view === 'bar' && { barKind: barKindFor(panel) }),
      ...descriptorProps(panel),
      connected: lines.some((l) => l.connection),
    }
  }

  const byId = new Map(section.panels.map((p) => [p.id, p]))
  const sharesOf = (id: string) => section.panels.filter((p) => p.view === 'share' && p.of === id)
  const placed = new Set<string>()
  const units: UnitModel[] = []
  for (const panel of section.panels) {
    if (panel.view === 'share') continue
    const shares = sharesOf(panel.id)
    for (const s of shares) placed.add(s.id)
    units.push({ main: build(panel), shares: shares.map((s) => build(s, s.by ?? ['entity'])) })
  }
  // A donut whose events chart is not drawn stands alone.
  for (const panel of section.panels) if (panel.view === 'share' && !placed.has(panel.id) && !(panel.of && byId.has(panel.of))) units.push({ main: build(panel, panel.by ?? ['entity']), shares: [] })

  // Health: the events of every events chart, not narrowed by the connection filter.
  const eventMetrics = new Set(section.panels.filter((p) => p.view === 'events').flatMap((p) => p.parts))
  const counted = all.filter((s) => eventMetrics.has(s.metric))
  const eventsTotal = counted.length === 0 ? null : counted.reduce((sum, s) => sum + eventsSummary(s.points).total, 0)
  return {
    rows,
    colours,
    units,
    eventsTotal,
    blocks: new Set(all.map((s) => s.entity?.entityId ?? s.vdcm?.vdcmId)).size,
    devices: new Set(all.map((s) => s.entity?.vdcmId ?? s.vdcm?.vdcmId)).size,
  }
}
