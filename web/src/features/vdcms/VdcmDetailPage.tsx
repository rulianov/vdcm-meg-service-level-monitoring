import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChevronLeft, Loader2, Pencil, RefreshCw, Trash2, Zap } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '@/api/client'
import { haGroupsQuery, modeOf } from '@/api/haGroups'
import { useSession } from '@/api/session'
import {
  VDCM_REFETCH_MS,
  deleteVdcm,
  rediscoverVdcm,
  testStoredVdcm,
  vdcmKeys,
  vdcmQuery,
  type TestResult,
  type Vdcm,
} from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { Tabs } from '@/components/ui/Tabs'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { TLS_MODE_LABEL, formatFingerprint } from '@/domain/vdcm'
import { formatClock, formatDateTime, formatRelative } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { ComplianceBadge } from '@/features/alarmAudit/ComplianceBadge'
import { TestSteps } from './ConnectionTestResult'
import { displayName, managementAddress, secondaryName } from './display'
import { deviceTagKeys } from '@/api/deviceTags'
import { DeviceTagChips } from '@/features/deviceTags'
import { HaModeBadge } from './HaModeBadge'
import { ProductBadge } from './ProductBadge'
import { ReachabilityChips } from './ReachabilityChip'
import { DETAIL_TABS, type DetailTab } from './search'
import { haRoleText } from './ha'
import { VdcmFormDialog } from './VdcmFormDialog'
import { VdcmMetricsPanel } from '@/features/metrics/MetricsPanels'
import { VdcmAlarmsPanel, VdcmServicesPanel } from './VdcmTabPanels'
import { HealthReasons } from '@/features/vdcmHealth/HealthReasons'
import { ReadinessPanel } from '@/features/readiness/ReadinessPanel'
import { CpuCharts, COMPACT_HEIGHT } from '@/features/vdcmHealth/CpuCharts'
import { CpuTempChip } from '@/features/vdcmHealth/CpuTempChip'
import { useSharedMetricsRange } from '@/features/timeWindow'
import { zoomRange } from '@/features/metrics/range'
import { HealthTab } from '@/features/vdcmHealth/HealthTab'
import { InterfacesTab } from '@/features/vdcmHealth/InterfacesTab'
import { LicencesTab } from '@/features/vdcmHealth/LicencesTab'
import { ProcessesTab } from '@/features/vdcmHealth/ProcessesTab'
import { VdcmUpgradeTab } from '@/features/upgrade/VdcmUpgradeTab'

/** How long the page waits for a queued discovery to report before it says so. */
const DISCOVERY_WAIT_MS = 120_000
const DISCOVERY_POLL_MS = 2_000

interface Notice {
  tone: 'error' | 'info'
  text: string
}

interface QueuedDiscovery {
  /** `lastDiscoveryAt` when the request was queued; a different value means a discovery has finished. */
  baseline: string | undefined
  at: number
}

function Definition({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <dt className="section-label">{term}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  )
}

