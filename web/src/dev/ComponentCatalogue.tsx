import { useMemo, useState, type ReactNode } from 'react'
import type { Annotation } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { CounterTile } from '@/components/ui/CounterTile'
import { dataTableColumns, DataTable, type SortingState } from '@/components/ui/DataTable'
import { Drawer } from '@/components/ui/Drawer'
import { EmptyState } from '@/components/ui/EmptyState'
import { FilterBar, type FilterDef, type FilterValue } from '@/components/ui/FilterBar'
import { LiveIndicator } from '@/components/ui/LiveIndicator'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { ProtectedChip, StateBadge } from '@/components/ui/StateBadge'
import { HEALTH_STATES, type HealthState } from '@/domain/health'
import type { AlarmTimelineResult, TimelineInterval } from '@/api/alarmTimeline'
import { AlarmTimeline } from '@/features/alarmTimeline/AlarmTimeline'
import { EtrGraph } from '@/features/alarmTimeline/EtrGraph'
import { buildLanes, defaultLanes, groupLanes } from '@/features/alarmTimeline/model'
import { MetricChart } from '@/features/metrics/MetricChart'
import type { ChartSeries } from '@/features/metrics/series'
import { SEVERITIES } from '@/domain/severity'
import { DENSITIES, ROW_HEIGHT_PX } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'

/*
 * Visual catalogue: every component in every state, dark and light side by side, at the
 * density chosen in the toolbar. Sample rows below are static, deterministic placeholders
 * for layout only; this route is not part of the production bundle unless
 * VITE_ENABLE_CATALOGUE=true.
 */

interface SampleRow {
  id: string
  state: HealthState
  service: string
  address: string
  since: string
}

const SAMPLE_STATES: readonly HealthState[] = ['ALARM', 'WARNING', 'OK', 'UNKNOWN', 'MAINTENANCE', 'OK', 'OK']
const SAMPLE_ROWS: readonly SampleRow[] = Array.from({ length: 2000 }, (_, i) => ({
  id: `row-${i}`,
  state: SAMPLE_STATES[i % SAMPLE_STATES.length] ?? 'OK',
  service: `Sample service ${String(i + 1).padStart(4, '0')}`,
  address: `233.31.${Math.floor(i / 250)}.${(i % 250) + 1}:50000`,
  since: `${String(i % 24).padStart(2, '0')}:${String((i * 7) % 60).padStart(2, '0')}`,
}))

const col = dataTableColumns<SampleRow>()
const COLUMNS = col.columns([
  col.accessor('state', { header: 'State', size: 2, enableSorting: false, cell: (c) => <StateBadge state={c.getValue()} /> }),
  col.accessor('service', { header: 'Service', size: 4 }),
  col.accessor('address', { header: 'Address', size: 3, cell: (c) => <span className="num">{c.getValue()}</span> }),
  col.accessor('since', { header: 'Since', size: 1, cell: (c) => <span className="num">{c.getValue()}</span> }),
])

const FILTERS: readonly FilterDef[] = [
  {
    kind: 'select',
    id: 'state',
    label: 'State',
    options: HEALTH_STATES.map((s) => ({ value: s, label: s })),
  },
  {
    kind: 'select',
    id: 'severity',
    label: 'Severity',
    options: SEVERITIES.map((s) => ({ value: s, label: s })),
  },
  { kind: 'toggle', id: 'unacked', label: 'Unacked' },
]

/** One hour at 15 s as the store serves it: samples missing in a hole and at the end, and a null. */
const CHART_FROM = 1_800_000_000
const CHART_SERIES: ChartSeries[] = (['Input A', 'Input B'] as const).map((label, k) => ({
  id: label,
  label,
  points: Array.from({ length: 236 }, (_, i) => i)
    .filter((i) => !(i > 90 && i < 110) && !(k === 1 && i > 150 && i < 152))
    .map((i): [number, number | null] => [
      CHART_FROM + i * 15,
      k === 1 && i === 200 ? null : (k === 0 ? 11_000_000 : 4_800_000) + Math.sin(i / 9) * 600_000 * (k + 1) + ((i * 7919) % 13) * 20_000,
    ]),
}))

/** The same two lines, but measured on two different vDCMs: the chart says so and tells them apart by pattern. */
const MIXED_SERIES: ChartSeries[] = CHART_SERIES.map((s, k) => ({
  ...s,
  label: k === 0 ? 'Input' : 'Output',
  source:
    k === 0
      ? { vdcmId: 'a', vdcmName: 'xCoder-01', entityLabel: 'UDP 233.1.1.1:50000', entityKind: 'source' }
      : { vdcmId: 'b', vdcmName: 'xCoder-02', entityLabel: 'UDP 239.9.9.1:5000', entityKind: 'output_ts' },
}))

