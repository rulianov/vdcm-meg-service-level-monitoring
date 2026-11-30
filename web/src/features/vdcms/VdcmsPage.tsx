import { keepPreviousData, useMutation, useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Download, Link2, Loader2, Plus, SlidersHorizontal, Upload } from 'lucide-react'
import { useCallback, useMemo, useState } from 'react'
import { useSession } from '@/api/session'
import { vdcmsQuery, type Vdcm, type VdcmFilter } from '@/api/vdcms'
import { exportVdcms } from '@/api/vdcmImport'
import { Button } from '@/components/ui/Button'
import { dataTableColumns, DataTable, type DataTableColumn } from '@/components/ui/DataTable'
import { EmptyState } from '@/components/ui/EmptyState'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { SearchBox } from '@/components/ui/SearchBox'
import { StateBadge } from '@/components/ui/StateBadge'
import { useToast } from '@/components/ui/Toast'
import { HEALTH_META, HEALTH_STATES, type HealthState } from '@/domain/health'
import { PRODUCT_LABEL, PRODUCTS, isProduct } from '@/domain/vdcm'
import { hasRole } from '@/domain/roles'
import { errorText } from '@/features/admin/adminErrors'
import { EnableDialog } from '@/features/readiness/EnableDialog'
import { formatClock, formatDateTime, formatRelative, type TimeZoneMode } from '@/lib/format'
import { matchModeOf } from '@/lib/matchMode'
import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { displayName, managementAddress, secondaryName } from './display'
import { deviceTagsQuery } from '@/api/deviceTags'
import { DeviceTagChips } from '@/features/deviceTags'
import { normalizeTag } from '@/lib/deviceTags/filter'
import { ProductBadge } from './ProductBadge'
import { ReachabilityChips } from './ReachabilityChip'
import type { VdcmsSearch } from './search'
import { usePublishMatchCount } from '@/features/search/matchCount'
import { HaGroupsDialog, type GroupsIntent } from './HaGroupsDialog'
import { haColumnText, haStateOf } from './ha'
import { VdcmFormDialog } from './VdcmFormDialog'
import { VdcmImportDialog } from './VdcmImportDialog'

const col = dataTableColumns<Vdcm>()
const NONE: readonly string[] = []

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['tags', 'version', 'discovery', 'ha', 'address'] as const

/** Unhealthy first (§4.1 ordering), then by name. */
const HEALTH_ORDER: Record<HealthState, number> = { ALARM: 0, WARNING: 1, UNKNOWN: 2, MAINTENANCE: 3, OK: 4 }

export function sortVdcms(items: readonly Vdcm[]): Vdcm[] {
  return [...items].sort(
    (a, b) => HEALTH_ORDER[a.health] - HEALTH_ORDER[b.health] || displayName(a).localeCompare(displayName(b)),
  )
}