function OverviewPanel({ vdcm, onOpenTab, onOpenMetrics }: { vdcm: Vdcm; onOpenTab: (tab: DetailTab) => void; onOpenMetrics?: ((section: string) => void) | undefined }) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  // The CPU block follows the shared time window of the header, like every chart; a drag over a chart zooms it.
  const { range, setRange } = useSharedMetricsRange()
  const cpuSync = `overview-${useId()}`
  const when = (iso: string | undefined) => (iso === undefined ? '–' : formatDateTime(new Date(iso), zone))
  const { read, privileged } = vdcm.credentials
  // The group's name and mode; only asked for when the device is in a group, and the id is shown until it arrives.
  const groups = useQuery({ ...haGroupsQuery, enabled: vdcm.ha.groupId !== null })
  const group = groups.data?.items.find((g) => g.id === vdcm.ha.groupId)
  const passwordText = (set: boolean) => (set ? 'Password set' : 'No password stored')
  return (
    <div className="grid grid-cols-1 gap-x-8 gap-y-5 lg:grid-cols-2">
      <HealthReasons vdcmId={vdcm.id} health={vdcm.health} onOpenTab={onOpenTab} />
      <ReadinessPanel vdcmId={vdcm.id} vdcmName={displayName(vdcm)} />
      <div className="lg:col-span-2">
        <CpuCharts
          vdcmId={vdcm.id}
          range={range}
          zone={zone}
          syncKey={cpuSync}
          onZoom={(from, to) => {
            const zoomed = zoomRange(from, to)
            if (zoomed) setRange(zoomed)
          }}
          height={COMPACT_HEIGHT}
          heading="CPU"
          headline
          hostReachable={vdcm.enabled && vdcm.reachability.hostMetrics === 'up'}
          {...(onOpenMetrics && {
            onOpenMetrics: () => {
              onOpenMetrics('host-cpu')
            },
          })}
        />
      </div>
      <section aria-labelledby="ov-connection" className="flex flex-col gap-2">
        <h2 id="ov-connection" className="font-semibold">Connection</h2>
        <dl className="grid grid-cols-2 gap-3">
          <Definition term="Management address"><span className="num">{managementAddress(vdcm)}</span></Definition>
          <Definition term="Service metrics port"><span className="num">{vdcm.metricsServicePort}</span></Definition>
          <Definition term="Host metrics port"><span className="num">{vdcm.metricsHostPort}</span></Definition>
          <Definition term="Reachability since">{when(vdcm.reachability.since)}</Definition>
        </dl>
      </section>

      <section aria-labelledby="ov-tls" className="flex flex-col gap-2">
        <h2 id="ov-tls" className="font-semibold">TLS</h2>
        <dl className="grid grid-cols-1 gap-3">
          <Definition term="Verification">{TLS_MODE_LABEL[vdcm.tls.mode]}</Definition>
          {vdcm.tls.mode === 'pinned' && (
            <Definition term="Pinned fingerprint (SHA-256)">
              {vdcm.tls.fingerprint ? <span className="num break-all">{formatFingerprint(vdcm.tls.fingerprint)}</span> : 'None'}
            </Definition>
          )}
        </dl>
      </section>

      <section aria-labelledby="ov-credentials" className="flex flex-col gap-2">
        <h2 id="ov-credentials" className="font-semibold">Credentials</h2>
        <dl className="grid grid-cols-2 gap-3">
          <Definition term="Read user"><span className="num">{read.username}</span></Definition>
          <Definition term="Read password">{passwordText(read.passwordSet)}</Definition>
          <Definition term="Privileged user">
            {privileged ? <span className="num">{privileged.username}</span> : 'None'}
          </Definition>
          <Definition term="Privileged password">{privileged ? passwordText(privileged.passwordSet) : '–'}</Definition>
        </dl>
        <p className="text-data text-fg-2">Passwords are write-only: they are stored encrypted and never shown.</p>
      </section>

      <section aria-labelledby="ov-ha" className="flex flex-col gap-2">
        <h2 id="ov-ha" className="font-semibold">High availability</h2>
        <dl className="grid grid-cols-2 gap-3">
          <Definition term="HA role">{haRoleText(vdcm.ha)}</Definition>
          <Definition term="HA group">
            {vdcm.ha.groupId ? (
              group ? (
                <span className="inline-flex flex-wrap items-center gap-2">
                  <span>{group.name}</span>
                  {group.type === 'pair' && modeOf(group) === 'active_active' && <HaModeBadge />}
                </span>
              ) : (
                <span className="num">{vdcm.ha.groupId}</span>
              )
            ) : (
              'None'
            )}
          </Definition>
          <Definition term="Node state">{vdcm.nodeActiveState ?? '–'}</Definition>
        </dl>
      </section>

      <section aria-labelledby="ov-monitoring" className="flex flex-col gap-2 lg:col-span-2">
        <h2 id="ov-monitoring" className="font-semibold">Monitoring</h2>
        <dl className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <Definition term="Monitoring">{vdcm.enabled ? 'Enabled' : 'Disabled'}</Definition>
          <Definition term="Type"><ProductBadge product={vdcm.product} /></Definition>
          {vdcm.nodeType !== undefined && vdcm.nodeType !== '' && (
            <Definition term="Node type (reported by the device)">{vdcm.nodeType}</Definition>
          )}
          <Definition term="Tags">{vdcm.tags.length > 0 ? vdcm.tags.join(', ') : 'None'}</Definition>
          <Definition term="Last discovery">{when(vdcm.lastDiscoveryAt)}</Definition>
          <Definition term="Added">{when(vdcm.createdAt)}</Definition>
        </dl>
      </section>
    </div>
  )
}