/** A steady TS bitrate with eleven flapping incidents, as in the report that the plot was washed over: the line must stay the clearest thing. */
const STEADY_SERIES: ChartSeries[] = [
  { id: 'steady', label: 'TS bitrate', points: Array.from({ length: 241 }, (_, i): [number, number | null] => [CHART_FROM + i * 15, 20e6 + Math.sin(i / 7) * 3e5]) },
]
const FLAPS: Annotation[] = Array.from({ length: 11 }, (_, i) => ({
  from: new Date((CHART_FROM + 300 + i * 200) * 1000).toISOString(),
  to: new Date((CHART_FROM + 300 + i * 200 + 140) * 1000).toISOString(),
  incidentId: `flap-${String(i)}`,
  severity: i % 3 === 0 ? 'critical' : i % 3 === 1 ? 'major' : 'minor',
  title: 'TS loss',
  state: 'cleared',
}))

/** Cumulative CC errors turned into events per 15 s step, three PIDs: the dots say how many and on which PID. */
const EVENT_SERIES: ChartSeries[] = [
  { id: 'p256', label: 'PID 256', at: [12, 13, 14, 60, 61, 150, 151, 152, 153, 154, 200], n: [1, 4, 2, 1, 1, 7, 3, 2, 1, 5, 2] },
  { id: 'p481', label: 'PID 481', at: [13, 100, 101, 210], n: [1, 2, 1, 1] },
  { id: 'p32', label: 'PID 32', at: [150, 151], n: [12, 30] },
].map(({ id, label, at, n }) => ({
  id,
  label,
  points: Array.from({ length: 241 }, (_, i): [number, number | null] => [CHART_FROM + i * 15, n[at.indexOf(i)] ?? 0]),
}))

const ALARM_NAMES: readonly { name: string; typeId?: number; priority?: string; category: string; severity: string }[] = [
  { name: 'CC Error', typeId: 3, priority: 'p1', category: 'etr290_p1', severity: 'major' },
  { name: 'TS Loss', typeId: 55, priority: 'p1', category: 'loss', severity: 'critical' },
  { name: 'PAT Error', typeId: 34, priority: 'p1', category: 'etr290_p1', severity: 'major' },
  { name: 'PTS Error', typeId: 933, priority: 'p2', category: 'etr290_p2', severity: 'minor' },
  { name: 'Transport Error', typeId: 929, priority: 'p2', category: 'etr290_p2', severity: 'minor' },
  { name: 'Unreferenced Pid Error', typeId: 32, priority: 'p3', category: 'etr290_p3', severity: 'warning' },
  { name: 'SRT connection loss', category: 'loss', severity: 'critical' },
  { name: 'Licensing Warning', category: 'licence', severity: 'warning' },
]

/** Deterministic alarms for the timeline samples: `lanes` alarm identities over two vDCMs, a few occurrences each. */
function sampleAlarms(from: number, lanes: number): TimelineInterval[] {
  const out: TimelineInterval[] = []
  for (let i = 0; i < lanes; i++) {
    const kind = ALARM_NAMES[i % ALARM_NAMES.length]
    if (!kind) continue
    const vdcm = i % 3 === 0 ? { id: 'b', name: 'xCoder-02' } : { id: 'a', name: 'xCoder-01' }
    const entity = `Input ${String.fromCharCode(65 + (i % 7))}${i >= ALARM_NAMES.length ? String(Math.floor(i / ALARM_NAMES.length)) : ''}`
    for (let k = 0; k < 1 + (i % 3); k++) {
      const start = from + 120 + ((i * 331 + k * 977) % 3000)
      const ongoing = k === 0 && i % 7 === 0
      const state = ongoing ? (i % 2 === 0 ? 'flapping' : 'open') : i % 11 === 0 ? 'soaking' : 'cleared'
      out.push({
        alarmId: `s${String(i)}-${String(k)}`,
        identity: `${kind.name}|${entity}`,
        name: kind.name,
        severity: kind.severity,
        category: kind.category,
        ...(kind.typeId !== undefined && { typeId: kind.typeId }),
        ...(kind.priority && { priority: kind.priority }),
        vdcmId: vdcm.id,
        vdcmName: vdcm.name,
        entityId: `e${String(i)}`,
        entityKind: 'source',
        entityLabel: entity,
        start: new Date(start * 1000).toISOString(),
        end: ongoing ? null : new Date((start + 90 + ((i * 53 + k * 211) % 700)) * 1000).toISOString(),
        state,
        flapCount: state === 'flapping' ? 6 : 0,
        activeSeconds: 0,
      })
    }
  }
  return out
}

