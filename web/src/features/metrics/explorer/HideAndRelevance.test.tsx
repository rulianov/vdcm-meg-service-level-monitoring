import '@/test/xyflow'
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { resetMockPlots } from '@/test/mockUplot'
import { labFleet } from '@/test/readFixtures'
import { relevanceMetricsOptions, type Origin } from '@/test/relevanceFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetMockPlots()
})
vi.setConfig({ testTimeout: 20_000 })

const TAB = '/services/s1?tab=metrics'
const mount = (origin: Origin, path = TAB) => {
  const backend = createFakeBackend({ ...labFleet(), metrics: relevanceMetricsOptions(origin) })
  return { backend, ...renderApp(path, backend) }
}
type Backend = ReturnType<typeof mount>['backend']

const sectionIds = () => Array.from(document.querySelectorAll('section[data-section]')).map((el) => el.getAttribute('data-section'))
const sectionOf = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-section="${id}"]`)
  if (!el) throw new Error(`no section ${id}`)
  return el
}
const asks = (b: Backend, prefix: string) => b.metrics.queries.some((q) => q.metrics.some((k) => k.startsWith(prefix)))
const hiddenButton = (n: number) => screen.getByRole('button', { name: `Hidden (${String(n)}), show the list` })
const storedKeys = (prefix: string) => Object.keys(localStorage).filter((k) => k.startsWith(prefix))
const VIS = 'vdcm.metricsVisibility.v1.'
const PREFS = 'vdcm.metrics.prefs.v1.'

describe('metrics relevance: an ABR2TS input (the service starts on ABR2TS)', () => {
  it('lists the ABR2TS sections first, opens the first, and leaves the RTP/FEC section out', async () => {
    const { backend } = mount('abr')
    await screen.findByRole('button', { name: 'ABR2TS input errors', expanded: true })
    expect(sectionIds()).toEqual(['abr2ts-input', 'abr2ts-metrics', 'ts-cc', 'dejitter', 'ts-out'])
    expect(screen.queryByRole('button', { name: 'FEC' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'ABR2TS Metrics', expanded: false })).toBeInTheDocument()
    expect(within(sectionOf('abr2ts-input')).getAllByRole('button').length).toBeGreaterThan(0)
    await waitFor(() => { expect(asks(backend, 'abr2ts.')).toBe(true) })
    // Not shown, so not asked for: nothing of the RTP/FEC family, in a section or in the overview.
    expect(asks(backend, 'fec.')).toBe(false)
  })

  it('has the ABR2TS metrics in the Summary, and no "Packets missing before and after FEC"', async () => {
    mount('abr')
    expect(await screen.findByRole('region', { name: 'ABR2TS download errors' })).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Packets missing before and after FEC' })).not.toBeInTheDocument()
  })

  it('keeps the section reachable: a "Hidden / not relevant" row in the outline, "Hidden (1)" and "Show all sections" in the toolbar', async () => {
    const { backend } = mount('abr')
    await screen.findByRole('button', { name: 'ABR2TS input errors', expanded: true })
    const outline = within(screen.getByTestId('outline-rail'))
    expect(outline.getByRole('treeitem', { name: /Hidden \/ not relevant/ })).toHaveTextContent('1')
    expect(hiddenButton(1)).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Show all sections' }))
    // It comes last, folded, and says it does not fit; a folded section asks for nothing.
    await waitFor(() => { expect(sectionIds().at(-1)).toBe('fec') })
    expect(screen.getByRole('button', { name: 'FEC', expanded: false })).toBeInTheDocument()
    expect(within(sectionOf('fec')).getByText('not relevant here')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Hidden \(\d+\), show the list/ })).not.toBeInTheDocument()
    expect(asks(backend, 'fec.')).toBe(false)

    await userEvent.click(screen.getByRole('button', { name: 'FEC' }))
    await waitFor(() => { expect(asks(backend, 'fec.')).toBe(true) })
    await userEvent.click(screen.getByRole('button', { name: 'FEC', expanded: true })) // and it folds like every other section
    expect(screen.getByRole('button', { name: 'FEC', expanded: false })).toBeInTheDocument()
  })

  it('"Unhide" on the not-relevant section keeps it for this service, though the rule would hide it', async () => {
    mount('abr')
    await screen.findByRole('button', { name: 'ABR2TS input errors', expanded: true })
    await userEvent.click(hiddenButton(1))
    await userEvent.click(await screen.findByRole('button', { name: 'Unhide section FEC' }))
    await waitFor(() => { expect(sectionIds()).toContain('fec') })
    expect(screen.queryByRole('button', { name: /^Hidden \(\d+\), show the list/ })).not.toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem(storedKeys(VIS)[0] ?? '') ?? '{}')).toMatchObject({ shownSections: ['fec'] })
    cleanup()
    resetMockPlots()
    mount('abr')
    await screen.findByRole('button', { name: 'ABR2TS input errors', expanded: true })
    expect(sectionIds()).toContain('fec')
  })
})

describe('metrics relevance: other inputs', () => {
  it('an SRT input: the SRT input section is first and open, no FEC and no ABR2TS', async () => {
    const { backend } = mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    expect(sectionIds().slice(0, 3)).toEqual(['srt-in', 'ts-cc', 'dejitter'])
    expect(sectionIds().some((id) => id?.startsWith('abr2ts') === true || id === 'fec')).toBe(false)
    await waitFor(() => { expect(asks(backend, 'srt.')).toBe(true) })
    expect(asks(backend, 'fec.')).toBe(false)
  })

  it('a UDP (RTP/FEC) input: the FEC section and the overview chart exist, and both fold and hide like the rest', async () => {
    const { backend } = mount('rtp')
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    expect(sectionIds()).toEqual(['ts-cc', 'dejitter', 'fec', 'ts-out']) // FEC never first
    const overview = await screen.findByRole('region', { name: 'Packets missing before and after FEC' })
    expect(overview).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'FEC', expanded: false }))
    await waitFor(() => { expect(within(sectionOf('fec')).getByRole('region', { name: 'RTP / FEC Pre EC' })).toBeInTheDocument() })
    await userEvent.click(screen.getByRole('button', { name: 'FEC', expanded: true }))
    expect(screen.getByRole('button', { name: 'FEC', expanded: false })).toBeInTheDocument()
    expect(within(sectionOf('fec')).queryByRole('region', { name: 'RTP / FEC Pre EC' })).not.toBeInTheDocument()
    expect(asks(backend, 'fec.')).toBe(true)
  })

  it('"Service overview" folds on its own, and the fold is remembered', async () => {
    mount('rtp')
    const fold = await screen.findByRole('button', { name: 'Service overview', expanded: true })
    await userEvent.click(fold)
    expect(screen.getByRole('button', { name: 'Service overview', expanded: false })).toBeInTheDocument()
    cleanup()
    resetMockPlots()
    mount('rtp')
    expect(await screen.findByRole('button', { name: 'Service overview', expanded: false })).toBeInTheDocument()
  })
})

describe('metrics relevance: hide and unhide, remembered per service', () => {
  it('hides a chart, lists it, remembers it for the service after navigating away and back, and unhides it', async () => {
    mount('srt')
    const rtt = await screen.findByRole('region', { name: 'Roundtrip Time' })
    await userEvent.click(within(rtt.parentElement as HTMLElement).getByRole('button', { name: 'Hide chart Roundtrip Time' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument() })
    expect(hiddenButton(2)).toBeInTheDocument() // the RTP/FEC section that does not fit, and this chart
    const keys = storedKeys(VIS)
    expect(keys).toHaveLength(1)
    expect(keys[0]).toMatch(/\.service\.s1$/)
    expect(JSON.parse(localStorage.getItem(keys[0] ?? '') ?? '{}')).toMatchObject({ hiddenPanels: ['srt-in-rtt'] })

    // Navigate away and back: a new mount, the same choice.
    cleanup()
    resetMockPlots()
    const again = mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await within(sectionOf('srt-in')).findByRole('region', { name: 'Transmission Errors' })
    expect(within(sectionOf('srt-in')).queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument()
    expect(hiddenButton(2)).toBeInTheDocument()
    await waitFor(() => { expect(again.backend.metrics.queries.length).toBeGreaterThan(0) })

    await userEvent.click(hiddenButton(2))
    await userEvent.click(await screen.findByRole('button', { name: 'Unhide chart Roundtrip Time of SRT · Input' }))
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem(keys[0] ?? '') ?? '{}')).toMatchObject({ hiddenPanels: [] })
  })

  it('the choice of one service does not touch another: each has a key of its own', async () => {
    mount('srt')
    const rtt = await screen.findByRole('region', { name: 'Roundtrip Time' })
    await userEvent.click(within(rtt.parentElement as HTMLElement).getByRole('button', { name: 'Hide chart Roundtrip Time' }))
    await waitFor(() => { expect(storedKeys(VIS)).toHaveLength(1) })
    const [key = ''] = storedKeys(VIS)
    expect(key.replace(/\.service\.s1$/, '.service.s2')).not.toBe(key)
    expect(localStorage.getItem(key.replace(/\.service\.s1$/, '.service.s2'))).toBeNull()
  })

  it('hides a whole section from its header and brings it back from the Hidden list', async () => {
    mount('rtp')
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.click(screen.getByRole('button', { name: 'Hide section Input Dejittering' }))
    await waitFor(() => { expect(sectionIds()).not.toContain('dejitter') })
    expect(hiddenButton(1)).toBeInTheDocument()
    expect(within(screen.getByTestId('outline-rail')).getByRole('treeitem', { name: /Hidden \/ not relevant/ })).toBeInTheDocument()
    await userEvent.click(hiddenButton(1))
    expect(await screen.findByRole('button', { name: 'Hidden (1)', expanded: true })).toBeInTheDocument()
    expect(screen.getByText('hidden by you', { exact: false })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Unhide section Input Dejittering' }))
    await waitFor(() => { expect(sectionIds()).toContain('dejitter') })
    expect(screen.queryByRole('button', { name: /^Hidden \(\d+\), show the list/ })).not.toBeInTheDocument()
  })

  it('"Unhide all" restores everything the reader hid at once', async () => {
    mount('rtp')
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.click(screen.getByRole('button', { name: 'Hide section Input Dejittering' }))
    await userEvent.click(screen.getByRole('button', { name: 'Hide section FEC' }))
    await waitFor(() => { expect(sectionIds()).toEqual(['ts-cc', 'ts-out']) })
    await userEvent.click(hiddenButton(2))
    await userEvent.click(await screen.findByRole('button', { name: 'Unhide all' }))
    await waitFor(() => { expect(sectionIds()).toEqual(['ts-cc', 'dejitter', 'fec', 'ts-out']) })
    const left = storedKeys(VIS)[0]
    expect(left === undefined || (JSON.parse(localStorage.getItem(left) ?? '{}') as { hiddenSections?: string[] }).hiddenSections?.length === 0).toBe(true)
  })

  it('hides an overview chart in the Summary', async () => {
    mount('rtp')
    const chart = await screen.findByRole('region', { name: 'Packets missing before and after FEC' })
    await userEvent.click(within(chart.parentElement?.parentElement as HTMLElement).getByRole('button', { name: 'Hide chart Packets missing before and after FEC' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Packets missing before and after FEC' })).not.toBeInTheDocument() })
    expect(hiddenButton(1)).toBeInTheDocument()
    await userEvent.click(hiddenButton(1))
    await userEvent.click(await screen.findByRole('button', { name: /^Unhide chart Packets missing before and after FEC/ }))
    expect(await screen.findByRole('region', { name: 'Packets missing before and after FEC' })).toBeInTheDocument()
  })
})

describe('metrics relevance: display preferences', () => {
  const openPrefs = async () => {
    await userEvent.click(await screen.findByRole('button', { name: 'Display preferences' }))
    return screen.findByRole('dialog', { name: 'Metrics display preferences' })
  }

  it('lists the charts by section with checkboxes, says that the data is still collected, and hides what is switched off, on the next visit too, without fetching it', async () => {
    mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    const dialog = await openPrefs()
    expect(within(dialog).getAllByText(/Data is still collected and stored/).length).toBeGreaterThan(0)
    expect(within(dialog).getByText('Show on Metrics pages')).toBeInTheDocument()
    const group = await waitFor(() => {
      const el = dialog.querySelector<HTMLElement>('[data-prefs-group="srt-in"]')
      if (!el) throw new Error('no srt-in group')
      return el
    })
    expect(within(dialog).getByRole('checkbox', { name: /Summary · Service overview/ })).toBeInTheDocument()
    expect(within(group).getByRole('checkbox', { name: 'Roundtrip Time' })).toBeChecked()
    await userEvent.click(within(group).getByRole('checkbox', { name: 'Packets Received / s' }))
    expect(within(group).getByRole('checkbox', { name: 'Packets Received / s' })).not.toBeChecked()
    expect(within(dialog).getByRole('status')).toHaveTextContent('1 chart is switched off for you.')
    expect(storedKeys(PREFS)).toHaveLength(1)
    expect(JSON.parse(localStorage.getItem(storedKeys(PREFS)[0] ?? '') ?? '{}')).toEqual({ disabled: ['srt-in-packets'] })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Packets Received / s' })).not.toBeInTheDocument() })

    // Next visit: not drawn, and not fetched.
    cleanup()
    resetMockPlots()
    const { backend } = mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })
    expect(within(sectionOf('srt-in')).queryByRole('region', { name: 'Packets Received / s' })).not.toBeInTheDocument()
    expect(hiddenButton(2)).toBeInTheDocument()
    expect(asks(backend, 'srt.packets')).toBe(false)
    expect(asks(backend, 'srt.rtt')).toBe(true)
  })

  it('a section switch turns all its charts off, and the search narrows the list', async () => {
    mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    const dialog = await openPrefs()
    await userEvent.type(await within(dialog).findByRole('searchbox', { name: 'Search charts' }), 'round')
    await waitFor(() => { expect(within(dialog).queryByRole('checkbox', { name: 'Transmission Errors' })).not.toBeInTheDocument() })
    expect(within(dialog.querySelector<HTMLElement>('[data-prefs-group="srt-in"]') as HTMLElement).getByRole('checkbox', { name: 'Roundtrip Time' })).toBeInTheDocument()
    await userEvent.clear(within(dialog).getByRole('searchbox', { name: 'Search charts' }))
    const group = dialog.querySelector<HTMLElement>('[data-prefs-group="ts-out"]') as HTMLElement
    await userEvent.click(within(group).getAllByRole('checkbox')[0] as HTMLElement)
    expect((JSON.parse(localStorage.getItem(storedKeys(PREFS)[0] ?? '') ?? '{}') as { disabled: string[] }).disabled.length).toBeGreaterThan(0)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Reset to defaults' }))
    expect(within(dialog).getByRole('status')).toHaveTextContent('Every chart is shown.')
  })

  it('an explicit Unhide on the service wins over the preference', async () => {
    mount('srt')
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    const dialog = await openPrefs()
    const group = await waitFor(() => {
      const el = dialog.querySelector<HTMLElement>('[data-prefs-group="srt-in"]')
      if (!el) throw new Error('no group')
      return el
    })
    await userEvent.click(within(group).getByRole('checkbox', { name: 'Packets Received / s' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Packets Received / s' })).not.toBeInTheDocument() })
    await userEvent.click(hiddenButton(2))
    await userEvent.click(await screen.findByRole('button', { name: /^Unhide chart Packets Received \/ s/ }))
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Packets Received / s' })).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem(storedKeys(VIS)[0] ?? '') ?? '{}')).toMatchObject({ shownPanels: ['srt-in-packets'] })
  })
})

describe('metrics relevance: search and links still reach hidden charts', () => {
  const hideRtt = async () => {
    const rtt = await screen.findByRole('region', { name: 'Roundtrip Time' })
    await userEvent.click(within(rtt.parentElement as HTMLElement).getByRole('button', { name: 'Hide chart Roundtrip Time' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument() })
  }

  it('finds a hidden chart, says it is hidden, and shows it for now when picked; "Hide again" puts it away', async () => {
    mount('srt')
    await hideRtt()
    const search = screen.getByRole('combobox', { name: /Search charts/ })
    await userEvent.type(search, 'roundtrip')
    const option = await screen.findByRole('option', { name: /Roundtrip Time.*\(hidden\)/ })
    expect(within(option).getByRole('button', { name: /^Unhide Roundtrip Time/ })).toBeInTheDocument()
    await userEvent.click(option)
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })).toBeInTheDocument()
    const note = await screen.findByText(/Shown for now/)
    expect(note).toHaveTextContent('Roundtrip Time')
    expect(hiddenButton(2)).toBeInTheDocument() // still hidden: this is a peek
    await userEvent.click(within(note.closest('p') as HTMLElement).getByRole('button', { name: 'Hide again' }))
    await waitFor(() => { expect(screen.queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument() })
  })

  it('offers "Unhide" in the palette, which brings the chart back for good', async () => {
    mount('srt')
    await hideRtt()
    await userEvent.type(screen.getByRole('combobox', { name: /Search charts/ }), 'roundtrip')
    const option = await screen.findByRole('option', { name: /Roundtrip Time.*\(hidden\)/ })
    await userEvent.click(within(option).getByRole('button', { name: /^Unhide Roundtrip Time/ }))
    await userEvent.clear(screen.getByRole('combobox', { name: /Search charts/ }))
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })).toBeInTheDocument()
    expect(hiddenButton(1)).toBeInTheDocument()
  })

  it('finds the charts of a section that does not fit the service', async () => {
    mount('abr')
    await screen.findByRole('button', { name: 'ABR2TS input errors', expanded: true })
    await userEvent.type(screen.getByRole('combobox', { name: /Search charts/ }), 'pre ec')
    const option = await screen.findByRole('option', { name: /RTP \/ FEC Pre EC.*\(hidden\)/ })
    await userEvent.click(option)
    expect(await within(sectionOf('fec')).findByRole('region', { name: 'RTP / FEC Pre EC' })).toBeInTheDocument()
  })

  it('a deep link to a hidden chart shows it for now', async () => {
    mount('srt', `${TAB}&m=srt.rtt&dev=in1`)
    // Hide it from the link's own view, then follow the link again in a new visit.
    await hideRtt()
    cleanup()
    resetMockPlots()
    mount('srt', `${TAB}&m=srt.rtt&dev=in1`)
    expect(await within(await screen.findByRole('button', { name: 'SRT · Input' }).then(() => sectionOf('srt-in'))).findByRole('region', { name: 'Roundtrip Time' })).toBeInTheDocument()
    expect(await screen.findByText(/Shown for now/)).toBeInTheDocument()
  })
})