interface VdcmDetailPageProps {
  id: string
  tab: DetailTab
  onTabChange: (tab: DetailTab) => void
  /** Opens the Metrics tab at a section (`host-codec`: Codec Statistics); without it the Health tab offers no such link. */
  onOpenMetrics?: (section: string) => void
  /** Called after the device was deleted (the page then has nothing to show). */
  onDeleted: () => void
}

export function VdcmDetailPage({ id, tab, onTabChange, onOpenMetrics, onDeleted }: VdcmDetailPageProps) {
  const session = useSession()
  const { preferences } = usePreferences()
  const queryClient = useQueryClient()
  const toast = useToast()
  const now = useNow(5_000)
  const canEdit = hasRole(session.role, 'engineer')

  const [queued, setQueued] = useState<QueuedDiscovery | null>(null)
  const [notice, setNotice] = useState<Notice | null>(null)
  const [testOutcome, setTestOutcome] = useState<{ result: TestResult; at: Date } | null>(null)
  const [editOpen, setEditOpen] = useState(false)
  const [deleteOpen, setDeleteOpen] = useState(false)

  const query = useQuery({
    ...vdcmQuery(id),
    // While a discovery is pending, look every 2 s so completion shows up quickly.
    refetchInterval: (q) =>
      queued !== null && q.state.data?.lastDiscoveryAt === queued.baseline && Date.now() - queued.at < DISCOVERY_WAIT_MS
        ? DISCOVERY_POLL_MS
        : VDCM_REFETCH_MS,
  })
  const vdcm = query.data

  const discovery: 'idle' | 'waiting' | 'done' | 'timeout' =
    queued === null || vdcm === undefined
      ? 'idle'
      : vdcm.lastDiscoveryAt !== queued.baseline
        ? 'done'
        : now.getTime() - queued.at > DISCOVERY_WAIT_MS
          ? 'timeout'
          : 'waiting'

  const announced = useRef<number | null>(null)
  useEffect(() => {
    if (discovery === 'done' && queued !== null && announced.current !== queued.at) {
      announced.current = queued.at
      toast.success('Discovery completed.')
    }
  }, [discovery, queued, toast])

  const test = useMutation({
    mutationFn: () => testStoredVdcm(id, session.csrfToken),
    onMutate: () => {
      setNotice(null)
    },
    onSuccess: (result) => {
      setTestOutcome({ result, at: new Date() })
    },
    onError: (error) => {
      setNotice({ tone: 'error', text: error instanceof ApiError ? error.message : 'Could not reach the monitor to run the test.' })
    },
  })

  const rediscover = useMutation({
    mutationFn: () => rediscoverVdcm(id, session.csrfToken),
    onMutate: () => {
      setNotice(null)
    },
    onSuccess: () => {
      setQueued({ baseline: vdcm?.lastDiscoveryAt, at: Date.now() })
    },
    onError: (error) => {
      setNotice({
        tone: 'error',
        text:
          error instanceof ApiError && error.status === 503
            ? 'Discovery cannot be started right now: it is not running on the monitor (service unavailable). Try again later or ask an administrator.'
            : error instanceof ApiError
              ? error.message
              : 'Could not reach the monitor to start discovery.',
      })
    },
  })

  const remove = useMutation({
    mutationFn: () => deleteVdcm(id, session.csrfToken),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: vdcmKeys.detail(id) })
      void queryClient.invalidateQueries({ queryKey: vdcmKeys.lists() })
      void queryClient.invalidateQueries({ queryKey: deviceTagKeys.all })
      toast.success(vdcm ? `Deleted device ${displayName(vdcm)}.` : 'Deleted the device.')
      onDeleted()
    },
    onError: (error) => {
      toast.error(error instanceof ApiError ? `Could not delete the device: ${error.message}` : 'Could not reach the monitor to delete the device.')
    },
  })

  const back = (
    <Link to="/devices" className="inline-flex items-center gap-1 text-accent underline-offset-2 hover:underline">
      <ChevronLeft className="size-4" aria-hidden="true" />
      Devices
    </Link>
  )

  if (query.isPending) {
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Device</h1>
        {back}
        <SkeletonRows rows={4} label="Loading device" />
      </section>
    )
  }
  if (vdcm === undefined) {
    const notFound = query.error instanceof ApiError && query.error.status === 404
    return (
      <section aria-labelledby="page-title" className="flex flex-col gap-3">
        <h1 id="page-title" className="sr-only">Device</h1>
        {back}
        <EmptyState
          tone="error"
          title={notFound ? 'This device does not exist' : 'Could not load the device'}
          description={notFound ? 'It may have been deleted. Go back to the list to pick another.' : query.error.message}
          action={
            notFound ? undefined : (
              <Button
                onClick={() => {
                  void query.refetch()
                }}
              >
                Retry
              </Button>
            )
          }
        />
      </section>
    )
  }

  const second = secondaryName(vdcm)
  const zone = preferences.timeZone

  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-3">
      {back}

      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-3">
          <StateBadge state={vdcm.health} />
          <CpuTempChip vdcmId={id} reachable={vdcm.enabled && vdcm.reachability.hostMetrics === 'up'} />
          <h1 id="page-title" className="text-title font-semibold">
            {displayName(vdcm)}
          </h1>
          {second !== undefined && <span className="text-fg-2">{second}</span>}
          <ProductBadge product={vdcm.product} />
          <DeviceTagChips tags={vdcm.tags} />
          {!vdcm.enabled && (
            <span className="rounded-chip border border-line px-1 text-data text-fg-2">Disabled</span>
          )}
          {canEdit && (
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <Button
                onClick={() => {
                  test.mutate()
                }}
                disabled={test.isPending}
              >
                {test.isPending ? <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" /> : <Zap className="size-4" aria-hidden="true" />}
                {test.isPending ? 'Testing…' : 'Test connection'}
              </Button>
              <Button
                onClick={() => {
                  rediscover.mutate()
                }}
                disabled={rediscover.isPending || discovery === 'waiting'}
              >
                <RefreshCw className="size-4" aria-hidden="true" />
                Rediscover
              </Button>
              <Button
                onClick={() => {
                  setEditOpen(true)
                }}
              >
                <Pencil className="size-4" aria-hidden="true" />
                Edit
              </Button>
              <Button
                variant="danger"
                onClick={() => {
                  setDeleteOpen(true)
                }}
              >
                <Trash2 className="size-4" aria-hidden="true" />
                Delete
              </Button>
            </div>
          )}
        </div>
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-fg-2">
          <span className="num">{managementAddress(vdcm)}</span>
          <span>Version {vdcm.swVersion ?? 'unknown'}</span>
          <span>{haRoleText(vdcm.ha)}</span>
          <span>
            Last discovery{' '}
            {vdcm.lastDiscoveryAt === undefined ? (
              'never'
            ) : (
              <time dateTime={vdcm.lastDiscoveryAt} title={formatDateTime(new Date(vdcm.lastDiscoveryAt), zone)}>
                {formatRelative(new Date(vdcm.lastDiscoveryAt), now)}
              </time>
            )}
          </span>
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <ReachabilityChips vdcm={vdcm} />
          {vdcm.reachability.since !== undefined && (
            <span className="text-data text-fg-2">since {formatClock(new Date(vdcm.reachability.since), zone)}</span>
          )}
          <ComplianceBadge vdcmId={id} />
        </div>
        {query.isError && (
          <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
            Could not refresh. Showing data from {formatClock(new Date(query.dataUpdatedAt), zone)}.
          </p>
        )}
      </header>

      <div className="flex flex-col gap-2">
        {notice !== null && (
          <p role={notice.tone === 'error' ? 'alert' : 'status'} className="rounded-chip border border-state-alarm px-2 py-1.5">
            {notice.text}
          </p>
        )}
        <div role="status" aria-live="polite">
          {discovery === 'waiting' && (
            <p className="inline-flex items-center gap-2">
              <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
              Discovery queued. Waiting for the device to report.
            </p>
          )}
          {discovery === 'done' && vdcm.lastDiscoveryAt !== undefined && (
            <p>Discovery completed at {formatClock(new Date(vdcm.lastDiscoveryAt), zone)}.</p>
          )}
          {discovery === 'timeout' && (
            <p>Discovery has not reported back yet. It may still be running; this page keeps refreshing.</p>
          )}
        </div>
        {testOutcome !== null && (
          <div className="flex max-w-3xl flex-col gap-1 rounded-card border border-line p-3">
            <p className="text-data text-fg-2">Test of the saved definition at {formatClock(testOutcome.at, zone)}</p>
            <TestSteps result={testOutcome.result} />
          </div>
        )}
      </div>

      <Tabs label="Device sections" tabs={DETAIL_TABS} value={tab} onChange={onTabChange}>
        {tab === 'overview' ? (
          <OverviewPanel vdcm={vdcm} onOpenTab={onTabChange} onOpenMetrics={onOpenMetrics} />
        ) : tab === 'health' ? (
          <HealthTab vdcmId={id} onOpenTab={onTabChange} {...(onOpenMetrics && { onOpenMetrics })} />
        ) : tab === 'interfaces' ? (
          <InterfacesTab vdcmId={id} />
        ) : tab === 'processes' ? (
          <ProcessesTab vdcmId={id} />
        ) : tab === 'licences' ? (
          <LicencesTab vdcmId={id} />
        ) : tab === 'services' ? (
          <VdcmServicesPanel vdcmId={id} />
        ) : tab === 'alarms' ? (
          <VdcmAlarmsPanel vdcmId={id} />
        ) : tab === 'metrics' ? (
          <VdcmMetricsPanel vdcmId={id} />
        ) : // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- every tab has a panel today; the fallback is for a tab added to DETAIL_TABS before its panel
        tab === 'upgrade' ? (
          <VdcmUpgradeTab vdcm={vdcm} />
        ) : (
          <EmptyState
            title="Not implemented yet"
            description={`The ${DETAIL_TABS.find((t) => t.id === tab)?.label ?? tab} tab is not built yet (docs/UI_DESIGN.md §4.5). No data is shown here on purpose.`}
          />
        )}
      </Tabs>

      {canEdit && <VdcmFormDialog open={editOpen} onOpenChange={setEditOpen} vdcm={vdcm} />}
      {canEdit && (
        <ConfirmDialog
          open={deleteOpen}
          onOpenChange={setDeleteOpen}
          title={`Delete ${displayName(vdcm)}?`}
          description={
            <>
              <p>
                Monitoring of <span className="num">{managementAddress(vdcm)}</span> stops and the device disappears from
                the list. Services found on it are retired. Recorded history, incidents and alarms are kept.
              </p>
              <p className="mt-2">Nothing is changed on the device itself.</p>
            </>
          }
          confirmLabel="Delete device"
          destructive
          onConfirm={() => remove.mutateAsync()}
        />
      )}
    </section>
  )
}
