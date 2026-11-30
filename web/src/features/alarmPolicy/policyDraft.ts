import type { PolicyBody, PolicyBounds, PolicyEntry, PolicyField, PolicyValues } from '@/api/alarmPolicy'
import { categoryLabel } from '@/features/alarms/parts'

/*
 * The edit form of an override, as text. An empty field inherits the default; the helpers here turn it into the
 * request body, validate it against the bounds the server sent, and explain what saving would change.
 */

export interface Draft {
  severity: string
  category: string
  raiseSoakS: string
  clearSoakS: string
  flapCount: string
  flapWindowS: string
  flapHoldS: string
  enabled: boolean
  note: string
}

export const NUMERIC_FIELDS = ['raiseSoakS', 'clearSoakS', 'flapCount', 'flapWindowS', 'flapHoldS'] as const
export type NumericField = (typeof NUMERIC_FIELDS)[number]

const num = (v: number | null) => (v === null ? '' : String(v))

/** The form as it stands for an entry: what its override sets, nothing where it inherits. */
export function draftOf(entry: PolicyEntry): Draft {
  const o = entry.override
  return {
    severity: o?.severity ?? '',
    category: o?.category ?? '',
    raiseSoakS: num(o?.raiseSoakS ?? null),
    clearSoakS: num(o?.clearSoakS ?? null),
    flapCount: num(o?.flapCount ?? null),
    flapWindowS: num(o?.flapWindowS ?? null),
    flapHoldS: num(o?.flapHoldS ?? null),
    enabled: o?.enabled ?? true,
    note: o?.note ?? '',
  }
}

const parse = (text: string): number | null => (text.trim() === '' ? null : Number(text))

export function bodyOf(d: Draft): PolicyBody {
  return {
    severity: d.severity === '' ? null : d.severity,
    category: d.category === '' ? null : d.category,
    raiseSoakS: parse(d.raiseSoakS),
    clearSoakS: parse(d.clearSoakS),
    flapCount: parse(d.flapCount),
    flapWindowS: parse(d.flapWindowS),
    flapHoldS: parse(d.flapHoldS),
    enabled: d.enabled,
    note: d.note.trim(),
  }
}

/** True when no value is set: such an override means nothing (reset it instead). */
export function isEmpty(d: Draft): boolean {
  return d.severity === '' && d.category === '' && NUMERIC_FIELDS.every((f) => d[f].trim() === '')
}

export function sameDraft(a: Draft, b: Draft): boolean {
  return (Object.keys(a) as (keyof Draft)[]).every((k) => (typeof a[k] === 'string' ? a[k].trim() === String(b[k]).trim() : a[k] === b[k]))
}

export const FIELD_LABEL: Record<NumericField, string> = {
  raiseSoakS: 'Raise soak (s)',
  clearSoakS: 'Clear soak (s)',
  flapCount: 'Flap threshold (changes)',
  flapWindowS: 'Flap window (s)',
  flapHoldS: 'Flap hold-down (s)',
}

/** Field name to message; empty when the form is valid. */
export function validate(d: Draft, bounds: PolicyBounds): Partial<Record<NumericField | 'note', string>> {
  const errors: Partial<Record<NumericField | 'note', string>> = {}
  for (const f of NUMERIC_FIELDS) {
    const text = d[f].trim()
    if (text === '') continue
    const n = Number(text)
    const b = bounds[f]
    if (!Number.isInteger(n) || n < b.min || n > b.max) errors[f] = `A whole number from ${b.min} to ${b.max}.`
  }
  if (d.note.trim().length > bounds.noteLength) errors.note = `At most ${bounds.noteLength} characters.`
  return errors
}

/** Mirrors internal/service: the categories whose major and critical alarms put a service in ALARM. */
const SERVICE_AFFECTING = new Set(['loss', 'etr290_p1', 'av', 'equipment', 'packager', 'timing'])
export const isServiceAffecting = (category: string) => SERVICE_AFFECTING.has(category)

const seconds = (n: number) => `${n} s`

export interface DiffRow {
  field: PolicyField
  label: string
  /** Without the override. */
  from: string
  /** With the draft applied. */
  to: string
  changed: boolean
}

/**
 * The default beside what the draft would give. A timing field the draft leaves empty follows the class policy of
 * the category; when the draft changes the category the client cannot know that value, and says so.
 */
export function diffRows(entry: PolicyEntry, d: Draft): DiffRow[] {
  const def = entry.default
  const active = d.enabled
  const category = active && d.category !== '' ? d.category : def.category
  const severity = active && d.severity !== '' ? d.severity : def.severity
  const rows: DiffRow[] = [
    { field: 'category', label: 'Category', from: categoryLabel(def.category), to: categoryLabel(category), changed: category !== def.category },
    { field: 'severity', label: 'Severity', from: def.severity, to: severity, changed: severity !== def.severity },
    {
      field: 'serviceAffecting',
      label: 'Can put a service in ALARM',
      from: def.serviceAffecting ? 'yes' : 'no',
      to: isServiceAffecting(category) ? 'yes' : 'no',
      changed: isServiceAffecting(category) !== def.serviceAffecting,
    },
  ]
  const unit: Record<NumericField, (n: number) => string> = {
    raiseSoakS: seconds,
    clearSoakS: seconds,
    flapCount: (n) => `${n} changes`,
    flapWindowS: seconds,
    flapHoldS: seconds,
  }
  for (const f of NUMERIC_FIELDS) {
    const text = d[f].trim()
    const set = active && text !== '' && Number.isInteger(Number(text))
    const inherited = category === def.category ? unit[f](def[f]) : `class policy of ${categoryLabel(category)}`
    const to = set ? unit[f](Number(text)) : inherited
    rows.push({ field: f, label: FIELD_LABEL[f].replace(/ \(.*\)$/, ''), from: unit[f](def[f]), to, changed: to !== unit[f](def[f]) })
  }
  return rows
}

/** Plain-language consequences of saving this draft, worth reading before it is saved. */
export function warnings(entry: PolicyEntry, d: Draft): string[] {
  if (!d.enabled || isEmpty(d)) return []
  const out: string[] = []
  const def = entry.default
  const category = d.category !== '' ? d.category : def.category
  const severity = d.severity !== '' ? d.severity : def.severity
  const was = def.serviceAffecting && (def.severity === 'critical' || def.severity === 'major')
  const now = isServiceAffecting(category) && (severity === 'critical' || severity === 'major')
  if (now && !was) out.push('Services that carry this alarm on their active path will go to ALARM while it is open.')
  if (was && !now) out.push('This alarm will no longer put a service in ALARM. It still warns, and it is still recorded.')
  if (severity === 'info') out.push('Info alarms are recorded and listed, but count nowhere in service health.')
  const raise = parse(d.raiseSoakS)
  if (raise !== null && raise > 60) out.push(`The alarm will count only ${raise} s after it is raised, so a real outage shows up that much later.`)
  const wasEtr = def.category.startsWith('etr290_')
  if (d.category !== '' && (d.category.startsWith('etr290_') || wasEtr) && d.category !== def.category) {
    out.push('Moving the alarm between ETR 290 groups changes the P1/P2/P3 graphs.')
  }
  return out
}

/** Values to show in a table cell for a field. */
export function formatValue(values: PolicyValues, field: PolicyField): string {
  const v = values[field]
  if (typeof v === 'boolean') return v ? 'yes' : 'no'
  if (field === 'category') return categoryLabel(String(v))
  return String(v)
}
