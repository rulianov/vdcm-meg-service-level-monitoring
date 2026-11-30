import type {
  CatalogueGroup,
  MetricEntry,
  MetricPanel,
  MetricSection,
  MetricsEntity,
  ServiceMetricsCatalogue,
  VdcmMetricsCatalogue,
} from '@/api/metrics'
import { protocolName } from '../context'

/*
 * The sections of the Metrics tab (docs/UI_DESIGN.md §4.3). The server describes them (`sections` and `panels` of the
 * catalogue answers, internal/metrics/panels.yaml); this module turns that and the blocks of a service into what the
 * explorer shows: only sections and panels that have data in this service, the blocks behind each, the keys to ask for.
 *
 * `fromGroups` is the adapter for a monitor that does not send descriptors yet: one section per catalogue group, one
 * chart per metric. It is the only place that knows about the old shape.
 */

/** Protocols whose blocks carry connections (callers, clients): their sections open with a roster. */
export const CONNECTION_PROTOCOLS: ReadonlySet<string> = new Set(['srt', 'rist', 'zixi'])

export type SectionDirection = 'in' | 'out' | 'both'

export interface ExplorerSection {
  id: string
  /** What the section is called on the page: `SRT · Input`. */
  title: string
  /** The catalogue's title ("SRT Input Stats"), for the tooltip. */
  catalogueTitle: string
  protocol: string
  direction: SectionDirection | undefined
  order: number
  scope: 'entity' | 'vdcm'
  /** The panels worth drawing (some part has data on some block), in Grafana order. */
  panels: MetricPanel[]
  /** The blocks of the service this section shows (entity scope). */
  blocks: MetricsEntity[]
  blockIds: ReadonlySet<string>
  /** Catalogue keys to ask the store for when the section is open. */
  keys: string[]
  /** Catalogue row of each key (titles of the parts, units). */
  entries: ReadonlyMap<string, MetricEntry>
  /** Opens with a connection roster. */
  connectionType: boolean
  /**
   * Makes sense for what the service's blocks are on the wire (an RTP/FEC section needs a UDP input, an ABR2TS section an ABR2TS
   * input ...). A section that does not waits in the hidden list; "Show all sections" brings it back.
   */
  relevant: boolean
  /** Where it sits in the signal chain: the input side, the output side, or elsewhere (codec, packager, status, host). */
  side: 'in' | 'out' | 'other'
  /**
   * Is the section of the input's own transport (an SRT or ABR2TS section: its protocol is a transport it requires), as against a
   * generic one (TS & CC) or one that merely needs a transport that can carry it (RTP/FEC on a UDP input)?
   */
  specific: boolean
}

export type SectionSide = ExplorerSection['side']

const INPUT_KINDS: ReadonlySet<string> = new Set(['source', 'input_service'])
const OUTPUT_KINDS: ReadonlySet<string> = new Set(['output_ts', 'output_ltts', 'output_service'])

/** The side of the chain a section is on, from the kinds of its blocks (the input wins in a section of both, like RTMP). */
export function sideOf(blocks: readonly MetricsEntity[]): SectionSide {
  if (blocks.some((b) => INPUT_KINDS.has(b.kind))) return 'in'
  if (blocks.some((b) => OUTPUT_KINDS.has(b.kind))) return 'out'
  return 'other'
}

/** Names that read better than the Grafana row title, in the words of the operators. Everything else keeps the catalogue title. */
const NAMES: Readonly<Record<string, string>> = {
  'ts-cc': 'TS & CC',
  'ts-out': 'TS & CC · Output',
  fec: 'FEC',
  'srt-in': 'SRT · Input',
  'srt-out': 'SRT · Output',
  'rist-in': 'RIST · Input',
  'rist-out': 'RIST · Output',
  'zixi-receiver': 'Zixi · Receiver',
  'zixi-feeder': 'Zixi · Feeder',
}

/** Label of a protocol chip. */
const CHIP: Readonly<Record<string, string>> = {
  ts: 'TS',
  fec: 'FEC',
  srt: 'SRT',
  rist: 'RIST',
  zixi: 'Zixi',
  rtmp: 'RTMP',
  abr2ts: 'ABR→TS',
  packager: 'Packager',
  processing: 'Processing',
  scramble: 'Scrambling',
  status: 'Status',
  smpte2022: 'ST 2022',
  smpte2110: 'ST 2110',
  tsohttp: 'TS/HTTP',
  realignment: 'Realignment',
  host: 'Host',
  app: 'Application',
  custom: 'Custom',
}

export const protocolChip = (protocol: string): string => CHIP[protocol] ?? protocolName(protocol)

const offered = (metrics: readonly MetricEntry[], key: string) => metrics.some((m) => m.key === key && m.available !== false)

function make(
  section: MetricSection,
  panels: MetricPanel[],
  blocks: MetricsEntity[],
  entries: ReadonlyMap<string, MetricEntry>,
  placement: { relevant: boolean; ranked: boolean } = { relevant: true, ranked: false },
): ExplorerSection {
  const keys = [...new Set(panels.flatMap((p) => p.parts))]
  return {
    id: section.id,
    title: NAMES[section.id] ?? section.title,
    catalogueTitle: section.title,
    protocol: section.protocol,
    direction: section.direction,
    order: section.order,
    scope: section.scope,
    panels,
    blocks,
    blockIds: new Set(blocks.map((b) => b.entityId)),
    keys,
    entries,
    connectionType: CONNECTION_PROTOCOLS.has(section.protocol),
    relevant: placement.relevant,
    side: placement.ranked ? sideOf(blocks) : 'other',
    specific: (section.requires ?? []).includes(section.protocol),
  }
}

