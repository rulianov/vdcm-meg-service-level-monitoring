import { ChevronRight, EyeOff, X } from 'lucide-react'
import { useMemo } from 'react'
import type { MetricsRange } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import type { TimeZoneMode } from '@/lib/format'
import { panelFocusId, type FocusSubject } from '../chartFocus/ids'
import { ConnectionRoster } from '../ConnectionRoster'
import { MetricChart, type IncidentClickHandler } from '../MetricChart'
import type { AlarmMarker } from '../marker'
import { ChartFrame, DirectionGlyph, HealthDot } from './parts'
import type { ExplorerSection } from './model'
import type { Health } from './outline'
import type { PanelModel, SectionDerived, UnitModel } from './panelData'
import type { SectionData } from './useSectionsData'

/** What the charts of the tab share: the cursor group, the zone and the zoom handler (the range lives in the owner). */
export interface ChartView {
  range: MetricsRange
  syncKey: string
  zone: TimeZoneMode
  onZoom: (from: number, to: number) => void
  /** "Jump to this alarm's time": drawn on every chart. */
  marker?: AlarmMarker | undefined
  /** A click on an incident mark of a chart. */
  onIncidentClick?: IncidentClickHandler | undefined
  /** Whose charts these are: their focus view can be opened on a page of its own. */
  subject?: FocusSubject | undefined
}

interface PanelChartProps {
  model: PanelModel
  data: SectionData
  view: ChartView
  filterKey: string | null
  onFilter: (key: string | null) => void
  /** "Hide this chart" (absent: the chart has no such button). */
  onHide?: (() => void) | undefined
}

/** One panel as a chart of the kind the server asks for, with the context line that says what it is. */
export function PanelChart({ model, data, view, filterKey, onFilter, onHide }: PanelChartProps) {
  const { panel } = model
  const status = data.status === 'error' ? 'error' : data.status === 'ready' ? 'ready' : 'loading'
  const problem = panel.parts.map((k) => data.problems.get(k)).filter((p): p is string => !!p).join(' ')
  const focused = filterKey === null ? null : (model.series.find((l) => l.connection?.key === filterKey)?.id ?? null)
  return (
    <ChartFrame title={panel.title} onHide={onHide} badge={panel.custom ? 'Custom' : undefined}>
    <MetricChart
      title={panel.title}
      unit={panel.unit}
      view={model.view}
      series={model.series}
      step={data.step}
      window={data.window}
      status={status}
      stale={data.stale}
      annotations={data.annotations}
      syncKey={view.syncKey}
      zone={view.zone}
      onZoom={view.onZoom}
      {...(view.marker && { marker: view.marker })}
      {...(view.onIncidentClick && { onIncidentClick: view.onIncidentClick })}
      focus={{ id: panelFocusId(panel.id), subject: view.subject, range: view.range }}
      context={model.context}
      {...(problem !== '' && { problem })}
      {...(model.yMin !== undefined && { yMin: model.yMin })}
      {...(model.yMax !== undefined && { yMax: model.yMax })}
      {...(model.thresholds && { thresholds: model.thresholds })}
      {...(model.description && { description: model.description })}
      {...(model.axisLabel && { axisLabel: model.axisLabel })}
      {...(model.overlays && { overlays: model.overlays })}
      {...(model.stack && { stack: model.stack })}
      {...(model.draw && { draw: model.draw })}
      {...(model.states && { states: model.states })}
      {...(model.barKind && { barKind: model.barKind })}
      {...(model.connected && {
        onFocusSeries: (id: string) => {
          const key = model.series.find((l) => l.id === id)?.connection?.key
          if (key) onFilter(key === filterKey ? null : key)
        },
        focusedId: focused,
      })}
    />
    </ChartFrame>
  )
}

export interface SectionViewProps {
  section: ExplorerSection
  open: boolean
  /** The search does not match this section: shown faded and folded. */
  dimmed: boolean
  health: Health
  data: SectionData
  derived: SectionDerived | undefined
  filterKey: string | null
  keyUnits: UnitModel[]
  moreUnits: UnitModel[]
  moreOpen: boolean
  onMore: (open: boolean) => void
  onToggle: () => void
  onFilter: (key: string | null) => void
  view: ChartView
  /** Panel to outline for a moment (deep link, palette). */
  highlight: string | undefined
  problemsOnly: boolean
  /** Number of blocks the section has before its data is in. */
  blocks: number
  onHidePanel?: ((panelId: string) => void) | undefined
  onHideSection?: (() => void) | undefined
}

const plural = (n: number, one: string, many: string) => `${String(n)} ${n === 1 ? one : many}`

/**
 * One section of the Metrics tab: a protocol and direction (or a family of host charts). Its header stays pinned under the
 * toolbar while its charts scroll, and says what it is and what it is filtered to; a connection roster comes first for
 * protocols that have connections; the key charts follow in Grafana order and the rest wait behind "More charts".
 * A folded section asks the metrics store for nothing.
 */
