import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2, Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import {
  purgeApply,
  purgeJobQuery,
  purgePlan,
  type PurgePlan,
  type PurgeScope,
  type PurgeScopeKind,
} from '@/api/retention'
import { flatten } from '@/api/readApi'
import { servicesQuery } from '@/api/services'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { errorText } from '@/features/admin/adminErrors'
import { Modal } from '@/features/admin/Modal'
import { mergedLabel } from '@/features/services/mergedLabel'
import { useDebounced } from '@/features/masks/useDebounced'
import { TextField } from '@/features/vdcms/fields'
import { formatCount } from '@/lib/format'

/** Purge section of the Data and retention tab. */
export function PurgeSection() {
  const [open, setOpen] = useState(false)
  return (
    <section aria-labelledby="purge-title" className="flex flex-col gap-2">
      <h2 id="purge-title" className="text-title font-semibold">
        Clean up data
      </h2>
      <p className="max-w-prose text-fg-2">
        Remove the recorded history of one service, a group of services, or everything: alarm history and events, incidents,
        superseded service path versions, health history, timeline events, daily KPIs, notification records and the
        service&apos;s metrics. Configuration is never removed: devices, services and their members, users, rules, masks, settings,
        correlation links and profiles stay as they are.
      </p>
      <p className="max-w-prose text-fg-2">
        The monitor keeps watching. Alarms that are open on the devices are raised again at the next poll, and metrics are
        written again from the next scrape, so a purge empties the past, not the present.
      </p>
      <div>
        <Button variant="danger" onClick={() => { setOpen(true) }}>
          <Trash2 className="size-4" aria-hidden="true" /> Purge data…
        </Button>
      </div>
      <Modal
        open={open}
        onOpenChange={setOpen}
        title="Purge data"
        description="Choose what to clean, check what would be removed, then confirm. Nothing is removed before the last step."
      >
        {open && <Wizard onClose={() => { setOpen(false) }} />}
      </Modal>
    </section>
  )
}

type Mode = 'services' | 'group' | 'all'

function Wizard({ onClose }: { onClose: () => void }) {
  const [mode, setMode] = useState<Mode>('services')
  const [selected, setSelected] = useState<Record<string, string>>({}) // id -> name
  const [tags, setTags] = useState('')
  const [nameContains, setNameContains] = useState('')
  const [includeMetrics, setIncludeMetrics] = useState(true)
  const [step, setStep] = useState<'scope' | 'review' | 'confirm' | 'run'>('scope')
  const [plan, setPlan] = useState<PurgePlan | null>(null)
  const [jobId, setJobId] = useState<string | undefined>(undefined)

  const session = useSession()
  const scope: PurgeScope = useMemo(() => {
    if (mode === 'all') return { kind: 'all' }
    if (mode === 'group') {
      const t = tags.split(',').map((x) => x.trim()).filter(Boolean)
      return { kind: 'filter', ...(t.length > 0 && { tags: t }), ...(nameContains.trim() !== '' && { nameContains: nameContains.trim() }) }
    }
    return { kind: 'services', serviceIds: Object.keys(selected) }
  }, [mode, selected, tags, nameContains])
  const scopeReady = mode === 'all' || (mode === 'services' ? Object.keys(selected).length > 0 : tags.trim() !== '' || nameContains.trim() !== '')

  const planner = useMutation({
    mutationFn: (metrics: boolean) => purgePlan(scope, metrics, session.csrfToken),
    onSuccess: (res) => {
      setPlan(res.plan)
      // From the scope step to the review; from the confirmation back to a fresh review when the services changed.
      setStep((s) => (s === 'scope' || s === 'confirm' ? 'review' : s))
    },
  })

  if (step === 'run' && jobId !== undefined && plan !== null) return <Progress jobId={jobId} plan={plan} onClose={onClose} />

  if (step === 'confirm' && plan !== null) {
    return (
      <Confirm
        plan={plan}
        scope={scope}
        includeMetrics={includeMetrics}
        onBack={() => { setStep('review') }}
        onStale={() => { planner.mutate(includeMetrics) }}
        refreshing={planner.isPending}
        onStarted={(id) => { setJobId(id); setStep('run') }}
      />
    )
  }

  if (step === 'review' && plan !== null) {
    return (
      <Review
        plan={plan}
        includeMetrics={includeMetrics}
        onIncludeMetrics={(v) => { setIncludeMetrics(v); planner.mutate(v) }}
        refreshing={planner.isPending}
        error={planner.isError ? errorText(planner.error, 'check the purge') : null}
        onBack={() => { setStep('scope') }}
        onNext={() => { setStep('confirm') }}
      />
    )
  }

  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        if (scopeReady && !planner.isPending) planner.mutate(includeMetrics)
      }}
      noValidate
    >
      <ScopeChoice mode={mode} onMode={setMode} selected={selected} onSelected={setSelected} tags={tags} onTags={setTags} nameContains={nameContains} onNameContains={setNameContains} />
      {planner.isError && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(planner.error, 'check the purge')}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button onClick={onClose}>Cancel</Button>
        <Button type="submit" variant="primary" disabled={!scopeReady || planner.isPending}>
          {planner.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Show what would be removed
        </Button>
      </div>
    </form>
  )
}

