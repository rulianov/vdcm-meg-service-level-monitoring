import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { MetricsSeries, VdcmMetricsCatalogue } from '@/api/metrics'
import { createFakeBackend, vdcmFixture, alarmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import {
  appFixture,
  healthyHost,
  hostFixture,
  licenceFixture,
  processingFixture,
  processesFixture,
  type HealthFixture,
} from '@/test/fakeHealthApi'
import { entryFixture, type FakeMetricsOptions } from '@/test/fakeMetricsApi'
import { resetMockPlots } from '@/test/mockUplot'
import { EXPLORER_PANELS } from '@/test/explorerCatalogue'
import { renderApp } from '@/test/renderApp'
import { isCpuChip, tempState } from './cpuTemp'
import { highestLimiter } from './limiter'
import { cpuTrend, diskTrend, maxTrend, maxTrendWhere, memoryTrend, timeAxis } from './trends'

// Each test mounts the whole application with its charts; give them room when the suite runs in parallel.
vi.setConfig({ testTimeout: 20_000 })

afterEach(() => {
  vi.unstubAllGlobals()
  resetMockPlots()
})

/*
 * Figures marked "reference host" are those of the real capture of 192.0.2.101 (reference/captures), as the
 * fixtures in test/fakeHealthApi.ts carry them; the rest is synthetic and says so.
 */

// The encoding load limiter of the three processing services of CX vDCM-xCoder-03 (lab, Grafana "Codec Statistics"): the highest
// non-normalised throttle is "ULTRA Champions League#1" at 21 %. vdcm_throttle_internal_usage of the same device reads 92 %: it is
// not the throttle and must not be shown as such.
const XCODER_03 = [
  { usertag: 'Halcyon Channel', throttle: 0, normalised: 0 },
  { usertag: 'ULTRA Champions League', throttle: 13, normalised: 0 },
  { usertag: 'ULTRA Champions League#1', throttle: 21, normalised: 21 },
]

/** The two CPU charts of the device catalogue, as the server describes them (internal/metrics/panels.yaml). */
const CPU_PANELS = EXPLORER_PANELS.filter((p) => p.id === 'host-cpu-load' || p.id === 'host-cpu-cores')

const catalogue = (withLimiter = true): VdcmMetricsCatalogue => ({
  vdcm: { vdcmId: 'a', vdcmName: 'Alpha' },
  partial: false,
  panels: CPU_PANELS,
  groups: [
    {
      key: 'host',
      title: 'Host',
      metrics: [
        entryFixture('host.cpu', { title: 'CPU time by mode', unit: 'cores', kind: 'rate', scope: 'vdcm' }),
        entryFixture('host.cpu_util', { title: 'CPU load', unit: '%', kind: 'ratio', scope: 'vdcm' }),
        entryFixture('host.cpu_busy', { title: 'CPU cores in use', unit: 'cores', kind: 'rate', scope: 'vdcm' }),
        entryFixture('host.cpu_active', { title: 'CPU cores in use by mode', unit: 'cores', kind: 'rate', scope: 'vdcm' }),
        entryFixture('host.cpu_cores', { title: 'CPU cores', unit: 'cores', kind: 'gauge', scope: 'vdcm' }),
        entryFixture('host.load1', { title: 'Load average (1 min)', unit: '', scope: 'vdcm' }),
        entryFixture('host.load15', { title: 'Load average (15 min)', unit: '', scope: 'vdcm' }),
        entryFixture('host.mem_available', { title: 'Memory available', unit: 'bytes', scope: 'vdcm' }),
        entryFixture('host.mem_total', { title: 'Memory total', unit: 'bytes', scope: 'vdcm' }),
        entryFixture('host.fs_avail', { title: 'Filesystem space available', unit: 'bytes', scope: 'vdcm' }),
        entryFixture('host.fs_size', { title: 'Filesystem size', unit: 'bytes', scope: 'vdcm' }),
        entryFixture('host.temperature', { title: 'Temperature', unit: 'C', scope: 'vdcm' }),
        entryFixture('host.chrony_offset', { title: 'Time offset to the time source', unit: 's', scope: 'vdcm' }),
      ],
    },
    { key: 'app', title: 'Application', metrics: [entryFixture('app.encoder_usage', { title: 'Encoder usage (internal)', unit: '%', scope: 'vdcm' })] },
    ...(withLimiter
      ? [
          {
            key: 'codec',
            title: 'Codec Statistics',
            metrics: [
              entryFixture('codec.throttle', { title: 'Encoding load limiter (non-normalised)', unit: '%', scope: 'vdcm' }),
              entryFixture('codec.normalised_throttle', { title: 'Encoding load limiter (normalised)', unit: '%', scope: 'vdcm' }),
            ],
          },
        ]
      : []),
  ],
})

/** A constant line on the time grid of a default series. */
const flat = (s: MetricsSeries, value: number, from = 0): MetricsSeries => ({ ...s, points: s.points.filter(([t]) => t >= from).map(([t]) => [t, value] as const) })

const withLabels = (s: MetricsSeries, labels: Record<string, string>): MetricsSeries => ({ ...s, labels })

function metricsOptions(patch: Partial<FakeMetricsOptions> = {}, services = XCODER_03): FakeMetricsOptions {
  return {
    groups: [{ key: 'host', title: 'Host' }, { key: 'app', title: 'Application' }, { key: 'codec', title: 'Codec Statistics' }],
    vdcms: { a: catalogue() },
    series: (_q, fallback) =>
      fallback().flatMap((s) => {
        switch (s.metric) {
          case 'codec.throttle':
            return services.map((x) => withLabels(flat(s, x.throttle), { usertag: x.usertag }))
          case 'codec.normalised_throttle':
            return services.map((x) => withLabels(flat(s, x.normalised), { usertag: x.usertag }))
          case 'app.encoder_usage':
            return [flat(s, 92)]
          case 'host.temperature':
            return [withLabels(s, { chip: 'platform_coretemp_0', sensor: 'temp1' })]
          case 'host.cpu':
            return [withLabels(s, { mode: 'user' }), withLabels(s, { mode: 'idle' })]
          case 'host.cpu_active':
            return [withLabels(s, { mode: 'user' }), withLabels(s, { mode: 'system' })]
          case 'host.fs_avail':
          case 'host.fs_size':
            return [withLabels(s, { mountpoint: '/' }), withLabels(s, { mountpoint: '/boot' })]
          default:
            return [s]
        }
      }),
    ...patch,
  }
}

const alpha = (patch: Parameters<typeof vdcmFixture>[0] extends infer P ? Partial<P> : never = {}) =>
  vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1', swVersion: '26.1.2-93', health: 'OK', ...patch })

function mount(path: string, health?: HealthFixture, extra: Partial<FakeOptions> = {}, patch: Parameters<typeof alpha>[0] = {}) {
  const backend = createFakeBackend({
    vdcms: [alpha(patch)],
    metrics: metricsOptions(),
    health: health ? { vdcms: { a: health } } : {},
    ...extra,
  })
  return { backend, ...renderApp(path, backend) }
}

// The charts below the tiles have regions of their own with similar names ("Temperature"): a tile is told by its marker.
const tile = (name: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(`[data-tile="${name}"]`)
  if (!el) throw new Error(`no tile ${name}`)
  return el
}
const application = () => document.querySelector<HTMLElement>('[data-section="application"]') as HTMLElement

describe('Health tab', () => {
  it('shows the tiles of the reference host with the figures of the capture', async () => {
    mount('/vdcms/a?tab=health', healthyHost())
    await screen.findByRole('heading', { name: 'CPU' })
    expect(tile('CPU')).toHaveTextContent('61 %')
    expect(tile('CPU')).toHaveTextContent('54 of 88 cores in use')
    expect(tile('Memory')).toHaveTextContent('42 %')
    expect(tile('Memory')).toHaveTextContent('28.3 GB of 67 GB') // 66.95 GB total, 38.69 GB available
    expect(tile('Load')).toHaveTextContent('81.68')
    expect(tile('Load')).toHaveTextContent('15 min 73.39')
    expect(tile('Disk')).toHaveTextContent('42 %')
    expect(tile('Disk')).toHaveTextContent('/')
    expect(tile('Disk')).toHaveTextContent('/boot 41 %')
    expect(tile('CPU temperature')).toHaveTextContent('65 °C')
    expect(tile('CPU temperature')).toHaveTextContent('Package id 0 (coretemp) · limit 93 °C')
    expect(document.querySelector('[data-tile="Temperature"]')).toBeNull() // renamed: it is the CPU sensor, not any sensor
    expect(tile('Time sync')).toHaveTextContent('-16 µs')
    expect(tile('Time sync')).toHaveTextContent('Clock synchronised')
    expect(tile('Time sync')).toHaveTextContent('+120 ms to the monitor')
    expect(screen.getByText('Rocky Linux 9.8 (Blue Onyx)')).toBeInTheDocument()
    expect(screen.getByText(/up 11 d 1 h/)).toBeInTheDocument()
    // Nothing is wrong, so no tile carries a state.
    expect(document.querySelectorAll('[data-state="WARNING"], [data-state="ALARM"]')).toHaveLength(0)
  })

  it('draws a sparkline per tile from one metrics query, and the history charts below', async () => {
    const { backend } = mount('/vdcms/a?tab=health', healthyHost())
    await screen.findByRole('heading', { name: 'CPU' })
    expect(await within(tile('CPU')).findByRole('img', { name: 'CPU busy share, last hour' })).toBeInTheDocument()
    for (const label of ['Memory used share, last hour', 'Load average, last hour', 'Disk used share, last hour', 'Hottest CPU sensor, last hour', 'Time source offset, last hour']) {
      expect(screen.getByRole('img', { name: label })).toBeInTheDocument()
    }
    // One request fetches all trends for the last hour.
    await waitFor(() => { expect(backend.metrics.queries.length).toBeGreaterThan(0) })
    const trend = backend.metrics.queries.find((q) => q.metrics.includes('host.mem_total'))
    expect(trend?.subject).toEqual({ vdcmId: 'a' })
    expect(trend ? trend.to - trend.from : 0).toBe(3600)
    expect(trend?.metrics).toEqual(['host.cpu', 'host.load1', 'host.mem_available', 'host.mem_total', 'host.fs_avail', 'host.fs_size', 'host.temperature', 'host.chrony_offset', 'codec.throttle', 'codec.normalised_throttle'])

    // The history: the charts the catalogue offers, in order, under their group titles.
    expect(await screen.findByRole('region', { name: 'CPU Load' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'CPU cores in use' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Memory available' })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: /Encoder usage/ })).not.toBeInTheDocument() // internal usage is not a health chart
    expect(screen.getByRole('button', { name: '1 h' })).toHaveAttribute('aria-pressed', 'true')
    // The load limiter tile appears because the vDCM reports vdcm_mfp_throttle.
    expect(await screen.findByRole('heading', { name: 'Encoding load limiter' })).toBeInTheDocument()
    // Nothing asks for the internal usage figure any more.
    expect(backend.metrics.queries.some((q) => q.metrics.includes('app.encoder_usage'))).toBe(false)
  })

  it('shows the highest non-normalised throttle of the vDCM with its service, not the internal usage figure', async () => {
    mount('/vdcms/a?tab=health', healthyHost())
    const heading = await screen.findByRole('heading', { name: 'Encoding load limiter' })
    const limiter = heading.closest('section') as HTMLElement
    await waitFor(() => { expect(limiter).toHaveTextContent('21 %') })
    expect(limiter).toHaveTextContent('ULTRA Champions League#1')
    expect(limiter).toHaveTextContent('normalised 21 %')
    expect(limiter).toHaveTextContent('highest of 3 services')
    expect(limiter).not.toHaveTextContent('92')
    expect(document.body).not.toHaveTextContent('Encoder throttle')
    expect(within(limiter).getByRole('img', { name: 'Encoding load limiter of ULTRA Champions League#1, last hour' })).toBeInTheDocument()
  })

  it('shows the normalised value of the service that has the highest throttle, even when it is lower', async () => {
    // SYNTHETIC: a codec whose normalised throttle is a fraction of its range.
    mount('/vdcms/a?tab=health', healthyHost(), {
      metrics: metricsOptions({}, [
        { usertag: 'A', throttle: 40, normalised: 10 },
        { usertag: 'B', throttle: 30, normalised: 60 },
      ]),
    })
    const heading = await screen.findByRole('heading', { name: 'Encoding load limiter' })
    const limiter = heading.closest('section') as HTMLElement
    await waitFor(() => { expect(limiter).toHaveTextContent('40 %') })
    expect(limiter).toHaveTextContent('normalised 10 %')
    expect(limiter).toHaveTextContent('highest of 2 services')
  })

  it('shows no limiter tile when the vDCM reports no throttle, and never falls back to the internal usage', async () => {
    // The device reports vdcm_throttle_internal_usage (92) but no vdcm_mfp_throttle.
    mount('/vdcms/a?tab=health', healthyHost(), { metrics: metricsOptions({ vdcms: { a: catalogue(false) } }) })
    await screen.findByRole('heading', { name: 'CPU' })
    await screen.findByRole('region', { name: 'CPU Load' })
    expect(screen.queryByRole('heading', { name: /Encoding load limiter|Encoder throttle/ })).not.toBeInTheDocument()
    expect(document.body).not.toHaveTextContent('92 %')
  })

  it('opens the vDCM Metrics tab at Codec Statistics from the limiter tile', async () => {
    mount('/vdcms/a?tab=health', healthyHost())
    await screen.findByRole('heading', { name: 'Encoding load limiter' })
    await userEvent.click(await screen.findByRole('button', { name: 'Open Codec Statistics' }))
    expect(await screen.findByRole('tab', { name: 'Metrics', selected: true })).toBeInTheDocument()
  })

  it('shows the CPU temperature, not the hottest sensor of the host, with the sparkline of the CPU sensors', async () => {
    // SYNTHETIC: a NIC at 71 °C (chip i350bb) is hotter than the hottest CPU core at 63 °C.
    const nic = { chip: '0000:00:01_0_0000:01:00_0', chipName: 'i350bb', sensor: 'temp1', celsius: 71, critCelsius: 100 }
    const core = { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 'temp8', label: 'Core 7', celsius: 63, critCelsius: 100 }
    const host = hostFixture({ temperatures: { sensors: 3, hottest: nic, cpu: core } })
    mount('/vdcms/a?tab=health', healthyHost({ summary: { host } }))
    await screen.findByRole('heading', { name: 'CPU temperature' })
    expect(tile('CPU temperature')).toHaveTextContent('63 °C')
    expect(tile('CPU temperature')).toHaveTextContent('Core 7 (coretemp) · limit 100 °C')
    expect(tile('CPU temperature')).not.toHaveTextContent('71')
    expect(tile('CPU temperature')).not.toHaveAttribute('data-state', 'WARNING')
    expect(tile('CPU temperature')).not.toHaveTextContent('Hottest sensor overall') // the NIC is not close to its limit
  })

  it('does not hide a NIC that is close to its limit behind a cool CPU', async () => {
    // SYNTHETIC: the NIC is 1 degree below its critical limit.
    const nic = { chip: '0000:00:01_0_0000:01:00_0', chipName: 'i350bb', sensor: 'temp1', label: 'NIC', celsius: 99, critCelsius: 100 }
    const core = { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 'temp8', label: 'Core 7', celsius: 63, critCelsius: 100 }
    mount('/vdcms/a?tab=health', healthyHost({ summary: { host: hostFixture({ temperatures: { sensors: 3, hottest: nic, cpu: core } }) } }))
    await screen.findByRole('heading', { name: 'CPU temperature' })
    expect(tile('CPU temperature')).toHaveTextContent('63 °C')
    expect(tile('CPU temperature')).toHaveTextContent('Hottest sensor overall: NIC 99 °C')
  })

  it('says there is no CPU sensor when the host reports none', async () => {
    const nic = { chip: '0000:00:01_0_0000:01:00_0', chipName: 'i350bb', sensor: 'temp1', celsius: 55, critCelsius: 100 }
    mount('/vdcms/a?tab=health', healthyHost({ summary: { host: hostFixture({ temperatures: { sensors: 1, hottest: nic } }) } }))
    await screen.findByRole('heading', { name: 'CPU temperature' })
    expect(tile('CPU temperature')).toHaveTextContent('–')
    expect(tile('CPU temperature')).toHaveTextContent('no CPU sensor')
    expect(tile('CPU temperature')).not.toHaveTextContent('55')
  })

  it('colours the tiles that are close to a limit, with an icon and a word', async () => {
    // SYNTHETIC: a disk at 96 %, a sensor 1 degree below its limit, a clock that is not synchronised.
    const host = hostFixture({
      disks: [{ mountpoint: '/', device: '/dev/mapper/rl-root', fstype: 'ext4', sizeBytes: 1e11, availBytes: 4e9, usedPercent: 96 }],
      temperatures: {
        sensors: 1,
        hottest: { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 't', celsius: 92, critCelsius: 93 },
        cpu: { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 't', celsius: 92, critCelsius: 93 },
      },
      timeSync: { synced: false },
      memoryErrors: { correctable: 0, uncorrectable: 3 },
    })
    mount('/vdcms/a?tab=health', healthyHost({ summary: { host } }))
    await screen.findByRole('heading', { name: /^Disk/ })
    expect(tile('Disk')).toHaveAttribute('data-state', 'ALARM')
    expect(tile('Disk')).toHaveTextContent('(ALARM)')
    expect(tile('CPU temperature')).toHaveAttribute('data-state', 'WARNING')
    expect(tile('Time sync')).toHaveAttribute('data-state', 'WARNING')
    expect(tile('Time sync')).toHaveTextContent('Clock not synchronised')
    expect(tile('Memory')).toHaveTextContent('3 uncorrectable memory errors')
    expect(tile('Memory')).toHaveAttribute('data-state', 'WARNING')
  })

  it('says so when the host has not been scraped yet, and when its data is stale', async () => {
    mount('/vdcms/a?tab=health')
    expect(await screen.findByText('No host metrics yet')).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'CPU' })).not.toBeInTheDocument()
  })

  it('warns when the host metrics have stopped arriving', async () => {
    mount('/vdcms/a?tab=health', healthyHost({ summary: { hostStale: true } }))
    expect(await screen.findByText(/the host metrics have stopped arriving/)).toBeInTheDocument()
  })

  it('shows an error with a retry when the summary cannot be loaded', async () => {
    const { backend } = mount('/vdcms/a?tab=health', healthyHost())
    backend.health.state.status = 500
    // The detail page itself loads; only the health read fails.
    expect(await screen.findByText('Could not load the health of the device')).toBeInTheDocument()
    backend.health.state.status = 200
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'CPU' })).toBeInTheDocument()
  })

  it('lists the recent host events', async () => {
    mount(
      '/vdcms/a?tab=health',
      healthyHost({
        summary: {
          events: [
            { id: 2, at: '2026-11-06T05:02:00.000Z', kind: 'process_restart', subject: 'proc_DCM_PACKAGER', detail: { reason: 'cpu_time_reset' } },
            { id: 1, at: '2026-11-06T04:00:00.000Z', kind: 'process_stopped', subject: 'DCM_MFP', detail: { reason: 'count_zero' } },
            { id: 0, at: '2026-11-05T22:00:00.000Z', kind: 'reboot' },
          ],
        },
      }),
    )
    const events = await screen.findByRole('heading', { name: 'Recent host events' })
    const list = events.parentElement as HTMLElement
    expect(list).toHaveTextContent('proc_DCM_PACKAGER restarted (its CPU time started over)')
    expect(list).toHaveTextContent('DCM_MFP stopped')
    expect(list).toHaveTextContent('The host rebooted')
  })

  it('jumps to an incident: the charts follow its time range', async () => {
    // SYNTHETIC incident, as the metrics API annotates a vDCM's charts with the incidents of that time.
    const now = Date.now()
    const start = new Date(now - 2 * 3600_000).toISOString()
    const end = new Date(now - 3600_000).toISOString()
    const { backend } = mount('/vdcms/a?tab=health', healthyHost(), {
      metrics: metricsOptions({ annotations: [{ from: start, to: end, incidentId: 'i1', severity: 'major', title: 'DCM_MFP restarted', state: 'resolved' }] }),
    })
    const select = await screen.findByRole('combobox', { name: 'Jump to incident' })
    await waitFor(() => { expect(select).toBeEnabled() })
    expect(within(select).getByRole('option', { name: /major · DCM_MFP restarted/ })).toBeInTheDocument()
    await userEvent.selectOptions(select, 'i1')

    await waitFor(() => { expect(screen.getByRole('button', { name: 'Custom' })).toHaveAttribute('aria-pressed', 'true') })
    await waitFor(() => {
      const q = backend.metrics.queries.filter((x) => x.metrics.includes('host.load15')).at(-1) // the history chart request
      expect(q).toBeDefined()
      // The incident (1 h long) with 10 minutes of context on both sides.
      expect(q ? q.to - q.from : 0).toBeGreaterThanOrEqual(3600 + 1200 - 60)
      expect(q ? q.to - q.from : 0).toBeLessThanOrEqual(3600 + 1200 + 120)
    })
  })

  it('says there is no incident to jump to when the metrics API names none', async () => {
    mount('/vdcms/a?tab=health', healthyHost())
    const select = await screen.findByRole('combobox', { name: 'Jump to incident' })
    await waitFor(() => { expect(within(select).getByRole('option', { name: 'No incidents in the last 7 days' })).toBeInTheDocument() })
    expect(select).toBeDisabled()
  })

  it('keeps the tiles, with no trend, when the metrics store does not answer', async () => {
    const { backend } = mount('/vdcms/a?tab=health', healthyHost())
    backend.metrics.state.queryStatus = 500
    await screen.findByRole('heading', { name: 'CPU' })
    expect(tile('Memory')).toHaveTextContent('42 %')
    expect(await within(tile('CPU')).findByRole('img', { name: 'CPU busy share, last hour: no data' })).toBeInTheDocument()
  })
})

