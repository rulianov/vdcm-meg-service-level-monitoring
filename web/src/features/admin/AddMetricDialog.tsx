import { useMutation } from '@tanstack/react-query'
import { Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { ApiError } from '@/api/client'
import {
  previewCustomMetric,
  type CustomMetric,
  type FamiliesResponse,
  type FamilyEntry,
  type PreviewResponse,
} from '@/api/customMetrics'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import { CheckboxField, SelectField, TextField, control } from '@/features/vdcms/fields'
import { normalise } from '@/features/metrics/explorer/search'
import { errorText } from './adminErrors'
import { Modal } from './Modal'
import {
  denominatorsFor,
  draftFor,
  draftProblems,
  idFromTitle,
  metricOf,
  parseScale,
  withKind,
  type Draft,
  type KindChoice,
} from './customMetricForm'

const KIND_LABEL: Record<KindChoice, string> = {
  gauge: 'A level (shown as it is)',
  rate: 'A rate (per second)',
  events: 'Events (how many happened in each step)',
  ratio: 'A ratio to another counter',
}

const SCOPE_HELP: Record<string, string> = {
  device: 'one set of lines for the whole device',
  input_ts: 'each input stream (TS) of a service',
  output_ts: 'each output stream (TS) of a service',
  input_service: 'each input service of a service',
  output_service: 'each output service of a service',
  processing_service: 'each processing service',
  packager: 'each packager',
}

/** Messages of fields the form shows no control for (a label list that is empty has none), so that they are not lost. */
function unseenMessages(e: unknown, draft: Draft | null): string[] {
  if (!(e instanceof ApiError) || !draft) return []
  const seen = new Set(['title', 'scope', 'source', 'kind', 'mode', 'denominator', 'unit', 'scale', 'agg', 'chart', 'section'])
  if ((draft.family.labels ?? []).length > 0) ['labels', 'match'].forEach((f) => seen.add(f))
  return (e.problem?.errors ?? []).filter((f) => !seen.has(f.field.replace(/^metrics\[\d+\]\./, ''))).map((f) => f.message)
}

/** The field a monitor message belongs to: `metrics[3].labels` is `labels`. */
function serverFields(e: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (e instanceof ApiError) for (const f of e.problem?.errors ?? []) out[f.field.replace(/^metrics\[\d+\]\./, '')] = f.message
  return out
}

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  families: FamiliesResponse
  /** Ids already used, so that a new id is free. */
  takenIds: ReadonlySet<string>
  /** Saves the metric; rejects with the monitor's problem. */
  onSave: (metric: CustomMetric) => Promise<unknown>
}

