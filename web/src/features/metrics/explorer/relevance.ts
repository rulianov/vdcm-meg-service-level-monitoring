import type { ExplorerSection } from './model'

/*
 * The order of the sections of a service's Metrics tab. What the reader came for is where the service starts: the sections
 * of its real input (an ABR2TS input's four sections, an SRT input's) come first, then the generic input sections (TS & CC,
 * de-jitter, input services), then the sections of the real outputs (SRT out), the generic output ones, and the rest
 * (codec, packager, status flags, host). Sections that make no sense for the service's transports come last, and only when
 * the reader asked for all of them. Within a rank an open alarm comes first, then the server's (Grafana) order.
 */

export const RANK_INPUT_SPECIFIC = 0
export const RANK_INPUT_GENERIC = 1
export const RANK_OUTPUT_SPECIFIC = 2
export const RANK_OUTPUT_GENERIC = 3
export const RANK_OTHER = 4
export const RANK_NOT_RELEVANT = 5

export function sectionRank(section: Pick<ExplorerSection, 'relevant' | 'side' | 'specific'>): number {
  if (!section.relevant) return RANK_NOT_RELEVANT
  if (section.side === 'in') return section.specific ? RANK_INPUT_SPECIFIC : RANK_INPUT_GENERIC
  if (section.side === 'out') return section.specific ? RANK_OUTPUT_SPECIFIC : RANK_OUTPUT_GENERIC
  return RANK_OTHER
}

/** Sections in display order (stable: the server's order breaks every tie). */
export function orderSections(sections: readonly ExplorerSection[], hasAlarm: (s: ExplorerSection) => boolean): ExplorerSection[] {
  return sections
    .map((s, i) => ({ s, i, rank: sectionRank(s), alarm: hasAlarm(s) }))
    .sort((a, b) => a.rank - b.rank || Number(b.alarm) - Number(a.alarm) || a.i - b.i)
    .map((x) => x.s)
}