describe('trends', () => {
  const series = (metric: string, points: [number, number | null][], labels: Record<string, string> = {}): MetricsSeries => ({ metric, unit: '', kind: 'gauge', labels, points })
  it('derives the busy share, memory and disk use from the series', () => {
    const all = [
      series('host.cpu', [[0, 7], [60, 3]], { mode: 'idle' }),
      series('host.cpu', [[0, 1], [60, 1]], { mode: 'iowait' }), // busy, as in Grafana (100 - idle)
      series('host.cpu', [[0, 2], [60, 6]], { mode: 'user' }),
      series('host.mem_total', [[0, 100], [60, 100]]),
      series('host.mem_available', [[0, 75], [60, null]]),
      series('host.fs_size', [[0, 1000]], { mountpoint: '/' }),
      series('host.fs_avail', [[0, 400]], { mountpoint: '/' }),
      series('host.fs_avail', [[0, 1]], { mountpoint: '/boot' }),
      series('host.temperature', [[0, 60], [60, 66]], { sensor: 'a' }),
      series('host.temperature', [[0, 65], [60, 64]], { sensor: 'b' }),
      series('host.chrony_offset', [[0, -0.5], [60, 0.2]]),
    ]
    const axis = timeAxis(all)
    expect(axis).toEqual([0, 60])
    expect(cpuTrend(all, axis)).toEqual([30, 70]) // 100 - idle: the iowait counts as busy, as in Grafana
    expect(memoryTrend(all, axis)).toEqual([25, null]) // a gap stays a gap
    expect(diskTrend(all, axis, '/')).toEqual([60, null])
    expect(maxTrend(all, axis, 'host.temperature')).toEqual([65, 66])
    expect(maxTrend(all, axis, 'host.chrony_offset', true)).toEqual([0.5, 0.2])
    expect(cpuTrend([], axis)).toEqual([])
  })
})

