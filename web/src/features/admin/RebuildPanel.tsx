import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, CheckCircle2, Circle, Download, Loader2, MinusCircle, RefreshCw, XOctagon } from 'lucide-react'
import { useState } from 'react'
import { ApiError } from '@/api/client'
import {
  rebuildJobQuery,
  rebuildJobsQuery,
  rebuildPlan,
  rebuildSnapshotUrl,
  rebuildStart,
  type RebuildCause,
  type RebuildJob,
  type RebuildOptions,
  type RebuildPlan,
  type RebuildStep,
} from '@/api/rebuild'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { TextField } from '@/features/vdcms/fields'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { errorText } from './adminErrors'

const CAUSE_TEXT: Record<RebuildCause, string> = {
  pending: 'the regular round would do this too',
  history: 'kept today only because of an earlier grouping',
}

const STATE_TEXT: Record<RebuildJob['state'], string> = {
  running: 'Running',
  done: 'Done',
  failed: 'Failed',
  interrupted: 'Interrupted',
}

/**
 * Admin › Rebuild (docs/DESIGN_REBUILD_DISCOVERY.md): read the devices again, form the services as a fresh installation would and
 * recompute every path. Not a wipe: service IDs and their history stay, user-made settings are never deleted, devices are only read.
 * A dry run comes first; the run needs its digest and the exact confirmation text.
 */
export function RebuildPanel() {
  const [options, setOptions] = useState<RebuildOptions>({ rediscover: true, regroup: true })
  const [plan, setPlan] = useState<RebuildPlan | null>(null)
  const [jobId, setJobId] = useState<string | undefined>(undefined)
  const session = useSession()
  const planner = useMutation({
    mutationFn: (o: RebuildOptions) => rebuildPlan(o, session.csrfToken),
    onSuccess: (p) => { setPlan(p) },
  })
  const change = (o: RebuildOptions) => {
    setOptions(o)
    setPlan(null) // a plan is for the options it was made with
  }

  return (
    <div className="flex flex-col gap-4">
      <section aria-labelledby="rebuild-title" className="flex flex-col gap-2">
        <h2 id="rebuild-title" className="text-title font-semibold">
          Rebuild discovery, services and paths
        </h2>
        <p className="max-w-prose text-fg-2">
          Reads every device again, forms the services as a fresh installation would from what the devices report, and recomputes
          every path. It is not a wipe: a service keeps its ID, and with it its alarms, incidents, SLA and path history, wherever its
          members are the same. Names you set, tags, masks, silences, maintenance windows, notification rules, overrides and link
          decisions are kept. Devices are only read, never written to.
        </p>
        <fieldset className="flex flex-col gap-2">
          <legend className="sr-only">Options</legend>
          <div>
            <label className="flex items-center gap-2">
              <input type="checkbox" className="size-4 accent-accent" checked={options.rediscover} aria-describedby="rebuild-rediscover-hint"
                onChange={(e) => { change({ ...options, rediscover: e.target.checked }) }} />
              <span className="font-medium">Read every device again first</span>
            </label>
            <p id="rebuild-rediscover-hint" className="pl-6 text-fg-2">Read-only requests, as a normal discovery. Without it the stored inventory is used.</p>
          </div>
          <div>
            <label className="flex items-center gap-2">
              <input type="checkbox" className="size-4 accent-accent" checked={options.regroup} aria-describedby="rebuild-regroup-hint"
                onChange={(e) => { change({ ...options, regroup: e.target.checked }) }} />
              <span className="font-medium">Form the services as a fresh installation would</span>
            </label>
            <p id="rebuild-regroup-hint" className="pl-6 text-fg-2">
              Forgets the groupings the monitor keeps only because they were made earlier (for example a backup that took another name
              during a failover). Without it the regular round runs.
            </p>
          </div>
        </fieldset>
        <div>
          <Button onClick={() => { planner.mutate(options) }} disabled={planner.isPending}>
            {planner.isPending ? <Loader2 className="size-4 animate-spin" aria-hidden="true" /> : <RefreshCw className="size-4" aria-hidden="true" />}
            {plan === null ? 'Check what would change' : 'Check again'}
          </Button>
        </div>
        {planner.isError && <p role="alert" className="text-state-alarm">{errorText(planner.error, 'compute the plan')}</p>}
      </section>

      {plan !== null && jobId === undefined && (
        <PlanView plan={plan} onStarted={setJobId} onStale={() => { planner.mutate(options) }} refreshing={planner.isPending} />
      )}
      {jobId !== undefined && <Progress jobId={jobId} onClose={() => { setJobId(undefined); setPlan(null) }} />}
      <History onOpen={setJobId} />
    </div>
  )
}