function FamilyPicker({ families, chosen, onPick }: { families: readonly FamilyEntry[]; chosen: string | undefined; onPick: (f: FamilyEntry) => void }) {
  const [query, setQuery] = useState('')
  const [showAll, setShowAll] = useState(false)
  const needle = normalise(query).trim()
  const rows = useMemo(() => {
    const match = (f: FamilyEntry) =>
      needle === '' || normalise([f.name, ...f.dashboards, ...(f.labels ?? [])].join(' ')).includes(needle)
    return families
      .filter((f) => (showAll || f.selectable) && match(f))
      .sort((a, b) => Number(b.selectable) - Number(a.selectable) || a.name.localeCompare(b.name))
  }, [families, needle, showAll])
  const unavailable = families.filter((f) => !f.selectable).length
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <Search aria-hidden="true" className="pointer-events-none absolute top-2 left-2 size-4 text-fg-2" />
        <input
          type="search"
          aria-label="Search families"
          placeholder="Search by family, Grafana dashboard or label"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
          }}
          className={cn(control, 'pl-8')}
        />
      </div>
      <CheckboxField
        label={`Also list the ${String(unavailable)} that cannot be used (already built in, or not available yet)`}
        checked={showAll}
        onChange={setShowAll}
      />
      <ul aria-label="Families" className="flex max-h-64 flex-col gap-1 overflow-y-auto rounded-card border border-line p-1">
        {rows.length === 0 && <li className="px-2 py-3 text-fg-2">No family matches “{query.trim()}”.</li>}
        {rows.map((f) => (
          <li key={f.name}>
            <button
              type="button"
              disabled={!f.selectable}
              aria-pressed={chosen === f.name}
              onClick={() => {
                onPick(f)
              }}
              className={cn(
                'flex w-full flex-col gap-0.5 rounded-chip border px-2 py-1.5 text-left disabled:opacity-60',
                chosen === f.name ? 'border-accent bg-raised' : 'border-transparent hover:bg-raised',
              )}
            >
              <span className="flex flex-wrap items-center gap-2">
                <span className="num font-medium wrap-anywhere">{f.name}</span>
                <span className="rounded-chip border border-line px-1.5 text-data text-fg-2">{f.type}</span>
                {!f.stored && f.selectable && <span className="rounded-chip border border-line px-1.5 text-data text-fg-2">not stored today</span>}
              </span>
              <span className="text-data text-fg-2">
                {f.selectable
                  ? `Grafana: ${f.dashboards.join(', ')}${f.labels && f.labels.length > 0 ? ` · labels: ${f.labels.join(', ')}` : ''}`
                  : (f.reason ?? 'not available')}
                {!f.selectable && f.reason === 'already built in' && f.builtIn && f.builtIn.length > 0 ? ` (${f.builtIn.join(', ')})` : ''}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  )
}

function MetricForm({ draft, set, families, errors }: { draft: Draft; set: (d: Draft) => void; families: FamiliesResponse; errors: Record<string, string> }) {
  const f = draft.family
  const scope = families.scopes.find((s) => s.id === draft.scope)
  const labelChoices = f.labels ?? []
  const toggleLabel = (l: string, on: boolean) => {
    set({ ...draft, labels: on ? [...draft.labels, l] : draft.labels.filter((x) => x !== l) })
  }
  const denominators = draft.kind === 'ratio' ? denominatorsFor(draft, families.families) : []
  const kinds: KindChoice[] = f.type === 'counter' ? ['rate', 'events', 'ratio'] : ['gauge']
  const sectionOptions = [{ value: 'custom', label: `Custom · ${scope?.title ?? ''}` }, ...(scope?.sections ?? []).map((s) => ({ value: s.id, label: s.title }))]
  return (
    <div className="flex flex-col gap-3">
      {!f.stored && (
        <p role="note" className="rounded-chip border border-line px-2 py-1 text-fg-2">
          The monitor does not store this family today. Saving the metric makes it store it, from every device, within about a minute, for as long as a custom metric reads it.
        </p>
      )}
      <TextField label="Title" value={draft.title} required error={errors.title} onChange={(title) => { set({ ...draft, title }) }} />
      <div className="grid gap-3 sm:grid-cols-2">
        {f.scopes.length > 1 ? (
          <SelectField
            label="Asked of"
            value={draft.scope}
            options={f.scopes.map((id) => ({ value: id, label: families.scopes.find((s) => s.id === id)?.title ?? id }))}
            hint={SCOPE_HELP[draft.scope]}
            error={errors.scope}
            onChange={(scopeId) => { set({ ...draft, scope: scopeId, section: 'custom' }) }}
          />
        ) : (
          <p className="text-data text-fg-2">
            <span className="block font-medium text-fg">Asked of</span>
            {scope?.title ?? draft.scope}: {SCOPE_HELP[draft.scope]}
          </p>
        )}
        {(f.sources?.length ?? 0) > 1 && (
          <SelectField
            label="Endpoint"
            value={draft.source}
            options={(f.sources ?? []).map((s) => ({ value: s, label: s === 'svc' ? 'Application (every 15 s)' : 'Host (every 30 s)' }))}
            hint="Both endpoints export this family."
            error={errors.source}
            onChange={(source) => { set({ ...draft, source }) }}
          />
        )}
      </div>
      {kinds.length > 1 && (
        <SelectField label="Show it as" value={draft.kind} options={kinds.map((k) => ({ value: k, label: KIND_LABEL[k] }))} error={errors.kind ?? errors.mode} onChange={(k) => { set(withKind(draft, k)) }} />
      )}
      {draft.kind === 'ratio' && (
        <SelectField
          label="Divide by"
          value={draft.denominator}
          options={[{ value: '', label: 'Pick a counter…' }, ...denominators.map((d) => ({ value: d.name, label: d.name }))]}
          hint="Rate of this family divided by the rate of that one (same labels)."
          error={errors.denominator}
          onChange={(denominator) => { set({ ...draft, denominator }) }}
        />
      )}
      <div className="grid gap-3 sm:grid-cols-3">
        <TextField label="Unit" value={draft.unit} error={errors.unit} hint={draft.kind === 'events' ? 'What is counted, such as “dropped packets”.' : 'Shown on the axis.'} onChange={(unit) => { set({ ...draft, unit }) }} />
        {draft.kind !== 'events' && (
          <TextField label="Multiply by" value={draft.scale} error={errors.scale} placeholder="1" inputMode="text" hint="Optional, such as 8 for bytes to bits." onChange={(scale) => { set({ ...draft, scale }) }} />
        )}
        {draft.kind === 'gauge' && (
          <SelectField
            label="Inside one step"
            value={draft.agg}
            options={[{ value: '', label: 'Average' }, { value: 'max', label: 'Highest' }, { value: 'min', label: 'Lowest' }]}
            error={errors.agg}
            onChange={(agg) => { set({ ...draft, agg }) }}
          />
        )}
      </div>

      {labelChoices.length > 0 && (
        <fieldset className="flex flex-col gap-1">
          <legend className="font-medium">Tell lines apart by</legend>
          <p className="text-data text-fg-2">Each value of a label you tick is its own line. Up to {families.limits.labels}; a label with very many values is refused.</p>
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            {labelChoices.map((l) => (
              <CheckboxField key={l} label={<span className="num">{l}</span>} checked={draft.labels.includes(l)} onChange={(on) => { toggleLabel(l, on) }} />
            ))}
          </div>
          {errors.labels && <p className="text-data text-state-alarm">{errors.labels}</p>}
        </fieldset>
      )}

      {labelChoices.length > 0 && (
        <fieldset className="flex flex-col gap-1">
          <legend className="font-medium">Only series where</legend>
          {draft.match.map((m, i) => (
            <div key={i} className="flex flex-wrap items-center gap-2">
              <select
                aria-label={`Fixed label ${String(i + 1)}`}
                value={m.label}
                onChange={(e) => { set({ ...draft, match: draft.match.map((x, j) => (j === i ? { ...x, label: e.target.value } : x)) }) }}
                className={cn(control, 'w-auto')}
              >
                <option value="">Pick a label…</option>
                {labelChoices.map((l) => (
                  <option key={l} value={l}>{l}</option>
                ))}
              </select>
              <span>=</span>
              <input
                aria-label={`Value of fixed label ${String(i + 1)}`}
                value={m.value}
                onChange={(e) => { set({ ...draft, match: draft.match.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)) }) }}
                className={cn(control, 'w-auto')}
              />
              <Button variant="ghost" onClick={() => { set({ ...draft, match: draft.match.filter((_, j) => j !== i) }) }}>
                Remove
              </Button>
            </div>
          ))}
          {draft.match.length < families.limits.matchers && (
            <div>
              <Button onClick={() => { set({ ...draft, match: [...draft.match, { label: '', value: '' }] }) }}>Add a fixed value</Button>
            </div>
          )}
          {errors.match && <p className="text-data text-state-alarm">{errors.match}</p>}
        </fieldset>
      )}

      <div className="grid gap-3 sm:grid-cols-3">
        {draft.kind === 'events' ? (
          <p className="text-data text-fg-2">
            <span className="block font-medium text-fg">Chart</span>Events, drawn as dots.
          </p>
        ) : (
          <SelectField
            label="Chart"
            value={draft.chart}
            options={[{ value: 'line', label: 'Line' }, ...(draft.kind === 'gauge' ? [{ value: 'state' as const, label: 'State bar (0/1 or a code)' }] : [])]}
            error={errors.chart}
            onChange={(chart) => { set({ ...draft, chart }) }}
          />
        )}
        <SelectField label="Put it in" value={draft.section} options={sectionOptions} error={errors.section} onChange={(section) => { set({ ...draft, section }) }} />
        <SelectField
          label="Show"
          value={draft.tier}
          options={[{ value: 'key', label: 'At once' }, { value: 'more', label: 'Behind “More charts”' }]}
          onChange={(tier) => { set({ ...draft, tier }) }}
        />
      </div>
    </div>
  )
}

