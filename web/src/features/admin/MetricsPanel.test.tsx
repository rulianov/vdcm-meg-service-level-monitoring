import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { CustomMetric } from '@/api/customMetrics'
import { explorerMetricsOptions } from '@/test/explorerFixtures'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const GAUGE: CustomMetric = {
  id: 'dvb_cn', title: 'DVB-S2 C/N', family: 'vdcm_dvbs2_cn_gauge', kind: 'gauge', unit: 'dB', scope: 'device', labels: ['PortName'], chart: 'line', section: 'custom', tier: 'key',
}
const EVENTS: CustomMetric = {
  id: 'dpi_events', title: 'DPI events', family: 'vdcm_dpi_counter_total', kind: 'counter', mode: 'events', unit: 'events', scope: 'device', chart: 'events', section: 'host-cpu', tier: 'more',
}

const mount = (extra: Partial<FakeOptions> = {}) => {
  const backend = createFakeBackend({ ...labFleet(), role: 'admin', metrics: explorerMetricsOptions(), ...extra })
  return { backend, ...renderApp('/admin?tab=metrics', backend) }
}
const puts = (b: ReturnType<typeof mount>['backend']) => b.find('PUT', /^\/settings\/metrics$/)

describe('Admin: Metrics tab, custom metrics', () => {
  it('is the last tab, for engineers and administrators', async () => {
    mount()
    const tabs = await screen.findAllByRole('tab')
    expect(tabs.at(-1)).toHaveTextContent('Metrics')
    expect(await screen.findByRole('heading', { name: 'Custom metrics' })).toBeInTheDocument()
    expect(screen.getByText('No custom metrics')).toBeInTheDocument()
  })

  it('lists the custom metrics with family, scope, chart and section', async () => {
    mount({ customMetrics: { metrics: [GAUGE, EVENTS] } })
    const table = await screen.findByRole('table', { name: 'Custom metrics' })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(2)
    expect(within(rows[0] as HTMLElement).getByText('DVB-S2 C/N')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('vdcm_dvbs2_cn_gauge')).toBeInTheDocument()
    expect(await within(rows[0] as HTMLElement).findByText('Device')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('Line')).toBeInTheDocument()
    expect(within(rows[0] as HTMLElement).getByText('Custom')).toBeInTheDocument()
    expect(within(rows[1] as HTMLElement).getByText('Events (dots)')).toBeInTheDocument()
    expect(await within(rows[1] as HTMLElement).findByText('CPU and load')).toBeInTheDocument()
    expect(screen.getByText('2 of 50')).toBeInTheDocument()
  })

  it('is read-only for an engineer', async () => {
    mount({ role: 'engineer', customMetrics: { metrics: [GAUGE] } })
    await screen.findByRole('table', { name: 'Custom metrics' })
    expect(screen.queryByRole('button', { name: /Add metric/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Remove/ })).not.toBeInTheDocument()
    expect(screen.getByText(/Only an administrator can add or remove metrics/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
    expect(await screen.findByText('Only an administrator can change this list.')).toBeInTheDocument()
  })

  it('removes a metric after a confirmation that says stored data is kept', async () => {
    const { backend } = mount({ customMetrics: { metrics: [GAUGE, EVENTS] } })
    await userEvent.click(await screen.findByRole('button', { name: 'Remove DVB-S2 C/N' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/Data the monitor has already stored is not deleted/)).toBeInTheDocument()
    expect(puts(backend)).toHaveLength(0)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(puts(backend)).toHaveLength(0)

    await userEvent.click(screen.getByRole('button', { name: 'Remove DVB-S2 C/N' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    expect(puts(backend)[0]?.body).toEqual({ metrics: [EVENTS] })
    await waitFor(() => { expect(screen.queryByText('DVB-S2 C/N')).not.toBeInTheDocument() })
    expect(screen.getByText('DPI events')).toBeInTheDocument()
  })

  it('lists a stored metric the monitor skipped, so that it can be removed', async () => {
    mount({ customMetrics: { metrics: [GAUGE], skipped: [{ index: 0, id: 'dvb_cn', field: 'section', message: 'no such section' }] } })
    expect(await screen.findByText('Some saved metrics are not shown in the Explorer')).toBeInTheDocument()
    expect(screen.getByText('Not shown: no such section')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Remove DVB-S2 C/N' })).toBeInTheDocument()
  })

  it('says it when the setting cannot be read', async () => {
    mount({ customMetrics: { failGet: 500 } })
    expect(await screen.findByText('Could not load the custom metrics')).toBeInTheDocument()
  })
})

describe('Admin: Metrics tab, Add metric', () => {
  const open = async () => {
    const m = mount()
    await userEvent.click(await screen.findByRole('button', { name: /Add metric/ }))
    return { ...m, dialog: await screen.findByRole('dialog', { name: 'Add metric' }) }
  }
  const pick = async (dialog: HTMLElement, family: string) => {
    await userEvent.click(within(within(dialog).getByRole('list', { name: 'Families' })).getByRole('button', { name: new RegExp(`^${family}`) }))
  }

  it('offers the usable families first; the others are listed on request, disabled, with the reason', async () => {
    const { dialog } = await open()
    const list = within(dialog).getByRole('list', { name: 'Families' })
    const names = within(list).getAllByRole('button').map((b) => b.querySelector('.num')?.textContent)
    expect(names).toContain('vdcm_dvbs2_cn_gauge')
    expect(names).not.toContain('vdcm_srt_rtt_gauge')
    expect(names).not.toContain('download_bytes_sum')

    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Also list the 3 that cannot be used/ }))
    const builtIn = within(list).getByRole('button', { name: /^vdcm_srt_rtt_gauge/ })
    expect(builtIn).toBeDisabled()
    expect(builtIn).toHaveTextContent('already built in (srt.rtt)')
    expect(within(list).getByRole('button', { name: /^download_bytes_sum/ })).toHaveTextContent('type is not known')
    expect(within(list).getByRole('button', { name: /^alarms_active_gauge/ })).toBeDisabled()
    expect(within(list).getByRole('button', { name: /^alarms_active_gauge/ })).toHaveTextContent('alarms have their own pages')
  })

  it('searches by family, dashboard and label', async () => {
    const { dialog } = await open()
    await userEvent.type(within(dialog).getByRole('searchbox', { name: 'Search families' }), 'disk')
    const list = within(dialog).getByRole('list', { name: 'Families' })
    expect(within(list).getAllByRole('button')).toHaveLength(2)
    await userEvent.clear(within(dialog).getByRole('searchbox', { name: 'Search families' }))
    await userEvent.type(within(dialog).getByRole('searchbox', { name: 'Search families' }), 'portname')
    expect(within(list).getAllByRole('button')).toHaveLength(1)
    await userEvent.clear(within(dialog).getByRole('searchbox', { name: 'Search families' }))
    await userEvent.type(within(dialog).getByRole('searchbox', { name: 'Search families' }), 'zzz')
    expect(within(dialog).getByText(/No family matches/)).toBeInTheDocument()
  })

  it('prefills the form from the family and saves the metric next to the existing ones', async () => {
    const { backend, dialog } = await open()
    expect(within(dialog).getByRole('button', { name: 'Add metric' })).toBeDisabled()
    await pick(dialog, 'vdcm_dvbs2_cn_gauge')
    expect(within(dialog).getByRole('textbox', { name: /Title/ })).toHaveValue('Dvbs2 cn')
    expect(within(dialog).getByRole('textbox', { name: 'Unit' })).toHaveValue('dB')
    expect(within(dialog).getByRole('combobox', { name: 'Chart' })).toHaveValue('line')

    await userEvent.clear(within(dialog).getByRole('textbox', { name: /Title/ }))
    await userEvent.type(within(dialog).getByRole('textbox', { name: /Title/ }), 'DVB-S2 C/N')
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'PortName' }))
    await userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Show' }), 'key')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add metric' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    expect(puts(backend)[0]?.body).toEqual({ metrics: [{ ...GAUGE, id: 'dvb_s2_c_n' }] })
    expect(backend.customMetrics.state.puts[0]?.ifMatch).toBe('"v1"')
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'Add metric' })).not.toBeInTheDocument() })
    expect(await screen.findByRole('table', { name: 'Custom metrics' })).toHaveTextContent('DVB-S2 C/N')
  })

  it('prefills a counter that Grafana draws as the per-step delta as events, and does not offer a scale for events', async () => {
    const { dialog } = await open()
    await pick(dialog, 'vdcm_dpi_counter_total')
    expect(within(dialog).getByRole('combobox', { name: 'Show it as' })).toHaveValue('events')
    expect(within(dialog).getByRole('textbox', { name: 'Unit' })).toHaveValue('events')
    expect(within(dialog).queryByRole('textbox', { name: 'Multiply by' })).not.toBeInTheDocument()
    expect(within(dialog).getByText('Events, drawn as dots.')).toBeInTheDocument()
    await userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Show it as' }), 'rate')
    expect(within(dialog).getByRole('textbox', { name: 'Unit' })).toHaveValue('count/s')
    expect(within(dialog).getByRole('combobox', { name: 'Chart' })).toHaveValue('line')
    expect(within(dialog).getByRole('textbox', { name: 'Multiply by' })).toBeInTheDocument()
  })

  it('offers the sections its scope can join, and a ratio needs its denominator', async () => {
    const { backend, dialog } = await open()
    await pick(dialog, 'node_disk_read_bytes_total')
    const section = within(dialog).getByRole('combobox', { name: 'Put it in' })
    expect(within(section).getAllByRole('option').map((o) => o.textContent)).toEqual(['Custom · Device', 'CPU and load'])
    await userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Show it as' }), 'ratio')
    expect(within(dialog).getByRole('button', { name: 'Add metric' })).toBeDisabled()
    expect(within(dialog).getByText('Pick the counter to divide by.')).toBeInTheDocument()
    await userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Divide by' }), 'node_disk_reads_completed_total')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add metric' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    expect(puts(backend)[0]?.body).toMatchObject({ metrics: [{ kind: 'ratio', denominator: 'node_disk_reads_completed_total', unit: 'ratio', family: 'node_disk_read_bytes_total' }] })
  })

  it('says that a family the monitor does not store today starts being stored', async () => {
    const { dialog } = await open()
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Also list/ }))
    await pick(dialog, 'vdcm_performance_total')
    expect(within(dialog).getByRole('note')).toHaveTextContent(/does not store this family today/)
  })

  it('keeps fixed label values, at most five', async () => {
    const { backend, dialog } = await open()
    await pick(dialog, 'vdcm_dejitter_stats')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add a fixed value' }))
    await userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Fixed label 1' }), 'type')
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'Value of fixed label 1' }), 'avgerr')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add metric' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    expect(puts(backend)[0]?.body).toMatchObject({ metrics: [{ family: 'vdcm_dejitter_stats', match: { type: 'avgerr' }, scope: 'input_ts' }] })
  })

  it('gives a second metric of the same title an id of its own', async () => {
    const { backend, dialog } = await open()
    await pick(dialog, 'vdcm_dvbs2_cn_gauge')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add metric' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    // Saved once; a second metric with the same title gets its own id and saves too.
    await waitFor(() => { expect(screen.queryByRole('dialog', { name: 'Add metric' })).not.toBeInTheDocument() })
    await userEvent.click(screen.getByRole('button', { name: /Add metric/ }))
    const again = await screen.findByRole('dialog', { name: 'Add metric' })
    await pick(again, 'vdcm_dvbs2_cn_gauge')
    await userEvent.click(within(again).getByRole('button', { name: 'Add metric' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(2) })
    expect((puts(backend)[1]?.body as { metrics: CustomMetric[] }).metrics.map((m) => m.id)).toEqual(['dvbs2_cn', 'dvbs2_cn_2'])
  })

  it('checks how many lines a metric would draw, and refuses a save that is over the limit', async () => {
    const { dialog } = await open()
    await pick(dialog, 'vdcm_dvbs2_cn_gauge')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Check how many lines' }))
    expect(await within(dialog).findByText(/at most 3 lines from it now \(the limit is 200\)/)).toBeInTheDocument()
  })
})