function Cause({ cause }: { cause: RebuildCause }) {
  return <span className={cn('text-fg-2', cause === 'history' && 'text-state-warning')}>{CAUSE_TEXT[cause]}</span>
}

function PlanView({ plan, onStarted, onStale, refreshing }: { plan: RebuildPlan; onStarted: (id: string) => void; onStale: () => void; refreshing: boolean }) {
  const s = plan.services
  const changes = s.changed.length + s.created.length + s.retired.length
  return (
    <section aria-labelledby="rebuild-plan-title" className="flex flex-col gap-3 rounded-card border border-line p-3">
      <h3 id="rebuild-plan-title" className="font-semibold">What the rebuild would do</h3>
      <p className="text-fg-2">
        Computed on {formatCount(plan.inventory.devicesEnabled)} devices, {formatCount(plan.inventory.entities)} discovered items and{' '}
        {formatCount(s.live)} services (redundancy model {plan.model}). Nothing has been written.
      </p>
      <ul aria-label="Summary" className="flex flex-col gap-0.5">
        <li data-plan-line="services">
          {changes === 0
            ? `Services: no change (${formatCount(s.unchanged)} stay as they are).`
            : `Services: ${formatCount(s.changed.length)} change, ${formatCount(s.created.length)} new, ${formatCount(s.retired.length)} retired; ${formatCount(s.unchanged)} stay as they are.`}
        </li>
        <li data-plan-line="paths">
          {plan.paths.new.length === 0
            ? 'Paths: no new version.'
            : `Paths: ${formatCount(plan.paths.new.length)} services get a new path version; ${formatCount(plan.paths.unchanged)} stay.`}
        </li>
        {s.forwardsMoved > 0 && <li>{formatCount(s.forwardsMoved)} masks, silences or maintenance windows move to the service that replaces theirs.</li>}
      </ul>

      {s.changed.length > 0 && (
        <details open>
          <summary className="cursor-pointer font-medium">Services that keep their ID and change ({s.changed.length})</summary>
          <ul className="mt-1 flex flex-col gap-1">
            {s.changed.map((c) => (
              <li key={c.id} data-change-row>
                <span className="font-medium">{c.name}</span>
                {c.newName !== undefined && <> → <span className="font-medium">{c.newName}</span></>}
                {': '}
                {c.added > 0 && `${c.added} members added`}{c.added > 0 && c.removed > 0 && ', '}{c.removed > 0 && `${c.removed} members removed`}
                {c.devices.length > 0 && <span className="text-fg-2"> · {c.devices.join(', ')}</span>} · <Cause cause={c.cause} />
              </li>
            ))}
          </ul>
        </details>
      )}
      {s.created.length > 0 && (
        <details open>
          <summary className="cursor-pointer font-medium">New services, with a new ID ({s.created.length})</summary>
          <ul className="mt-1 flex flex-col gap-1">
            {s.created.map((c, i) => (
              <li key={`${c.name}-${i}`} data-created-row>
                <span className="font-medium">{c.name}</span>: {c.members} members
                {c.devices.length > 0 && <span className="text-fg-2"> · {c.devices.join(', ')}</span>}
                {c.from.length > 0 && <span className="text-fg-2"> · taken from {c.from.map((f) => f.name).join(', ')}</span>} · <Cause cause={c.cause} />
              </li>
            ))}
          </ul>
        </details>
      )}
      {s.retired.length > 0 && (
        <details open>
          <summary className="cursor-pointer font-medium">Retired services ({s.retired.length}): their history stays under their ID</summary>
          <ul className="mt-1 flex flex-col gap-1">
            {s.retired.map((r) => (
              <li key={r.id} data-retired-row>
                <span className="font-medium">{r.name}</span>
                {r.forwardTo !== null && <span className="text-fg-2"> · replaced by {r.forwardTo.name}</span>} · <Cause cause={r.cause} />
              </li>
            ))}
          </ul>
        </details>
      )}
      {plan.paths.new.length > 0 && (
        <details>
          <summary className="cursor-pointer font-medium">Services that get a new path version ({plan.paths.new.length})</summary>
          <ul className="mt-1 flex flex-col gap-0.5">
            {plan.paths.new.map((p, i) => (
              <li key={`${p.serviceId}-${i}`}>
                {p.name}{p.version > 0 ? <span className="text-fg-2"> · after version {p.version}</span> : <span className="text-fg-2"> · its first version</span>}
              </li>
            ))}
          </ul>
        </details>
      )}

      <div className="grid gap-3 md:grid-cols-2">
        <CountList title="Kept: your settings" items={plan.kept} />
        <CountList title="Kept: history under the service IDs" items={plan.history} />
      </div>
      {plan.notes.length > 0 && (
        <ul aria-label="Notes" className="flex flex-col gap-1 text-fg-2">
          {plan.notes.map((n) => <li key={n}>{n}</li>)}
        </ul>
      )}
      {plan.running !== null ? (
        <p role="status" className="text-state-warning">
          A rebuild started by {plan.running.requestedBy} is running. A new one can start when it has ended.
        </p>
      ) : (
        <Confirm plan={plan} onStarted={onStarted} onStale={onStale} refreshing={refreshing} />
      )}
    </section>
  )
}