function sampleEtr(from: number): AlarmTimelineResult {
  const alarm = (alarmId: number, name: string, priority: string) => ({ alarmId, name, priority })
  return {
    scope: { kind: 'service', id: 'sample', name: 'Sample service' },
    from: new Date(from * 1000).toISOString(),
    to: new Date((from + 3600) * 1000).toISOString(),
    generatedAt: new Date((from + 3300) * 1000).toISOString(),
    window: { from, to: from + 3600 },
    intervals: sampleAlarms(from, 24).filter((i) => i.priority !== undefined),
    total: 0,
    truncated: false,
    etr290: [
      { key: 'p1', title: 'P1', description: 'ETR 290 priority 1: the stream cannot be decoded reliably', alarms: [alarm(2, 'Sync Byte Error', 'p1'), alarm(3, 'CC Error', 'p1'), alarm(9, 'PID Error', 'p1'), alarm(34, 'PAT Error', 'p1'), alarm(35, 'PMT Error', 'p1'), alarm(55, 'TS Loss', 'p1')] },
      { key: 'p2', title: 'P2', description: 'ETR 290 priority 2: the stream is decodable but degraded', alarms: [alarm(929, 'Transport Error', 'p2'), alarm(933, 'PTS Error', 'p2'), alarm(934, 'CAT Error', 'p2')] },
      { key: 'p3', title: 'P3', description: 'ETR 290 priority 3: application dependent errors', alarms: [alarm(32, 'Unreferenced Pid Error', 'p3')] },
    ],
    audit: {
      available: true,
      profileName: 'ETR 290 baseline',
      vdcms: [
        { vdcmId: 'a', vdcmName: 'xCoder-01', status: 'ok', checkedAt: null, notes: [{ alarmId: 55, name: 'TS Loss', priority: 'p1', status: 'northbound_off', problems: ['northbound_off'] }, { alarmId: 934, name: 'CAT Error', priority: 'p2', status: 'disabled', problems: ['disabled'] }] },
        { vdcmId: 'b', vdcmName: 'xCoder-02', status: 'never', checkedAt: null, notes: [] },
      ],
    },
  }
}

const SAMPLE_WINDOW = { from: CHART_FROM, to: CHART_FROM + 3600 }

function TimelineSamples({ theme }: { theme: 'dark' | 'light' }) {
  const [many, setMany] = useState(false)
  const win = SAMPLE_WINDOW
  const now = CHART_FROM + 3300
  const lanes = useMemo(() => buildLanes(sampleAlarms(CHART_FROM, many ? 200 : 14)), [many])
  const shown = useMemo(() => (many ? lanes : defaultLanes(lanes, win)), [many, lanes, win])
  const ordered = useMemo(() => groupLanes(shown, 'category').flatMap((g) => g.lanes), [shown])
  const etr = useMemo(() => sampleEtr(CHART_FROM), [])
  return (
    <>
      <div className="flex basis-full items-center gap-3">
        <label className="inline-flex items-center gap-2">
          <input type="checkbox" checked={many} onChange={(e) => { setMany(e.target.checked) }} />
          200 lanes
        </label>
        <span className="text-fg-2">Arrow: still active. Hatched: flapping. Pale dashed: soaking. Drag to zoom (reports the window).</span>
      </div>
      <div className="flex basis-full flex-col gap-2 rounded-card border border-line bg-surface p-3">
        <AlarmTimeline title={`Alarm lanes (${theme})`} lanes={ordered} window={win} now={now} zone="utc" syncKey={`catalogue-${theme}`} headings="category" onZoom={() => undefined} onOpenAlarm={() => undefined} />
        <MetricChart title="TS bitrate (shares the cursor with the lanes)" unit="bit/s" series={CHART_SERIES} step={15} window={win} status="ready" zone="utc" syncKey={`catalogue-${theme}`} />
      </div>
      <div className="flex basis-full flex-col gap-2">
        <EtrGraph data={etr} zone="utc" syncKey={`catalogue-etr-${theme}`} storageUser={`catalogue-${theme}`} />
      </div>
    </>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <h3 className="section-label">{title}</h3>
      <div className="flex flex-wrap items-start gap-2">{children}</div>
    </section>
  )
}