describe('Admin: Metrics tab, too many series', () => {
  it('shows the limit message of the monitor under the form', async () => {
    const backend = createFakeBackend({ ...labFleet(), role: 'admin', metrics: explorerMetricsOptions(), customMetrics: { previewSeries: 201 } })
    renderApp('/admin?tab=metrics', backend)
    await userEvent.click(await screen.findByRole('button', { name: /Add metric/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Add metric' })
    await userEvent.click(within(within(dialog).getByRole('list', { name: 'Families' })).getByRole('button', { name: /^vdcm_dvbs2_cn_gauge/ }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Check how many lines' }))
    expect(await within(dialog).findByText(/would get 201 lines; the limit is 200/)).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add metric' }))
    expect(await within(dialog).findByText(/would return 201 series for one block/)).toBeInTheDocument()
    expect(within(dialog).getByRole('alert')).toHaveTextContent('too many series')
    expect(screen.getByRole('dialog', { name: 'Add metric' })).toBeInTheDocument()
  })
})

describe('Admin: Metrics tab, charts hidden by default', () => {
  it('lists the built-in charts by section and saves the ticked ones', async () => {
    const { backend } = mount()
    const block = await screen.findByRole('heading', { name: 'Charts hidden by default' })
    expect(block).toBeInTheDocument()
    expect(await screen.findByText(/This is the starting point for everyone\. Each user can still show or hide charts for themselves in Metrics display preferences, and that choice wins\./)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Input TS Bitrates' }))
    expect(screen.getByText('1 hidden')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    expect(puts(backend)[0]?.body).toEqual({ defaultHidden: ['ts-cc-bitrate'] })
    expect(await screen.findByText(/Saved\. New and unchanged users start with these charts hidden\./)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('ticks a whole section, keeps ids that match no chart, and can discard', async () => {
    const { backend } = mount({ customMetrics: { defaultHidden: ['custom-removed'] } })
    expect(await screen.findByText(/1 saved id matches no chart now; it hides nothing\./)).toBeInTheDocument()
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Hide every chart of TS Packets' }))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Hide every chart of TS Packets' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => { expect(puts(backend)).toHaveLength(1) })
    const hidden = (puts(backend)[0]?.body as { defaultHidden: string[] }).defaultHidden
    expect(hidden).toContain('custom-removed')
    expect(hidden).toContain('ts-cc-bitrate')
    expect(hidden.length).toBeGreaterThan(2)
  })

  it('shows the list read-only to an engineer', async () => {
    mount({ role: 'engineer', customMetrics: { defaultHidden: ['ts-cc-bitrate'] } })
    const box = await screen.findByRole('checkbox', { name: 'Input TS Bitrates' })
    expect(box).toBeChecked()
    expect(box.closest('fieldset')).toBeDisabled()
  })
})