// ---- step 1: scope ------------------------------------------------------------------------------

interface ScopeChoiceProps {
  mode: Mode
  onMode: (m: Mode) => void
  selected: Record<string, string>
  onSelected: (s: Record<string, string>) => void
  tags: string
  onTags: (t: string) => void
  nameContains: string
  onNameContains: (t: string) => void
}

const MODES: { value: Mode; label: string; hint: string }[] = [
  { value: 'services', label: 'One or more services', hint: 'Search and tick the services.' },
  { value: 'group', label: 'A group of services', hint: 'All services that carry a tag, and/or whose name contains some text.' },
  { value: 'all', label: 'Everything', hint: 'The history of every service and device.' },
]

function ScopeChoice(p: ScopeChoiceProps) {
  const name = useId()
  return (
    <fieldset className="flex flex-col gap-2 border-0 p-0">
      <legend className="section-label mb-1">What to purge</legend>
      {MODES.map((m) => (
        <div key={m.value} className="flex items-start gap-2">
          <input
            id={`${name}-${m.value}`}
            type="radio"
            name={name}
            checked={p.mode === m.value}
            aria-describedby={`${name}-${m.value}-hint`}
            onChange={() => { p.onMode(m.value) }}
            className="mt-1 size-4 accent-accent"
          />
          <div>
            <label htmlFor={`${name}-${m.value}`} className="font-medium">{m.label}</label>
            <p id={`${name}-${m.value}-hint`} className="text-data text-fg-2">{m.hint}</p>
          </div>
        </div>
      ))}
      {p.mode === 'services' && <ServicePicker selected={p.selected} onChange={p.onSelected} />}
      {p.mode === 'group' && (
        <div className="flex flex-col gap-2 pl-6">
          <TextField label="Tags" value={p.tags} onChange={p.onTags} hint="Comma-separated. A service with any of them is included." />
          <TextField label="Name contains" value={p.nameContains} onChange={p.onNameContains} hint="With both, a service must match both." />
        </div>
      )}
    </fieldset>
  )
}

/**
 * The services to purge. The list is the normal service list: a merged service (services that read the same input
 * service) is one entry, "Halcyon Channel · 2 services", and picking it purges every service in it. The review step
 * lists them all, by name and id, before anything can be confirmed.
 */
function ServicePicker({ selected, onChange }: { selected: Record<string, string>; onChange: (s: Record<string, string>) => void }) {
  const [search, setSearch] = useState('')
  const q = useDebounced(search.trim(), 300)
  const list = useInfiniteQuery(servicesQuery({ q }))
  const services = flatten(list.data)
  const ids = Object.keys(selected)
  return (
    <div className="flex flex-col gap-2 pl-6">
      <TextField label="Find a service" value={search} onChange={setSearch} placeholder="Part of the name or channel" />
      {list.isError ? (
        <p role="alert" className="text-state-alarm">The service list could not be loaded.</p>
      ) : (
        <ul aria-label="Services" className="max-h-48 overflow-y-auto rounded-chip border border-line">
          {list.isPending && <li className="px-2 py-1 text-fg-2">Loading…</li>}
          {!list.isPending && services.length === 0 && <li className="px-2 py-1 text-fg-2">No service matches.</li>}
          {services.map((s) => (
            <li key={s.id} className="border-b border-line last:border-b-0">
              <label className="flex items-center gap-2 px-2 py-1">
                <input
                  type="checkbox"
                  checked={selected[s.id] !== undefined}
                  onChange={(e) => {
                    onChange(
                      e.target.checked
                        ? { ...selected, [s.id]: mergedLabel(s.name, s.memberCount) }
                        : Object.fromEntries(Object.entries(selected).filter(([id]) => id !== s.id)),
                    )
                  }}
                  className="size-4 accent-accent"
                />
                <span className="min-w-0 flex-1 truncate">{mergedLabel(s.name, s.memberCount)}</span>
                {s.tags.length > 0 && <span className="text-data text-fg-2">{s.tags.join(', ')}</span>}
              </label>
            </li>
          ))}
        </ul>
      )}
      <p className="text-fg-2" aria-live="polite">
        {ids.length === 0 ? 'No service selected.' : `${ids.length} selected: ${ids.map((id) => selected[id]).join(', ')}`}
      </p>
      <p className="text-data text-fg-2">A service shown with a number stands for all of those services: the data of every one of them is purged. The next step lists them.</p>
    </div>
  )
}

