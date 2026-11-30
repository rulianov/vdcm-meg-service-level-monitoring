import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import {
  byWave,
  createJob,
  deletePackage,
  formatBytes,
  jobsQuery,
  packagesQuery,
  previewPlan,
  storageQuery,
  STRATEGY_HELP,
  STRATEGY_LABEL,
  upgradeKeys,
  type JobRequest,
  type Plan,
  type Strategy,
  type UpgradeJob,
  type UpgradeOptions,
  type UpgradePackage,
} from '@/api/upgrade'
import { vdcmsQuery, type Vdcm } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { cn } from '@/lib/cn'
import { JobStateChip } from './chips'
import { JobPanel } from './JobPanel'
import { NEW_UPGRADE_ID, PackageUpload } from './PackageUpload'

function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.problem?.errors?.[0]?.message ?? e.message
  return e instanceof Error ? e.message : 'Could not reach the monitor.'
}

export interface UpgradePageProps {
  /** The open job (`?job=`). */
  jobId?: string | undefined
  /** Devices to preselect (`?devices=`), from a device page. */
  devices?: string[] | undefined
  onOpenJob: (id: string | undefined) => void
}

/**
 * Upgrades (API_SPEC §3.10b, docs/DESIGN_VDCM_UPGRADE.md §6): upload a software package, choose devices and a strategy,
 * preview the order, run the dry run, start, and watch each device through its phases. Engineers see everything; the
 * actions that change anything need an administrator.
 */
export function UpgradePage({ jobId, devices, onOpenJob }: UpgradePageProps) {
  const session = useSession()
  const isAdmin = hasRole(session.role, 'admin')
  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-4 pb-8">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Software upgrade
        </h1>
        <p className="basis-full text-fg-2">
          Upgrades the vDCM application software. The device's REST API has no separate OS upgrade; the OS update flag exists for appliances only and is not
          used. Every upgrade pulls a settings backup first.
        </p>
      </header>
      {!isAdmin && (
        <p role="status" className="rounded-chip border border-line px-2 py-1.5 text-fg-2">
          You can follow upgrades here. Uploading packages, the dry run and starting an upgrade need an administrator.
        </p>
      )}
      {jobId !== undefined && (
        <div className="flex flex-col gap-2">
          <Button
            variant="ghost"
            className="w-fit"
            onClick={() => {
              onOpenJob(undefined)
            }}
          >
            ← All upgrades
          </Button>
          <JobPanel jobId={jobId} />
        </div>
      )}
      {jobId === undefined && (
        <>
          <Packages isAdmin={isAdmin} />
          {isAdmin && <NewUpgrade initialDevices={devices} onCreated={onOpenJob} />}
          <Jobs onOpen={onOpenJob} />
        </>
      )}
    </section>
  )
}

// ---- packages -------------------------------------------------------------------------------------------------------