describe('CPU temperature and the load limiter helpers', () => {
  const series = (metric: string, points: [number, number | null][], labels: Record<string, string> = {}): MetricsSeries => ({ metric, unit: '', kind: 'gauge', labels, points })

  it('tells CPU chips from NICs and power supplies', () => {
    expect(isCpuChip('platform_coretemp_0')).toBe(true)
    expect(isCpuChip('pci0000:00_0000:00:18_3', 'k10temp')).toBe(true)
    expect(isCpuChip('thermal_thermal_zone0', 'cpu_thermal')).toBe(true)
    expect(isCpuChip('0000:00:01_0_0000:01:00_0', 'i350bb')).toBe(false)
    expect(isCpuChip('power_supply_p111', 'p111')).toBe(false)
  })

  it('takes the hottest CPU sensor at each time, ignoring a hotter NIC', () => {
    const all = [
      series('host.temperature', [[0, 50], [60, 55]], { chip: 'platform_coretemp_0', sensor: 'temp1' }),
      series('host.temperature', [[0, 58], [60, 52]], { chip: 'platform_coretemp_1', sensor: 'temp1' }),
      series('host.temperature', [[0, 71], [60, 72]], { chip: '0000:00:01_0_0000:01:00_0', sensor: 'temp1' }),
    ]
    const axis = timeAxis(all)
    expect(maxTrend(all, axis, 'host.temperature')).toEqual([71, 72])
    expect(maxTrendWhere(all, axis, 'host.temperature', (l) => isCpuChip(l.chip ?? ''))).toEqual([58, 55])
  })

  it('colours a sensor close to its limit', () => {
    expect(tempState({ chip: 'c', sensor: 's', celsius: 91, critCelsius: 93 })).toBe('WARNING')
    expect(tempState({ chip: 'c', sensor: 's', celsius: 60, critCelsius: 93 })).toBeUndefined()
    expect(tempState({ chip: 'c', sensor: 's', celsius: 60, critAlarm: true })).toBe('WARNING')
    expect(tempState(undefined)).toBeUndefined()
  })

  it('picks the service with the highest current throttle, and ignores a service that stopped reporting', () => {
    const t = (name: string, v: number, end = 3600): MetricsSeries => series('codec.throttle', [[0, v], [end, v]], { usertag: name })
    const n = (name: string, v: number): MetricsSeries => series('codec.normalised_throttle', [[0, v], [3600, v]], { usertag: name })
    const all = [t('A', 10), t('B', 21), t('Gone', 90, 1000), series('app.encoder_usage', [[0, 92], [3600, 92]]), n('A', 5), n('B', 7)]
    const reading = highestLimiter(all)
    expect(reading).toMatchObject({ name: 'B', throttle: 21, normalised: 7, services: 2 })
    expect(reading?.trend).toEqual([21, null, 21]) // on the shared axis [0, 1000, 3600]: a gap stays a gap
    // No vdcm_mfp_throttle series: nothing, whatever the internal usage says.
    expect(highestLimiter([series('app.encoder_usage', [[0, 92], [3600, 92]])])).toBeUndefined()
    expect(highestLimiter([])).toBeUndefined()
  })
})

