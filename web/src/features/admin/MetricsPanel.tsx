import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { metricsCatalogueQuery, metricsKeys } from '@/api/metrics'
import {
  customMetricsKeys,
  customMetricsQuery,
  metricFamiliesQuery,
  saveCustomMetrics,
  type CustomMetric,
  type CustomMetricsSetting,
} from '@/api/customMetrics'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { groupsOf } from '@/features/metrics/explorer/PrefsDialog'
import { normalise } from '@/features/metrics/explorer/search'
import { errorText } from './adminErrors'
import { AddMetricDialog } from './AddMetricDialog'

const CHART_LABEL: Record<string, string> = { line: 'Line', events: 'Events (dots)', state: 'State bar' }

/**
 * Admin > Metrics: the metrics an administrator adds to the Explorer on top of the built-in ones, and the charts hidden for
 * everyone by default. Engineers see both read-only.
 */
export function MetricsPanel() {
  const session = useSession()
  const admin = hasRole(session.role, 'admin')
  const setting = useQuery(customMetricsQuery())
  if (setting.isPending) return <SkeletonRows rows={4} label="Loading the custom metrics" />
  if (setting.isError) return <QueryError what="the custom metrics" error={setting.error} onRetry={() => void setting.refetch()} />
  return (
    <div className="flex max-w-5xl flex-col gap-8">
      <CustomMetricsBlock setting={setting.data} admin={admin} />
      <DefaultHiddenBlock setting={setting.data} admin={admin} />
    </div>
  )
}

function useSave(admin: boolean) {
  const session = useSession()
  const queryClient = useQueryClient()
  return {
    admin,
    save: async (setting: CustomMetricsSetting, body: { metrics?: CustomMetric[]; defaultHidden?: string[] }) => {
      const next = await saveCustomMetrics(body, setting.etag, session.csrfToken)
      queryClient.setQueryData(customMetricsKeys.setting, next)
      // What the Explorer reads: the catalogue (charts, default hidden) of every Metrics page.
      await queryClient.invalidateQueries({ queryKey: metricsKeys.catalogue() })
      void queryClient.invalidateQueries({ queryKey: ['metrics'] })
      return next
    },
  }
}