function Packages({ isAdmin }: { isAdmin: boolean }) {
  const headingId = useId()
  const session = useSession()
  const queryClient = useQueryClient()
  const storage = useQuery(storageQuery())
  const list = useQuery(packagesQuery())
  const [toDelete, setToDelete] = useState<UpgradePackage | undefined>(undefined)
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <h2 id={headingId} className="font-semibold">
        Packages
      </h2>
      {storage.data !== undefined && (
        <p className="text-data text-fg-2">
          {storage.data.error !== undefined ? (
            <span className="text-state-alarm">Uploads are off: {storage.data.error}.</span>
          ) : (
            <>
              Package disk: {formatBytes(storage.data.freeBytes)} free of {formatBytes(storage.data.totalBytes)}; packages use{' '}
              {formatBytes(storage.data.usedBytes)}. At most {formatBytes(storage.data.maxPackageBytes)} per package; {formatBytes(storage.data.minFreeBytes)}{' '}
              must stay free.
            </>
          )}
        </p>
      )}
      {storage.data?.warning !== undefined && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          {storage.data.warning}
        </p>
      )}
      {isAdmin && storage.data !== undefined && storage.data.error === undefined && (
        <PackageUpload storage={storage.data} packages={list.data ?? []} onDiscard={setToDelete} />
      )}
      {list.isPending ? (
        <SkeletonRows rows={2} label="Loading packages" />
      ) : list.data === undefined ? (
        <QueryError what="the packages" error={list.error} onRetry={() => void list.refetch()} />
      ) : list.data.length === 0 ? (
        <EmptyState title="No packages" description="Upload a vDCM installer (.zip) to start." />
      ) : (
        <ul className="divide-y divide-line rounded-card border border-line">
          {list.data.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
              <span className="min-w-0 truncate font-medium">{p.fileName}</span>
              {p.version !== undefined && p.version !== '' && <span className="num text-data">{p.version}</span>}
              <span className="num text-data text-fg-2">{formatBytes(p.sizeBytes)}</span>
              <span className={cn('text-data', p.state === 'ready' ? 'text-state-ok' : p.state === 'failed' ? 'text-state-alarm' : 'text-state-warning')}>
                {p.state === 'ready'
                  ? p.expectedSha256
                    ? 'Ready, checksum verified'
                    : 'Ready (no checksum given)'
                  : p.state === 'uploading'
                    ? `Incomplete: ${formatBytes(p.receivedBytes)} received`
                    : (p.error ?? 'Failed')}
              </span>
              {isAdmin && (
                <Button
                  variant="ghost"
                  className="ml-auto"
                  aria-label={`Delete ${p.fileName}`}
                  disabled={(p.inUse?.length ?? 0) > 0}
                  title={(p.inUse?.length ?? 0) > 0 ? 'An unfinished upgrade uses it' : 'Delete from the monitor'}
                  onClick={() => {
                    setToDelete(p)
                  }}
                >
                  <Trash2 className="size-4" aria-hidden="true" />
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={toDelete !== undefined}
        onOpenChange={(o) => {
          if (!o) setToDelete(undefined)
        }}
        title="Delete the package"
        destructive
        confirmLabel="Delete"
        description={<p>{toDelete?.fileName} is deleted from the monitor's disk. Devices are not touched; the history of finished upgrades stays.</p>}
        onConfirm={async () => {
          if (toDelete === undefined) return
          await deletePackage(toDelete.id, session.csrfToken)
          void queryClient.invalidateQueries({
            queryKey: upgradeKeys.packages,
          })
          void queryClient.invalidateQueries({ queryKey: upgradeKeys.storage })
        }}
      />
    </section>
  )
}

// ---- a new upgrade ---------------------------------------------------------------------------------------------------

const STRATEGIES: Strategy[] = ['ha_rolling', 'rolling', 'single', 'bulk']

function haText(v: Vdcm): string {
  if (v.ha.groupId === null) return 'standalone'
  const state = v.nodeActiveState === undefined || v.nodeActiveState === '' ? '' : `, ${v.nodeActiveState.toLowerCase()}`
  return `${v.ha.role} of ${v.ha.groupName ?? 'a pair'}${state}`
}

function NewUpgrade({ initialDevices, onCreated }: { initialDevices: string[] | undefined; onCreated: (id: string) => void }) {
  const headingId = useId()
  const session = useSession()
  const queryClient = useQueryClient()
  const vdcms = useQuery(vdcmsQuery())
  const pkgs = useQuery(packagesQuery())
  const ready = (pkgs.data ?? []).filter((p) => p.state === 'ready')
  const [packageId, setPackageId] = useState('')
  const [selected, setSelected] = useState<Set<string>>(() => new Set(initialDevices ?? []))
  const [strategy, setStrategy] = useState<Strategy>('ha_rolling')
  const [batch, setBatch] = useState(1)
  const [soak, setSoak] = useState(300)
  const [onFailure, setOnFailure] = useState<'stop' | 'continue'>('stop')
  const [allowAlarms, setAllowAlarms] = useState(false)
  const [ack, setAck] = useState(false)
  const [reason, setReason] = useState('')
  const [plan, setPlan] = useState<Plan | undefined>(undefined)
  const [filter, setFilter] = useState('')

  const devices = useMemo(() => {
    const q = filter.trim().toLowerCase()
    return (vdcms.data?.items ?? []).filter(
      (v) => q === '' || v.name.toLowerCase().includes(q) || v.mgmtHost.includes(q) || (v.ha.groupName ?? '').toLowerCase().includes(q),
    )
  }, [vdcms.data, filter])
  const pkgID = packageId !== '' ? packageId : (ready[0]?.id ?? '')
  const options: UpgradeOptions = {
    strategy,
    soakSeconds: soak,
    onFailure,
    allowOpenAlarms: allowAlarms,
    acknowledgeOnAir: ack,
    ...(strategy === 'rolling' && { maxUnavailable: batch }),
  }
  const request: JobRequest = {
    packageId: pkgID,
    vdcmIds: [...selected],
    options,
    reason: reason.trim(),
  }

  const preview = useMutation({
    mutationFn: () => previewPlan(request, session.csrfToken),
    onSuccess: setPlan,
  })
  const create = useMutation({
    mutationFn: () => createJob(request, session.csrfToken),
    onSuccess: (j) => {
      void queryClient.invalidateQueries({ queryKey: upgradeKeys.all })
      onCreated(j.id)
    },
  })
  const changed = () => {
    setPlan(undefined)
    preview.reset()
    create.reset()
  }
  const toggle = (id: string) => {
    const next = new Set(selected)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    setSelected(next)
    changed()
  }
  const needsAck = strategy === 'bulk'
  const canPreview = pkgID !== '' && selected.size > 0 && (!needsAck || ack) && !(strategy === 'single' && selected.size !== 1)

  return (
    <section id={NEW_UPGRADE_ID} tabIndex={-1} aria-labelledby={headingId} className="flex flex-col gap-3 rounded-card border border-line p-3 outline-none">
      <h2 id={headingId} className="font-semibold">
        New upgrade
      </h2>
      {ready.length === 0 ? (
        <p className="text-fg-2">Upload a package first.</p>
      ) : (
        <label className="flex flex-col gap-1">
          <span className="text-data text-fg-2">Package</span>
          <select
            value={pkgID}
            onChange={(e) => {
              setPackageId(e.target.value)
              changed()
            }}
            className="w-fit max-w-full rounded-chip border border-line bg-surface px-2 py-1"
          >
            {ready.map((p) => (
              <option key={p.id} value={p.id}>
                {p.fileName}
                {p.version ? ` (${p.version})` : ''}
              </option>
            ))}
          </select>
        </label>
      )}

      <fieldset className="flex flex-col gap-1">
        <legend className="text-data text-fg-2">Devices ({selected.size} chosen)</legend>
        <input
          type="search"
          value={filter}
          onChange={(e) => {
            setFilter(e.target.value)
          }}
          placeholder="Filter by name, address or HA group"
          aria-label="Filter devices"
          className="w-full max-w-sm rounded-chip border border-line bg-surface px-2 py-1"
        />
        {vdcms.isPending ? (
          <SkeletonRows rows={3} label="Loading devices" />
        ) : (
          <ul className="grid max-h-72 gap-x-4 overflow-auto rounded-card border border-line p-2 sm:grid-cols-2">
            {devices.map((v) => (
              <li key={v.id}>
                <div className="flex items-start gap-2 py-1">
                  <input
                    id={`upgrade-device-${v.id}`}
                    type="checkbox"
                    checked={selected.has(v.id)}
                    onChange={() => {
                      toggle(v.id)
                    }}
                    className="mt-1"
                  />
                  <label htmlFor={`upgrade-device-${v.id}`} className="min-w-0">
                    <span className="font-medium">{v.name}</span> <span className="num text-data text-fg-2">{v.swVersion ?? ''}</span>
                    <span className="block text-data text-fg-2">
                      {v.mgmtHost} · {haText(v)}
                      {v.credentials.privileged === undefined ? ' · no privileged credential' : ''}
                    </span>
                  </label>
                </div>
              </li>
            ))}
          </ul>
        )}
      </fieldset>

      <fieldset className="flex flex-col gap-2">
        <legend className="text-data text-fg-2">Strategy</legend>
        <div className="grid gap-2 md:grid-cols-2">
          {STRATEGIES.map((s) => (
            <label key={s} className={cn('flex items-start gap-2 rounded-card border p-2', strategy === s ? 'border-accent' : 'border-line')}>
              <input
                type="radio"
                name="strategy"
                value={s}
                checked={strategy === s}
                onChange={() => {
                  setStrategy(s)
                  setAck(false)
                  changed()
                }}
                className="mt-1"
              />
              <span>
                <span className={cn('font-medium', s === 'bulk' && 'text-state-alarm')}>{STRATEGY_LABEL[s]}</span>
                {s === 'ha_rolling' && <span className="ml-1 text-data text-state-ok">recommended</span>}
                <span className="block text-data text-fg-2">{STRATEGY_HELP[s]}</span>
              </span>
            </label>
          ))}
        </div>
      </fieldset>

      <div className="flex flex-wrap gap-4">
        {strategy === 'rolling' && (
          <label className="flex flex-col gap-1">
            <span className="text-data text-fg-2">Devices at the same time</span>
            <input
              type="number"
              min={1}
              max={10}
              value={batch}
              onChange={(e) => {
                setBatch(Math.max(1, Number(e.target.value)))
                changed()
              }}
              className="w-24 rounded-chip border border-line bg-surface px-2 py-1"
            />
          </label>
        )}
        <label className="flex flex-col gap-1">
          <span className="text-data text-fg-2">Soak after each device (seconds)</span>
          <input
            type="number"
            min={0}
            max={86400}
            value={soak}
            onChange={(e) => {
              setSoak(Math.max(0, Number(e.target.value)))
              changed()
            }}
            className="w-28 rounded-chip border border-line bg-surface px-2 py-1"
          />
        </label>
        <label className="flex min-w-0 max-w-full flex-col gap-1">
          <span className="text-data text-fg-2">When a device fails</span>
          <select
            value={onFailure}
            onChange={(e) => {
              setOnFailure(e.target.value === 'continue' ? 'continue' : 'stop')
              changed()
            }}
            className="max-w-full rounded-chip border border-line bg-surface px-2 py-1"
          >
            <option value="stop">Stop the job (recommended)</option>
            <option value="continue">Go on with other devices (never its partner)</option>
          </select>
        </label>
        <label className="flex items-center gap-2 self-end">
          <input
            type="checkbox"
            checked={allowAlarms}
            onChange={(e) => {
              setAllowAlarms(e.target.checked)
              changed()
            }}
          />
          Allow devices with open critical alarms
        </label>
      </div>
      {needsAck && (
        <label className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
          <input
            type="checkbox"
            checked={ack}
            onChange={(e) => {
              setAck(e.target.checked)
              changed()
            }}
            className="mt-1"
          />
          <span>I understand that every chosen device restarts at the same time and their services go off air until the devices are back.</span>
        </label>
      )}
      <label className="flex flex-col gap-1">
        <span className="text-data text-fg-2">Reason (goes to the audit log)</span>
        <input
          value={reason}
          onChange={(e) => {
            setReason(e.target.value)
          }}
          maxLength={500}
          className="rounded-chip border border-line bg-surface px-2 py-1"
        />
      </label>
      <div className="flex flex-wrap gap-2">
        <Button
          disabled={!canPreview || preview.isPending}
          onClick={() => {
            preview.mutate()
          }}
        >
          Preview the order
        </Button>
        <Button
          variant="primary"
          disabled={plan === undefined || reason.trim() === '' || create.isPending}
          onClick={() => {
            create.mutate()
          }}
        >
          Create the upgrade job
        </Button>
      </div>
      {(preview.isError || create.isError) && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
          {errorText(preview.error ?? create.error)}
        </p>
      )}
      {plan !== undefined && <PlanPreview plan={plan} pkg={ready.find((p) => p.id === pkgID)} options={options} />}
      <p className="text-data text-fg-2">Creating the job changes nothing. Next you run the dry run, which reads each device; then you start it.</p>
    </section>
  )
}

/** "V26.01.01" and "26.1.1" are different spellings of what the device and the package call a version; compare the numbers. */
const versionKey = (v: string): string =>
  v
    .replace(/^v/i, '')
    .split(/[._]/)
    .map((n) => String(Number.parseInt(n, 10)))
    .join('.')

/**
 * What the job will do, before it is created: the package, the settings it runs with, and the devices in order with the
 * version each one has now and gets. Everything shown is the current form (any change clears the preview).
 */
function PlanPreview({ plan, pkg, options }: { plan: Plan; pkg: UpgradePackage | undefined; options: UpgradeOptions }) {
  const waves = byWave(plan.targets)
  const warnings = plan.warnings ?? []
  const newVersion = pkg?.version
  const same = newVersion === undefined ? [] : plan.targets.filter((t) => t.versionBefore !== undefined && versionKey(t.versionBefore) === versionKey(newVersion))
  const steps = `${plan.targets.length} device${plan.targets.length === 1 ? '' : 's'} in ${waves.length} step${waves.length === 1 ? '' : 's'}`
  return (
    <div className="flex flex-col gap-2 rounded-card border border-line p-2" aria-label="Planned order">
      <dl className="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-data text-fg-2">Package</dt>
        <dd>
          {pkg === undefined ? 'none chosen' : pkg.fileName}
          {pkg !== undefined && (
            <span className="text-data text-fg-2">
              {pkg.version === undefined ? '' : ` · installs ${pkg.version}`} · {formatBytes(pkg.sizeBytes)}
            </span>
          )}
        </dd>
        <dt className="text-data text-fg-2">Strategy</dt>
        <dd>
          {STRATEGY_LABEL[plan.strategy]} <span className="text-data text-fg-2">· {steps}</span>
        </dd>
        <dt className="text-data text-fg-2">Settings</dt>
        <dd className="text-data">
          wait {options.soakSeconds ?? 0} s after each device · if a device fails: {options.onFailure === 'continue' ? 'carry on with the others' : 'stop the job'} ·
          devices with open critical alarms: {options.allowOpenAlarms === true ? 'allowed' : 'not allowed'}
        </dd>
        <dt className="text-data text-fg-2">Each device</dt>
        <dd className="text-data">settings backup, upload the package, install, verify (the dry run checks all of this first, without changing anything)</dd>
      </dl>
      <ol className="flex flex-col gap-1">
        {waves.map((w, i) => (
          <li key={i} className="flex flex-wrap items-baseline gap-2">
            <span className="num w-16 shrink-0 text-data text-fg-2">Step {i + 1}</span>
            {w.map((t) => (
              <span key={t.vdcmId} className="rounded-chip border border-line px-1.5">
                {t.name}
                <span className="text-data text-fg-2">
                  {' '}
                  {t.haRole === 'standalone' ? '' : `${t.haRole}${t.wasActive === true ? ', active' : t.wasActive === false ? ', standby' : ''}`}
                  {t.versionBefore !== undefined && ` · ${t.versionBefore}${newVersion === undefined ? '' : ` → ${newVersion}`}`}
                </span>
                {t.needsSwitchover && <span className="text-data text-state-warning"> · pause for switch-over first</span>}
              </span>
            ))}
          </li>
        ))}
      </ol>
      {(warnings.length > 0 || same.length > 0) && (
        <ul className="flex flex-col gap-1 rounded-chip border border-state-warning px-2 py-1.5">
          {same.map((t) => (
            <li key={t.vdcmId}>
              {t.name} already runs {t.versionBefore}: this package installs the same version.
            </li>
          ))}
          {warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}
    </div>
  )
}

// ---- jobs -----------------------------------------------------------------------------------------------------------

function Jobs({ onOpen }: { onOpen: (id: string) => void }) {
  const headingId = useId()
  const jobs = useQuery(jobsQuery())
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <h2 id={headingId} className="font-semibold">
        Upgrade jobs
      </h2>
      {jobs.isPending ? (
        <SkeletonRows rows={3} label="Loading upgrade jobs" />
      ) : jobs.data === undefined ? (
        <QueryError what="the upgrade jobs" error={jobs.error} onRetry={() => void jobs.refetch()} />
      ) : jobs.data.length === 0 ? (
        <EmptyState title="No upgrades yet" description="Jobs appear here when they are created." />
      ) : (
        <JobList jobs={jobs.data} onOpen={onOpen} />
      )}
    </section>
  )
}

export function JobList({ jobs, onOpen }: { jobs: UpgradeJob[]; onOpen: (id: string) => void }) {
  return (
    <ul className="divide-y divide-line rounded-card border border-line">
      {jobs.map((j) => {
        const done = j.targets.filter((t) => t.state === 'succeeded').length
        return (
          <li key={j.id}>
            <button
              type="button"
              onClick={() => {
                onOpen(j.id)
              }}
              className="flex w-full flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-left hover:bg-surface"
            >
              <span className="min-w-0 truncate font-medium text-accent">{j.name}</span>
              <JobStateChip state={j.state} />
              <span className="text-data text-fg-2">
                {STRATEGY_LABEL[j.options.strategy]} · {done} of {j.targets.length} upgraded
              </span>
              <span className="ml-auto text-data text-fg-2">
                {j.createdBy}, <time dateTime={j.createdAt}>{new Date(j.createdAt).toLocaleString()}</time>
              </span>
            </button>
          </li>
        )
      })}
    </ul>
  )
}
