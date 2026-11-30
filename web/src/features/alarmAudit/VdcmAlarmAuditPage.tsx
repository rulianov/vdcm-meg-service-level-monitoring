import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronLeft, Loader2, Play, TriangleAlert, Wrench } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import {
  auditKeys,
  auditProfilesQuery,
  runAudit,
  vdcmAuditQuery,
  type AuditFacts,
  type ItemRef,
  type RemediateResponse,
  type VdcmAudit,
} from '@/api/alarmAudit'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { FindingsTable } from './FindingsTable'
import { RemediationDialog } from './RemediationDialog'
import { RunStatusChip, auditErrorText, findingKey } from './parts'

function Fact({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <dt className="section-label">{term}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  )
}

const onOff = (v: boolean | undefined) => (v === undefined ? 'Unknown' : v ? 'On' : 'Off')

/** What was read from the device next to the alarms (thumbnail switch, generateAlarms, families that could not be read, notes). */
function Facts({ facts }: { facts: AuditFacts }) {
  const missing = facts.missingFamilies ?? []
  const notes = facts.notes ?? []
  return (
    <section aria-labelledby="audit-facts" className="flex flex-col gap-2">
      <h2 id="audit-facts" className="font-semibold">
        Facts read from the device
      </h2>
      <dl className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Fact term="Thumbnails">{onOff(facts.thumbnailEnabled)}</Fact>
        <Fact term="generateAlarms">{facts.generateAlarms !== undefined && facts.generateAlarms !== '' ? facts.generateAlarms : 'Unknown'}</Fact>
        <Fact term="Node sends northbound">{onOff(facts.nodeSendNorthbound)}</Fact>
        <Fact term="Families not read">{missing.length > 0 ? missing.join(', ') : 'None'}</Fact>
        <div className="col-span-2 flex flex-col gap-0.5 lg:col-span-4">
          <dt className="section-label">Notes</dt>
          <dd>
            {notes.length > 0 ? (
              <ul className="list-disc pl-5">
                {notes.map((n, i) => (
                  <li key={i}>{n}</li>
                ))}
              </ul>
            ) : (
              'None'
            )}
          </dd>
        </div>
      </dl>
    </section>
  )
}

interface VdcmAlarmAuditPageProps {
  id: string
  /** Profile id from the URL; absent means the default profile. */
  profileId: string | undefined
  onProfileChange: (profileId: string | undefined) => void
}