describe('CPU temperature in the header', () => {
  const chip = () => document.querySelector<HTMLElement>('[data-chip="cpu-temperature"]')

  it('shows "CPU 65 °C" next to the health badge with a single health request shared with the Health tab', async () => {
    const { backend } = mount('/vdcms/a?tab=health', healthyHost())
    await screen.findByRole('heading', { name: 'CPU temperature' })
    await waitFor(() => { expect(chip()).not.toBeNull() })
    expect(chip()).toHaveTextContent('CPU')
    expect(chip()).toHaveTextContent('65 °C')
    expect(chip()?.title).toContain('Package id 0 (coretemp)')
    expect(backend.requests.filter((r) => r.method === 'GET' && r.path === '/vdcms/a/health')).toHaveLength(1)
  })

  it('is on every tab, amber with a word when the sensor is close to its limit', async () => {
    const hot = { chip: 'platform_coretemp_0', chipName: 'coretemp', sensor: 'temp1', label: 'Package id 0', celsius: 92, critCelsius: 93 }
    mount('/vdcms/a', healthyHost({ summary: { host: hostFixture({ temperatures: { sensors: 1, hottest: hot, cpu: hot } }) } }))
    await waitFor(() => { expect(chip()).not.toBeNull() })
    expect(chip()).toHaveTextContent('92 °C')
    expect(chip()).toHaveAttribute('data-state', 'WARNING')
    expect(chip()).toHaveTextContent('(WARNING)')
  })

  it('is hidden when the host reports no CPU sensor', async () => {
    const nic = { chip: '0000:00:01_0_0000:01:00_0', chipName: 'i350bb', sensor: 'temp1', celsius: 55 }
    mount('/vdcms/a', healthyHost({ summary: { host: hostFixture({ temperatures: { sensors: 1, hottest: nic } }) } }))
    await screen.findByRole('heading', { level: 1, name: 'Alpha' })
    await new Promise((r) => setTimeout(r, 50))
    expect(chip()).toBeNull()
  })

  it('is hidden while the vDCM is unreachable, and when the host figures are stale', async () => {
    mount('/vdcms/a', healthyHost(), {}, { reachability: { rest: 'down', serviceMetrics: 'down', hostMetrics: 'down' } })
    await screen.findByRole('heading', { level: 1, name: 'Alpha' })
    await new Promise((r) => setTimeout(r, 50))
    expect(chip()).toBeNull()
  })

  it('is hidden when the host figures are out of date', async () => {
    mount('/vdcms/a', healthyHost({ summary: { hostStale: true } }))
    await screen.findByRole('heading', { level: 1, name: 'Alpha' })
    await new Promise((r) => setTimeout(r, 50))
    expect(chip()).toBeNull()
  })
})