function CustomMetricsBlock({ setting, admin }: { setting: CustomMetricsSetting; admin: boolean }) {
  const toast = useToast()
  const { save } = useSave(admin)
  const families = useQuery(metricFamiliesQuery(true))
  const [adding, setAdding] = useState(false)
  const [removing, setRemoving] = useState<CustomMetric | null>(null)
  const scopes = families.data?.scopes ?? []
  const scopeTitle = (id: string) => scopes.find((s) => s.id === id)?.title ?? id
  const sectionTitle = (m: CustomMetric) =>
    m.section === 'custom' ? 'Custom' : (scopes.find((s) => s.id === m.scope)?.sections.find((s) => s.id === m.section)?.title ?? m.section)
  const taken = useMemo(() => new Set(setting.metrics.map((m) => m.id)), [setting.metrics])
  const skipped = new Map(setting.skipped.map((s) => [s.id ?? '', s]))
  const full = setting.metrics.length >= setting.limits.metrics

  return (
    <section aria-labelledby="custom-metrics-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="custom-metrics-title" className="text-title font-semibold">
          Custom metrics
        </h2>
        <span className="text-fg-2">
          {setting.metrics.length} of {setting.limits.metrics}
        </span>
        {admin && (
          <Button
            variant="primary"
            className="ml-auto"
            disabled={!families.isSuccess || full}
            title={full ? `At most ${String(setting.limits.metrics)} custom metrics` : undefined}
            onClick={() => { setAdding(true) }}
          >
            <Plus className="size-4" aria-hidden="true" /> Add metric
          </Button>
        )}
      </div>
      <p className="text-fg-2">
        The Explorer shows the built-in metrics by use case. Add a metric from any family the Grafana dashboards chart and it appears in the Explorer, in the
        section you choose, for everyone. Built-in metrics cannot be removed here; each user hides the charts he does not want in Metrics display preferences.
        {!admin && ' Only an administrator can add or remove metrics.'}
      </p>
      {families.isError && <p role="alert" className="text-state-alarm">The list of families could not be loaded: {families.error.message}</p>}

      {setting.skipped.length > 0 && (
        <div role="alert" className="rounded-card border border-state-warning px-3 py-2">
          <p className="font-medium">Some saved metrics are not shown in the Explorer</p>
          <ul className="list-disc pl-5 text-fg-2">
            {setting.skipped.map((s) => (
              <li key={`${String(s.index)}-${s.field}`}>
                {s.id ?? 'A metric'}: {s.message}
              </li>
            ))}
          </ul>
          {admin && <p className="text-fg-2">Remove them below, or add them again.</p>}
        </div>
      )}

      {setting.metrics.length === 0 ? (
        <EmptyState title="No custom metrics" description={admin ? 'Add one to chart a Grafana family the built-in metrics do not cover.' : 'An administrator has not added any.'} />
      ) : (
        <div className="overflow-x-auto rounded-card border border-line bg-surface">
          <table className="w-full text-left">
            <caption className="sr-only">Custom metrics</caption>
            <thead>
              <tr className="border-b border-line">
                {['Title', 'Family', 'Asked of', 'Chart', 'Section', ...(admin ? ['Actions'] : [])].map((h) => (
                  <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {setting.metrics.map((m) => (
                <tr key={m.id} className="border-b border-line last:border-b-0 hover:bg-raised">
                  <th scope="row" className="px-3 py-2 font-normal">
                    <span className="block font-medium wrap-anywhere">{m.title}</span>
                    {skipped.has(m.id) && <span className="block text-data text-state-warning">Not shown: {skipped.get(m.id)?.message}</span>}
                  </th>
                  <td className="num px-3 py-2 wrap-anywhere">{m.family}</td>
                  <td className="px-3 py-2">{scopeTitle(m.scope)}</td>
                  <td className="px-3 py-2">{CHART_LABEL[m.chart] ?? m.chart}</td>
                  <td className="px-3 py-2">{sectionTitle(m)}</td>
                  {admin && (
                    <td className="px-3 py-1">
                      <Button
                        variant="ghost"
                        aria-label={`Remove ${m.title}`}
                        title="Remove"
                        onClick={() => { setRemoving(m) }}
                      >
                        <Trash2 className="size-4" aria-hidden="true" />
                      </Button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p className="text-data text-fg-2">Every change is written to the audit log.</p>

      {admin && families.data && (
        <AddMetricDialog
          open={adding}
          onOpenChange={setAdding}
          families={families.data}
          takenIds={taken}
          onSave={async (metric) => {
            await save(setting, { metrics: [...setting.metrics, metric] })
            toast.success(`Added “${metric.title}”. It is in the Explorer now.`)
          }}
        />
      )}
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => { if (!open) setRemoving(null) }}
        title="Remove this metric?"
        description={
          <>
            “{removing?.title}” disappears from the Explorer for everyone. Data the monitor has already stored is not deleted.
          </>
        }
        confirmLabel="Remove"
        destructive
        onConfirm={async () => {
          if (!removing) return
          try {
            await save(setting, { metrics: setting.metrics.filter((m) => m.id !== removing.id) })
            toast.success(`Removed “${removing.title}”.`)
          } catch (e) {
            toast.error(errorText(e, 'remove the metric'))
            throw e
          }
        }}
      />
    </section>
  )
}

function DefaultHiddenBlock({ setting, admin }: { setting: CustomMetricsSetting; admin: boolean }) {
  const toast = useToast()
  const { save } = useSave(admin)
  const catalogue = useQuery(metricsCatalogueQuery())
  const groups = useMemo(() => groupsOf(catalogue.data?.sections ?? [], catalogue.data?.panels ?? []), [catalogue.data])
  const [draft, setDraft] = useState<ReadonlySet<string>>(new Set(setting.defaultHidden))
  const [query, setQuery] = useState('')
  const stored = useMemo(() => new Set(setting.defaultHidden), [setting.defaultHidden])
  const changed = draft.size !== stored.size || [...draft].some((id) => !stored.has(id))
  const needle = normalise(query).trim()
  const shown = groups
    .map((g) => {
      if (needle === '') return g
      return normalise(`${g.title} ${g.hint}`).includes(needle) ? g : { ...g, panels: g.panels.filter((p) => normalise(`${p.title} ${p.id}`).includes(needle)) }
    })
    .filter((g) => g.panels.length > 0)
  const known = useMemo(() => new Set(groups.flatMap((g) => g.panels.map((p) => p.id))), [groups])

  const set = (ids: readonly string[], hidden: boolean) => {
    const next = new Set(draft)
    for (const id of ids) {
      if (hidden) next.add(id)
      else next.delete(id)
    }
    setDraft(next)
  }
  const mutation = useMutation({
    mutationFn: () => save(setting, { defaultHidden: [...draft] }),
    onSuccess: (next) => {
      setDraft(new Set(next.defaultHidden))
      toast.success('Saved. New and unchanged users start with these charts hidden.')
    },
    onError: (e) => { toast.error(errorText(e, 'save the list')) },
  })
  // Ids the list holds that no chart has any more are kept as they are: they hide nothing.
  const stale = [...draft].filter((id) => catalogue.isSuccess && !known.has(id)).length

  return (
    <section aria-labelledby="default-hidden-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="default-hidden-title" className="text-title font-semibold">
          Charts hidden by default
        </h2>
        <span className="text-fg-2" role="status">
          {draft.size === 0 ? 'None' : `${String(draft.size)} hidden`}
        </span>
      </div>
      <p className="text-fg-2">
        This is the starting point for everyone. Each user can still show or hide charts for themselves in Metrics display preferences, and that choice wins.
        The data is still collected; only the chart is not drawn.
      </p>
      {catalogue.isPending && <SkeletonRows rows={3} label="Loading the list of charts" />}
      {catalogue.isError && <QueryError what="the list of charts" error={catalogue.error} onRetry={() => void catalogue.refetch()} />}
      {catalogue.isSuccess && (
        <>
          <input
            type="search"
            aria-label="Search charts to hide"
            placeholder="Search charts and sections"
            value={query}
            onChange={(e) => { setQuery(e.target.value) }}
            className="h-8 w-full max-w-md rounded-chip border border-line bg-surface px-2 text-fg placeholder:text-fg-muted"
          />
          {shown.length === 0 && <p role="status">No chart matches “{query.trim()}”.</p>}
          <div className="grid gap-3 lg:grid-cols-2">
            {shown.map((g) => {
              const ids = g.panels.map((p) => p.id)
              const hidden = ids.filter((id) => draft.has(id)).length
              return (
                <fieldset key={g.id} className="flex flex-col gap-0.5 rounded-card border border-line px-3 py-2" data-hidden-group={g.id} disabled={!admin}>
                  <legend className="px-1 font-medium">
                    <label className="inline-flex items-center gap-2">
                      <input
                        type="checkbox"
                        aria-label={`Hide every chart of ${g.title}`}
                        checked={hidden === ids.length}
                        ref={(el) => { if (el) el.indeterminate = hidden > 0 && hidden < ids.length }}
                        onChange={(e) => { set(ids, e.target.checked) }}
                      />
                      <span>
                        {g.title}
                        <span className="ml-2 font-normal text-fg-2">
                          {g.hint} · {hidden}/{ids.length} hidden
                        </span>
                      </span>
                    </label>
                  </legend>
                  {g.panels.map((p) => (
                    <label key={p.id} className="flex min-h-7 items-center gap-2 pl-5">
                      <input type="checkbox" checked={draft.has(p.id)} onChange={(e) => { set([p.id], e.target.checked) }} />
                      <span>{p.title}</span>
                      {p.extra && <span className="text-data text-fg-2">({p.extra})</span>}
                    </label>
                  ))}
                </fieldset>
              )
            })}
          </div>
          {stale > 0 && <p className="text-data text-fg-2">{stale} saved {stale === 1 ? 'id matches' : 'ids match'} no chart now; {stale === 1 ? 'it hides' : 'they hide'} nothing.</p>}
          {admin && (
            <div className="flex flex-wrap items-center gap-3">
              <Button variant="primary" disabled={!changed || mutation.isPending} onClick={() => { mutation.mutate() }}>
                {mutation.isPending ? 'Saving…' : 'Save'}
              </Button>
              <Button disabled={!changed || mutation.isPending} onClick={() => { setDraft(new Set(stored)) }}>
                Discard changes
              </Button>
            </div>
          )}
          {!admin && <p className="text-data text-fg-2">Only an administrator can change this list.</p>}
        </>
      )}
    </section>
  )
}