/** Sections of a service, in the server's order. Sections without a drawable panel are left out. */
export function buildServiceSections(catalogue: ServiceMetricsCatalogue, groupTitles: Readonly<Record<string, string>> = {}): ExplorerSection[] {
  const { sections, panels, hops } = catalogue
  const entries = new Map<string, MetricEntry>()
  for (const h of hops) for (const m of h.metrics) if (!entries.has(m.key)) entries.set(m.key, m)
  if (!sections || !panels || panels.length === 0) return fromGroups(catalogue, groupTitles, entries)

  const out: ExplorerSection[] = []
  for (const section of [...sections].sort((a, b) => a.order - b.order)) {
    if (section.scope !== 'entity') continue
    const own = panels.filter((p) => p.section === section.id).sort((a, b) => a.order - b.order)
    const ids = new Set(own.map((p) => p.id))
    // A block belongs to the section when the server lists one of its panels for it (else: by kind).
    const carriers = hops.filter((h) => (h.panelIds ? h.panelIds.some((id) => ids.has(id)) : (section.kinds ?? []).includes(h.entity.kind)))
    // ... and it is a block the section makes sense for when the server lists the panel as relevant (an old server does not say: all are).
    const fitting = carriers.filter((h) => h.relevantPanelIds === undefined || h.relevantPanelIds.some((id) => ids.has(id)))
    // Blocks that fit are the section's; when none does, it is built from the blocks it does not fit, flagged as not relevant.
    const relevant = fitting.length > 0
    const pool = relevant ? fitting : carriers
    const drawn = own.filter((p) => pool.some((h) => p.parts.some((k) => offered(h.metrics, k))))
    if (drawn.length === 0) continue
    const keys = new Set(drawn.flatMap((p) => p.parts))
    const blocks = pool.filter((h) => [...keys].some((k) => offered(h.metrics, k))).map((h) => h.entity)
    out.push(make(section, drawn, blocks, entries, { relevant, ranked: true }))
  }
  return out
}

/** Sections of one vDCM (host and application), in the server's order. */
export function buildVdcmSections(catalogue: VdcmMetricsCatalogue): ExplorerSection[] {
  const entries = new Map<string, MetricEntry>()
  for (const g of catalogue.groups) for (const m of g.metrics) entries.set(m.key, m)
  const { sections, panels } = catalogue
  if (!sections || !panels || panels.length === 0) return fromVdcmGroups(catalogue.groups, entries)
  const out: ExplorerSection[] = []
  for (const section of [...sections].sort((a, b) => a.order - b.order)) {
    if (section.scope !== 'vdcm') continue
    const drawn = panels
      .filter((p) => p.section === section.id)
      .sort((a, b) => a.order - b.order)
      .filter((p) => p.parts.some((k) => entries.get(k)?.available !== false && entries.has(k)))
    if (drawn.length > 0) out.push(make(section, drawn, [], entries))
  }
  return out
}

/** One chart per metric: what a monitor without descriptors offers. */
function groupPanels(group: string, metrics: readonly MetricEntry[]): MetricPanel[] {
  return metrics.map((m, i) => ({
    id: m.key,
    section: `group:${group}`,
    title: m.title,
    parts: [m.key],
    view: m.kind === 'events' ? ('events' as const) : ('line' as const),
    unit: m.unit,
    tier: 'key' as const,
    order: i,
  }))
}

function fromGroups(catalogue: ServiceMetricsCatalogue, titles: Readonly<Record<string, string>>, entries: ReadonlyMap<string, MetricEntry>): ExplorerSection[] {
  const groups: string[] = []
  for (const h of catalogue.hops) for (const m of h.metrics) if (m.available !== false && !groups.includes(m.group)) groups.push(m.group)
  return groups.map((group, i) => {
    const hops = catalogue.hops.filter((h) => h.metrics.some((m) => m.group === group && m.available !== false))
    const metrics = [...new Map(hops.flatMap((h) => h.metrics.filter((m) => m.group === group && m.available !== false)).map((m) => [m.key, m])).values()]
    const title = titles[group] ?? group
    return make({ id: `group:${group}`, title, protocol: group, scope: 'entity', order: i }, groupPanels(group, metrics), hops.map((h) => h.entity), entries)
  })
}

function fromVdcmGroups(groups: readonly CatalogueGroup[], entries: ReadonlyMap<string, MetricEntry>): ExplorerSection[] {
  return groups.flatMap((g, i) => {
    const metrics = g.metrics.filter((m) => m.available !== false)
    return metrics.length === 0 ? [] : [make({ id: `group:${g.key}`, title: g.title, protocol: g.key, scope: 'vdcm', order: i }, groupPanels(g.key, metrics), [], entries)]
  })
}

/** Colour slot of each vDCM, fixed by sorted id, so a device looks the same in the toolbar, the roster and the chart headers. */
export function vdcmSlotsOf(sections: readonly ExplorerSection[]): Map<string, number> {
  const ids = new Set<string>()
  for (const s of sections) for (const b of s.blocks) ids.add(b.vdcmId)
  return new Map([...ids].sort().map((id, i) => [id, i]))
}

/** Devices behind the sections, by name. */
export function devicesOf(sections: readonly ExplorerSection[]): { id: string; name: string }[] {
  const map = new Map<string, string>()
  for (const s of sections) for (const b of s.blocks) map.set(b.vdcmId, b.vdcmName)
  return [...map].map(([id, name]) => ({ id, name })).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
}

/** ":25005" from a block label ("SRT :25005", "UDP 233.31.1.11:50000"), or the whole address when it has a host. */
export function addressOfLabel(label: string): string | undefined {
  const m = /(\d{1,3}(?:\.\d{1,3}){3})?(:\d{2,5})\b/.exec(label)
  return m ? (m[1] ? `${m[1]}${m[2] ?? ''}` : m[2]) : undefined
}