/** The latest alarm-settings audit of one vDCM, with Run audit (engineer and above) and Fix drift (admin). */
export function VdcmAlarmAuditPage({ id, profileId, onProfileChange }: VdcmAlarmAuditPageProps) {
  const session = useSession()
  const { preferences } = usePreferences()
  const queryClient = useQueryClient()
  const toast = useToast()
  const now = useNow()
  const canRun = hasRole(session.role, 'engineer')
  const canFix = hasRole(session.role, 'admin')

  const query = useQuery(vdcmAuditQuery(id, profileId))
  const profiles = useQuery(auditProfilesQuery())
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const [fixOpen, setFixOpen] = useState(false)
  const [runError, setRunError] = useState<string | null>(null)

  const audit = query.data
  const findings = useMemo(() => audit?.findings ?? [], [audit])

  // Rows chosen in the table that can still be fixed; a refreshed audit may have made some of them compliant.
  const items = useMemo<ItemRef[]>(
    () => findings.filter((f) => f.remediable && f.status !== 'compliant' && selected.has(findingKey(f))).map((f) => ({ scope: f.scope, alarmId: f.alarmId })),
    [findings, selected],
  )

  function show(next: VdcmAudit) {
    queryClient.setQueryData(auditKeys.detail(id, profileId), next)
    void queryClient.invalidateQueries({ queryKey: auditKeys.summaries() })
  }

  const run = useMutation({
    mutationFn: () => runAudit(id, session.csrfToken, profileId),
    onMutate: () => {
      setRunError(null)
    },
    onSuccess: (next) => {
      show(next)
      toast.success(next.status === 'error' ? 'The audit finished with an error.' : 'Audit finished.')
    },
    onError: (error) => {
      setRunError(auditErrorText(error, 'run'))
    },
  })

  function applied(response: RemediateResponse) {
    if (response.audit) show(response.audit)
    else void queryClient.invalidateQueries({ queryKey: auditKeys.all })
    setSelected(new Set())
    if (response.outcome && response.outcome.failed.length === 0) toast.success('Drift fixed.')
  }

  const back = (name: string | undefined) => (
    <Link to="/devices/$id" params={{ id }} className="inline-flex items-center gap-1 text-accent underline-offset-2 hover:underline">
      <ChevronLeft className="size-4" aria-hidden="true" />
      {name ?? 'Device'}
    </Link>
  )

  if (query.isPending) {
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Alarm audit</h1>
        {back(undefined)}
        <SkeletonRows rows={6} label="Loading the alarm audit" />
      </section>
    )
  }
  if (audit === undefined) {
    const notFound = query.error instanceof ApiError && query.error.status === 404
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Alarm audit</h1>
        {back(undefined)}
        {notFound ? (
          <EmptyState tone="error" title="Nothing to show here" description={`${query.error.message}. Go back to pick another device or profile.`} />
        ) : (
          <QueryError what="the alarm audit" error={query.error} onRetry={() => void query.refetch()} />
        )}
      </section>
    )
  }

  const zone = preferences.timeZone
  const stale = audit.status === 'error' && audit.checkedAt !== null
  const hasFindings = audit.findings.length > 0
  const profileList = profiles.data?.items ?? []
  const defaultProfile = profileList.find((p) => p.isDefault)
  const drift = audit.findings.filter((f) => f.status !== 'compliant' && f.status !== 'unknown').length

  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-3">
      {back(audit.vdcm.name)}

      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-3">
          <RunStatusChip status={audit.status} title={audit.error} />
          <h1 id="page-title" className="text-title font-semibold">
            Alarm audit <span className="text-fg-2">{audit.vdcm.name}</span>
          </h1>
          <div className="ml-auto flex flex-wrap items-center gap-2">
            {canRun && (
              <Button
                onClick={() => {
                  run.mutate()
                }}
                disabled={run.isPending}
              >
                {run.isPending ? <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" /> : <Play className="size-4" aria-hidden="true" />}
                {run.isPending ? 'Reading the device…' : 'Run audit'}
              </Button>
            )}
            {canFix && (
              <Button
                variant="primary"
                onClick={() => {
                  setFixOpen(true)
                }}
                disabled={run.isPending || !hasFindings}
              >
                <Wrench className="size-4" aria-hidden="true" />
                {items.length > 0 ? `Fix drift (${items.length} selected)` : 'Fix drift'}
              </Button>
            )}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-fg-2">
          <span>Profile {audit.profile.name}</span>
          <span className="num">{audit.vdcm.mgmtHost}</span>
          {audit.checkedAt !== null && (
            <span>
              Checked <RelativeTime iso={audit.checkedAt} now={now} zone={zone} />
              {audit.trigger !== undefined && audit.trigger !== '' && ` (${audit.trigger})`}
            </span>
          )}
          <span>
            {audit.vdcm.hasPrivilegedCredential ? 'Privileged credential stored' : 'No privileged credential'}
          </span>
          {profileList.length > 1 && (
            <SelectFilter
              label="Profile"
              anyLabel={defaultProfile ? `${defaultProfile.name} (default)` : 'Default profile'}
              value={profileId ?? ''}
              options={profileList.filter((p) => !p.isDefault).map((p) => ({ value: p.id, label: p.name }))}
              onChange={(v) => {
                setSelected(new Set())
                onProfileChange(v === '' ? undefined : v)
              }}
            />
          )}
        </div>
        {hasFindings && (
          <p className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span className="num">{audit.required}</span> required ·{' '}
            <span><span className="num">{audit.compliant}</span> compliant</span> ·{' '}
            <span><span className="num">{drift}</span> drifted</span>
            {audit.unknown > 0 && (
              <span>
                · <span className="num">{audit.unknown}</span> not checked
              </span>
            )}
          </p>
        )}
        {canFix && !audit.vdcm.hasPrivilegedCredential && (
          <p className="text-fg-2">
            This device has no privileged credential, so drift cannot be fixed from here. Add one when editing the device.
          </p>
        )}
        {query.isError && (
          <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
            Could not refresh. Showing the data loaded earlier.
          </p>
        )}
      </header>

      {stale && (
        <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-warning px-2 py-1.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
          <span>
            <span className="font-semibold">Stale result.</span> The latest audit attempt failed
            {audit.error !== undefined && audit.error !== '' ? `: ${audit.error}` : ''}. The findings below are from the last successful
            audit{audit.checkedAt !== null && <>, <RelativeTime iso={audit.checkedAt} now={now} zone={zone} /></>}.
          </span>
        </p>
      )}
      {runError !== null && (
        <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
          {runError}
        </p>
      )}
      {audit.status === 'partial' && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Some alarm families could not be read. Their rows say Not checked and are not counted as drift.
        </p>
      )}

      {hasFindings ? (
        <FindingsTable
          findings={audit.findings}
          selection={canFix ? { selected, onChange: setSelected } : undefined}
        />
      ) : audit.status === 'never' ? (
        <EmptyState
          title="This device has never been audited"
          description={canRun ? 'Run an audit to read its alarm settings now. The monitor also audits every device hourly.' : 'The monitor audits every device hourly. An engineer can run one now.'}
        />
      ) : (
        <EmptyState
          tone={audit.status === 'error' ? 'error' : 'neutral'}
          title={audit.status === 'error' ? 'The device could not be audited' : 'No findings'}
          description={audit.error ?? 'The profile has no required alarms.'}
        />
      )}

      {hasFindings && <Facts facts={audit.facts} />}

      {canFix && (
        <RemediationDialog
          open={fixOpen}
          onOpenChange={setFixOpen}
          vdcmId={id}
          profileId={profileId}
          items={items.length > 0 ? items : undefined}
          onApplied={applied}
        />
      )}
    </section>
  )
}
