import { ChevronDown, ChevronRight } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import { formatDateTime } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { DEFAULT_SELECTION, GROUP_BYS, groupLanes, toggleLanes, type GroupBy, type Lane } from './model'
import type { LaneMode, TimelineView } from './storage'

interface PickerProps {
  /** Every lane the range has. */
  lanes: readonly Lane[]
  /** The lanes the graph shows now (the default view or the user's choice). */
  chosen: readonly Lane[]
  view: TimelineView
  onChange: (view: TimelineView) => void
}

function Check({ label, checked, mixed, onChange, className }: { label: string; checked: boolean; mixed?: boolean; onChange: (on: boolean) => void; className?: string }) {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = mixed === true && !checked
  }, [mixed, checked])
  return (
    <label className={cn('inline-flex min-w-0 items-center gap-2', className)}>
      <input
        ref={ref}
        type="checkbox"
        checked={checked}
        onChange={(e) => {
          onChange(e.target.checked)
        }}
        className="size-3.5 shrink-0 accent-[var(--accent)]"
      />
      <span className="min-w-0">{label}</span>
    </label>
  )
}

/**
 * What tells two entries of the list apart when they would read the same. Two alarm identities (another board, port or
 * stream of the device) can carry one name on one service, and "Service Loss · device · channel" twice looks like a
 * duplicate. Their number of occurrences and the time of the latest one is the difference the operator can use.
 */
export function laneHint(lane: Lane, zone: 'utc' | 'local'): string {
  const n = lane.bars.length
  const last = lane.bars.reduce((t, b) => Math.max(t, b.start), 0)
  const when = last > 0 ? `, latest ${formatDateTime(new Date(last * 1000), zone)}` : ''
  return `${String(n)} ${n === 1 ? 'occurrence' : 'occurrences'}${when}`
}

/** The keys of the lanes whose label and detail another lane has too. */
export function lookAlikes(lanes: readonly Lane[]): ReadonlySet<string> {
  const seen = new Map<string, string[]>()
  for (const l of lanes) {
    const k = `${l.label} · ${l.detail}`
    seen.set(k, [...(seen.get(k) ?? []), l.key])
  }
  return new Set([...seen.values()].filter((keys) => keys.length > 1).flat())
}

const matches = (lane: Lane, q: string) => `${lane.label} ${lane.detail} ${lane.category}`.toLowerCase().includes(q)

/**
 * Choose the alarms and groups of alarms the timeline shows: a checkbox tree (groups, then alarms) with a
 * search box, a switch for the grouping and for one lane per alarm or per group. A group can be ticked as a
 * whole, an alarm on its own. The choice is the caller's state (and is remembered by it).
 */
