import { useQuery } from '@tanstack/react-query'
import { Pencil } from 'lucide-react'
import { useMemo, useState } from 'react'
import { policyQuery, type PolicyEntry } from '@/api/alarmPolicy'
import { useSession } from '@/api/session'
import { dataTableColumns, DataTable, type DataTableColumn } from '@/components/ui/DataTable'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SelectFilter } from '@/components/ui/SelectFilter'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { asSeverity } from '@/domain/severity'
import { alarmName, categoryLabel } from '@/features/alarms/parts'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { ROW_HEIGHT_PX } from '@/preferences/preferences'
import { OverrideDialog } from './OverrideDialog'

const col = dataTableColumns<PolicyEntry>()

/** What goes first when the table is too narrow for all columns (DataTable `hideOrder`). */
const HIDE_ORDER = ['source', 'flap', 'category', 'soak'] as const

/** A value with a mark when an override sets it, and the default in the tooltip. */
function Value({ entry, field, children }: { entry: PolicyEntry; field: keyof PolicyEntry['sources']; children: React.ReactNode }) {
  const overridden = entry.sources[field] === 'override'
  return (
    <span
      className={cn('inline-flex items-center gap-1', overridden && 'font-medium')}
      title={overridden ? `Overridden. Default: ${String(entry.default[field])}` : undefined}
    >
      {children}
      {overridden && (
        <>
          <span aria-hidden="true" className="inline-block size-1.5 rounded-full bg-accent" />
          <span className="sr-only"> (overridden)</span>
        </>
      )}
    </span>
  )
}

