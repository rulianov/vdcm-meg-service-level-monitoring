import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Play, ShieldCheck, SkipForward, Square } from 'lucide-react'
import { useId, useState } from 'react'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import {
  backupDownloadUrl,
  byWave,
  cancelJob,
  continueJob,
  eventsQuery,
  isActiveJob,
  jobQuery,
  runPreflight,
  startJob,
  STRATEGY_LABEL,
  upgradeKeys,
  type UpgradeJob,
  type UpgradeTarget,
} from '@/api/upgrade'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { useNow } from '@/lib/useNow'
import { CheckIcon, JobStateChip, PhaseSteps, TargetStateChip } from './chips'
import { ActionDialog } from './ActionDialog'

function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.problem?.errors?.[0]?.message ?? e.message
  return 'Could not reach the monitor.'
}

type Dialog = 'start' | 'continue' | 'force' | 'cancel' | undefined

/** One upgrade job: its plan by wave with live progress per device, the pre-flight, the actions and the log. */
export function JobPanel({ jobId }: { jobId: string }) {
  const headingId = useId()
  const session = useSession()
  const isAdmin = hasRole(session.role, 'admin')
  const queryClient = useQueryClient()
  const query = useQuery(jobQuery(jobId))
  const job = query.data
  const events = useQuery({
    ...eventsQuery(jobId, job !== undefined && isActiveJob(job)),
    enabled: job !== undefined,
  })
  const [dialog, setDialog] = useState<Dialog>(undefined)
  const now = useNow(30_000)

  const refresh = (j: UpgradeJob) => {
    queryClient.setQueryData(upgradeKeys.job(j.id), j)
    void queryClient.invalidateQueries({ queryKey: upgradeKeys.all })
  }
  const preflight = useMutation({
    mutationFn: () => runPreflight(jobId, session.csrfToken),
    onSuccess: refresh,
  })

  if (query.isPending) return <SkeletonRows rows={4} label="Loading the upgrade job" />
  if (job === undefined) return <QueryError what="the upgrade job" error={query.error} onRetry={() => void query.refetch()} />

  const preflightFresh = job.preflight !== undefined && now.getTime() - new Date(job.preflight.at).getTime() < 30 * 60_000
  const canStart = isAdmin && job.state === 'planned' && job.preflight?.ok === true && preflightFresh
  const gated = job.targets.filter((t) => t.state === 'awaiting_switchover')
  const bulk = job.options.strategy === 'bulk'

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3 rounded-card border border-line p-3">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 id={headingId} className="min-w-0 truncate font-semibold">
          {job.name}
        </h2>
        <JobStateChip state={job.state} />
        <span className="text-data text-fg-2">
          {STRATEGY_LABEL[job.options.strategy]} · {job.targets.length} device
          {job.targets.length === 1 ? '' : 's'}
          {job.package !== undefined && ` · ${job.package.fileName}${job.package.version ? ` (${job.package.version})` : ''}`}
        </span>
        {isAdmin && (
          <div className="ml-auto flex flex-wrap gap-2">
            {job.state === 'planned' && (
              <Button
                onClick={() => {
                  preflight.mutate()
                }}
                disabled={preflight.isPending}
                title="Reads every device with its privileged account; nothing is written"
              >
                <ShieldCheck className="size-4" aria-hidden="true" />
                {preflight.isPending ? 'Checking…' : job.preflight ? 'Run the dry run again' : 'Dry run (pre-flight)'}
              </Button>
            )}
            {job.state === 'planned' && (
              <Button
                variant={bulk ? 'danger' : 'primary'}
                disabled={!canStart}
                onClick={() => {
                  setDialog('start')
                }}
              >
                <Play className="size-4" aria-hidden="true" />
                Start upgrade…
              </Button>
            )}
            {job.state === 'paused' && gated.length > 0 && (
              <>
                <Button
                  variant="primary"
                  onClick={() => {
                    setDialog('continue')
                  }}
                >
                  <SkipForward className="size-4" aria-hidden="true" />
                  Switched over — continue
                </Button>
                <Button
                  variant="danger"
                  onClick={() => {
                    setDialog('force')
                  }}
                >
                  Upgrade active device anyway…
                </Button>
              </>
            )}
            {!['succeeded', 'failed', 'cancelled'].includes(job.state) && (
              <Button
                onClick={() => {
                  setDialog('cancel')
                }}
              >
                <Square className="size-4" aria-hidden="true" />
                Cancel…
              </Button>
            )}
          </div>
        )}
      </header>

      {job.message !== undefined && job.message !== '' && (
        <p role="status" className={job.state === 'paused' || job.state === 'failed' ? 'rounded-chip border border-state-warning px-2 py-1.5' : 'text-fg-2'}>
          {job.message}
        </p>
      )}
      {preflight.isError && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
          {errorText(preflight.error)}
        </p>
      )}
      {job.state === 'planned' && !isAdmin && <p className="text-data text-fg-2">Running the dry run and starting the upgrade need an administrator.</p>}
      {job.state === 'planned' && isAdmin && job.preflight === undefined && (
        <p className="text-data text-fg-2">
          Next: run the dry run. It reads each device (version, HA state, partner, alarms) and changes nothing. Start is possible once it passes.
        </p>
      )}
      {job.state === 'planned' && job.preflight !== undefined && !preflightFresh && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          The dry run is older than 30 minutes; run it again before starting.
        </p>
      )}

      {job.preflight !== undefined && job.state === 'planned' && <PreflightView job={job} />}

      <Waves job={job} />

      <details className="rounded-card border border-line" open={job.state !== 'planned'}>
        <summary className="cursor-pointer px-3 py-2 font-medium">Log</summary>
        {events.data === undefined ? (
          <SkeletonRows rows={2} label="Loading the log" />
        ) : (
          <ol className="max-h-72 overflow-auto px-3 pb-2 font-mono text-data" aria-label="Job log">
            {events.data.map((e, i) => (
              <li key={i} className={e.level === 'error' ? 'text-state-alarm' : e.level === 'warning' ? 'text-state-warning' : undefined}>
                <time dateTime={e.at} className="text-fg-2">
                  {new Date(e.at).toLocaleTimeString()}
                </time>{' '}
                {e.message}
              </li>
            ))}
          </ol>
        )}
      </details>

      <ActionDialog
        open={dialog === 'start'}
        onOpenChange={(o) => {
          if (!o) setDialog(undefined)
        }}
        title={bulk ? 'Start a BULK upgrade' : 'Start the upgrade'}
        destructive
        confirmLabel="Upgrade now"
        typeToConfirm={bulk ? 'BULK' : undefined}
        withSchedule
        description={
          <>
            <p>
              {job.targets.length} device{job.targets.length === 1 ? '' : 's'} will be upgraded with {job.package?.fileName ?? 'the package'}: settings backup,
              upload, install, restart, verify.{' '}
              {bulk
                ? 'ALL devices restart at the same time: their services go OFF AIR until they are back.'
                : 'Services on a device are interrupted while it restarts unless its partner carries them.'}
            </p>
            <p className="mt-2">There is no automatic rollback: the device API has none. The settings backups are kept for a manual restore.</p>
          </>
        }
        onConfirm={async ({ muteAlarms, startAt }) => {
          refresh(
            await startJob(
              job.id,
              {
                confirm: true,
                muteAlarms,
                ...(startAt !== undefined && { startAt }),
              },
              session.csrfToken,
            ),
          )
        }}
      />
      <ActionDialog
        open={dialog === 'continue'}
        onOpenChange={(o) => {
          if (!o) setDialog(undefined)
        }}
        title="Continue after the switch-over"
        confirmLabel="Continue"
        description={
          <p>
            The monitor reads {gated.map((t) => t.name).join(', ')} again and upgrades {gated.length === 1 ? 'it' : 'them'} only if no longer active. If one
            still carries the services, the job pauses again.
          </p>
        }
        onConfirm={async () => {
          refresh(await continueJob(job.id, { force: false, acknowledgeOnAir: false }, session.csrfToken))
        }}
      />
      <ActionDialog
        open={dialog === 'force'}
        onOpenChange={(o) => {
          if (!o) setDialog(undefined)
        }}
        title="Upgrade the ACTIVE device"
        destructive
        confirmLabel="Upgrade while active"
        typeToConfirm="ON AIR"
        description={
          <p>
            {gated.map((t) => t.name).join(', ')} still carr
            {gated.length === 1 ? 'ies' : 'y'} the services. Upgrading now restarts {gated.length === 1 ? 'it' : 'them'}: the services go through a failover to
            the partner, or off air if the pair does not fail over.
          </p>
        }
        onConfirm={async () => {
          refresh(await continueJob(job.id, { force: true, acknowledgeOnAir: true }, session.csrfToken))
        }}
      />
      <ActionDialog
        open={dialog === 'cancel'}
        onOpenChange={(o) => {
          if (!o) setDialog(undefined)
        }}
        title="Cancel the upgrade"
        destructive
        confirmLabel="Cancel the job"
        cancelLabel="Keep it"
        description={
          <p>
            Devices not started are not touched. A device that is uploading stops and its partial file is deleted. A device whose installation has started
            cannot be stopped: the monitor watches it to the end.
          </p>
        }
        onConfirm={async () => {
          refresh(await cancelJob(job.id, session.csrfToken))
        }}
      />
    </section>
  )
}

