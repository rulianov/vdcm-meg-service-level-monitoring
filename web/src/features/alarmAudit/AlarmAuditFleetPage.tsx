import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Info, KeyRound } from 'lucide-react'
import { useId, useMemo } from 'react'
import { RUN_STATUSES, auditProfilesQuery, auditSummaryQuery, type SummaryRow } from '@/api/alarmAudit'
import { Button } from '@/components/ui/Button'
import { CounterTile } from '@/components/ui/CounterTile'
import { DataTable, dataTableColumns, type DataTableColumn } from '@/components/ui/DataTable'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SelectFilter } from '@/components/ui/SelectFilter'
import type { TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { AuditSearch } from './search'
import { RUN_META, RunStatusChip } from './parts'

const col = dataTableColumns<SummaryRow>()

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['privileged', 'checked'] as const

const STATUS_OPTIONS = RUN_STATUSES.map((s) => ({ value: s, label: s === 'never' ? 'Never audited' : RUN_META[s].label }))

function columns(profile: string | undefined, now: Date, zone: TimeZoneMode): DataTableColumn<SummaryRow>[] {
  return [
    col.display({
      id: 'name',
      header: 'Device',
      size: 200,
      minSize: 180,
      cell: (c) => {
        const r = c.row.original
        return (
          <span className="flex min-w-0 items-baseline gap-2">
            <Link
              to="/devices/$id/alarm-audit"
              params={{ id: r.vdcmId }}
              search={profile === undefined ? {} : { profile }}
              onClick={(event) => {
                event.stopPropagation() // the row opens the same page
              }}
              className="truncate font-medium text-accent underline-offset-2 hover:underline"
            >
              {r.name}
            </Link>
            <span className="num truncate text-fg-2">{r.mgmtHost}</span>
            {!r.enabled && <span className="rounded-chip border border-line px-1 text-data text-fg-2">Disabled</span>}
          </span>
        )
      },
    }),
    col.display({
      id: 'drifted',
      header: 'Drifted / required',
      size: 120,
      minSize: 130,
      cell: (c) => {
        const r = c.row.original
        if (r.checkedAt === null) return <span className="text-fg-muted">–</span>
        return (
          <span className="num" title={r.unknown > 0 ? `${r.unknown} not checked` : undefined}>
            <span className={r.drifted > 0 ? 'font-semibold' : undefined}>{r.drifted}</span> / {r.required}
            <span className="sr-only"> drifted</span>
          </span>
        )
      },
    }),
    col.display({
      id: 'status',
      header: 'Status',
      size: 140,
      minSize: 120,
      cell: (c) => {
        const r = c.row.original
        const hasError = r.error !== undefined && r.error !== ''
        return (
          <span className="flex min-w-0 items-center gap-1.5">
            <RunStatusChip status={r.status} title={hasError ? r.error : undefined} />
            {hasError && (
              <span title={r.error}>
                <Info className="size-3.5 shrink-0 text-fg-2" aria-hidden="true" />
                <span className="sr-only">{r.error}</span>
              </span>
            )}
          </span>
        )
      },
    }),
    col.display({
      id: 'checked',
      header: 'Checked',
      size: 130,
      minSize: 110,
      cell: (c) => {
        const r = c.row.original
        if (r.checkedAt === null) return <span className="text-fg-muted">never</span>
        return (
          <span className="flex items-baseline gap-1.5">
            <RelativeTime iso={r.checkedAt} now={now} zone={zone} className="text-fg-2" />
            {r.status === 'error' && <span className="text-state-warning" title="The latest attempt failed; these are the results of an earlier audit">stale</span>}
          </span>
        )
      },
    }),
    col.display({
      id: 'privileged',
      header: 'Privileged credential',
      size: 130,
      minSize: 155,
      cell: (c) =>
        c.row.original.hasPrivilegedCredential ? (
          <span className="inline-flex items-center gap-1">
            <KeyRound className="size-3.5 shrink-0 text-state-ok" aria-hidden="true" />
            Stored
          </span>
        ) : (
          <span className="text-fg-2">None</span>
        ),
    }),
  ]
}

/** Errors first, then vDCMs with drift (most drift first), then healthy ones, and the never-audited last. */
function rank(r: SummaryRow): number {
  if (r.status === 'error') return 0
  if (r.drifted > 0) return 1
  if (r.status === 'never') return 3
  return 2
}

interface AlarmAuditFleetPageProps {
  search: AuditSearch
  onSearchChange: (next: AuditSearch) => void
  /** Opens the audit of one vDCM, in the profile being looked at. */
  onOpen: (vdcmId: string, profile: string | undefined) => void
}

/** Alarm-settings audit of the whole fleet (UI_DESIGN §4.9): totals, filters and one row per vDCM. */
export function AlarmAuditFleetPage({ search, onSearchChange, onOpen }: AlarmAuditFleetPageProps) {
  const { preferences } = usePreferences()
  const now = useNow()
  const driftedId = useId()
  const query = useQuery(auditSummaryQuery(search.profile))
  const profiles = useQuery(auditProfilesQuery())

  const data = query.data
  const filtered = search.status !== undefined || search.drifted === true
  const rows = useMemo(() => {
    const all = [...(data?.items ?? [])].filter(
      (r) => (search.status === undefined || r.status === search.status) && (search.drifted !== true || r.drifted > 0),
    )
    return all.sort((a, b) => rank(a) - rank(b) || b.drifted - a.drifted || a.name.localeCompare(b.name))
  }, [data, search.status, search.drifted])
  const cols = useMemo(() => columns(search.profile, now, preferences.timeZone), [search.profile, now, preferences.timeZone])

  const profileList = profiles.data?.items ?? []
  const defaultProfile = profileList.find((p) => p.isDefault)
  const totals = data?.totals

  return (
    <section aria-labelledby="page-title" className="flex h-full min-h-0 flex-col gap-3">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Alarm audit
        </h1>
        {data && (
          <span className="text-fg-2">
            Profile {data.profile.name}, <span className="num">{data.profile.required}</span> required alarms
          </span>
        )}
      </header>
      <p className="max-w-prose text-fg-2">
        The monitor only sees alarms that are enabled and sent northbound on the device. This shows where that is not the case.
      </p>

      <div role="group" aria-label="Audit totals" className="flex flex-wrap gap-3">
        <CounterTile label="Devices" value={totals?.vdcms ?? null} detail={totals ? `${totals.audited} audited` : undefined} />
        <CounterTile label="Compliant" value={totals?.compliant ?? null} state="OK" />
        <CounterTile
          label="Drifted"
          value={totals?.drifted ?? null}
          state="WARNING"
          detail={totals ? `${totals.driftedAlarms} drifted ${totals.driftedAlarms === 1 ? 'alarm' : 'alarms'}` : undefined}
        />
        <CounterTile label="Errors" value={totals?.errors ?? null} state="ALARM" detail="latest attempt failed" />
        <CounterTile label="Never audited" value={totals?.never ?? null} state="UNKNOWN" />
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <SelectFilter
          label="Status"
          anyLabel="Any status"
          value={search.status ?? ''}
          options={STATUS_OPTIONS}
          onChange={(v) => {
            onSearchChange({ ...search, status: v === '' ? undefined : (v as NonNullable<AuditSearch['status']>) })
          }}
        />
        <div className="inline-flex items-center gap-1.5">
          <input
            id={driftedId}
            type="checkbox"
            checked={search.drifted === true}
            onChange={(e) => {
              onSearchChange({ ...search, drifted: e.target.checked ? true : undefined })
            }}
          />
          <label htmlFor={driftedId} className="text-fg-2">
            Only devices with drift
          </label>
        </div>
        {profileList.length > 1 && (
          <SelectFilter
            label="Profile"
            anyLabel={defaultProfile ? `${defaultProfile.name} (default)` : 'Default profile'}
            value={search.profile ?? ''}
            options={profileList.filter((p) => !p.isDefault).map((p) => ({ value: p.id, label: p.name }))}
            onChange={(v) => {
              onSearchChange({ ...search, profile: v === '' ? undefined : v })
            }}
          />
        )}
        {filtered && (
          <button
            type="button"
            className="text-body text-accent underline-offset-2 hover:underline"
            onClick={() => {
              onSearchChange(search.profile === undefined ? {} : { profile: search.profile })
            }}
          >
            Clear filters
          </button>
        )}
      </div>

      {query.isError && data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the audit. Showing the data loaded earlier.
        </p>
      )}

      {query.isError && !data ? (
        <QueryError what="the alarm audit" error={query.error} onRetry={() => void query.refetch()} />
      ) : (
        <DataTable
          label="Alarm audit by device"
          columns={cols}
          data={rows}
          getRowId={(r) => r.vdcmId}
          rowHeight={ROW_HEIGHT_PX[preferences.density]}
          isLoading={query.isPending}
          onRowOpen={(r) => {
            onOpen(r.vdcmId, search.profile)
          }}
          openOnClick
          hideOrder={HIDE_ORDER}
          className="min-h-0 flex-1"
          empty={
            filtered ? (
              <EmptyState
                title="No devices match these filters"
                action={
                  <Button
                    onClick={() => {
                      onSearchChange(search.profile === undefined ? {} : { profile: search.profile })
                    }}
                  >
                    Clear filters
                  </Button>
                }
              />
            ) : (
              <EmptyState title="No devices yet" description="Register a device to have its alarm settings audited." />
            )
          }
        />
      )}
    </section>
  )
}
