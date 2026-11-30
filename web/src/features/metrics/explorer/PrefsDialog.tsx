import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { metricsCatalogueQuery, type MetricPanel, type MetricSection } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { Drawer } from '@/components/ui/Drawer'
import { normalise } from './search'
import { OVERVIEW_PANELS, overviewId } from './summary'

/*
 * "Metrics display preferences": which charts the reader wants on the Metrics pages at all. A chart switched off here is not
 * drawn and, because only the charts on the page are asked for, not fetched either; the monitor keeps collecting and storing
 * every metric. Kept per user (`vdcm.metrics.prefs.v1.<user>`), applied to every service and device. Hiding a chart on one
 * service (the "Hide" button of a chart) is separate and wins when the reader unhides it there.
 */

interface Group {
  id: string
  title: string
  hint: string
  panels: { id: string; title: string; extra?: string }[]
}

/** The sections and charts of the catalogue as checkbox groups: service sections, then device sections, plus the summary's overview charts. */
export function groupsOf(sections: readonly MetricSection[], panels: readonly MetricPanel[]): Group[] {
  const groups: Group[] = [
    { id: 'summary', title: 'Summary · Service overview', hint: 'Summary of a service', panels: OVERVIEW_PANELS.map((p) => ({ id: overviewId(p.id), title: p.title })) },
  ]
  for (const s of [...sections].sort((a, b) => a.order - b.order)) {
    const own = panels.filter((p) => p.section === s.id).sort((a, b) => a.order - b.order)
    if (own.length === 0) continue
    groups.push({
      id: s.id,
      title: s.title,
      hint: s.scope === 'vdcm' ? 'Device (vDCM) tab' : `Service tab · ${s.direction === 'in' ? 'input' : s.direction === 'out' ? 'output' : 'input and output'}`,
      panels: own.map((p) => ({ id: p.id, title: p.title, ...(p.view === 'share' && { extra: 'share' }) })),
    })
  }
  return groups
}

export interface PrefsDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Panel ids switched off for the reader: his own choices on top of the administrator's default. */
  disabled: readonly string[]
  /** The charts the administrator hides by default; "Reset to defaults" goes back to this. */
  defaults?: readonly string[]
  onChange: (disabled: string[]) => void
}

export function PrefsDialog({ open, onOpenChange, disabled, defaults = [], onChange }: PrefsDialogProps) {
  const catalogue = useQuery({ ...metricsCatalogueQuery(), enabled: open })
  const [query, setQuery] = useState('')
  const off = useMemo(() => new Set(disabled), [disabled])
  const atDefaults = off.size === defaults.length && defaults.every((id) => off.has(id))
  const groups = useMemo(() => groupsOf(catalogue.data?.sections ?? [], catalogue.data?.panels ?? []), [catalogue.data])
  const needle = normalise(query).trim()
  const shown = useMemo(
    () =>
      groups
        .map((g) => {
          if (needle === '') return g
          const whole = normalise(`${g.title} ${g.hint}`).includes(needle)
          return whole ? g : { ...g, panels: g.panels.filter((p) => normalise(`${p.title} ${p.id}`).includes(needle)) }
        })
        .filter((g) => g.panels.length > 0),
    [groups, needle],
  )

  const set = (ids: readonly string[], on: boolean) => {
    const next = new Set(off)
    for (const id of ids) {
      if (on) next.delete(id)
      else next.add(id)
    }
    onChange([...next])
  }

  return (
    <Drawer
      open={open}
      onOpenChange={onOpenChange}
      title="Metrics display preferences"
      description="Choose which charts the Metrics pages show for you. Data is still collected and stored; this only hides charts."
      className="w-[min(36rem,100vw)]"
      footer={
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-fg-2" role="status">
            {off.size === 0 ? 'Every chart is shown.' : `${String(off.size)} ${off.size === 1 ? 'chart is' : 'charts are'} switched off for you.`}
          </span>
          <div className="flex gap-2">
            <Button
              disabled={atDefaults}
              onClick={() => {
                onChange([...defaults])
              }}
            >
              Reset to defaults
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                onOpenChange(false)
              }}
            >
              Done
            </Button>
          </div>
        </div>
      }
    >
      <div className="flex flex-col gap-3">
        <p className="rounded-chip border border-line px-2 py-1 text-fg-2">
          Data is still collected and stored; this only hides charts on the Metrics pages. A chart you unhide on one service with its Hidden list is shown there whatever is set here.
          {defaults.length > 0 && ' Your administrator starts everyone with some charts hidden; what you choose here wins, and Reset to defaults goes back to that start.'}
        </p>
        <input
          type="search"
          aria-label="Search charts"
          placeholder="Search charts and sections"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
          }}
          className="h-8 w-full rounded-chip border border-line bg-surface px-2 text-fg placeholder:text-fg-muted"
        />
        {catalogue.isPending && <p role="status">Loading the list of charts…</p>}
        {catalogue.isError && <p role="alert">The list of charts could not be loaded: {catalogue.error.message}</p>}
        {catalogue.isSuccess && groups.length <= 1 && <p role="status">The monitor did not send its list of charts, so only the overview charts are listed.</p>}
        {catalogue.isSuccess && shown.length === 0 && <p role="status">No chart matches “{query.trim()}”.</p>}
        <p className="font-semibold">Show on Metrics pages</p>
        <div className="flex flex-col gap-3">
          {shown.map((g) => {
            const ids = g.panels.map((p) => p.id)
            const on = ids.filter((id) => !off.has(id)).length
            return (
              <fieldset key={g.id} className="flex flex-col gap-0.5 rounded-card border border-line px-3 py-2" data-prefs-group={g.id}>
                <legend className="px-1 font-medium">
                  <label className="inline-flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={on === ids.length}
                      ref={(el) => {
                        if (el) el.indeterminate = on > 0 && on < ids.length
                      }}
                      onChange={(e) => {
                        set(ids, e.target.checked)
                      }}
                    />
                    <span>
                      {g.title}
                      <span className="ml-2 font-normal text-fg-2">
                        {g.hint} · {on}/{ids.length}
                      </span>
                    </span>
                  </label>
                </legend>
                {g.panels.map((p) => (
                  <label key={p.id} className="flex min-h-7 items-center gap-2 pl-5">
                    <input
                      type="checkbox"
                      checked={!off.has(p.id)}
                      onChange={(e) => {
                        set([p.id], e.target.checked)
                      }}
                    />
                    <span>{p.title}</span>
                    {p.extra && <span className="text-data text-fg-2">({p.extra})</span>}
                  </label>
                ))}
              </fieldset>
            )
          })}
        </div>
      </div>
    </Drawer>
  )
}
