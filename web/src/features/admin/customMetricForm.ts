import type { CustomChart, CustomMetric, CustomScope, FamilyEntry } from '@/api/customMetrics'

/*
 * The pure parts of the "Add metric" form: what a family prefills, how a title becomes an id, and how the form's choices
 * become the row the monitor stores. The monitor checks every row again; nothing here is trusted.
 */

/** What the metric is, in the words of the form: a gauge is drawn as it is, a counter as a rate, as events or as a ratio. */
export type KindChoice = 'gauge' | 'rate' | 'events' | 'ratio'

export interface MatchRow {
  label: string
  value: string
}

export interface Draft {
  family: FamilyEntry
  title: string
  scope: CustomScope
  source: 'svc' | 'host'
  kind: KindChoice
  denominator: string
  unit: string
  /** Text, so that a half-typed number is not lost; empty is "as the device exports it". */
  scale: string
  agg: '' | 'avg' | 'max' | 'min'
  labels: string[]
  match: MatchRow[]
  chart: CustomChart
  section: string
  tier: 'key' | 'more'
}

/** "vdcm_dvbs2_cn_gauge" becomes "Dvbs2 cn". */
export function humaniseFamily(name: string): string {
  const s = name
    .replace(/^vdcm_/, '')
    .replace(/_(gauge|total|sum)$/g, '')
    .replace(/_(gauge|total|sum)$/g, '')
    .replaceAll('_', ' ')
    .trim()
  return s === '' ? name : s.charAt(0).toUpperCase() + s.slice(1)
}

/** The id part of a key: lower case letters, digits and underscores, starting with a letter, at most 40 characters, not taken yet. */
export function idFromTitle(title: string, taken: ReadonlySet<string>): string {
  let base = title
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
  if (base === '') base = 'metric'
  if (!/^[a-z]/.test(base)) base = `m_${base}`
  base = base.slice(0, 36).replace(/_+$/g, '')
  if (!taken.has(base)) return base
  for (let n = 2; ; n++) {
    const id = `${base}_${String(n)}`
    if (!taken.has(id)) return id
  }
}

export function defaultChart(kind: KindChoice): CustomChart {
  return kind === 'events' ? 'events' : 'line'
}

export function defaultUnit(f: FamilyEntry, kind: KindChoice): string {
  switch (kind) {
    case 'events':
      return 'events'
    case 'ratio':
      return 'ratio'
    case 'rate':
      return f.unit ? (f.unit.endsWith('/s') ? f.unit : `${f.unit}/s`) : 'count/s'
    default:
      return f.unit ?? ''
  }
}

/** A draft for a family, prefilled from its type, labels and how Grafana draws it. */
export function draftFor(f: FamilyEntry): Draft {
  const kind: KindChoice = f.type === 'counter' ? (f.draw === 'events' ? 'events' : 'rate') : 'gauge'
  return {
    family: f,
    title: humaniseFamily(f.name),
    scope: f.scopes[0] ?? 'device',
    source: f.sources?.[0] ?? 'svc',
    kind,
    denominator: '',
    unit: defaultUnit(f, kind),
    scale: '',
    agg: '',
    labels: [],
    match: [],
    chart: defaultChart(kind),
    section: 'custom',
    tier: 'more',
  }
}

/** Changing the kind keeps what the reader typed unless it was the previous prefill. */
export function withKind(d: Draft, kind: KindChoice): Draft {
  const typedUnit = d.unit !== defaultUnit(d.family, d.kind)
  return {
    ...d,
    kind,
    denominator: kind === 'ratio' ? d.denominator : '',
    unit: typedUnit ? d.unit : defaultUnit(d.family, kind),
    scale: kind === 'events' ? '' : d.scale,
    agg: kind === 'gauge' ? d.agg : '',
    chart: defaultChart(kind),
  }
}

/** Counter families a ratio can divide by: the same endpoint and join, any counter (also one a built-in metric reads). */
export function denominatorsFor(d: Draft, families: readonly FamilyEntry[]): FamilyEntry[] {
  return families.filter(
    (f) => f.type === 'counter' && f.name !== d.family.name && f.join === d.family.join && (f.sources ?? []).includes(d.source) && (f.selectable || f.reason === 'already built in'),
  )
}

/** The scale as a number, or undefined when it is empty; NaN when it is not a number. */
export function parseScale(text: string): number | undefined {
  const t = text.trim()
  if (t === '') return undefined
  return /^[0-9]*\.?[0-9]+(e[+-]?[0-9]+)?$/i.test(t) ? Number(t) : Number.NaN
}

/** The row the monitor stores for a draft. */
export function metricOf(d: Draft, id: string): CustomMetric {
  const scale = parseScale(d.scale)
  const match = Object.fromEntries(d.match.filter((m) => m.label !== '').map((m) => [m.label, m.value]))
  return {
    id,
    title: d.title.trim(),
    family: d.family.name,
    ...((d.family.sources?.length ?? 0) > 1 && { source: d.source }),
    kind: d.kind === 'gauge' ? 'gauge' : d.kind === 'ratio' ? 'ratio' : 'counter',
    ...(d.kind === 'rate' && { mode: 'rate' as const }),
    ...(d.kind === 'events' && { mode: 'events' as const }),
    ...(d.kind === 'ratio' && { denominator: d.denominator }),
    unit: d.unit.trim(),
    ...(scale !== undefined && scale !== 1 && { scale }),
    ...(d.kind === 'gauge' && d.agg !== '' && { agg: d.agg }),
    scope: d.scope,
    ...(Object.keys(match).length > 0 && { match }),
    ...(d.labels.length > 0 && { labels: d.labels }),
    chart: d.chart,
    section: d.section,
    tier: d.tier,
  }
}

/** What is wrong with a draft before it is sent (the monitor says the rest). */
export function draftProblems(d: Draft, limits: { matchers: number; labels: number }): Record<string, string> {
  const out: Record<string, string> = {}
  if (d.title.trim() === '') out.title = 'Give the metric a title.'
  if (d.kind === 'ratio' && d.denominator === '') out.denominator = 'Pick the counter to divide by.'
  if (d.unit.trim() === '' && d.kind !== 'gauge') out.unit = 'Name the unit.'
  if (Number.isNaN(parseScale(d.scale))) out.scale = 'A number, such as 0.001 or 8.'
  if (d.labels.length > limits.labels) out.labels = `At most ${String(limits.labels)} labels.`
  const filled = d.match.filter((m) => m.label !== '')
  if (filled.length > limits.matchers) out.match = `At most ${String(limits.matchers)} fixed values.`
  if (filled.some((m) => m.value.trim() === '')) out.match = 'Give each fixed label a value.'
  return out
}