function PreflightView({ job }: { job: UpgradeJob }) {
  const pf = job.preflight
  if (pf === undefined) return null
  return (
    <div className="flex flex-col gap-2">
      <h3 className="flex items-center gap-2 font-medium">
        Dry run <span className="text-data font-normal text-fg-2">{new Date(pf.at).toLocaleString()}</span>
        <span className={pf.ok ? 'text-state-ok' : 'text-state-alarm'}>{pf.ok ? '— ready to start' : '— blocked'}</span>
      </h3>
      <ul className="grid gap-2 md:grid-cols-2">
        {pf.devices.map((d) => (
          <li key={d.vdcmId} className="rounded-card border border-line p-2">
            <p className="flex flex-wrap items-center gap-2 font-medium">
              {d.name}
              {d.softwareVersion !== undefined && <span className="num text-data font-normal text-fg-2">{d.softwareVersion}</span>}
              {d.osVersion !== undefined && d.osVersion !== '' && <span className="text-data font-normal text-fg-2">· {d.osVersion}</span>}
            </p>
            <ul className="mt-1 flex flex-col gap-1">
              {d.checks.map((c) => (
                <li key={c.id} className="flex items-start gap-2">
                  <CheckIcon status={c.status} />
                  <span className="min-w-0">
                    <span className="font-medium">{c.label}:</span> {c.message}
                  </span>
                </li>
              ))}
            </ul>
          </li>
        ))}
      </ul>
    </div>
  )
}

