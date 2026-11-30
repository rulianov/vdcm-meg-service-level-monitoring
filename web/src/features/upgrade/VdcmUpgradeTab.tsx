import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Archive, ArrowUpCircle, Download } from 'lucide-react'
import { useId } from 'react'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { backupDownloadUrl, backupNow, backupsQuery, formatBytes, jobsQuery, upgradeKeys } from '@/api/upgrade'
import type { Vdcm } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { JobStateChip } from './chips'

/**
 * Upgrade tab of a device: the version it runs, its settings backups (download, or pull one now) and the upgrade jobs
 * that included it, with a way into a new upgrade of this device on the Upgrades page.
 */
export function VdcmUpgradeTab({ vdcm }: { vdcm: Vdcm }) {
  const session = useSession()
  const isAdmin = hasRole(session.role, 'admin')
  const isEngineer = hasRole(session.role, 'engineer')
  const queryClient = useQueryClient()
  const backupsId = useId()
  const jobsId = useId()
  const backups = useQuery({ ...backupsQuery(vdcm.id), enabled: isEngineer })
  const jobs = useQuery({ ...jobsQuery(vdcm.id), enabled: isEngineer })
  const pull = useMutation({
    mutationFn: () => backupNow(vdcm.id, session.csrfToken),
    onSuccess: () =>
      void queryClient.invalidateQueries({
        queryKey: upgradeKeys.backups(vdcm.id),
      }),
  })

  if (!isEngineer) {
    return <EmptyState title="Engineers only" description="Software upgrades and settings backups are shown to engineers and administrators." />
  }
  const noPriv = vdcm.credentials.privileged === undefined
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <p>
          Software <span className="num font-semibold">{vdcm.swVersion ?? 'not known'}</span>
          {vdcm.ha.groupId !== null && (
            <span className="text-fg-2">
              {' '}
              · {vdcm.ha.role} of {vdcm.ha.groupName ?? 'a pair'}
              {vdcm.nodeActiveState ? `, ${vdcm.nodeActiveState.toLowerCase()}` : ''}
            </span>
          )}
        </p>
        <Link
          to="/upgrades"
          search={{ devices: [vdcm.id] }}
          className="ml-auto inline-flex items-center gap-1.5 rounded-chip border border-line px-3 py-1 font-medium hover:bg-raised"
        >
          <ArrowUpCircle className="size-4" aria-hidden="true" />
          Plan an upgrade…
        </Link>
      </div>
      {noPriv && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          No privileged (Rest user) credential is stored for this device: it cannot be backed up or upgraded until one is added.
        </p>
      )}

      <section aria-labelledby={backupsId} className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h2 id={backupsId} className="font-semibold">
            Settings backups
          </h2>
          {isAdmin && (
            <Button
              className="ml-auto"
              disabled={noPriv || pull.isPending}
              onClick={() => {
                pull.mutate()
              }}
              title="Reads the settings backup (.tgz) from the device; nothing is written"
            >
              <Archive className="size-4" aria-hidden="true" />
              {pull.isPending ? 'Pulling…' : 'Back up now'}
            </Button>
          )}
        </div>
        {pull.isError && (
          <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
            {pull.error instanceof ApiError ? pull.error.message : 'Could not reach the monitor.'}
          </p>
        )}
        {backups.isPending ? (
          <SkeletonRows rows={2} label="Loading backups" />
        ) : backups.data === undefined ? (
          <QueryError what="the backups" error={backups.error} onRetry={() => void backups.refetch()} />
        ) : backups.data.length === 0 ? (
          <EmptyState title="No backups" description="A backup is pulled before every upgrade; an administrator can also pull one now." />
        ) : (
          <ul className="divide-y divide-line rounded-card border border-line">
            {backups.data.map((b) => (
              <li key={b.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
                <span className="min-w-0 truncate font-mono text-data">{b.fileName}</span>
                <span className="num text-data text-fg-2">{formatBytes(b.sizeBytes)}</span>
                <span className="text-data text-fg-2">
                  {b.jobId ? 'before an upgrade' : 'by hand'}, <time dateTime={b.createdAt}>{new Date(b.createdAt).toLocaleString()}</time>
                </span>
                {isAdmin && (
                  <a href={backupDownloadUrl(b.id)} download className="ml-auto inline-flex items-center gap-1 text-accent underline-offset-2 hover:underline">
                    <Download className="size-4" aria-hidden="true" />
                    Download
                  </a>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-labelledby={jobsId} className="flex flex-col gap-2">
        <h2 id={jobsId} className="font-semibold">
          Upgrades of this device
        </h2>
        {jobs.isPending ? (
          <SkeletonRows rows={2} label="Loading upgrades" />
        ) : jobs.data === undefined ? (
          <QueryError what="the upgrades" error={jobs.error} onRetry={() => void jobs.refetch()} />
        ) : jobs.data.length === 0 ? (
          <EmptyState title="No upgrades" description="This device has not been upgraded from the monitor." />
        ) : (
          <ul className="divide-y divide-line rounded-card border border-line">
            {jobs.data.map((j) => {
              const t = j.targets.find((x) => x.vdcmId === vdcm.id)
              return (
                <li key={j.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
                  <Link to="/upgrades" search={{ job: j.id }} className="min-w-0 truncate font-medium text-accent underline-offset-2 hover:underline">
                    {j.name}
                  </Link>
                  <JobStateChip state={j.state} />
                  {t !== undefined && (
                    <span className="num text-data text-fg-2">
                      {t.versionBefore ?? '?'}
                      {t.versionAfter ? ` → ${t.versionAfter}` : ''}
                    </span>
                  )}
                  <time className="ml-auto text-data text-fg-2" dateTime={j.createdAt}>
                    {new Date(j.createdAt).toLocaleString()}
                  </time>
                </li>
              )
            })}
          </ul>
        )}
      </section>
    </div>
  )
}