function Panel({ theme }: { theme: 'dark' | 'light' }) {
  const { preferences } = usePreferences()
  const [filters, setFilters] = useState<FilterValue>({ state: ['ALARM'] })
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [destructiveOpen, setDestructiveOpen] = useState(false)
  const [selectedTile, setSelectedTile] = useState<HealthState | null>('ALARM')
  const [sorting, setSorting] = useState<SortingState>([{ id: 'service', desc: false }])

  const rows = useMemo(() => {
    const first = sorting[0]
    const filtered = (filters.state ?? []).length
      ? SAMPLE_ROWS.filter((r) => (filters.state ?? []).includes(r.state))
      : SAMPLE_ROWS
    if (!first) return filtered
    const dir = first.desc ? -1 : 1
    const key = first.id as keyof SampleRow
    return [...filtered].sort((a, b) => a[key].localeCompare(b[key]) * dir)
  }, [filters, sorting])

  return (
    <div data-theme={theme} className="flex min-w-0 flex-1 basis-[36rem] flex-col gap-6 rounded-card border border-line bg-canvas p-4 text-fg">
      <h2 className="text-title font-semibold">{theme === 'dark' ? 'Dark theme' : 'Light theme'}</h2>

      <Section title="StateBadge: every health state">
        {HEALTH_STATES.map((s) => (
          <StateBadge key={s} state={s} />
        ))}
        <ProtectedChip />
      </Section>

      <Section title="SeverityChip: normal, acknowledged, flapping">
        {SEVERITIES.map((s) => (
          <SeverityChip key={s} severity={s} />
        ))}
        <div className="flex basis-full flex-wrap gap-2">
          {SEVERITIES.map((s) => (
            <SeverityChip key={s} severity={s} acknowledged />
          ))}
        </div>
        <div className="flex basis-full flex-wrap gap-2">
          <SeverityChip severity="minor" flapCount={7} />
          <SeverityChip severity="major" acknowledged flapCount={3} />
        </div>
      </Section>

      <Section title="CounterTile: state, unknown value, stale, selected">
        <CounterTile label="Services" value={1248} />
        {HEALTH_STATES.filter((s) => s !== 'MAINTENANCE').map((s) => (
          <CounterTile
            key={s}
            label={s}
            state={s}
            value={s === 'ALARM' ? 7 : s === 'WARNING' ? 23 : s === 'OK' ? 1209 : 9}
            detail={s === 'ALARM' ? '2 unacked' : undefined}
            selected={selectedTile === s}
            onSelect={() => {
              setSelectedTile(selectedTile === s ? null : s)
            }}
          />
        ))}
        <CounterTile label="Loading" value={null} state="UNKNOWN" detail="No data yet" />
        <CounterTile label="Stale" value={1248} stale detail="Feed down 42 s" />
      </Section>

      <Section title="FilterBar (interactive)">
        <FilterBar filters={FILTERS} value={filters} onChange={setFilters} />
      </Section>

      <Section title="LiveIndicator">
        <LiveIndicator status="live" />
        <LiveIndicator status="reconnecting" />
        <LiveIndicator status="stale" detail="2 min" />
      </Section>

      <Section title="Drawer and ConfirmDialog (rendered in the page theme)">
        <Button
          onClick={() => {
            setDrawerOpen(true)
          }}
        >
          Open drawer
        </Button>
        <Button
          onClick={() => {
            setConfirmOpen(true)
          }}
        >
          Open confirm
        </Button>
        <Button
          variant="danger"
          onClick={() => {
            setDestructiveOpen(true)
          }}
        >
          Open destructive confirm
        </Button>
        <Drawer open={drawerOpen} onOpenChange={setDrawerOpen} title="Drawer title" description="Right-side detail panel.">
          <p>Drawer content.</p>
        </Drawer>
        <ConfirmDialog
          open={confirmOpen}
          onOpenChange={setConfirmOpen}
          title="Acknowledge incident?"
          description="All alarms in this incident will be acknowledged. Repeat notifications stop."
          confirmLabel="Acknowledge"
          onConfirm={() => undefined}
        />
        <ConfirmDialog
          open={destructiveOpen}
          onOpenChange={setDestructiveOpen}
          title="Enable northbound?"
          description="This changes alarm settings on the device and is written to the audit log."
          confirmLabel="Enable"
          destructive
          onConfirm={() => undefined}
        />
      </Section>

      <Section title="MetricChart: unit-aware axis, gaps, shared cursor, incident shading, legend toggles; the Expand button opens the focus view (a chart with a focus id)">
        <div className="flex basis-full flex-col gap-2">
          <MetricChart
            title="TS bitrate"
            unit="bit/s"
            series={CHART_SERIES}
            step={15}
            window={{ from: CHART_FROM, to: CHART_FROM + 3600 }}
            status="ready"
            zone="utc"
            syncKey={`catalogue-${theme}`}
            focus={{ id: `catalogue-bitrate-${theme}` }}
            annotations={[{ from: '2027-01-15T08:03:30Z', to: '2027-01-15T08:05:00Z', incidentId: 'i1', severity: 'major', title: 'TS loss', state: 'cleared' }]}
          />
          <MetricChart title="Dropped packets" unit="packets/s" series={[]} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="ready" zone="utc" syncKey={`catalogue-${theme}`} />
          <MetricChart title="Round-trip time" unit="ms" series={[]} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="error" zone="utc" syncKey={`catalogue-${theme}`} />
        </div>
      </Section>

      <Section title="MetricChart: incident marks on a flapping service (strip on the top edge, faint tint for critical and major) and events as dots by PID">
        <div className="flex basis-full flex-col gap-2">
          <MetricChart title="TS bitrate" unit="bit/s" series={STEADY_SERIES} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="ready" zone="utc" syncKey={`catalogue-flap-${theme}`} annotations={FLAPS} />
          <MetricChart title="Continuity counter errors" unit="CC errors" mode="events" series={EVENT_SERIES} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="ready" zone="utc" syncKey={`catalogue-flap-${theme}`} annotations={FLAPS} focus={{ id: `catalogue-cc-${theme}` }} />
          <MetricChart title="Continuity counter errors" unit="CC errors" mode="events" series={[{ id: 'q', label: 'Continuity counter errors', points: [[CHART_FROM, 0], [CHART_FROM + 15, 0]] }]} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="ready" zone="utc" />
        </div>
      </Section>

      <Section title="MetricChart with two sources: mixed-source label, legend grouped by device, a line pattern per device, tooltip with the source">
        <div className="flex basis-full flex-col gap-2">
          <MetricChart title="Bitrate across devices" unit="bit/s" series={MIXED_SERIES} step={15} window={{ from: CHART_FROM, to: CHART_FROM + 3600 }} status="ready" zone="utc" syncKey={`catalogue-mixed-${theme}`} />
        </div>
      </Section>

      <Section title="Alarm timeline and ETR 290 P1/P2/P3 graph">
        <TimelineSamples theme={theme} />
      </Section>

      <Section title="EmptyState">
        <div className="grid w-full gap-2 md:grid-cols-3">
          <EmptyState title="Not implemented yet" description="Neutral placeholder." />
          <EmptyState tone="ok" title="All 1 248 services OK" description="Last incident resolved 20:55." />
          <EmptyState tone="error" title="Could not load services" description="The API returned status 503." />
        </div>
      </Section>

      <Section title="Skeleton">
        <SkeletonRows rows={3} className="w-full" />
      </Section>

      <Section title={`DataTable: ${rows.length} sample rows, virtualised, sortable, keyboard (j/k, Enter)`}>
        <DataTable
          label={`Sample services (${theme})`}
          columns={COLUMNS}
          data={rows}
          getRowId={(r) => r.id}
          rowHeight={ROW_HEIGHT_PX[preferences.density]}
          sorting={sorting}
          onSortingChange={setSorting}
          className="h-72 w-full"
        />
        <p className="basis-full text-fg-2">Loading</p>
        <DataTable label="Loading example" columns={COLUMNS} data={[]} getRowId={(r) => r.id} rowHeight={ROW_HEIGHT_PX[preferences.density]} isLoading className="h-48 w-full" />
        <p className="basis-full text-fg-2">Empty</p>
        <DataTable label="Empty example" columns={COLUMNS} data={[]} getRowId={(r) => r.id} rowHeight={ROW_HEIGHT_PX[preferences.density]} className="h-48 w-full" empty={<EmptyState tone="ok" title="No matching services" />} />
      </Section>
    </div>
  )
}

export function ComponentCatalogue() {
  const { preferences, update } = usePreferences()
  return (
    <div className="min-h-dvh bg-canvas p-4 text-fg">
      <header className="mb-4 flex flex-wrap items-center gap-4">
        <h1 className="text-title font-semibold">Component catalogue</h1>
        <div role="group" aria-label="Density" className="flex gap-1">
          {DENSITIES.map((d) => (
            <Button
              key={d}
              aria-pressed={preferences.density === d}
              variant={preferences.density === d ? 'primary' : 'secondary'}
              onClick={() => {
                update({ density: d })
              }}
            >
              {d}
            </Button>
          ))}
        </div>
        <span className="text-fg-2">Row height {ROW_HEIGHT_PX[preferences.density]} px. Both themes are shown side by side.</span>
      </header>
      <div className="flex flex-wrap gap-4">
        <Panel theme="dark" />
        <Panel theme="light" />
      </div>
    </div>
  )
}