// ---- step 2: what would be removed ----------------------------------------------------------------

function scopeText(plan: PurgePlan): string {
  const s = plan.scope
  if (s.kind === 'all') return `Everything: ${formatCount(s.serviceCount)} ${s.serviceCount === 1 ? 'service' : 'services'} and all devices`
  return s.services.length === 1 ? `Service ${s.services[0]?.name ?? ''}` : `${formatCount(s.services.length)} services`
}

function Review({
  plan,
  includeMetrics,
  onIncludeMetrics,
  refreshing,
  error,
  onBack,
  onNext,
}: {
  plan: PurgePlan
  includeMetrics: boolean
  onIncludeMetrics: (v: boolean) => void
  refreshing: boolean
  error: string | null
  onBack: () => void
  onNext: () => void
}) {
  const rows = plan.tables.filter((t) => t.rows > 0 || t.error)
  const m = plan.metrics
  return (
    <div className="flex flex-col gap-4">
      <p>
        <strong>{scopeText(plan)}</strong>
      </p>
      {(plan.scope.requested ?? []).some((r) => r.serviceCount > 1) && (
        <p className="text-fg-2" role="status">
          {(plan.scope.requested ?? []).map((r) => mergedLabel(r.name, r.serviceCount)).join('; ')}: a merged service is purged as a whole, every one of its services is listed below.
        </p>
      )}
      {plan.scope.kind !== 'all' && (
        <section aria-label="Services that will be purged" className="flex flex-col gap-1">
          <h3 className="font-medium">Services that will be purged ({formatCount(plan.scope.services.length)})</h3>
          <ul className="max-h-40 overflow-y-auto rounded-chip border border-line">
            {plan.scope.services.map((s) => (
              <li key={s.id} className="flex flex-wrap items-baseline gap-x-2 border-b border-line px-2 py-1 last:border-b-0">
                <span className="font-medium">{s.name}</span>
                <code className="num text-data text-fg-2">{s.id}</code>
                {s.retired === true && <span className="text-data text-fg-2">(retired)</span>}
              </li>
            ))}
          </ul>
        </section>
      )}
      <div className="overflow-x-auto rounded-card border border-line bg-surface">
        <table className="w-full text-left">
          <caption className="sr-only">Rows that would be removed</caption>
          <thead>
            <tr className="border-b border-line">
              <th scope="col" className="section-label px-3 py-2 font-normal uppercase">Data</th>
              <th scope="col" className="section-label px-3 py-2 text-right font-normal uppercase">Rows</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={2} className="px-3 py-2 text-fg-2">No recorded history to remove.</td>
              </tr>
            )}
            {rows.map((t) => (
              <tr key={t.key} className="border-b border-line last:border-b-0">
                <th scope="row" className="px-3 py-1.5 font-normal">{t.title}</th>
                <td className="num px-3 py-1.5 text-right">{t.error ? <span className="text-state-warning">{t.error}</span> : `${t.estimated ? '≈ ' : ''}${formatCount(t.rows)}`}</td>
              </tr>
            ))}
          </tbody>
          <tfoot>
            <tr className="border-t border-line">
              <th scope="row" className="px-3 py-1.5 font-semibold">Total</th>
              <td className="num px-3 py-1.5 text-right font-semibold">{formatCount(plan.totalRows)}</td>
            </tr>
          </tfoot>
        </table>
      </div>

      <div className="flex flex-col gap-1">
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={includeMetrics} disabled={refreshing} onChange={(e) => { onIncludeMetrics(e.target.checked) }} className="size-4 accent-accent" />
          <span className="font-medium">Also delete the metrics of {plan.scope.kind === 'all' ? 'everything the monitor wrote' : 'these services'}</span>
        </label>
        {includeMetrics && m.warning !== undefined && <p role="status" className="text-state-warning">{m.warning}</p>}
        {includeMetrics && m.enabled && m.warning === undefined && (
          <p className="text-fg-2">
            {m.series === null ? 'The number of series could not be counted.' : `${m.seriesCapped ? 'More than ' : ''}${formatCount(m.series)} series in the metrics store.`}{' '}
            {plan.scope.kind !== 'all' && 'Series that belong to a transport stream are shared by every programme of it, so they also go when a sibling service is not part of this purge.'}
          </p>
        )}
      </div>

      <p className="rounded-chip border border-line bg-surface px-2 py-1.5 text-fg-2">
        Configuration stays. Open alarms that are still open on the devices come back at the next poll, and new metrics are
        written again from the next scrape.
      </p>
      {error !== null && <p role="alert" className="text-state-alarm">{error}</p>}
      <div className="flex justify-end gap-2">
        <Button onClick={onBack}>Back</Button>
        <Button variant="danger" onClick={onNext} disabled={refreshing || plan.totalRows === 0 && !(includeMetrics && m.enabled)}>
          Continue to confirmation
        </Button>
      </div>
    </div>
  )
}

