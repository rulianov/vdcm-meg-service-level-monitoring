import { addressOfLabel, protocolChip, type ExplorerSection } from './model'
import type { SectionDerived } from './panelData'

/*
 * The outline of the page, as data: Summary, then Protocol -> Section (protocol and direction) -> Connection. Counts and
 * health dots come from what has loaded; a section nobody opened has no health (`unknown`), which the dot says in words.
 */

/** alarm: a block has an open alarm. events: events in the range. ok: data and none. none: loaded, no event counters. unknown: not loaded. */
export type Health = 'alarm' | 'events' | 'ok' | 'none' | 'unknown'

const RANK: Record<Health, number> = { alarm: 4, events: 3, unknown: 2, ok: 1, none: 0 }
export const worst = (a: Health, b: Health): Health => (RANK[a] >= RANK[b] ? a : b)

export function sectionHealth(alarmed: boolean, derived: SectionDerived | undefined): Health {
  if (alarmed) return 'alarm'
  if (!derived) return 'unknown'
  if (derived.eventsTotal === null) return 'none'
  return derived.eventsTotal > 0 ? 'events' : 'ok'
}

export type OutlineKind = 'summary' | 'protocol' | 'section' | 'connection' | 'hidden'

export interface OutlineNode {
  /** `summary`, `protocol:srt`, `section:srt-in`, `conn:srt-in:<key>`. */
  id: string
  kind: OutlineKind
  label: string
  /** Connections of a section, blocks when its connections are not known yet; the sum for a protocol. */
  count?: number
  health?: Health
  sectionId?: string
  connectionKey?: string
  /** Direction word for the arrow glyph of a section. */
  direction?: 'in' | 'out' | 'both'
  /** The colour dot of a connection, as its charts draw it. */
  colour?: string
  children: OutlineNode[]
}

export interface OutlineInput {
  sections: readonly ExplorerSection[]
  derived: ReadonlyMap<string, SectionDerived>
  alarmed: ReadonlySet<string>
  /** Search is on: counts are the matches, by section. */
  matches?: ReadonlyMap<string, number> | undefined
  hasSummary: boolean
  /** Sections and charts that are not on the page: the last row, `Hidden / not relevant (n)`. */
  hiddenCount?: number
}

export const sectionHasAlarm = (section: ExplorerSection, alarmed: ReadonlySet<string>) => section.blocks.some((b) => alarmed.has(b.entityId))

/** Short label of a section under its protocol: "SRT · Input" under SRT reads "Input". */
function shortLabel(section: ExplorerSection): string {
  const prefix = `${protocolChip(section.protocol)} · `
  return section.title.startsWith(prefix) ? section.title.slice(prefix.length) : section.title
}

export function buildOutline(input: OutlineInput): OutlineNode[] {
  const out: OutlineNode[] = []
  if (input.hasSummary) out.push({ id: 'summary', kind: 'summary', label: 'Summary', children: [] })
  const groups = new Map<string, OutlineNode>()
  // A protocol's count is its distinct blocks, not the sum of its sections (a block is in several).
  const blocks = new Map<string, Set<string>>()
  for (const section of input.sections) {
    const derived = input.derived.get(section.id)
    const health = sectionHealth(sectionHasAlarm(section, input.alarmed), derived)
    const match = input.matches?.get(section.id)
    const own = match ?? (derived && derived.rows.length > 0 ? derived.rows.length : section.scope === 'vdcm' ? undefined : section.blocks.length)
    const children: OutlineNode[] =
      match === undefined && derived
        ? derived.rows.map((row) => ({
            id: `conn:${section.id}:${row.key}`,
            kind: 'connection',
            label: [row.device, row.address ?? addressOfLabel(row.block), row.peer].filter((p): p is string => !!p).join(' '),
            sectionId: section.id,
            connectionKey: row.key,
            colour: derived.colours.get(row.key) ?? row.colour,
            health: row.lost !== null && row.lost > 0 ? 'events' : row.state === 'down' ? 'alarm' : 'ok',
            children: [],
          }))
        : []
    const node: OutlineNode = {
      id: `section:${section.id}`,
      kind: 'section',
      label: shortLabel(section),
      sectionId: section.id,
      health,
      children,
      ...(section.direction && { direction: section.direction }),
      ...(own !== undefined && { count: own }),
    }
    let group = groups.get(section.protocol)
    if (!group) {
      group = { id: `protocol:${section.protocol}`, kind: 'protocol', label: protocolChip(section.protocol), count: 0, health: 'none', children: [] }
      groups.set(section.protocol, group)
      out.push(group)
    }
    group.children.push(node)
    const seen = blocks.get(section.protocol) ?? new Set<string>()
    for (const id of section.blockIds) seen.add(id)
    blocks.set(section.protocol, seen)
    group.count = match !== undefined || seen.size === 0 ? (group.count ?? 0) + (own ?? 0) : seen.size
    group.health = worst(group.health ?? 'none', health)
  }
  if (input.hiddenCount && input.hiddenCount > 0) out.push({ id: 'hidden', kind: 'hidden', label: 'Hidden / not relevant', count: input.hiddenCount, children: [] })
  return out
}
