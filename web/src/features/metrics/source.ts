/*
 * Where a chart line comes from. A service can pass through several vDCMs (or live on one), so a line is
 * only meaningful together with the vDCM and the block it was measured on. The server says both in every
 * series (`entity` for blocks of a service, `vdcm` for host and application metrics).
 */

/** What a block of a service is called in the path (docs/UI_DESIGN.md §4.3). */
export const ENTITY_KIND_LABEL: Record<string, string> = {
  source: 'Input',
  input_service: 'Input service',
  processing_service: 'Processing',
  profile: 'ABR profile',
  output_service: 'Output service',
  output_ts: 'Output',
  output_ltts: 'Output (long-term TS)',
  packager: 'Packager',
  packager_format: 'Packager format',
  decode_output: 'Decode output',
}

export interface SeriesSource {
  vdcmId: string
  vdcmName: string
  /** The block (or, for host metrics, the part of the vDCM) the line is about: "Input A", "Host". */
  entityLabel?: string
  /** Block kind from the inventory: source, output_ts, packager... */
  entityKind?: string
}

/** `vDCM name · entity label`, the text of a legend entry's source and of a tooltip row. */
export function sourceText(source: SeriesSource): string {
  return source.entityLabel ? `${source.vdcmName} · ${source.entityLabel}` : source.vdcmName
}

/** Kind of the block in words ("Input", "Packager"), or ''. */
export function kindText(source: SeriesSource): string {
  return source.entityKind ? (ENTITY_KIND_LABEL[source.entityKind] ?? source.entityKind.replaceAll('_', ' ')) : ''
}

/** Line patterns that tell vDCMs apart in a chart that mixes them; the first vDCM is solid. */
export const VDCM_DASHES: readonly (readonly number[] | undefined)[] = [undefined, [2, 3], [10, 3, 2, 3], [1, 5]]

/** CSS `border-top-style` of the legend swatch for each pattern of VDCM_DASHES. */
export const VDCM_SWATCH_STYLES = ['solid', 'dotted', 'dashed', 'double'] as const

export interface SourceGroup {
  vdcmId: string
  vdcmName: string
  /** Position among the chart's vDCMs (ordered by id, so it is the same on every refresh); picks the line pattern. */
  index: number
  /** Indices into the chart's series. */
  members: number[]
}

export interface SourceSummary {
  /** The vDCMs the chart draws, in order. Empty when no series says where it comes from. */
  groups: SourceGroup[]
  /** Per series: the position of its vDCM in `groups`, undefined for a series without a source. */
  vdcmIndex: (number | undefined)[]
  /** More than one vDCM, or more than one block: the chart mixes sources and says so. */
  mixed: boolean
  /** More than one vDCM: the legend is grouped by vDCM and the lines get patterns. */
  multiVdcm: boolean
}

export function summariseSources(series: readonly { source?: SeriesSource | undefined }[]): SourceSummary {
  const byVdcm = new Map<string, SourceGroup>()
  const blocks = new Set<string>()
  series.forEach((s, i) => {
    if (!s.source) return
    let g = byVdcm.get(s.source.vdcmId)
    if (!g) {
      g = { vdcmId: s.source.vdcmId, vdcmName: s.source.vdcmName, index: 0, members: [] }
      byVdcm.set(s.source.vdcmId, g)
    }
    g.members.push(i)
    blocks.add(`${s.source.vdcmId}|${s.source.entityLabel ?? ''}`)
  })
  const groups = [...byVdcm.values()].sort((a, b) => a.vdcmId.localeCompare(b.vdcmId))
  groups.forEach((g, i) => {
    g.index = i
  })
  const vdcmIndex: (number | undefined)[] = new Array<number | undefined>(series.length).fill(undefined)
  for (const g of groups) for (const m of g.members) vdcmIndex[m] = g.index
  return { groups, vdcmIndex, mixed: blocks.size > 1, multiVdcm: groups.length > 1 }
}

/** Dash pattern of a line: its vDCM's pattern in a multi-vDCM chart, else the "ninth line and later" dash. */
export function lineDash(summary: SourceSummary, seriesIndex: number, slots: number, vdcmIndex: number | undefined): number[] | undefined {
  const own = summary.multiVdcm && vdcmIndex !== undefined ? VDCM_DASHES[vdcmIndex % VDCM_DASHES.length] : undefined
  if (own) return [...own]
  return seriesIndex >= slots ? [6, 4] : undefined
}