export function SectionView(p: SectionViewProps) {
  const { section, open, derived, data } = p
  const rows = derived?.rows ?? []
  const filterRow = p.filterKey === null ? undefined : rows.find((r) => r.key === p.filterKey)
  const filterName = filterRow ? `${filterRow.device}${filterRow.address ? ` ${filterRow.address}` : ''}` : undefined
  const headingId = `sec-${section.id}-title`
  const bodyId = `sec-${section.id}-body`
  const connections = derived && (section.connectionType || rows.length > 0) ? rows.length : undefined
  const meta = [
    connections !== undefined ? plural(connections, 'connection', 'connections') : section.scope === 'entity' ? plural(p.blocks, 'block', 'blocks') : '',
    derived && derived.devices > 1 ? plural(derived.devices, 'device', 'devices') : '',
  ].filter((t) => t !== '')

  const hide = (panelId: string) => (p.onHidePanel ? () => { p.onHidePanel?.(panelId) } : undefined)
  const showRoster = open && (section.connectionType || rows.length > 0)
  const all = useMemo(() => [...p.keyUnits, ...(p.moreOpen ? p.moreUnits : [])], [p.keyUnits, p.moreUnits, p.moreOpen])
  const rosterStatus = data.status === 'error' ? 'error' : data.status === 'ready' ? 'ready' : 'loading'

  return (
    <section
      id={`sec-${section.id}`}
      data-spy-id={section.id}
      data-section={section.id}
      aria-labelledby={headingId}
      className={cn('flex flex-col scroll-mt-[calc(var(--explorer-top,0px)+0.5rem)]', p.dimmed && 'opacity-50')}
    >
      <div className={cn('z-20 flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-canvas py-1.5', open && 'sticky top-[calc(var(--explorer-top,0px)-1rem)]')}>
        <h2 id={headingId} className="min-w-0 font-semibold">
          <button
            type="button"
            aria-expanded={open}
            aria-controls={bodyId}
            title={section.catalogueTitle !== section.title ? section.catalogueTitle : undefined}
            onClick={p.onToggle}
            className="inline-flex min-h-7 items-center gap-1.5 rounded-chip pr-2 hover:bg-raised focus-visible:outline-2"
          >
            <ChevronRight aria-hidden="true" className={cn('size-4 shrink-0 text-fg-2 transition-transform motion-reduce:transition-none', open && 'rotate-90')} />
            <DirectionGlyph direction={section.direction} />
            <span>{section.title}</span>
          </button>
        </h2>
        {meta.length > 0 && <span className="num text-fg-2">· {meta.join(' · ')}</span>}
        <HealthDot health={p.health} />
        {!section.relevant && (
          <span className="rounded-chip border border-line px-1.5 text-data text-fg-2" title="This section does not fit what the service's blocks are (for example the RTP/FEC counters of an ABR2TS input). It is shown because you asked for all sections.">
            not relevant here
          </span>
        )}
        {filterName && (
          <button
            type="button"
            aria-label={`Filter: ${filterName}. Clear the filter`}
            className="inline-flex items-center gap-1 rounded-chip border border-accent px-2 text-data hover:bg-raised focus-visible:outline-2"
            onClick={() => {
              p.onFilter(null)
            }}
          >
            filter: {filterName}
            <X aria-hidden="true" className="size-3.5" />
          </button>
        )}
        {p.onHideSection && (
          <button
            type="button"
            aria-label={`Hide section ${section.title}`}
            title="Hide this section (Unhide it from the Hidden list at the end of the page)"
            onClick={p.onHideSection}
            className="ml-auto inline-flex min-h-7 items-center gap-1 rounded-chip px-1.5 text-data text-fg-2 hover:bg-raised hover:text-fg focus-visible:outline-2"
          >
            <EyeOff aria-hidden="true" className="size-3.5" />
            Hide section
          </button>
        )}
      </div>

      {open && (
        <div id={bodyId} className="flex flex-col gap-3 pt-3">
          {data.general.length > 0 && (
            <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
              Some history may be incomplete: {data.general.slice(0, 3).join('; ')}
            </p>
          )}
          {showRoster && (
            <ConnectionRoster
              rows={rows}
              title={`${section.title} connections`}
              status={rosterStatus}
              activeKey={p.filterKey}
              onFilter={p.onFilter}
              colours={derived?.colours}
              emptyText={data.status === 'ready' ? 'No connections found for this section in the range.' : undefined}
            />
          )}
          {data.status !== 'idle' && all.length === 0 && (
            <p role="status" className="text-fg-2">
              {p.problemsOnly ? 'No chart of this section has events in the range.' : 'No chart of this section matches.'}
            </p>
          )}
          <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
            {all.map((u) => (
              <div
                key={u.main.panel.id}
                data-panel={u.main.panel.id}
                data-highlight={p.highlight === u.main.panel.id ? 'on' : undefined}
                className={cn(
                  'min-w-0 scroll-mt-[calc(var(--explorer-top,0px)+3.25rem)] rounded-card',
                  u.shares.length > 0 && 'lg:col-span-2',
                  p.highlight === u.main.panel.id && 'outline-2 outline-offset-2 outline-accent',
                )}
              >
                {u.shares.length > 0 ? (
                  <div className="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
                    <PanelChart model={u.main} data={data} view={p.view} filterKey={p.filterKey} onFilter={p.onFilter} onHide={hide(u.main.panel.id)} />
                    <div className="flex min-w-0 flex-col gap-3">
                      {u.shares.map((s) => (
                        <PanelChart key={s.panel.id} model={s} data={data} view={p.view} filterKey={p.filterKey} onFilter={p.onFilter} onHide={hide(s.panel.id)} />
                      ))}
                    </div>
                  </div>
                ) : (
                  <PanelChart model={u.main} data={data} view={p.view} filterKey={p.filterKey} onFilter={p.onFilter} onHide={hide(u.main.panel.id)} />
                )}
              </div>
            ))}
          </div>
          {p.moreUnits.length > 0 && (
            <div>
              <Button
                aria-expanded={p.moreOpen}
                onClick={() => {
                  p.onMore(!p.moreOpen)
                }}
              >
                {p.moreOpen ? 'Fewer charts' : `More charts (${String(p.moreUnits.length)})`}
              </Button>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