function buildColumns(now: Date, zone: TimeZoneMode, openGroup: ((groupId: string) => void) | undefined): DataTableColumn<Vdcm>[] {
  return [
    col.display({
      id: 'health',
      header: 'Health',
      size: 112,
      minSize: 108,
      cell: (c) => <StateBadge state={c.row.original.health} />,
    }),
    col.display({
      id: 'name',
      header: 'Name',
      size: 170,
      minSize: 160,
      cell: (c) => {
        const v = c.row.original
        const second = secondaryName(v)
        return (
          <span className="flex min-w-0 items-baseline gap-2">
            <Link
              to="/devices/$id"
              params={{ id: v.id }}
              onClick={(event) => {
                event.stopPropagation() // the row opens the same page; one navigation is enough
              }}
              className="min-w-0 truncate font-medium text-accent underline-offset-2 hover:underline"
            >
              {displayName(v)}
            </Link>
            {second !== undefined && <span className="min-w-0 shrink-[4] truncate text-fg-2">{second}</span>}
            {!v.enabled && (
              <span className="shrink-0 rounded-chip border border-line px-1 text-data text-fg-2" title="Monitoring is switched off for this device">
                Disabled
              </span>
            )}
          </span>
        )
      },
    }),
    col.display({
      id: 'product',
      header: 'Type',
      size: 60,
      minSize: 56,
      cell: (c) => <ProductBadge product={c.row.original.product} />,
    }),
    col.display({
      id: 'address',
      header: 'Management address',
      size: 140,
      minSize: 152,
      cell: (c) => <span className="num">{managementAddress(c.row.original)}</span>,
    }),
    col.display({
      id: 'version',
      header: 'Version',
      size: 80,
      minSize: 76,
      cell: (c) => <span className="num">{c.row.original.swVersion ?? '–'}</span>,
    }),
    col.display({
      id: 'reachability',
      header: 'REST / Svc metrics / Host metrics',
      size: 290,
      minSize: 297,
      cell: (c) => <ReachabilityChips vdcm={c.row.original} />,
    }),
    col.display({
      id: 'ha',
      header: 'HA',
      size: 170,
      minSize: 120,
      cell: (c) => {
        const { ha } = c.row.original
        const text = haColumnText(ha)
        if (haStateOf(ha) === 'declared') return <span className="text-state-warning">{text}</span>
        if (ha.groupId === null || openGroup === undefined) return text
        const groupId = ha.groupId
        return (
          <button
            type="button"
            title="Open this HA group"
            onClick={(event) => {
              event.stopPropagation() // the row opens the device; this opens its group
              openGroup(groupId)
            }}
            className="max-w-full truncate text-accent underline-offset-2 hover:underline"
          >
            {text}
          </button>
        )
      },
    }),
    col.display({
      id: 'discovery',
      header: 'Last discovery',
      size: 90,
      minSize: 112,
      cell: (c) => {
        const at = c.row.original.lastDiscoveryAt
        if (at === undefined) return <span className="text-fg-2">never</span>
        const date = new Date(at)
        return (
          <time dateTime={at} title={formatDateTime(date, zone)} className="text-fg-2">
            {formatRelative(date, now)}
          </time>
        )
      },
    }),
    col.display({
      id: 'tags',
      header: 'Tags',
      size: 180,
      minSize: 120,
      cell: (c) => <DeviceTagChips tags={c.row.original.tags} dash oneLine />,
    }),
  ]
}

const PRODUCT_FILTER: FilterDef = {
  kind: 'select',
  id: 'product',
  label: 'Type',
  options: PRODUCTS.map((p) => ({ value: p, label: PRODUCT_LABEL[p] })),
}

/** A device is in the selection when it carries any chosen tag (without regard to case). */
export function hasAnyTag(v: Pick<Vdcm, 'tags'>, chosen: readonly string[]): boolean {
  if (chosen.length === 0) return true
  return v.tags.some((t) => chosen.some((c) => normalizeTag(c) === normalizeTag(t)))
}

const HEALTH_FILTER: FilterDef = {
  kind: 'select',
  id: 'health',
  label: 'Health',
  options: HEALTH_STATES.map((s) => ({ value: s, label: HEALTH_META[s].label })),
}

interface VdcmsPageProps {
  search: VdcmsSearch
  onSearchChange: (next: VdcmsSearch) => void
  onOpen: (id: string) => void
}

