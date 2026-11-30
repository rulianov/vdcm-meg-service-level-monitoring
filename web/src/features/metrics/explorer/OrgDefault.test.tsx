import '@/test/xyflow'
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { resetMockPlots } from '@/test/mockUplot'
import { OVERVIEW_SERVICE, overviewMetricsOptions, overviewPath } from '@/test/overviewFixtures'
import { labFleet } from '@/test/readFixtures'
import { relevanceMetricsOptions } from '@/test/relevanceFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetMockPlots()
})
vi.setConfig({ testTimeout: 20_000 })

/*
 * The organisation default for hidden charts (Admin > Metrics): where a reader made no choice the default applies, his own
 * choice wins, "Reset to defaults" goes back to the default, and with no default nothing changes.
 */

const TAB = '/services/s1?tab=metrics'
const mount = (defaultHidden: string[] | undefined, path = TAB, extra: Partial<FakeOptions> = {}) => {
  const backend = createFakeBackend({
    ...labFleet(),
    metrics: relevanceMetricsOptions('srt'),
    ...(defaultHidden && { customMetrics: { defaultHidden } }),
    ...extra,
  })
  return { backend, ...renderApp(path, backend) }
}
type Backend = ReturnType<typeof mount>['backend']

const sectionOf = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-section="${id}"]`)
  if (!el) throw new Error(`no section ${id}`)
  return el
}
const asks = (b: Backend, prefix: string) => b.metrics.queries.some((q) => q.metrics.some((k) => k.startsWith(prefix)))
const hiddenButton = (n: number) => screen.getByRole('button', { name: `Hidden (${String(n)}), show the list` })
const PREFS = 'vdcm.metrics.prefs.v1.'
const storedPrefs = () => {
  const key = Object.keys(localStorage).find((k) => k.startsWith(PREFS))
  return key ? (JSON.parse(localStorage.getItem(key) ?? '{}') as unknown) : undefined
}
const packets = () => within(sectionOf('srt-in')).queryByRole('region', { name: 'Packets Received / s' })
const openPrefs = async () => {
  await userEvent.click(await screen.findByRole('button', { name: 'Display preferences' }))
  const dialog = await screen.findByRole('dialog', { name: 'Metrics display preferences' })
  const group = await waitFor(() => {
    const el = dialog.querySelector<HTMLElement>('[data-prefs-group="srt-in"]')
    if (!el) throw new Error('no srt-in group')
    return el
  })
  return { dialog, group }
}

describe('metrics display: the organisation default', () => {
  it('hides the chart for a reader who never touched his preferences, without fetching it, and lists it as hidden', async () => {
    const { backend } = mount(['srt-in-packets'])
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })
    expect(packets()).toBeNull()
    expect(hiddenButton(2)).toBeInTheDocument() // the section that does not fit an SRT input, and the chart
    expect(asks(backend, 'srt.packets')).toBe(false)
    expect(storedPrefs()).toBeUndefined()
  })

  it('changes nothing with no default', async () => {
    const { backend } = mount(undefined)
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Packets Received / s' })).toBeInTheDocument()
    expect(asks(backend, 'srt.packets')).toBe(true)
    expect(hiddenButton(1)).toBeInTheDocument() // only the section that does not fit
  })

  it('shows the default in the display preferences, and the reader\'s own choice wins over it, on the next visit too', async () => {
    mount(['srt-in-packets'])
    const { dialog, group } = await openPrefs()
    expect(within(dialog).getByText(/Your administrator starts everyone with some charts hidden/)).toBeInTheDocument()
    const box = within(group).getByRole('checkbox', { name: 'Packets Received / s' })
    expect(box).not.toBeChecked()
    expect(within(dialog).getByRole('status')).toHaveTextContent('1 chart is switched off for you.')
    await userEvent.click(box)
    expect(box).toBeChecked()
    // Only the difference from the default is kept.
    expect(storedPrefs()).toEqual({ disabled: [], enabled: ['srt-in-packets'] })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Packets Received / s' })).toBeInTheDocument()

    cleanup()
    resetMockPlots()
    const { backend } = mount(['srt-in-packets'])
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Packets Received / s' })).toBeInTheDocument()
    expect(asks(backend, 'srt.packets')).toBe(true)
  })

  it('keeps what the reader switched off himself, on top of the default', async () => {
    mount(['srt-in-packets'])
    const { dialog, group } = await openPrefs()
    await userEvent.click(within(group).getByRole('checkbox', { name: 'Roundtrip Time' }))
    expect(storedPrefs()).toEqual({ disabled: ['srt-in-rtt'] })
    expect(within(dialog).getByRole('status')).toHaveTextContent('2 charts are switched off for you.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument() })
    expect(packets()).toBeNull()
  })

  it('goes back to the default on "Reset to defaults", not to every chart shown', async () => {
    mount(['srt-in-packets'])
    const { dialog, group } = await openPrefs()
    const reset = within(dialog).getByRole('button', { name: 'Reset to defaults' })
    expect(reset).toBeDisabled() // already at the default
    await userEvent.click(within(group).getByRole('checkbox', { name: 'Packets Received / s' }))
    await userEvent.click(within(group).getByRole('checkbox', { name: 'Roundtrip Time' }))
    expect(within(dialog).getByRole('status')).toHaveTextContent('1 chart is switched off for you.')
    expect(reset).toBeEnabled()
    await userEvent.click(reset)
    expect(storedPrefs()).toEqual({ disabled: [] })
    expect(within(group).getByRole('checkbox', { name: 'Packets Received / s' })).not.toBeChecked()
    expect(within(group).getByRole('checkbox', { name: 'Roundtrip Time' })).toBeChecked()
    expect(within(dialog).getByRole('status')).toHaveTextContent('1 chart is switched off for you.')
    expect(reset).toBeDisabled()
  })

  it('lets a reader unhide the chart on one service whatever the default says', async () => {
    mount(['srt-in-packets'])
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await userEvent.click(await screen.findByRole('button', { name: 'Hidden (2), show the list' }))
    await userEvent.click(await screen.findByRole('button', { name: /^Unhide chart Packets Received \/ s/ }))
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Packets Received / s' })).toBeInTheDocument()
  })

  it('hides an overview chart named as overview:<family>', async () => {
    const backend = createFakeBackend({
      ...labFleet(),
      path: { paths: { [OVERVIEW_SERVICE]: overviewPath() } },
      metrics: overviewMetricsOptions(),
      customMetrics: { defaultHidden: ['overview:ts-bitrate'] },
    })
    renderApp(`/services/${OVERVIEW_SERVICE}?tab=metrics`, backend)
    const overview = await screen.findByRole('region', { name: 'Service overview' })
    await waitFor(() => { expect(within(overview).getAllByRole('region').length).toBeGreaterThan(0) })
    expect(within(overview).queryByRole('region', { name: 'TS bitrate, in and out' })).not.toBeInTheDocument()
  })
})

describe('metrics display: stale ids and links to a removed custom chart', () => {
  it('ignores an unknown id in the default, in the reader\'s choices and in the hidden list', async () => {
    localStorage.setItem(`${PREFS}alice`, JSON.stringify({ disabled: ['custom-gone'], enabled: ['custom-gone-too'] }))
    mount(['custom-gone-as-well', 'srt-in-packets'])
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })
    expect(packets()).toBeNull()
    expect(hiddenButton(2)).toBeInTheDocument() // the unfit section and the real chart; the stale ids add nothing
  })

  it('ignores ?sec=, ?m= and ?focus= that name a custom chart which is gone', async () => {
    mount(undefined, `${TAB}&sec=custom-input-ts&m=custom-gone&focus=panel%3Acustom-gone`)
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.queryByText(/something went wrong/i)).not.toBeInTheDocument()
  })
})
