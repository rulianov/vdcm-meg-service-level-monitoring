import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2, Play } from 'lucide-react'
import { useState } from 'react'
import { ApiError } from '@/api/client'
import {
  retentionKeys,
  retentionQuery,
  runRetention,
  saveRetention,
  type MetricsRetention,
  type RetentionResponse,
  type RetentionRun,
  type RetentionSetting,
} from '@/api/retention'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { errorText } from '@/features/admin/adminErrors'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { PurgeSection } from './PurgeWizard'
import { daysError, describeDays } from './retentionText'

/**
 * Data and retention section of the Admin page: how long each kind of data is kept in the database, what
 * the metrics store keeps (read-only), and the purge wizard.
 */
export function DataPanel() {
  const query = useQuery(retentionQuery())
  if (query.isPending) return <SkeletonRows rows={6} label="Loading retention settings" />
  if (query.isError) return <QueryError what="the retention settings" error={query.error} onRetry={() => void query.refetch()} />
  return (
    <div className="flex flex-col gap-8">
      <RetentionForm data={query.data} />
      <MetricsRetentionBox vm={query.data.victoriaMetrics} />
      <PurgeSection />
    </div>
  )
}

// ---- retention periods -------------------------------------------------------------------

function RetentionForm({ data }: { data: RetentionResponse }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  // What the user typed, by key; a key without an entry shows the stored value.
  const [draft, setDraft] = useState<Record<string, string>>({})
  const [conflict, setConflict] = useState(false)

  const shown = (s: RetentionSetting) => draft[s.key] ?? String(s.days)
  const errors = Object.fromEntries(data.items.map((s) => [s.key, daysError(shown(s), s.minDays)]))
  const changed = data.items.filter((s) => draft[s.key] !== undefined && Number(draft[s.key]) !== s.days)
  const invalid = changed.some((s) => errors[s.key] !== undefined)

  const save = useMutation({
    mutationFn: () => saveRetention(changed.map((s) => ({ key: s.key, days: Number(draft[s.key]) })), data.etag, session.csrfToken),
    onSuccess: (res) => {
      queryClient.setQueryData(retentionKeys.all, res)
      setDraft({})
      setConflict(false)
      toast.success('Retention saved. It applies at the next run.')
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 412) {
        setConflict(true)
        void queryClient.invalidateQueries({ queryKey: retentionKeys.all })
      }
    },
  })
  const run = useMutation({
    mutationFn: () => runRetention(session.csrfToken),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: retentionKeys.all })
      toast.success('Retention run started.')
    },
    onError: (e) => { toast.error(errorText(e, 'start the run')) },
  })

  const groups = [...new Set(data.items.map((s) => s.group))]
  return (
    <section aria-labelledby="retention-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id="retention-title" className="text-title font-semibold">
          How long data is kept
        </h2>
        <Button className="ml-auto" disabled={data.running || run.isPending} onClick={() => { run.mutate() }}>
          {data.running || run.isPending ? <Loader2 className="size-4 animate-spin" aria-hidden="true" /> : <Play className="size-4" aria-hidden="true" />}{' '}
          {data.running ? 'Running…' : 'Run now'}
        </Button>
      </div>
      <p className="max-w-prose text-fg-2">
        The monitor removes data older than these periods every {data.scheduleEveryHours} hours, in small batches that never
        hold long locks. 0 keeps the data forever. Open alarms, the current version of a service path and the open health
        interval are never removed.
      </p>
      <LastRun run={data.lastRun} running={data.running} />

      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (changed.length > 0 && !invalid && !save.isPending) save.mutate()
        }}
        className="flex flex-col gap-3"
        noValidate
      >
        <div className="overflow-x-auto rounded-card border border-line bg-surface">
          <table className="w-full text-left">
            <caption className="sr-only">Retention periods</caption>
            <thead>
              <tr className="border-b border-line">
                {['Data', 'Keep for (days)', 'Default', 'Now'].map((h) => (
                  <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            {groups.map((g) => (
              <tbody key={g}>
                {data.items
                  .filter((s) => s.group === g)
                  .map((s) => {
                    const err = errors[s.key]
                    return (
                      <tr key={s.key} className="border-b border-line align-top last:border-b-0">
                        <th scope="row" className="px-3 py-2 font-normal">
                          <label htmlFor={`ret-${s.key}`} className="block font-medium">
                            {s.title}
                          </label>
                          <span className="block max-w-prose text-data text-fg-2">{s.description}</span>
                          {s.custom && s.updatedBy !== undefined && s.updatedBy !== '' && (
                            <span className="block text-data text-fg-2">Set by {s.updatedBy}</span>
                          )}
                        </th>
                        <td className="px-3 py-2">
                          <input
                            id={`ret-${s.key}`}
                            type="number"
                            inputMode="numeric"
                            min={0}
                            value={shown(s)}
                            aria-invalid={err !== undefined}
                            aria-describedby={err !== undefined ? `ret-${s.key}-err` : undefined}
                            onChange={(e) => { setDraft((d) => ({ ...d, [s.key]: e.target.value })) }}
                            className="num w-28 rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg aria-[invalid=true]:border-state-alarm"
                          />
                          {err !== undefined && (
                            <p id={`ret-${s.key}-err`} className="mt-1 max-w-48 text-data text-state-alarm">
                              {err}
                            </p>
                          )}
                          {Number(shown(s)) !== s.defaultDays && (
                            <Button variant="ghost" className="mt-1 px-1.5" onClick={() => { setDraft((d) => ({ ...d, [s.key]: String(s.defaultDays) })) }}>
                              Use the default
                            </Button>
                          )}
                        </td>
                        <td className="px-3 py-2 text-fg-2">{describeDays(s.defaultDays)}</td>
                        <td className="px-3 py-2">{describeDays(s.days)}</td>
                      </tr>
                    )
                  })}
              </tbody>
            ))}
          </table>
        </div>
        {conflict && (
          <p role="alert" className="rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
            Someone else changed the retention settings while you were editing. The current values are shown; check your
            entries and save again.
          </p>
        )}
        {save.isError && !conflict && (
          <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
            {errorText(save.error, 'save the retention settings')}
          </p>
        )}
        <div className="flex items-center gap-2">
          <Button type="submit" variant="primary" disabled={changed.length === 0 || invalid || save.isPending}>
            {save.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Save retention
          </Button>
          <Button disabled={changed.length === 0 || save.isPending} onClick={() => { setDraft({}); setConflict(false) }}>
            Discard changes
          </Button>
          {changed.length > 0 && <span className="text-fg-2">{changed.length} unsaved {changed.length === 1 ? 'change' : 'changes'}</span>}
        </div>
      </form>
    </section>
  )
}

function LastRun({ run, running }: { run: RetentionRun | null; running: boolean }) {
  const now = useNow()
  const { preferences } = usePreferences()
  if (run === null) {
    return <p className="text-fg-2">{running ? 'The first run is in progress.' : 'No run yet. The first one starts a minute after the monitor starts, then every day.'}</p>
  }
  const deleted = run.results.filter((r) => !r.key.startsWith('partitions:')).reduce((n, r) => n + r.deleted, 0)
  const failed = run.results.filter((r) => r.error !== undefined && r.error !== '')
  const unfinished = run.results.filter((r) => r.unfinished)
  return (
    <div className="flex flex-col gap-1" aria-label="Last retention run">
      <p>
        Last run{' '}
        {run.finishedAt !== null ? <RelativeTime iso={run.finishedAt} now={now} zone={preferences.timeZone} /> : 'is still running'},{' '}
        {run.trigger === 'api' ? `started by ${run.startedBy ?? 'an administrator'}` : 'scheduled'}:{' '}
        <strong className={cn(run.status === 'error' && 'text-state-alarm')}>{run.status === 'ok' ? 'finished' : run.status}</strong>,{' '}
        {formatCount(deleted)} {deleted === 1 ? 'row' : 'rows'} removed.
      </p>
      {failed.length > 0 && (
        <ul className="text-state-alarm">
          {failed.map((r) => (
            <li key={r.key}>
              {r.title ?? r.key}: {r.error}
            </li>
          ))}
        </ul>
      )}
      {unfinished.length > 0 && (
        <p className="text-fg-2">Time ran out for {unfinished.map((r) => r.title ?? r.key).join(', ')}; the rest follows in the next run.</p>
      )}
    </div>
  )
}

// ---- metrics ----------------------------------------------------------------------------------

function MetricsRetentionBox({ vm }: { vm: MetricsRetention }) {
  return (
    <section aria-labelledby="vm-title" className="flex flex-col gap-2">
      <h2 id="vm-title" className="text-title font-semibold">
        Metrics retention (VictoriaMetrics)
      </h2>
      <div className="rounded-card border border-line bg-surface p-3">
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
          <dt className="section-label">Effective value</dt>
          <dd>
            {!vm.configured ? (
              <span className="text-fg-2">No metrics store is configured (tsdb_url is empty).</span>
            ) : !vm.reachable ? (
              <span className="text-state-warning">The metrics store cannot be reached{vm.error ? `: ${vm.error}` : ''}.</span>
            ) : vm.retention ? (
              <strong className="num">
                {vm.retention}
                {vm.days !== undefined && <span className="font-normal text-fg-2"> (about {formatCount(Math.round(vm.days))} days)</span>}
              </strong>
            ) : (
              <span className="text-state-warning">{vm.error ?? 'The store does not report its retention.'}</span>
            )}
          </dd>
          <dt className="section-label">Set by</dt>
          <dd>
            <code className="num">{vm.flag}</code> of VictoriaMetrics, from <code className="num">{vm.deployVariable}</code> in the deployment
          </dd>
        </dl>
        <p className="mt-2 max-w-prose text-fg-2">{vm.explanation}</p>
        <p className="mt-1 max-w-prose text-fg-2">This value is read-only here: the monitor cannot trim metrics by age.</p>
      </div>
    </section>
  )
}