export function AlarmPicker({ lanes, chosen, view, onChange }: PickerProps) {
  const { preferences } = usePreferences()
  const [query, setQuery] = useState('')
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  const searchId = useId()
  const q = query.trim().toLowerCase()
  const chosenKeys = useMemo(() => new Set(chosen.map((l) => l.key)), [chosen])
  const groups = useMemo(() => groupLanes(lanes, view.groupBy), [lanes, view.groupBy])
  const alike = useMemo(() => lookAlikes(lanes), [lanes])
  const absent = view.selection.custom ? view.selection.alarms.filter((a) => !lanes.some((l) => l.key === a.key)) : []

  const set = (patch: Partial<TimelineView>) => {
    onChange({ ...view, ...patch })
  }
  const toggle = (target: readonly Lane[], on: boolean, group?: { by: GroupBy; key: string; label: string }) => {
    set({ selection: toggleLanes(view.selection, chosen, lanes, target, on, group) })
  }
  const expand = (key: string) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  return (
    <div className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3" role="group" aria-label="Choose alarms">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <label htmlFor={searchId} className="sr-only">
          Search alarms
        </label>
        <input
          id={searchId}
          type="search"
          value={query}
          placeholder="Search alarms, devices, blocks"
          onChange={(e) => {
            setQuery(e.target.value)
          }}
          className="min-w-48 flex-1 rounded-chip border border-line bg-canvas px-2 py-1 text-fg"
        />
        <label className="inline-flex items-center gap-1.5 text-fg-2">
          Group by
          <select
            value={view.groupBy}
            onChange={(e) => {
              set({ groupBy: e.target.value as GroupBy })
            }}
            className="rounded-chip border border-line bg-surface px-2 py-0.5 text-fg"
          >
            {GROUP_BYS.map((g) => (
              <option key={g.id} value={g.id}>
                {g.label}
              </option>
            ))}
          </select>
        </label>
        <label className="inline-flex items-center gap-1.5 text-fg-2">
          Lanes
          <select
            value={view.laneMode}
            onChange={(e) => {
              set({ laneMode: e.target.value as LaneMode })
            }}
            className="rounded-chip border border-line bg-surface px-2 py-0.5 text-fg"
          >
            <option value="alarm">One per alarm</option>
            <option value="group">One per group</option>
          </select>
        </label>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <span className="text-data text-fg-2" data-testid="picker-count">
          {view.selection.custom ? `${String(chosen.length)} of ${String(lanes.length)} alarms chosen` : `Default view: ${String(chosen.length)} open or recently active of ${String(lanes.length)}`}
        </span>
        <Button
          className="ml-auto"
          onClick={() => {
            set({ selection: { custom: true, alarms: lanes.map((l) => ({ key: l.key, label: l.label })), groups: [] } })
          }}
        >
          Select all
        </Button>
        <Button
          onClick={() => {
            set({ selection: { custom: true, alarms: [], groups: [] } })
          }}
        >
          Clear
        </Button>
        <Button
          variant="ghost"
          disabled={!view.selection.custom}
          onClick={() => {
            set({ selection: DEFAULT_SELECTION })
          }}
        >
          Default view
        </Button>
      </div>

      <ul className="flex max-h-72 flex-col gap-0.5 overflow-y-auto" aria-label="Alarms by group">
        {groups.map(({ group, lanes: members }) => {
          const shown = q === '' ? members : members.filter((l) => matches(l, q) || group.label.toLowerCase().includes(q))
          if (shown.length === 0) return null
          const all = members.every((l) => chosenKeys.has(l.key))
          const some = members.some((l) => chosenKeys.has(l.key))
          const open = q !== '' || expanded.has(group.key)
          const picked = { by: view.groupBy, key: group.key, label: group.label }
          return (
            <li key={group.key}>
              <div className="flex items-center gap-1">
                <button
                  type="button"
                  aria-expanded={open}
                  aria-label={`${open ? 'Collapse' : 'Expand'} ${group.label}`}
                  onClick={() => {
                    expand(group.key)
                  }}
                  className="rounded-chip p-0.5 text-fg-2 hover:bg-raised"
                >
                  {open ? <ChevronDown className="size-4" aria-hidden="true" /> : <ChevronRight className="size-4" aria-hidden="true" />}
                </button>
                <Check
                  label={`${group.label} (${String(members.length)})`}
                  checked={all}
                  mixed={some}
                  className="font-medium"
                  onChange={(on) => {
                    toggle(members, on, picked)
                  }}
                />
              </div>
              {open && (
                <ul className="ml-7 flex flex-col gap-0.5" aria-label={`${group.label} alarms`}>
                  {shown.map((l) => (
                    <li key={l.key}>
                      <Check
                        label={alike.has(l.key) ? `${l.label} · ${l.detail} · ${laneHint(l, preferences.timeZone)}` : `${l.label} · ${l.detail}`}
                        checked={chosenKeys.has(l.key)}
                        onChange={(on) => {
                          toggle([l], on)
                        }}
                      />
                    </li>
                  ))}
                </ul>
              )}
            </li>
          )
        })}
        {lanes.length === 0 && <li className="px-2 py-3 text-fg-2">No alarms were active in this range.</li>}
        {absent.length > 0 && (
          <li>
            <span className="section-label">Chosen, quiet in this range</span>
            <ul className="ml-2 flex flex-col gap-0.5">
              {absent.map((a) => (
                <li key={a.key}>
                  <Check
                    label={a.label}
                    checked
                    onChange={() => {
                      set({ selection: { ...view.selection, alarms: view.selection.alarms.filter((x) => x.key !== a.key) } })
                    }}
                  />
                </li>
              ))}
            </ul>
          </li>
        )}
      </ul>
    </div>
  )
}