export function VdcmsPage({ search, onSearchChange, onOpen }: VdcmsPageProps) {
  const session = useSession()
  const { preferences } = usePreferences()
  const now = useNow()
  const canEdit = hasRole(session.role, 'engineer')
  const canImport = hasRole(session.role, 'admin')
  const [addOpen, setAddOpen] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [enableOpen, setEnableOpen] = useState(false)
  const [groupsOpen, setGroupsOpen] = useState(false)
  const [groupsIntent, setGroupsIntent] = useState<GroupsIntent>({ kind: 'list' })
  const toast = useToast()
  const exportFile = useMutation({
    mutationFn: exportVdcms,
    onError: (error) => {
      toast.error(errorText(error, 'export the list'))
    },
  })

  const healthSel = search.health ?? NONE
  const tagSel = search.tag ?? NONE
  const productSel = search.product ?? NONE
  // The registry takes one value per field; several selected values are matched here instead.
  const serverFilter: VdcmFilter = {
    ...(search.q !== undefined && { q: search.q, ...matchModeOf(search) }),
    ...(healthSel.length === 1 && healthSel[0] !== undefined && { health: healthSel[0] }),
    ...(tagSel.length === 1 && tagSel[0] !== undefined && { tag: tagSel[0] }),
    // Both types selected is the same as none: one value is all the registry takes.
    ...(productSel.length === 1 && productSel[0] !== undefined && isProduct(productSel[0]) && { product: productSel[0] }),
  }
  // Keep showing the previous rows while a changed filter loads, instead of flashing a skeleton.
  const list = useQuery({ ...vdcmsQuery(serverFilter), placeholderData: keepPreviousData })
  // The tags in use and how many devices carry each: the choices of this page's own Tag filter (not the global switcher).
  const deviceTags = useQuery(deviceTagsQuery())

  const items = useMemo(
    () =>
      sortVdcms(
        (list.data?.items ?? []).filter(
          (v) =>
            (healthSel.length === 0 || healthSel.includes(v.health)) &&
            hasAnyTag(v, tagSel) &&
            (productSel.length === 0 || productSel.includes(v.product)),
        ),
      ),
    [list.data, healthSel, tagSel, productSel],
  )

  usePublishMatchCount(list.data ? items.length : undefined, list.isFetching, 'devices')

  const enableTargets = useMemo(() => items.filter((v) => v.enabled).map((v) => ({ id: v.id, name: displayName(v) })), [items])

  const tagOptions = useMemo(() => {
    const options = (deviceTags.data?.tags ?? []).map((t) => ({ value: t.tag, label: `${t.tag} (${t.devices})` }))
    // A tag chosen in a shared link that no device carries any more stays visible, so that it can be removed.
    for (const chosen of tagSel) {
      if (!options.some((o) => normalizeTag(o.value) === normalizeTag(chosen))) options.push({ value: chosen, label: chosen })
    }
    return options
  }, [deviceTags.data, tagSel])

  const filters: FilterDef[] = [PRODUCT_FILTER, HEALTH_FILTER, { kind: 'select', id: 'tag', label: 'Tag', options: tagOptions }]
  const filterValue: FilterValue = {
    ...(productSel.length > 0 && { product: productSel }),
    ...(healthSel.length > 0 && { health: healthSel }),
    ...(tagSel.length > 0 && { tag: tagSel }),
  }
  const filtered =
    search.q !== undefined || healthSel.length > 0 || tagSel.length > 0 || productSel.length > 0

  const openGroup = useCallback((groupId: string) => {
    setGroupsIntent({ kind: 'edit', groupId })
    setGroupsOpen(true)
  }, [])
  const columns = useMemo(
    () => buildColumns(now, preferences.timeZone, canEdit ? openGroup : undefined),
    [now, preferences.timeZone, canEdit, openGroup],
  )

  const addButton = canEdit ? (
    <Button
      variant="primary"
      onClick={() => {
        setAddOpen(true)
      }}
    >
      <Plus className="size-4" aria-hidden="true" />
      Add device
    </Button>
  ) : undefined

  return (
    <section aria-labelledby="page-title" className="flex h-full min-h-0 flex-col gap-3">
      <header className="flex flex-wrap items-center gap-3">
        <h1 id="page-title" className="text-title font-semibold">
          Devices
        </h1>
        {list.data && (
          <span className="num text-fg-2" aria-label={`${list.data.total} devices`}>
            {items.length === list.data.total ? list.data.total : `${items.length} of ${list.data.total}`}
          </span>
        )}
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Button
            onClick={() => {
              exportFile.mutate()
            }}
            disabled={exportFile.isPending}
            title="Download all registered devices as an Excel workbook (no passwords)"
          >
            {exportFile.isPending ? <Loader2 className="size-4 animate-spin" aria-hidden="true" /> : <Download className="size-4" aria-hidden="true" />}
            Export Excel
          </Button>
          {canImport && (
            <Button
              onClick={() => {
                setImportOpen(true)
              }}
            >
              <Upload className="size-4" aria-hidden="true" />
              Import…
            </Button>
          )}
          <Button
            onClick={() => {
              setGroupsIntent({ kind: 'list' })
              setGroupsOpen(true)
            }}
            title="Pairs and pools of devices that back each other up, and how a pair runs: Active / Standby or Active / Active"
          >
            <Link2 className="size-4" aria-hidden="true" />
            HA groups…
          </Button>
          {canEdit && (
            <Button
              onClick={() => {
                setEnableOpen(true)
              }}
              disabled={enableTargets.length === 0}
              title="Switch the alarms, thumbnails and metrics exposure the monitor needs on the devices shown"
            >
              <SlidersHorizontal className="size-4" aria-hidden="true" />
              Enable monitoring settings…
            </Button>
          )}
          {addButton}
        </div>
      </header>

      <div className="flex flex-wrap items-center gap-3">
        <SearchBox
          label="Search devices"
          placeholder="Search name, address, tag"
          value={search.q ?? ''}
          onCommit={(q, m) => { onSearchChange({ ...search, q: q === '' ? undefined : q, qWord: q === '' ? undefined : m.qWord, qRegex: q === '' ? undefined : m.qRegex }) }}
          mode={matchModeOf(search)}
        />
        <FilterBar
          filters={filters}
          value={filterValue}
          onChange={(next) => {
            onSearchChange({
              ...(search.q !== undefined && { q: search.q, ...matchModeOf(search) }),
              ...(next.product && { product: [...next.product] }),
              ...(next.health && { health: [...next.health] }),
              ...(next.tag && { tag: [...next.tag] }),
            })
          }}
        />
      </div>

      {list.isError && list.data && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          Could not refresh the list. Showing data from {formatClock(new Date(list.dataUpdatedAt), preferences.timeZone)}.
        </p>
      )}

      {list.isError && !list.data ? (
        <EmptyState
          tone="error"
          title="Could not load the device list"
          description={list.error.message}
          action={
            <span className="flex gap-2">
              <Button
                onClick={() => {
                  void list.refetch()
                }}
              >
                Retry
              </Button>
              {filtered && (
                <Button
                  onClick={() => {
                    onSearchChange({})
                  }}
                >
                  Clear filters
                </Button>
              )}
            </span>
          }
        />
      ) : (
        <DataTable
          label="Devices"
          columns={columns}
          data={items}
          getRowId={(v) => v.id}
          rowHeight={ROW_HEIGHT_PX[preferences.density]}
          isLoading={list.isPending}
          onRowOpen={(v) => {
            onOpen(v.id)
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
                      onSearchChange({})
                    }}
                  >
                    Clear filters
                  </Button>
                }
              />
            ) : (
              <EmptyState
                title="No devices registered yet"
                description={
                  canEdit
                    ? 'Add the first device to start monitoring its services and alarms.'
                    : 'An engineer can register devices here.'
                }
                action={addButton}
              />
            )
          }
        />
      )}

      {groupsOpen && <HaGroupsDialog open={groupsOpen} onOpenChange={setGroupsOpen} intent={groupsIntent} />}
      {canEdit && <VdcmFormDialog open={addOpen} onOpenChange={setAddOpen} />}
      {canImport && <VdcmImportDialog open={importOpen} onOpenChange={setImportOpen} />}
      {canEdit && (
        <EnableDialog
          // The devices shown (after the filters); a disabled device is not talked to, so it is left out.
          targets={enableOpen ? enableTargets : undefined}
          initialItems={['thumbnails', 'metrics']}
          onClose={() => {
            setEnableOpen(false)
          }}
        />
      )}
    </section>
  )
}