function Waves({ job }: { job: UpgradeJob }) {
  const waves = byWave(job.targets)
  return (
    <ol className="flex flex-col gap-2" aria-label="Upgrade order">
      {waves.map((targets, i) => (
        <li key={i} className="rounded-card border border-line">
          <p className="border-b border-line px-3 py-1.5 text-data font-medium text-fg-2">
            Step {i + 1} of {waves.length}
            {targets.length > 1 ? ` — ${targets.length} devices at the same time` : ''}
          </p>
          <ul className="divide-y divide-line">
            {targets.map((t) => (
              <TargetRow key={t.vdcmId} t={t} />
            ))}
          </ul>
        </li>
      ))}
    </ol>
  )
}

function role(t: UpgradeTarget): string {
  if (t.haRole === 'standalone') return 'standalone'
  const active = t.wasActive === null ? 'state unknown' : t.wasActive ? 'active' : 'standby'
  return `${t.haRole} of ${t.haGroupName ?? 'a pair'}, ${active}`
}

function TargetRow({ t }: { t: UpgradeTarget }) {
  return (
    <li className="flex flex-col gap-1.5 px-3 py-2">
      <p className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="font-medium">{t.name}</span>
        <TargetStateChip state={t.state} />
        <span className="text-data text-fg-2">{role(t)}</span>
        {t.needsSwitchover && <span className="text-data text-state-warning">pauses for the switch-over</span>}
        <span className="num ml-auto text-data text-fg-2">
          {t.versionBefore ?? '?'}
          {t.versionAfter !== undefined && t.versionAfter !== '' ? ` → ${t.versionAfter}` : ''}
        </span>
      </p>
      <PhaseSteps phase={t.phase} state={t.state} progress={t.progress} />
      {t.message !== undefined && t.message !== '' && <p className={t.state === 'failed' ? 'text-state-alarm' : 'text-fg-2'}>{t.message}</p>}
      {t.backupId !== undefined && t.backupId !== '' && (
        <a
          className="inline-flex w-fit items-center gap-1 text-data text-accent underline-offset-2 hover:underline"
          href={backupDownloadUrl(t.backupId)}
          download
        >
          <Download className="size-3.5" aria-hidden="true" />
          Settings backup taken before the upgrade
        </a>
      )}
    </li>
  )
}