describe('Overview: why the device is not OK', () => {
  it('lists the reachability finding and the open alarm, and opens the alarm', async () => {
    const alarm = alarmFixture({ id: 'x1', origin: 'monitor', name: 'bond_degraded', category: 'redundancy', severity: 'warning', subject: { vdcmId: 'a', vdcmName: 'Alpha', label: 'Alpha' } })
    const { backend } = mount(
      '/vdcms/a',
      {
        summary: {
          health: 'WARNING',
          reasons: [
            { level: 'WARNING', kind: 'reachability', text: 'Service metrics (:9123): not answering.', since: '2026-11-06T05:00:00.000Z' },
            { level: 'WARNING', kind: 'alarm', text: 'bond_degraded: Bond bond0 runs on 1 of 2 members (down: enp10s0)', alarmId: 'x1', severity: 'warning', since: '2026-11-06T05:10:00.000Z' },
          ],
        },
      },
      { alarms: [alarm] },
      { health: 'WARNING' },
    )
    const why = await screen.findByRole('region', { name: 'Why this device is WARNING' })
    const items = await within(why).findAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(items[0]).toHaveTextContent('Service metrics (:9123): not answering.')
    expect(items[1]).toHaveTextContent('Bond bond0 runs on 1 of 2 members (down: enp10s0)')
    expect(items[1]).toHaveAttribute('data-level', 'WARNING')
    expect(within(items[0] as HTMLElement).queryByRole('button', { name: 'Open alarm' })).not.toBeInTheDocument()

    await userEvent.click(within(items[1] as HTMLElement).getByRole('button', { name: 'Open alarm' }))
    await waitFor(() => { expect(backend.requests.some((r) => r.path === '/alarms/x1')).toBe(true) })
    await userEvent.keyboard('{Escape}') // close the drawer; it hides the page behind it

    // The links to the tabs work.
    await userEvent.click(within(why).getByRole('button', { name: 'Health tab' }))
    expect(await screen.findByText('No host metrics yet')).toBeInTheDocument()
  })

  it('shows an ALARM reason with its own word, and says so when nothing explains the state', async () => {
    mount('/vdcms/a', { summary: { health: 'ALARM', reasons: [{ level: 'ALARM', kind: 'reachability', text: 'Neither the REST interface (not answering) nor the service metrics (not answering) answer.' }] } }, {}, { health: 'ALARM' })
    const why = await screen.findByRole('region', { name: 'Why this device is ALARM' })
    expect(await within(why).findByText('ALARM')).toBeInTheDocument()
  })

  it('does not say anything for a device that is OK', async () => {
    mount('/vdcms/a', healthyHost())
    await screen.findByRole('heading', { level: 1, name: 'Alpha' })
    expect(screen.queryByRole('region', { name: /Why this device/ })).not.toBeInTheDocument()
  })

  it('admits it when no finding explains the state', async () => {
    mount('/vdcms/a', { summary: { health: 'WARNING', reasons: [] } }, {}, { health: 'WARNING' })
    expect(await screen.findByText(/No open finding explains this state/)).toBeInTheDocument()
  })
})

