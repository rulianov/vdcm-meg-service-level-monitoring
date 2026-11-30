import type { MetricsEntity } from '@/api/metrics'
import { protocolCode, protocolName } from '../context'
import type { RosterRow } from '../roster'
import { protocolChip, type ExplorerSection } from './model'
import type { HiddenReason } from './visibility'

/*
 * Search over what the page can offer: metric titles, protocol, direction, section, device name, block (which carries the
 * TS id and the address), and, as the charts load, the connections (SRT config, client name, IP). The first level comes
 * from the catalogue alone; connection rows are added for the sections that have loaded. Every word of the query must
 * occur in the same candidate (a chart of a block or of a connection), in any order.
 */

export interface SearchItem {
  sectionId: string
  panelId: string
  /** Metric key the deep link names (`?m=`). */
  metric: string
  /** The block the item is about (`?dev=`). */
  entityId?: string
  connectionKey?: string
  /** The palette entry: `Packets lost · SRT in · xCoder-03 :25005`. */
  label: string
  /** Lower-case text the words are looked up in. */
  text: string
  /** The chart is not on the page, and why: the palette says so and offers "Unhide"; picking it shows the chart for now. */
  hidden?: HiddenReason
}

const DIRECTION_WORDS = { in: 'in input receiver rx', out: 'out output sender tx feeder', both: 'in out input output' } as const

export const normalise = (text: string): string => text.toLowerCase().normalize('NFKD').replace(/\p{M}/gu, '')

export function words(query: string): string[] {
  return normalise(query).split(/[\s,;]+/).filter((w) => w !== '')
}

/** Candidates of one section: each chart for each block, or for each connection once the roster is known. */
export function sectionItems(section: ExplorerSection, rows: readonly RosterRow[] | undefined): SearchItem[] {
  const head = [section.title, section.catalogueTitle, section.protocol, protocolCode(section.protocol), protocolName(section.protocol), protocolChip(section.protocol), DIRECTION_WORDS[section.direction ?? 'both']]
  const dir = section.direction === 'in' || section.direction === 'out' ? ` ${section.direction}` : ''
  const proto = `${protocolCode(section.protocol)}${dir}`
  const out: SearchItem[] = []
  const blockOf = (row: RosterRow): MetricsEntity | undefined => section.blocks.find((b) => b.vdcmId === row.deviceId && b.label === row.block)
  const targets: { entity?: MetricsEntity; row?: RosterRow }[] =
    section.scope === 'vdcm' ? [{}] : rows && rows.length > 0 ? rows.map((row) => ({ row, entity: blockOf(row) })) : section.blocks.map((entity) => ({ entity }))
  for (const panel of section.panels) {
    if (panel.view === 'share') continue
    const parts = panel.parts.map((k) => section.entries.get(k)?.title ?? k)
    for (const t of targets) {
      const where = t.row ? [t.row.device, t.row.block, t.row.address, t.row.peer] : t.entity ? [t.entity.vdcmName, t.entity.label, t.entity.protocol] : []
      const place = t.row ? `${t.row.device}${t.row.address ? ` ${t.row.address}` : ''}${t.row.peer ? ` ${t.row.peer}` : ''}` : t.entity ? `${t.entity.vdcmName} ${t.entity.label}` : ''
      out.push({
        sectionId: section.id,
        panelId: panel.id,
        metric: panel.parts[0] ?? panel.id,
        ...(t.entity && { entityId: t.entity.entityId }),
        ...(t.row && { connectionKey: t.row.key }),
        label: [panel.title, proto, place].filter((p) => p !== '').join(' · '),
        text: normalise([...head, panel.title, ...parts, ...panel.parts, ...where].filter((p): p is string => !!p).join(' ')),
      })
    }
  }
  return out
}

export interface SearchResult {
  /** Items that match, in index order. */
  items: SearchItem[]
  /** Sections with at least one match, and the charts that match in each. */
  sections: ReadonlyMap<string, ReadonlySet<string>>
  /** Distinct blocks or connections that match, by section: the outline's count while searching. */
  targets: ReadonlyMap<string, number>
}

export function runSearch(items: readonly SearchItem[], query: string): SearchResult {
  const ws = words(query)
  const matched = ws.length === 0 ? [] : items.filter((it) => ws.every((w) => it.text.includes(w)))
  const sections = new Map<string, Set<string>>()
  const targets = new Map<string, Set<string>>()
  for (const it of matched) {
    if (!sections.has(it.sectionId)) sections.set(it.sectionId, new Set())
    sections.get(it.sectionId)?.add(it.panelId)
    if (!targets.has(it.sectionId)) targets.set(it.sectionId, new Set())
    targets.get(it.sectionId)?.add(it.connectionKey ?? it.entityId ?? '')
  }
  return { items: matched, sections, targets: new Map([...targets].map(([k, v]) => [k, v.size])) }
}

/** Palette order: entries whose chart title starts with the first word, then the shorter ones; at most `limit`. */
export function rankItems(items: readonly SearchItem[], query: string, limit = 40): SearchItem[] {
  const first = words(query)[0] ?? ''
  const score = (it: SearchItem) => (normalise(it.label).startsWith(first) ? 0 : normalise(it.label.split(' · ')[0] ?? '').includes(first) ? 1 : 2)
  return items
    .map((it, i) => ({ it, i, s: score(it) }))
    .sort((a, b) => a.s - b.s || a.i - b.i)
    .slice(0, limit)
    .map((x) => x.it)
}