/** "Add metric": pick a family, check what it prefilled, save. */
export function AddMetricDialog({ open, onOpenChange, families, takenIds, onSave }: Props) {
  const session = useSession()
  const [draft, setDraft] = useState<Draft | null>(null)
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [general, setGeneral] = useState<string | null>(null)
  const [preview, setPreview] = useState<PreviewResponse | null>(null)
  const [saving, setSaving] = useState(false)

  const id = draft ? idFromTitle(draft.title, takenIds) : ''
  const problems = draft ? draftProblems(draft, families.limits) : {}
  const invalid = Object.keys(problems).length > 0 || (draft !== null && Number.isNaN(parseScale(draft.scale)))

  const check = useMutation({
    mutationFn: (d: Draft) => previewCustomMetric(metricOf(d, id), session.csrfToken),
    onSuccess: (r) => { setPreview(r); setErrors({}); setGeneral(null) },
    onError: (e) => { setPreview(null); setErrors(serverFields(e)); setGeneral([errorText(e, 'check the metric'), ...unseenMessages(e, draft)].join(' ')) },
  })

  const change = (d: Draft) => {
    setDraft(d)
    setPreview(null)
    setErrors({})
    setGeneral(null)
  }

  async function save() {
    if (!draft || invalid) return
    setSaving(true)
    try {
      await onSave(metricOf(draft, id))
      onOpenChange(false)
    } catch (e) {
      setErrors(serverFields(e))
      setGeneral([errorText(e, 'save the metric'), ...unseenMessages(e, draft)].join(' '))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!next) { setDraft(null); setErrors({}); setGeneral(null); setPreview(null) }
        onOpenChange(next)
      }}
      title="Add metric"
      description="Pick a family the Grafana dashboards chart, check what it suggests, and save. The chart appears in the Explorer for everyone."
      busy={saving}
      size="wide"
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        <section aria-label="Family" className="flex flex-col gap-2">
          <h3 className="font-semibold">1. Family</h3>
          <FamilyPicker families={families.families} chosen={draft?.family.name} onPick={(f) => { change(draftFor(f)) }} />
        </section>
        {draft && (
          <section aria-label="Metric" className="flex flex-col gap-2">
            <h3 className="font-semibold">2. The metric</h3>
            <MetricForm draft={draft} set={change} families={families} errors={{ ...problems, ...errors }} />
            {preview && (
              <p role="status" className={preview.ok ? 'text-fg-2' : 'text-state-alarm'}>
                {!preview.known
                  ? 'The metrics store could not say how many lines this draws; it is checked again when you save.'
                  : preview.ok
                    ? `One block gets at most ${String(preview.series)} ${preview.series === 1 ? 'line' : 'lines'} from it now (the limit is ${String(preview.limit)}).`
                    : `One block would get ${String(preview.series)} lines; the limit is ${String(preview.limit)}. Tell lines apart by fewer labels, or fix a label to one value.`}
              </p>
            )}
            {general && (
              <p role="alert" className="text-state-alarm">
                {general}
              </p>
            )}
          </section>
        )}
        <div className="flex flex-wrap justify-end gap-2">
          <Button
            disabled={!draft || invalid || check.isPending || saving}
            onClick={() => { if (draft) check.mutate(draft) }}
          >
            {check.isPending ? 'Checking…' : 'Check how many lines'}
          </Button>
          <Button onClick={() => { onOpenChange(false) }} disabled={saving}>Cancel</Button>
          <Button type="submit" variant="primary" disabled={!draft || invalid || saving}>
            {saving ? 'Saving…' : 'Add metric'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}