describe('Application section', () => {
  it('shows the node, the applications, ports, proxies and the status of processing services', async () => {
    // Proxies and the failing service are SYNTHETIC copies of the shapes of 203.0.113.103 / 128.
    const app = appFixture({
      ports: [
        { interface: 'Data1', number: 0, name: '198.51.100.12', streaming: 'Active', linkLoss: false },
        { interface: 'Data2', number: 2, name: 'Port 3', streaming: 'Active', linkLoss: true },
      ],
      proxies: [
        { kind: 'ECMg', id: 'p1', name: 'Test1', connections: [{ addr: '10.10.10.10:5000', state: 'connectionClosed' }], connected: false },
        { kind: 'EMMg', id: 'p2', name: 'test', state: 'waitingSocketConnection', connected: false },
      ],
      packagers: [{ name: 'AP-Bot', alarmed: true }, { name: 'warden', alarmed: false }],
      processing: [
        processingFixture({ entityId: 'h1', name: 'Healthy ABR' }),
        processingFixture({ entityId: 'p1', name: 'Warden', family: 'linear_transcode', inputPresent: false }),
        processingFixture({ entityId: 'pk', name: 'ru', kind: 'packager', family: 'packager', inputPresent: undefined, processingActive: undefined, serviceLoss: undefined, publish: [{ format: 'DASH_ISO', publish: 'Enabled' }, { format: 'HLS', publish: 'Disabled' }] }),
        processingFixture({ entityId: 'd1', name: 'Decode 1', family: 'decode', inputPresent: undefined, processingActive: undefined, serviceLoss: undefined, error: 'the account may not read this status (403)' }),
      ],
      processingPolledAt: '2026-11-06T06:00:00.000Z',
    })
    mount('/vdcms/a?tab=health', healthyHost({ application: { application: app } }))
    await screen.findByRole('heading', { level: 2, name: 'Application' })
    const section = application()
    await within(section).findByText('Link loss on 1 of 2')
    expect(within(section).getAllByText('Operational')).toHaveLength(2)
    expect(within(section).getByText('Link loss on 1 of 2')).toBeInTheDocument()

    const ports = within(section).getByRole('table', { name: 'Data ports of the device' })
    expect(within(ports).getByText('Link loss')).toBeInTheDocument()
    expect(within(ports).getByText('198.51.100.12')).toBeInTheDocument()

    const proxies = within(section).getByRole('table', { name: 'Conditional access proxies and their connections' })
    expect(within(proxies).getAllByText('Not connected')).toHaveLength(2)
    expect(within(proxies).getByText('connectionClosed')).toBeInTheDocument()
    expect(within(proxies).getByText('waitingSocketConnection')).toBeInTheDocument()

    expect(within(section).getByText('AP-Bot').closest('li')).toHaveTextContent('Alarmed')

    const processing = within(section).getByRole('table', { name: 'Status of the processing services and packagers' })
    const rows = within(processing).getAllByRole('row').slice(1)
    // Problems first: the missing input and the disabled publish, then the healthy one, with the unreadable one counted apart.
    expect(rows.map((r) => within(r).getAllByRole('cell')[0]?.textContent)).toEqual(expect.arrayContaining(['Warden', 'ru', 'Healthy ABR', 'Decode 1']))
    expect(rows[0]).toHaveAttribute('data-problem', 'true')
    expect(rows[1]).toHaveAttribute('data-problem', 'true')
    expect(within(section).getByText('4 read, 2 with a problem, 1 could not be read.')).toBeInTheDocument()
    const decode = rows.find((r) => r.textContent.includes('Decode 1'))
    expect(decode).toHaveTextContent('Not read')
    expect(decode).toHaveTextContent('the account may not read this status (403)')
    expect(decode).not.toHaveAttribute('data-problem')
    expect(rows.find((r) => r.textContent.includes('ru'))).toHaveTextContent('Disabled')
  })

  it('says it when nothing has been read, and lists only the first services of a long list', async () => {
    mount('/vdcms/a?tab=health', healthyHost({ application: { observedAt: null, application: null } }))
    expect(await screen.findByText('No application status yet')).toBeInTheDocument()
  })

  it('pages a long list of processing services', async () => {
    const many = Array.from({ length: 40 }, (_, i) => processingFixture({ entityId: `s${String(i)}`, name: `Svc ${String(i).padStart(2, '0')}` }))
    mount('/vdcms/a?tab=health', healthyHost({ application: { application: appFixture({ processing: many, processingPolledAt: '2026-11-06T06:00:00.000Z' }) } }))
    const table = await screen.findByRole('table', { name: 'Status of the processing services and packagers' })
    expect(within(table).getAllByRole('row')).toHaveLength(26)
    await userEvent.click(screen.getByRole('button', { name: 'Show all 40' }))
    expect(within(table).getAllByRole('row')).toHaveLength(41)
  })
})