// ---- step 3: confirmation --------------------------------------------------------------------------

function Confirm({
  plan,
  scope,
  includeMetrics,
  onBack,
  onStale,
  refreshing,
  onStarted,
}: {
  plan: PurgePlan
  scope: PurgeScope
  includeMetrics: boolean
  onBack: () => void
  /** The services changed since the preview: show the new preview. */
  onStale: () => void
  refreshing: boolean
  onStarted: (jobId: string) => void
}) {
  const session = useSession()
  const [typed, setTyped] = useState('')
  const apply = useMutation({
    // The digest ties the purge to the preview that was reviewed: the server refuses it when the services are no longer the same.
    mutationFn: () => purgeApply({ ...scope, ...(plan.scope.digest !== undefined && { expectDigest: plan.scope.digest }) }, includeMetrics, typed, session.csrfToken),
    onSuccess: (res) => { onStarted(res.jobId) },
  })
  const matches = typed === plan.confirmWith
  const stale = apply.error instanceof ApiError && apply.error.status === 409
  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        if (matches && !apply.isPending) apply.mutate()
      }}
      noValidate
    >
      <p>
        This removes {formatCount(plan.totalRows)} rows{includeMetrics && plan.metrics.enabled ? ' and the metrics series' : ''} for{' '}
        <strong>{scopeText(plan).toLowerCase()}</strong>. It cannot be undone.
      </p>
      <TextField
        label={`Type ${plan.confirmWith} to confirm`}
        value={typed}
        onChange={setTyped}
        mono
        hint={<>Exactly: <code className="num">{plan.confirmWith}</code></>}
        error={typed !== '' && !matches ? 'This does not match yet.' : undefined}
      />
      {apply.isError && stale && (
        <div role="alert" className="flex flex-col gap-2 rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          <p>The services of this purge changed since the preview (a service joined or left a merged service). Nothing was removed. Look at the new list before you confirm.</p>
          <div>
            <Button onClick={onStale} disabled={refreshing}>
              {refreshing && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Show the new preview
            </Button>
          </div>
        </div>
      )}
      {apply.isError && !stale && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(apply.error, 'start the purge')}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button onClick={onBack} disabled={apply.isPending}>Back</Button>
        <Button type="submit" variant="danger" disabled={!matches || apply.isPending || stale}>
          {apply.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Purge now
        </Button>
      </div>
    </form>
  )
}

// ---- step 4: progress -----------------------------------------------------------------------------------

function Progress({ jobId, plan, onClose }: { jobId: string; plan: PurgePlan; onClose: () => void }) {
  const queryClient = useQueryClient()
  const job = useQuery(purgeJobQuery(jobId))
  const done = job.data !== undefined && job.data.state !== 'running'
  if (done) void queryClient.invalidateQueries({ queryKey: ['alarms'] })
  const out = job.data?.outcome
  return (
    <div className="flex flex-col gap-3">
      {!done ? (
        <p role="status" className="inline-flex items-center gap-2">
          <Loader2 className="size-4 animate-spin" aria-hidden="true" /> Purging {scopeText(plan).toLowerCase()}…
        </p>
      ) : (
        <p role={job.data.state === 'failed' ? 'alert' : 'status'} className={job.data.state === 'failed' ? 'text-state-alarm' : undefined}>
          {job.data.state === 'failed' ? 'The purge finished with errors.' : 'The purge is done.'}
        </p>
      )}
      {job.isError && <p role="alert" className="text-state-alarm">{errorText(job.error, 'read the purge job')}</p>}
      {out && (
        <>
          <ul aria-label="Purge result" className="flex flex-col gap-0.5">
            {out.tables.filter((t) => t.deleted > 0 || t.error).map((t) => (
              <li key={t.key} className={t.error ? 'text-state-alarm' : undefined}>
                {t.title}: {t.error ? t.error : `${formatCount(t.deleted)} removed`}
              </li>
            ))}
            {out.tables.every((t) => t.deleted === 0 && !t.error) && <li className="text-fg-2">Nothing was left to remove.</li>}
          </ul>
          {out.metrics.attempted && (
            <p className={out.metrics.error ? 'text-state-alarm' : undefined}>
              Metrics: {out.metrics.error ? out.metrics.error : out.metrics.deleted ? 'the series were deleted.' : 'nothing deleted.'}
            </p>
          )}
          {out.metrics.warning && <p className="text-state-warning">{out.metrics.warning}</p>}
        </>
      )}
      <div className="flex justify-end">
        <Button variant={done ? 'primary' : 'secondary'} onClick={onClose}>
          {done ? 'Close' : 'Close (the purge continues)'}
        </Button>
      </div>
    </div>
  )
}

export type { PurgeScopeKind }