function columns(onEdit: (e: PolicyEntry) => void): DataTableColumn<PolicyEntry>[] {
  return [
    col.display({
      id: 'name',
      header: 'Alarm',
      size: 260,
      minSize: 180,
      cell: (c) => {
        const e = c.row.original
        return (
          <span className="flex min-w-0 items-baseline gap-2">
            <button
              type="button"
              className="truncate font-medium text-accent underline-offset-2 hover:underline"
              aria-label={`Edit ${alarmName(e.name)}`}
              onClick={(event) => {
                event.stopPropagation()
                onEdit(e)
              }}
            >
              {alarmName(e.name)}
            </button>
            {e.typeId !== undefined && <span className="num text-fg-muted">#{e.typeId}</span>}
          </span>
        )
      },
    }),
    col.display({
      id: 'category',
      header: 'Category',
      size: 120,
      minSize: 90,
      cell: (c) => (
        <Value entry={c.row.original} field="category">
          {categoryLabel(c.row.original.effective.category)}
        </Value>
      ),
    }),
    col.display({
      id: 'severity',
      header: 'Severity',
      size: 110,
      minSize: 100,
      cell: (c) => (
        <Value entry={c.row.original} field="severity">
          <SeverityChip severity={asSeverity(c.row.original.effective.severity)} />
        </Value>
      ),
    }),
    col.display({
      id: 'affecting',
      header: 'Affects service',
      size: 130,
      minSize: 116,
      cell: (c) => (
        <Value entry={c.row.original} field="serviceAffecting">
          {c.row.original.effective.serviceAffecting ? 'Yes' : 'No'}
        </Value>
      ),
    }),
    col.display({
      id: 'soak',
      header: 'Raise / clear',
      size: 130,
      minSize: 110,
      cell: (c) => {
        const e = c.row.original
        return (
          <span className="num">
            <Value entry={e} field="raiseSoakS">
              {e.effective.raiseSoakS} s
            </Value>
            {' / '}
            <Value entry={e} field="clearSoakS">
              {e.effective.clearSoakS} s
            </Value>
          </span>
        )
      },
    }),
    col.display({
      id: 'flap',
      header: 'Flaps when',
      size: 150,
      minSize: 120,
      cell: (c) => {
        const e = c.row.original
        const minutes = e.effective.flapWindowS / 60
        return (
          <span className="num">
            <Value entry={e} field="flapCount">
              {e.effective.flapCount}
            </Value>
            {' in '}
            <Value entry={e} field="flapWindowS">
              {Number.isInteger(minutes) ? `${minutes} min` : `${e.effective.flapWindowS} s`}
            </Value>
          </span>
        )
      },
    }),
    col.display({
      id: 'source',
      header: 'Source',
      size: 170,
      minSize: 110,
      cell: (c) => {
        const e = c.row.original
        if (e.override) {
          return (
            <span className={cn('whitespace-nowrap', e.override.enabled ? 'text-accent' : 'text-fg-2')} title={`Changed by ${e.override.updatedBy}`}>
              {e.override.enabled ? 'Override' : 'Override (off)'}
            </span>
          )
        }
        return <span className="text-fg-2">{e.mapped ? 'Default' : 'Default (unmapped)'}</span>
      },
    }),
    col.display({
      id: 'open',
      header: 'Open now',
      size: 80,
      minSize: 76,
      cell: (c) => {
        const open = c.row.original.seen?.open ?? 0
        return open > 0 ? <span className="num">{open}</span> : <span className="text-fg-muted">–</span>
      },
    }),
    col.display({
      id: 'edit',
      header: '',
      size: 50,
      minSize: 50,
      cell: (c) => (
        <span className="text-fg-2" aria-hidden="true" title={`Edit ${c.row.original.name}`}>
          <Pencil className="size-3.5" />
        </span>
      ),
    }),
  ]
}

const SOURCE_OPTIONS = [
  { value: 'override', label: 'Overridden' },
  { value: 'default', label: 'Default only' },
  { value: 'unmapped', label: 'Unmapped' },
] as const

/**
 * Alarm policy section of the Admin page (engineers and administrators): every alarm kind with the settings
 * in force, where each value comes from, and the dialog to override severity, category, soak and flap
 * parameters. An override never stops an alarm from being recorded (that is what masks are for).
 */
export function AlarmPolicyPanel() {
  const session = useSession()
  const canEdit = hasRole(session.role, 'engineer')
  const { preferences } = usePreferences()
  const list = useQuery(policyQuery())
  const [q, setQ] = useState('')
  const [source, setSource] = useState('')
  const [category, setCategory] = useState('')
  const [editingKey, setEditingKey] = useState<string | null>(null)

  const items = useMemo(() => list.data?.items ?? [], [list.data])
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return items.filter(
      (e) =>
        (needle === '' || e.name.toLowerCase().includes(needle) || String(e.typeId ?? '').includes(needle)) &&
        (source === '' || (source === 'unmapped' ? !e.mapped : source === 'override' ? e.override !== null : e.override === null)) &&
        (category === '' || e.effective.category === category),
    )
  }, [items, q, source, category])
  const overridden = items.filter((e) => e.override !== null).length
  const unmapped = items.filter((e) => !e.mapped).length
  const editing = items.find((e) => e.key === editingKey) ?? null
  const cols = useMemo(() => columns((e) => { setEditingKey(e.key) }), [])

  if (list.isPending) return <SkeletonRows rows={8} label="Loading the alarm policy" />
  if (list.isError) return <QueryError what="the alarm policy" error={list.error} onRetry={() => void list.refetch()} />

  return (
    <div className="flex min-h-0 flex-col gap-3">
      <p className="max-w-3xl text-fg-2">
        What the monitor makes of each kind of alarm. An override changes the severity, the category (which decides whether the alarm can put a service in
        ALARM) and the soak and flap timing of one alarm; the rest follows the defaults. It never stops an alarm from being recorded: to hide an alarm, use an
        alarm mask.
      </p>
      <div className="flex flex-wrap items-center gap-3">
        <input
          type="search"
          aria-label="Search alarms by name or ID"
          placeholder="Search by name or ID"
          value={q}
          onChange={(e) => { setQ(e.target.value) }}
          className="w-64 rounded-chip border border-line bg-canvas px-2 py-0.5"
        />
        <SelectFilter label="Show" anyLabel="All alarms" value={source} options={SOURCE_OPTIONS} onChange={setSource} />
        <SelectFilter
          label="Category"
          anyLabel="Any"
          value={category}
          options={list.data.categories.map((c) => ({ value: c, label: categoryLabel(c) }))}
          onChange={setCategory}
        />
        <span className="num text-fg-2" aria-live="polite">
          {formatCount(shown.length)} of {formatCount(items.length)} alarms · {overridden} overridden · {unmapped} unmapped
        </span>
        {(q !== '' || source !== '' || category !== '') && (
          <button
            type="button"
            className="text-body text-accent underline-offset-2 hover:underline"
            onClick={() => {
              setQ('')
              setSource('')
              setCategory('')
            }}
          >
            Clear filters
          </button>
        )}
      </div>
      {list.data.truncated && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
          The catalogue is cut off at {formatCount(items.length)} alarms. Search to find the one you need.
        </p>
      )}
      <DataTable
        label="Alarm policy"
        columns={cols}
        data={shown}
        getRowId={(e) => e.key}
        rowHeight={ROW_HEIGHT_PX[preferences.density]}
        onRowOpen={(e) => { setEditingKey(e.key) }}
        openOnClick
        hideOrder={HIDE_ORDER}
        className="max-h-[70vh] min-h-64"
        empty={<EmptyState title="No alarms match these filters" />}
      />
      {editing && (
        <OverrideDialog
          key={editing.key}
          entry={editing}
          bounds={list.data.bounds}
          categories={list.data.categories}
          severities={list.data.severities}
          canEdit={canEdit}
          onClose={() => { setEditingKey(null) }}
        />
      )}
    </div>
  )
}