describe('Interfaces tab', () => {
  it('lists the interfaces of the reference host with bond membership and a down port', async () => {
    mount('/vdcms/a?tab=interfaces', healthyHost())
    const table = await screen.findByRole('table', { name: 'Network interfaces of the device host' })
    const row = (name: string) => within(table).getByRole('row', { name: new RegExp(`^${name}\\b`) })
    expect(within(table).getAllByRole('row')).toHaveLength(6)
    expect(row('bond0')).toHaveTextContent('2 of 2 active: enp10s0 + enp9s0')
    expect(row('bond0')).toHaveTextContent('10 G')
    expect(row('bond0')).toHaveTextContent('64.1 Mb/s')
    expect(row('bond0')).toHaveTextContent('31.9 Mb/s')
    expect(row('enp9s0')).toHaveTextContent('member of bond0')
    expect(row('enp1s0f0')).toHaveTextContent('1 G')
    expect(row('enp1s0f0')).toHaveTextContent('200 kb/s')
    // A down interface shows state and carrier changes only.
    const down = row('enp1s0f1')
    expect(down).toHaveAttribute('data-state', 'down')
    expect(down).toHaveTextContent('down')
    expect(within(down).getAllByText('–').length).toBeGreaterThanOrEqual(5)
    expect(screen.queryByText(/runs on .* members/)).not.toBeInTheDocument()
  })

  it('warns when a bond runs on fewer members than configured', async () => {
    // SYNTHETIC: bond0 lost enp10s0.
    const fx = healthyHost()
    fx.interfaces = {
      ...fx.interfaces,
      bonds: [{ name: 'bond0', activeMembers: 1, configuredMembers: 2, degraded: true, members: ['enp10s0', 'enp9s0'], membersDown: ['enp10s0'] }],
      interfaces: (fx.interfaces?.interfaces ?? []).map((i) => (i.name === 'enp10s0' ? { ...i, state: 'down', rxBps: undefined, txBps: undefined } : i)),
    }
    mount('/vdcms/a?tab=interfaces', fx)
    const banner = await screen.findByText(/Bond bond0 runs on 1 of 2 members/)
    expect(banner).toHaveTextContent('down: enp10s0')
  })

  it('says so when the host has not been scraped', async () => {
    mount('/vdcms/a?tab=interfaces')
    expect(await screen.findByText('No interface data yet')).toBeInTheDocument()
  })

  it('shows an error with a retry', async () => {
    const { backend } = mount('/vdcms/a?tab=interfaces', healthyHost())
    backend.health.state.status = 500
    expect(await screen.findByText('Could not load the interfaces')).toBeInTheDocument()
    backend.health.state.status = 200
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: 'Network interfaces of the device host' })).toBeInTheDocument()
  })
})

describe('Processes tab', () => {
  it('lists the process groups with restarts, uptime and the host events', async () => {
    mount(
      '/vdcms/a?tab=processes',
      healthyHost({
        processes: {
          events: [{ id: 5, at: '2026-11-06T05:02:00.000Z', kind: 'process_restart', subject: 'proc_DCM_PACKAGER', detail: { reason: 'cpu_time_reset' } }],
          lastReboot: { at: '2026-10-26T04:39:48.000Z', kind: 'reboot' },
        },
      }),
    )
    const table = await screen.findByRole('table', { name: 'Process groups of the device host' })
    const row = (name: string) => within(table).getByRole('row', { name: new RegExp(`^${name}`) })
    expect(within(table).getAllByRole('row')).toHaveLength(5)
    expect(row('DCM_IO xgress')).toHaveTextContent('375')
    expect(row('DCM_IO xgress')).toHaveTextContent('6.17 GB')
    expect(row('DCM_IO xgress')).toHaveTextContent('core')
    expect(row('DCM_Nginx')).toHaveTextContent('91')
    expect(row('proc_DCM_PACKAGER')).not.toHaveTextContent('core')
    // One restart in 24 h is flagged; the others have none.
    const restarted = row('proc_DCM_PACKAGER').querySelector('[data-restarted]')
    expect(restarted).toHaveTextContent('1')
    expect(row('DCM_MFP').querySelector('[data-restarted]')).toBeNull()
    // The monitor did not see DCM_MFP start, so its uptime is a lower bound.
    expect(row('DCM_MFP')).toHaveTextContent('≥')
    expect(row('proc_DCM_PACKAGER')).not.toHaveTextContent('≥')
    const events = screen.getByRole('heading', { name: 'Restarts, stops and reboots' }).parentElement as HTMLElement
    expect(events).toHaveTextContent('proc_DCM_PACKAGER restarted (its CPU time started over)')
    expect(screen.queryByText(/not running/)).not.toBeInTheDocument()
  })

  it('flags a process group that is not running', async () => {
    // SYNTHETIC: DCM_MFP is gone.
    const rows = processesFixture().map((p) => (p.name === 'DCM_MFP' ? { ...p, running: false, count: 0, threads: 0, rssBytes: 0, stoppedAt: '2026-11-06T05:50:00.000Z', upSince: undefined } : p))
    mount('/vdcms/a?tab=processes', healthyHost({ processes: { processes: rows } }))
    const banner = await screen.findByText(/DCM_MFP\./)
    expect(banner).toHaveTextContent('A process group is not running: DCM_MFP.')
    const table = screen.getByRole('table', { name: 'Process groups of the device host' })
    const stopped = within(table).getByRole('row', { name: /^DCM_MFP/ })
    expect(stopped).toHaveAttribute('data-running', 'false')
    expect(stopped).toHaveTextContent('stopped')
  })

  it('says so when nothing has been scraped', async () => {
    mount('/vdcms/a?tab=processes')
    expect(await screen.findByText('No process data yet')).toBeInTheDocument()
  })
})