function CountList({ title, items }: { title: string; items: RebuildPlan['kept'] }) {
  return (
    <div>
      <h4 className="section-label uppercase">{title}</h4>
      <dl className="mt-1 grid grid-cols-[1fr_auto] gap-x-3 gap-y-0.5">
        {items.map((c) => (
          <div key={c.key} className="contents">
            <dt className="text-fg-2">{c.label}</dt>
            <dd className="num text-right">{formatCount(c.count)}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

function Confirm({ plan, onStarted, onStale, refreshing }: { plan: RebuildPlan; onStarted: (id: string) => void; onStale: () => void; refreshing: boolean }) {
  const session = useSession()
  const queryClient = useQueryClient()
  const [typed, setTyped] = useState('')
  const start = useMutation({
    mutationFn: () => rebuildStart(plan.options, plan.digest, typed, session.csrfToken),
    onSuccess: (job) => {
      void queryClient.invalidateQueries({ queryKey: ['admin', 'rebuild', 'jobs'] })
      onStarted(job.id)
    },
  })
  const matches = typed === plan.confirmWith
  const stale = start.error instanceof ApiError && start.error.status === 409
  return (
    <form
      className="flex flex-col gap-3 border-t border-line pt-3"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        if (matches && !start.isPending) start.mutate()
      }}
    >
      <p>
        A snapshot point of every service is saved first and can be downloaded from the run. The run is recorded in the audit log.
      </p>
      <TextField
        label={`Type ${plan.confirmWith} to confirm`}
        value={typed}
        onChange={setTyped}
        mono
        hint={<>Exactly: <code className="num">{plan.confirmWith}</code></>}
        error={typed !== '' && !matches ? 'This does not match yet.' : undefined}
      />
      {start.isError && stale && (
        <div role="alert" className="flex flex-col gap-2 rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          <p>{start.error.message}. Nothing was changed.</p>
          <div>
            <Button onClick={onStale} disabled={refreshing}>
              {refreshing && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Show the new plan
            </Button>
          </div>
        </div>
      )}
      {start.isError && !stale && <p role="alert" className="text-state-alarm">{errorText(start.error, 'start the rebuild')}</p>}
      <div className="flex justify-end">
        <Button type="submit" variant="danger" disabled={!matches || start.isPending || stale}>
          {start.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Rebuild now
        </Button>
      </div>
    </form>
  )
}

function StepMark({ step }: { step: RebuildStep }) {
  const map = {
    pending: { Icon: Circle, color: 'text-fg-2', label: 'Waiting' },
    running: { Icon: Loader2, color: 'text-accent', label: 'Running' },
    done: { Icon: CheckCircle2, color: 'text-state-ok', label: 'Done' },
    skipped: { Icon: MinusCircle, color: 'text-fg-2', label: 'Skipped' },
    failed: { Icon: XOctagon, color: 'text-state-alarm', label: 'Failed' },
  }[step.state]
  return (
    <span className={cn('inline-flex w-24 shrink-0 items-center gap-1 font-medium', map.color)}>
      <map.Icon className={cn('size-4', step.state === 'running' && 'animate-spin')} aria-hidden="true" />
      {map.label}
    </span>
  )
}

function Progress({ jobId, onClose }: { jobId: string; onClose: () => void }) {
  const queryClient = useQueryClient()
  const job = useQuery(rebuildJobQuery(jobId))
  const j = job.data
  const ended = j !== undefined && j.state !== 'running'
  if (ended) void queryClient.invalidateQueries({ queryKey: ['admin', 'rebuild', 'jobs'] })
  if (job.isError && j === undefined) return <QueryError what="the rebuild" error={job.error} onRetry={() => void job.refetch()} />
  if (j === undefined) return <p role="status" className="inline-flex items-center gap-2"><Loader2 className="size-4 animate-spin" aria-hidden="true" /> Starting…</p>
  const r = j.result
  return (
    <section aria-labelledby="rebuild-run-title" className="flex flex-col gap-3 rounded-card border border-line p-3">
      <h3 id="rebuild-run-title" className="font-semibold">Rebuild: {STATE_TEXT[j.state]}</h3>
      <ol aria-label="Steps" className="flex flex-col gap-1">
        {j.steps.map((st) => (
          <li key={st.id} data-step={st.id} className="flex items-baseline gap-x-2">
            <StepMark step={st} />
            <span className="min-w-0">
              <span className="font-medium">{st.label}</span>
              {st.detail !== '' && <span className="block text-fg-2 [overflow-wrap:anywhere]">{st.detail}</span>}
            </span>
          </li>
        ))}
      </ol>
      {j.state === 'done' && r !== null && (
        <p role="status" className={r.remaining === 0 && r.settled ? 'text-state-ok' : 'text-state-warning'}>
          {r.remaining === 0 && r.settled
            ? 'The services and paths are now what a fresh computation of the device data gives.'
            : `${formatCount(r.remaining)} services would still change, or the engines did not settle. Run it again; if it stays, report it.`}
        </p>
      )}
      {(j.state === 'failed' || j.state === 'interrupted') && (
        <p role="alert" className="inline-flex items-start gap-1 text-state-alarm">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden="true" /> {j.error} Each finished step stays done; the monitor goes on
          keeping services and paths current.
        </p>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        {j.hasSnapshot && (
          <a className="inline-flex items-center gap-1 rounded-chip border border-line bg-surface px-3 py-1.5 hover:bg-raised" href={rebuildSnapshotUrl(j.id)} download>
            <Download className="size-4" aria-hidden="true" /> Snapshot point (JSON)
          </a>
        )}
        <Button variant={ended ? 'primary' : 'secondary'} onClick={onClose}>{ended ? 'Close' : 'Hide (the rebuild continues)'}</Button>
      </div>
    </section>
  )
}

function History({ onOpen }: { onOpen: (id: string) => void }) {
  const jobs = useQuery(rebuildJobsQuery())
  const now = useNow()
  const { preferences } = usePreferences()
  if (jobs.isError) return <QueryError what="the earlier rebuilds" error={jobs.error} onRetry={() => void jobs.refetch()} />
  const items = jobs.data?.items ?? []
  if (items.length === 0) return null
  return (
    <section aria-labelledby="rebuild-history-title" className="flex flex-col gap-1">
      <h3 id="rebuild-history-title" className="section-label uppercase">Earlier rebuilds</h3>
      <ul className="flex flex-col gap-0.5">
        {items.map((j) => (
          <li key={j.id} data-history-row className="flex flex-wrap items-baseline gap-x-2">
            <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => { onOpen(j.id) }}>
              <RelativeTime iso={j.startedAt} now={now} zone={preferences.timeZone} />
            </button>
            <span>{STATE_TEXT[j.state]}</span>
            <span className="text-fg-2">
              by {j.requestedBy}
              {j.options.rediscover ? ' · devices read again' : ''}
              {j.options.regroup ? ' · fresh grouping' : ''}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}