describe('Licences tab', () => {
  it('shows the licence of the reference host and its functions', async () => {
    mount('/vdcms/a?tab=licences', healthyHost())
    const state = await screen.findByText('authorized')
    expect(state).toBeInTheDocument()
    expect(screen.getByText('timeLimited')).toBeInTheDocument()
    expect(screen.getByText('0000FCH2216V1QL')).toBeInTheDocument()
    expect(screen.getByText(/v18\.01\.00/)).toBeInTheDocument()
    const table = screen.getByRole('table', { name: 'Licensed functions' })
    const srt = within(table).getByRole('row', { name: /SRT Receiver/ })
    expect(srt).toHaveTextContent('VDCM_XGRESS_P1')
    expect(srt).toHaveTextContent('22')
    expect(srt).toHaveTextContent('550')
    expect(document.querySelector('[data-expiring-soon]')).toBeNull()
    expect(screen.queryByText('Expiring soon')).not.toBeInTheDocument()
    expect(screen.getByText(/in \d[\d ]* d/)).toBeInTheDocument()
  })

  it('marks a licence that ends soon', async () => {
    // SYNTHETIC: the lab has no licence that ends within a year.
    const soon = new Date(Date.now() + 5 * 86400_000).toISOString()
    mount('/vdcms/a?tab=licences', healthyHost({ licences: { licence: licenceFixture({ expiresAt: soon, expiringSoon: true, expiresInSeconds: 5 * 86400 }) } }))
    expect(await screen.findByText('Expiring soon')).toBeInTheDocument()
    expect(document.querySelector('[data-expiring-soon="true"]')).toHaveTextContent('in 5 d')
  })

  it('says so when the licence status has not been read', async () => {
    mount('/vdcms/a?tab=licences')
    expect(await screen.findByText('No licence data yet')).toBeInTheDocument()
  })

  it('shows a perpetual licence without an expiry', async () => {
    mount('/vdcms/a?tab=licences', healthyHost({ licences: { licence: licenceFixture({ type: 'perpetual', expiresAt: undefined, expiresInSeconds: undefined }) } }))
    expect(await screen.findByText(/does not apply \(perpetual\)/)).toBeInTheDocument()
  })
})

describe('Health tab: the focus view of the history charts', () => {
  const TAB = '/devices/a?tab=health'
  const memory = async () => await screen.findByRole('region', { name: 'Memory available' })

  it('has an Expand button on every history chart; the focus view is the same chart, from the data already loaded', async () => {
    const { backend } = mount(TAB, healthyHost())
    const chart = await memory()
    await waitFor(() => { expect(within(chart).getByRole('list', { name: 'Memory available series' })).toBeInTheDocument() })
    const requests = backend.metrics.queries.length
    await userEvent.click(within(chart).getByRole('button', { name: 'Expand Memory available' }))
    const dialog = await screen.findByRole('dialog', { name: 'Memory available' })
    expect(within(dialog).getByRole('region', { name: 'Memory available' })).toBeInTheDocument()
    expect(within(within(dialog).getByRole('list', { name: 'Memory available series' })).getAllByRole('button')).toHaveLength(1)
    expect(backend.metrics.queries).toHaveLength(requests)
    // The CPU charts of the history have it too.
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(within(screen.getByRole('region', { name: 'CPU Load' })).getByRole('button', { name: 'Expand CPU Load' })).toBeInTheDocument()
  })

  it('links to the page of the chart with the range of the history (its own, not the address) and the tab', async () => {
    mount(TAB, healthyHost())
    const chart = await memory()
    await userEvent.click(within(chart).getByRole('button', { name: 'Expand Memory available' }))
    const link = within(await screen.findByRole('dialog')).getByRole('link', { name: 'Open in new tab' })
    const href = new URL(link.getAttribute('href') ?? '', 'http://x')
    expect(href.pathname).toBe('/chart/device/a/metric%3Ahost.mem_available')
    expect(Object.fromEntries(href.searchParams)).toEqual({ from: 'now-1h', tab: 'health' })
  })

  it('opens for an address that carries the chart, on the Health and Overview tabs', async () => {
    mount(`${TAB}&focus=metric%3Ahost.mem_available`, healthyHost())
    expect(await screen.findByRole('dialog', { name: 'Memory available' })).toBeInTheDocument()
    cleanup()
    mount('/devices/a?focus=panel%3Ahost-cpu-load', healthyHost())
    expect(await screen.findByRole('dialog', { name: 'CPU Load' })).toBeInTheDocument()
  })

  it('has the button on the compact CPU charts of the Overview tab too', async () => {
    mount('/devices/a', healthyHost())
    const load = await screen.findByRole('region', { name: 'CPU Load' })
    await userEvent.click(within(load).getByRole('button', { name: 'Expand CPU Load' }))
    expect(await screen.findByRole('dialog', { name: 'CPU Load' })).toBeInTheDocument()
  })

  it('has a page of its own for a chart of the History, with Back to the Health tab', async () => {
    mount('/chart/device/a/metric%3Ahost.mem_available?tab=health', healthyHost())
    expect(await screen.findByRole('heading', { level: 1, name: 'Memory available' })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: 'Memory available' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to Health' }).getAttribute('href')).toMatch(/^\/devices\/a\?tab=health/)
  })

  it('says "Chart not found" for a metric the device does not have', async () => {
    mount('/chart/device/a/metric%3Ahost.nothing?tab=health', healthyHost())
    expect(await screen.findByRole('heading', { level: 2, name: 'Chart not found' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to Health' })).toBeInTheDocument()
  })
})
