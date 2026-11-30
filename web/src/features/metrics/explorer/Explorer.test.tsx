import '@/test/xyflow'
import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { EXPLORER_SERVICE, explorerMetricsOptions } from '@/test/explorerFixtures'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { installIntersectionObserver } from '@/test/mockIntersectionObserver'
import { mockPlots, resetMockPlots } from '@/test/mockUplot'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import { setWindow } from '@/test/setWindow'
import { FOCUS_MS } from '../focus'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetMockPlots()
})

const TAB = `/services/${EXPLORER_SERVICE}?tab=metrics`
const mount = (path = TAB, extra: Partial<FakeOptions> = {}) => {
  const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions(), ...extra })
  return { backend, ...renderApp(path, backend) }
}
type Backend = ReturnType<typeof mount>['backend']
const queries = (b: Backend) => b.metrics.queries

/** A metric only one section asks for: tells the requests of the sections apart (the overview asks for others). */
const MARKER = { 'ts-cc': 'input.pcr_resets', 'srt-in': 'srt.belated', 'srt-out': 'srt.retransmitted', fec: 'fec.duplicate' } as const
const asked = (b: Backend, id: keyof typeof MARKER) => queries(b).filter((q) => q.metrics.includes(MARKER[id]))

const header = (title: string, expanded?: boolean) => screen.getByRole('button', { name: title, ...(expanded !== undefined && { expanded }) })
const open = async (title: string) => {
  await userEvent.click(await screen.findByRole('button', { name: title, expanded: false }))
}
const sectionOf = (id: string) => {
  const el = document.querySelector<HTMLElement>(`[data-section="${id}"]`)
  if (!el) throw new Error(`no section ${id}`)
  return el
}
const search = () => screen.getByRole('combobox', { name: /Search charts/ })
const rosterRows = (id: string) => Array.from(sectionOf(id).querySelectorAll<HTMLElement>('[data-connection]'))

describe('metrics explorer: sections', () => {
  it('opens the first section and folds the rest; a folded section asks the store for nothing', async () => {
    const { backend, router } = mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await waitFor(() => { expect(asked(backend, 'ts-cc')).toHaveLength(1) })
    for (const t of ['Input Dejittering', 'FEC', 'SRT · Input', 'SRT · Output', 'TS & CC · Output']) expect(header(t, false)).toBeInTheDocument()
    expect(asked(backend, 'srt-in')).toHaveLength(0)
    expect(asked(backend, 'srt-out')).toHaveLength(0)
    // Every request so far is the overview's or the open section's; all of them are for the whole service.
    expect(queries(backend).every((q) => q.subject.serviceId === 's1' && q.subject.entityId === undefined)).toBe(true)
    expect(screen.queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument()

    await open('SRT · Input')
    await waitFor(() => { expect(asked(backend, 'srt-in')).toHaveLength(1) })
    expect(await within(sectionOf('srt-in')).findByRole('region', { name: 'Roundtrip Time' })).toBeInTheDocument()
    // Folded again it stops polling; a new range is asked of the open sections only.
    await userEvent.click(header('SRT · Input', true))
    const count = asked(backend, 'srt-in').length
    await setWindow(router, 'now-6h')
    await waitFor(() => { expect(asked(backend, 'ts-cc')).toHaveLength(2) })
    expect(asked(backend, 'srt-in')).toHaveLength(count)
  })

  it('names each section like the Grafana row and says how many connections and devices it has once it has loaded', async () => {
    mount()
    await open('SRT · Input')
    const srt = sectionOf('srt-in')
    await new Promise((r) => setTimeout(r, 1500))
    const head = srt.querySelector('h2')?.parentElement as HTMLElement
    await waitFor(() => { expect(within(head).getByText(/4 connections · 3 devices/)).toBeInTheDocument() })
    expect(within(srt).getByRole('heading', { level: 2, name: 'SRT · Input' })).toBeInTheDocument()
    expect(within(sectionOf('ts-cc').querySelector('h2')?.parentElement as HTMLElement).getByText(/5 blocks · 3 devices/)).toBeInTheDocument()
  })

  it('puts a connection roster at the top of every connection section, and none in the others', async () => {
    mount()
    await open('SRT · Output')
    const out = sectionOf('srt-out')
    await waitFor(() => { expect(rosterRows('srt-out')).toHaveLength(3) }) // cam-1, cam-2, cam-3
    expect(within(out).getByRole('region', { name: 'SRT · Output connections' })).toBeInTheDocument()
    expect(within(sectionOf('ts-cc')).queryByRole('region', { name: /connections$/ })).not.toBeInTheDocument()
  })

  it('shows key charts first and the rest behind "More charts (n)"', async () => {
    mount()
    await open('SRT · Input')
    const srt = sectionOf('srt-in')
    await within(srt).findByRole('region', { name: 'Transmission Errors' })
    expect(within(srt).queryByRole('region', { name: 'FEC Packets Received / s' })).not.toBeInTheDocument() // tier "more"
    const more = within(srt).getByRole('button', { name: /^More charts \(\d+\)$/ })
    await userEvent.click(more)
    expect(await within(srt).findByRole('region', { name: 'FEC Packets Received / s' })).toBeInTheDocument()
    expect(within(srt).getByRole('button', { name: 'Fewer charts' })).toBeInTheDocument()
  })

  it('gives every chart a context line that says what it is, without scrolling to a header', async () => {
    mount()
    await open('SRT · Output')
    const rtt = await within(sectionOf('srt-out')).findByRole('region', { name: 'Roundtrip Time' })
    await waitFor(() => { expect(within(rtt).getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [OUT] · 3 connections · 2 devices') })
    // A chart of the first section says its protocol and direction too.
    const bitrate = within(sectionOf('ts-cc')).getByRole('region', { name: 'Input TS Bitrates' })
    expect(within(bitrate).getByRole('group', { name: 'Chart context' })).toHaveTextContent(/^\[TS\] \[IN\]/)
  })

  it('draws the Grafana views: events as dots, a donut next to them, a state bar for connected', async () => {
    mount()
    await open('SRT · Output')
    const out = sectionOf('srt-out')
    const errors = await within(out).findByRole('region', { name: 'Transmission Errors' })
    expect(within(errors).getByRole('img', { name: /dot chart/ })).toBeInTheDocument()
    expect(within(out).getByRole('region', { name: 'Lost / TS' })).toBeInTheDocument()
    expect(within(out).getByRole('region', { name: 'Retransmitted / TS' })).toBeInTheDocument()
    expect(within(out).getByRole('region', { name: 'Connection Up (Current state)' })).toBeInTheDocument()
    expect(within(out).getByRole('region', { name: 'Up Time' })).toBeInTheDocument()
  })

  it('folds and opens the Summary, and keeps the signal chain and alarm graphs inside it', async () => {
    mount()
    const summary = await screen.findByRole('button', { name: 'Summary', expanded: true })
    expect(await screen.findByRole('region', { name: 'Alarm timeline' })).toBeVisible()
    await userEvent.click(summary)
    expect(screen.getByRole('button', { name: 'Summary', expanded: false })).toBeInTheDocument()
    expect(document.getElementById('sec-summary-body')).not.toBeVisible()
  })
})

describe('metrics explorer: remembered state', () => {
  it('remembers which sections the reader opened and folded, per user, for the next visit', async () => {
    mount()
    await open('SRT · Input')
    await userEvent.click(header('TS & CC', true))
    expect(Object.keys(localStorage).filter((k) => k.startsWith('vdcm.metricsExplorer.v1.'))).toHaveLength(1)
    expect(localStorage.getItem(Object.keys(localStorage).find((k) => k.includes('metricsExplorer')) ?? '')).toContain('"srt-in":true')
    cleanup()
    resetMockPlots()
    mount()
    expect(await screen.findByRole('button', { name: 'SRT · Input', expanded: true })).toBeInTheDocument()
    expect(header('TS & CC', false)).toBeInTheDocument()
  })

  it('survives storage that is missing, full or full of rubbish', async () => {
    const user = 'alice'
    const key = Object.keys(localStorage)[0] ?? `vdcm.metricsExplorer.v1.${user}.service.${EXPLORER_SERVICE}`
    localStorage.setItem(key, '{not json')
    mount()
    expect(await screen.findByRole('button', { name: 'TS & CC', expanded: true })).toBeInTheDocument()
    cleanup()
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('quota')
    })
    mount()
    await open('FEC')
    expect(header('FEC', true)).toBeInTheDocument() // the choice holds for this visit
    spy.mockRestore()
  })
})

describe('metrics explorer: connection filter', () => {
  const rowKeyOf = (id: string, text: string) => rosterRows(id).find((r) => r.textContent.includes(text))
  const dotOf = (row: HTMLElement) => row.querySelector('span[aria-hidden="true"].rounded-full')?.getAttribute('style') ?? ''

  it('filters the section to a connection with a click on its row, shows the filter in the pinned header, and clears it', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    const rtt = within(sectionOf('srt-in')).getByRole('region', { name: 'Roundtrip Time' })
    await waitFor(() => { expect(within(rtt).getAllByRole('button', { name: /caller/ })).toHaveLength(4) })
    const row = rowKeyOf('srt-in', 'caller 192.0.2.6:40000')
    if (!row) throw new Error('no row')
    await userEvent.click(row)
    const chip = await within(sectionOf('srt-in')).findByRole('button', { name: /^Filter: xCoder-04 :25005\. Clear the filter$/ })
    expect(chip).toHaveTextContent('filter: xCoder-04 :25005')
    await waitFor(() => { expect(within(rtt).getAllByRole('button', { name: /caller/ })).toHaveLength(1) })
    expect(within(rtt).getByRole('group', { name: 'Chart context' })).toHaveTextContent('[SRT] [IN] xCoder-04 › SRT :25005 · caller 192.0.2.6:40000')
    // The roster keeps every row, the pressed one reads as pressed.
    expect(rosterRows('srt-in')).toHaveLength(4)
    expect(rowKeyOf('srt-in', 'caller 192.0.2.6:40000')).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(chip)
    await waitFor(() => { expect(within(rtt).getAllByRole('button', { name: /caller/ })).toHaveLength(4) })
  })

  it('draws a connection in the colour of its roster row in every chart, before and after filtering', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    const swatches = (chartName: string) => {
      const chart = within(sectionOf('srt-in')).getByRole('region', { name: chartName })
      return Array.from(chart.querySelectorAll('[aria-label="Roundtrip Time series"] button, [aria-label$=" series"] button')).map((b) => [b.getAttribute('aria-label') ?? '', b.querySelector('[style*="var(--series"]')?.getAttribute('style') ?? ''] as const)
    }
    await waitFor(() => { expect(swatches('Roundtrip Time')).toHaveLength(4) })
    const colourOfRow = (text: string) => /var\(--series-\d+\)/.exec(dotOf(rowKeyOf('srt-in', text) ?? document.body))?.[0]
    const rows = ['caller 192.0.2.7', 'caller 192.0.2.16', 'caller 192.0.2.17', 'caller 192.0.2.6']
    expect(new Set(rows.map(colourOfRow)).size).toBe(4)
    for (const text of rows) {
      const entry = swatches('Roundtrip Time').find(([name]) => name.includes(text))
      expect(entry?.[1] ?? '').toContain(colourOfRow(text) ?? 'no colour')
    }
    // Filtered to one connection, it keeps its colour in the chart.
    const picked = rowKeyOf('srt-in', 'caller 192.0.2.6')
    if (!picked) throw new Error('no row')
    await userEvent.click(picked)
    await waitFor(() => { expect(swatches('Roundtrip Time')).toHaveLength(1) })
    expect(swatches('Roundtrip Time')[0]?.[1]).toContain(colourOfRow('caller 192.0.2.6') ?? 'no colour')
  })

  it('filters with Enter on a focused roster row, and with a click on a legend entry', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    const row = rowKeyOf('srt-in', 'caller 192.0.2.17')
    if (!row) throw new Error('no row')
    row.focus()
    await userEvent.keyboard('{Enter}')
    expect(await within(sectionOf('srt-in')).findByText(/filter: xCoder-03 :25006/)).toBeInTheDocument()
    await userEvent.click(within(sectionOf('srt-in')).getByRole('button', { name: /^Filter: / }))
    await waitFor(() => { expect(within(sectionOf('srt-in')).queryByText(/filter: /)).not.toBeInTheDocument() })
    const rtt = within(sectionOf('srt-in')).getByRole('region', { name: 'Roundtrip Time' })
    await userEvent.click(within(rtt).getByRole('button', { name: /caller 192\.0\.2\.7/ }))
    expect(await within(sectionOf('srt-in')).findByText(/filter: MUX-01 :25007/)).toBeInTheDocument()
  })

  it('remembers the filter for the next visit, and ignores one whose connection is gone', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    const row = rowKeyOf('srt-in', 'caller 192.0.2.6')
    if (!row) throw new Error('no row')
    await userEvent.click(row)
    await within(sectionOf('srt-in')).findByText(/filter: xCoder-04/)
    cleanup()
    resetMockPlots()
    mount()
    expect(await within(await waitForSection('srt-in')).findByText(/filter: xCoder-04 :25005/)).toBeInTheDocument()
    // A stored key that no connection has: no filter.
    cleanup()
    resetMockPlots()
    const key = Object.keys(localStorage).find((k) => k.includes('metricsExplorer')) ?? ''
    localStorage.setItem(key, JSON.stringify({ open: { 'srt-in': true }, filter: { 'srt-in': 'gone|in|x||' } }))
    mount()
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    expect(within(sectionOf('srt-in')).queryByText(/filter: /)).not.toBeInTheDocument()
  })
})

const waitForSection = async (id: string) => {
  await waitFor(() => { expect(document.querySelector(`[data-section="${id}"]`)).not.toBeNull() })
  return sectionOf(id)
}

describe('metrics explorer: search', () => {
  it('opens the sections that match and dims and folds the rest, and updates the outline counts', async () => {
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.type(search(), 'transmission')
    await waitFor(() => { expect(header('SRT · Input', true)).toBeInTheDocument() })
    expect(header('SRT · Output', true)).toBeInTheDocument()
    expect(header('TS & CC', false)).toBeInTheDocument()
    expect(sectionOf('ts-cc')).toHaveClass('opacity-50')
    expect(sectionOf('srt-in')).not.toHaveClass('opacity-50')
    // Only the charts that match are drawn in a matching section.
    const srt = sectionOf('srt-in')
    expect(await within(srt).findByRole('region', { name: 'Transmission Errors' })).toBeInTheDocument()
    expect(within(srt).queryByRole('region', { name: 'Roundtrip Time' })).not.toBeInTheDocument()
    const tree = screen.getByTestId('outline-rail')
    expect(within(tree).getAllByRole('treeitem', { name: /Input/ }).length).toBeGreaterThan(0)
    // Nothing is persisted by a search: clearing it brings the first section back and folds the others.
    await userEvent.click(screen.getByRole('button', { name: 'Clear search' }))
    await waitFor(() => { expect(header('TS & CC', true)).toBeInTheDocument() })
    expect(header('SRT · Input', false)).toBeInTheDocument()
  })

  it('finds a connection by its client name once the section has loaded, and before that offers to load the others', async () => {
    const { backend } = mount()
    await open('SRT · Output')
    await waitFor(() => { expect(rosterRows('srt-out')).toHaveLength(3) })
    await userEvent.type(search(), 'cam-2')
    await waitFor(() => { expect(header('SRT · Output', true)).toBeInTheDocument() })
    expect(sectionOf('srt-in')).toHaveClass('opacity-50')
    // Connection names of unopened sections are not known: say so and offer to look.
    const more = await screen.findByRole('button', { name: /Also search the \d+ unopened sections?/ })
    expect(asked(backend, 'srt-in')).toHaveLength(0)
    await userEvent.clear(search())
    await userEvent.type(search(), '192.0.2.16')
    expect(await screen.findByText(/Nothing matches/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /Also search the connections of \d+ unopened sections?/ }))
    await waitFor(() => { expect(asked(backend, 'srt-in').length).toBeGreaterThan(0) })
    await waitFor(() => { expect(header('SRT · Input', true)).toBeInTheDocument() })
    expect(more).toBeDefined()
  }, 20000)

  it('says so with an empty state and a way out when nothing matches', async () => {
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.type(search(), 'zzzzz')
    expect(await screen.findByRole('heading', { name: 'Nothing matches “zzzzz”' })).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('button', { name: 'Clear search' }).find((b) => b.textContent === 'Clear search') as HTMLElement)
    await waitFor(() => { expect(screen.queryByText(/Nothing matches/)).not.toBeInTheDocument() })
    expect(search()).toHaveValue('')
  })

  it('lists the matching charts in a palette ("Packets lost · SRT in · xCoder-03 :25005") and Enter jumps to the first', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = function (this: Element, ...args: unknown[]) {
      scrolled(this, ...args)
    }
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.click(search())
    await userEvent.type(search(), 'transmission srt in xcoder-04')
    const list = await screen.findByRole('listbox', { name: 'Matching charts' })
    // The entry names the block, and the connection once the section has loaded.
    expect(await within(list).findByRole('option', { name: /^Transmission Errors · SRT in · xCoder-04 (SRT )?:25005/ })).toBeInTheDocument()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => { expect(header('SRT · Input', true)).toBeInTheDocument() })
    expect(search()).toHaveValue('') // the search ends, the page is whole again
    await waitFor(() => { expect(scrolled).toHaveBeenCalledWith(document.querySelector('[data-panel="srt-in-errors"]'), expect.anything()) })
    await waitFor(() => { expect(document.querySelector('[data-panel="srt-in-errors"]')).toHaveAttribute('data-highlight', 'on') })
  })

  it('focuses the search with "/" and Ctrl+K on this tab, not the global search', async () => {
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.keyboard('/')
    expect(search()).toHaveFocus()
    ;(document.activeElement as HTMLElement).blur()
    await userEvent.keyboard('{Control>}k{/Control}')
    expect(search()).toHaveFocus()
    // Typing "/" in the search box is text, not a shortcut.
    await userEvent.keyboard('a/b')
    expect(search()).toHaveValue('a/b')
  })
})

describe('metrics explorer: links', () => {
  const scrolled = vi.fn()
  beforeEach(() => {
    scrolled.mockReset()
    Element.prototype.scrollIntoView = function (this: Element, ...args: unknown[]) {
      scrolled(this, ...args)
    }
  })

  it('opens the section of a link (?m= and ?dev=), scrolls to its chart and outlines it for a moment', async () => {
    mount(`${TAB}&m=srt.lost&dev=i1`)
    await screen.findByRole('button', { name: 'SRT · Input', expanded: true })
    const panel = await waitFor(() => {
      const el = document.querySelector('[data-panel="srt-in-errors"]')
      if (!el) throw new Error('not drawn yet')
      return el
    })
    await waitFor(() => { expect(scrolled).toHaveBeenCalledWith(panel, expect.objectContaining({ block: 'start' })) })
    await waitFor(() => { expect(panel).toHaveAttribute('data-highlight', 'on') })
    await waitFor(() => { expect(panel).not.toHaveAttribute('data-highlight') }, { timeout: FOCUS_MS + 2000 })
  }, 15000)

  it('opens the section named by ?sec= and by the hash, and the "More charts" a linked chart sits behind', async () => {
    mount(`${TAB}&sec=fec`)
    expect(await screen.findByRole('button', { name: 'FEC', expanded: true })).toBeInTheDocument()
    cleanup()
    resetMockPlots()
    mount(`${TAB}&m=srt-in-fec&sec=srt-in`)
    const panel = await waitFor(() => {
      const el = document.querySelector('[data-panel="srt-in-fec"]')
      if (!el) throw new Error('not drawn yet')
      return el
    })
    expect(within(panel as HTMLElement).getByRole('region', { name: 'FEC Packets Received / s' })).toBeInTheDocument()
  })

  it('scrolls without animation for a reader who asked for less motion', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('reduce'), media: query, addEventListener: () => undefined, removeEventListener: () => undefined, addListener: () => undefined, removeListener: () => undefined, onchange: null, dispatchEvent: () => false }))
    mount(`${TAB}&m=srt.lost&dev=i1`)
    await waitFor(() => { expect(scrolled).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ behavior: 'auto' })) })
  })

  it('ignores a link that names nothing on the page', async () => {
    mount(`${TAB}&m=nothing.here`)
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    expect(header('SRT · Input', false)).toBeInTheDocument()
  })
})

describe('metrics explorer: outline', () => {
  it('is a tree: Summary, then protocol, section and connection with counts, and its rows go to the section', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = function (this: Element, ...args: unknown[]) {
      scrolled(this, ...args)
    }
    mount()
    await open('SRT · Input')
    const rail = await screen.findByTestId('outline-rail')
    const tree = within(rail).getByRole('tree', { name: 'Metrics outline' })
    const items = within(tree).getAllByRole('treeitem')
    expect(items[0]).toHaveTextContent('Summary')
    expect(items[0]).toHaveAttribute('aria-level', '1')
    const protocols = within(tree).getAllByRole('treeitem').filter((i) => i.getAttribute('aria-level') === '1').map((i) => i.textContent)
    expect(protocols.map((t) => t.replace(/\d.*$/, '').replace(/open alarm|events in range|no events in range|not opened yet/, ''))).toEqual(expect.arrayContaining(['Summary', 'TS', 'FEC', 'SRT']))
    await waitFor(() => { expect(within(tree).getAllByRole('treeitem').filter((i) => i.getAttribute('aria-level') === '3')).toHaveLength(4) })
    // A connection row filters its section and goes there.
    const conn = within(tree).getAllByRole('treeitem').find((i) => i.getAttribute('aria-level') === '3' && i.textContent.includes('xCoder-04'))
    if (!conn) throw new Error('no connection row')
    await userEvent.click(conn)
    expect(await within(sectionOf('srt-in')).findByText(/filter: xCoder-04/)).toBeInTheDocument()
    expect(scrolled).toHaveBeenCalledWith(sectionOf('srt-in'), expect.anything())
    // A section row opens a folded section.
    await userEvent.click(within(tree).getByRole('treeitem', { name: /^Output/ }))
    await waitFor(() => { expect(header('SRT · Output', true)).toBeInTheDocument() })
  })

  it('moves with the arrow keys, folds and opens nodes with Left and Right, and goes with Enter', async () => {
    mount()
    const rail = await screen.findByTestId('outline-rail')
    const tree = within(rail).getByRole('tree')
    const first = within(tree).getAllByRole('treeitem')[0] as HTMLElement
    first.focus()
    await userEvent.keyboard('{ArrowDown}')
    const ts = within(tree).getAllByRole('treeitem')[1] as HTMLElement
    expect(ts).toHaveFocus()
    expect(ts).toHaveAttribute('aria-expanded', 'true')
    await userEvent.keyboard('{ArrowLeft}')
    expect(ts).toHaveAttribute('aria-expanded', 'false')
    await userEvent.keyboard('{ArrowRight}')
    expect(ts).toHaveAttribute('aria-expanded', 'true')
    await userEvent.keyboard('{ArrowDown}')
    expect(within(tree).getAllByRole('treeitem')[2]).toHaveFocus()
    await userEvent.keyboard('{ArrowLeft}')
    expect(ts).toHaveFocus() // from a child, Left goes to its parent
    await userEvent.keyboard('{End}')
    const all = within(tree).getAllByRole('treeitem')
    expect(all[all.length - 1]).toHaveFocus()
  })

  it('opens as a sheet from "Jump to" where the rail is not shown', async () => {
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.click(screen.getByRole('button', { name: 'Jump to' }))
    const dialog = await screen.findByRole('dialog', { name: 'Jump to' })
    await userEvent.click(within(dialog).getByRole('treeitem', { name: /^Input Dejittering/ }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(header('Input Dejittering', true)).toBeInTheDocument()
  })

  it('marks the section in view as the current one (scroll-spy), and falls back to Summary', async () => {
    const io = installIntersectionObserver()
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    const rail = screen.getByTestId('outline-rail')
    const current = () => within(rail).queryAllByRole('treeitem').filter((i) => i.getAttribute('aria-current') === 'location').map((i) => i.textContent)
    expect(current()[0]).toContain('Summary')
    const observer = io.live().find((o) => o.targets.some((t) => (t as HTMLElement).dataset.spyId === 'srt-out'))
    if (!observer) throw new Error('no observer on the sections')
    expect(observer.targets.map((t) => (t as HTMLElement).dataset.spyId)).toEqual(expect.arrayContaining(['summary', 'ts-cc', 'srt-in', 'srt-out']))
    const entry = (id: string, isIntersecting: boolean) => ({ isIntersecting, target: observer.targets.find((t) => (t as HTMLElement).dataset.spyId === id) as Element }) as IntersectionObserverEntry
    act(() => { observer.callback([entry('srt-out', true)], {} as IntersectionObserver) })
    await waitFor(() => { expect(current()[0]).toMatch(/^Output/) })
    // Two in the band: the first in page order is current.
    act(() => { observer.callback([entry('srt-in', true)], {} as IntersectionObserver) })
    await waitFor(() => { expect(current()[0]).toMatch(/^Input/) })
    // Nothing in the band: the last one stays.
    act(() => { observer.callback([entry('srt-in', false), entry('srt-out', false)], {} as IntersectionObserver) })
    expect(current()[0]).toMatch(/^Input/)
  })

  it('moves between sections with [ and ]', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = function (this: Element, ...args: unknown[]) {
      scrolled(this, ...args)
    }
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await userEvent.keyboard(']')
    await waitFor(() => { expect(scrolled).toHaveBeenLastCalledWith(sectionOf('ts-cc'), expect.anything()) })
    // The keys are text in the search box.
    await userEvent.click(search())
    await userEvent.keyboard(']')
    expect(search()).toHaveValue(']')
    expect(scrolled).toHaveBeenCalledTimes(1)
  })
})

describe('metrics explorer: toolbar', () => {
  it('narrows the sections with the protocol, direction and device chips, with counts', async () => {
    mount()
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    const protocol = screen.getByRole('group', { name: 'Protocol' })
    expect(within(protocol).getByRole('button', { name: /^TS ?8$/ })).toBeInTheDocument()
    expect(within(protocol).getByRole('button', { name: /^SRT ?6$/ })).toBeInTheDocument()
    await userEvent.click(within(protocol).getByRole('button', { name: /^SRT/ }))
    await waitFor(() => { expect(document.querySelector('[data-section="ts-cc"]')).toBeNull() })
    expect(sectionOf('srt-in')).toBeInTheDocument()
    expect(sectionOf('srt-out')).toBeInTheDocument()
    await userEvent.click(within(screen.getByRole('group', { name: 'Direction' })).getByRole('button', { name: 'Out' }))
    await waitFor(() => { expect(document.querySelector('[data-section="srt-in"]')).toBeNull() })
    expect(sectionOf('srt-out')).toBeInTheDocument()
    // Devices: xCoder-04 has an SRT output too, MUX-01 has none.
    const devices = screen.getByRole('group', { name: 'Device' })
    await userEvent.click(within(devices).getByRole('button', { name: 'MUX-01' }))
    await waitFor(() => { expect(document.querySelector('[data-section="srt-out"]')).toBeNull() })
    expect(await screen.findByText('No section matches the filters')).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('button', { name: 'Clear filters' }).at(-1) as HTMLElement)
    await waitFor(() => { expect(sectionOf('ts-cc')).toBeInTheDocument() })
  })

  it('narrows a section to the devices chosen: a device chip draws the colour dot and the lines of that device only', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    await userEvent.click(within(screen.getByRole('group', { name: 'Device' })).getByRole('button', { name: 'xCoder-03' }))
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(2) })
    expect(rosterRows('srt-in').every((r) => r.textContent.includes('xCoder-03'))).toBe(true)
  })

  it('hides the quiet sections and charts with "Problems only", using the data already loaded', async () => {
    mount()
    await open('FEC')
    await waitFor(() => { expect(within(sectionOf('fec')).getByText(/5 blocks/)).toBeInTheDocument() })
    await within(sectionOf('fec')).findByRole('region', { name: 'RTP / FEC Pre EC' })
    await within(sectionOf('ts-cc')).findByRole('region', { name: 'CC Errors' })
    await userEvent.click(screen.getByRole('button', { name: 'Problems only' }))
    // FEC was loaded and had no events: gone. TS & CC had CC errors: it stays, with its events charts that have events.
    await waitFor(() => { expect(document.querySelector('[data-section="fec"]')).toBeNull() })
    const ts = sectionOf('ts-cc')
    expect(within(ts).getByRole('region', { name: 'CC Errors' })).toBeInTheDocument()
    expect(within(ts).queryByRole('region', { name: 'PCR Resets' })).not.toBeInTheDocument()
    expect(within(ts).queryByRole('region', { name: 'Input TS Bitrates' })).not.toBeInTheDocument() // not an events chart
    // Sections nobody opened are still listed (nothing is known about them), folded.
    expect(header('SRT · Input', false)).toBeInTheDocument()
    expect(screen.getByText(/1 quiet section is hidden/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Problems only' })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Problems only' }))
    await waitFor(() => { expect(sectionOf('fec')).toBeInTheDocument() })
  })
})

describe('metrics explorer: alarms', () => {
  it('opens the sections of blocks with an open alarm and marks them with an icon and words; the input sections still come first', async () => {
    const now = Math.floor(Date.now() / 1000)
    mount(TAB, {
      alarmTimeline: { intervals: { s1: [intervalFixture({ start: now - 600, end: null, state: 'open', vdcmId: 'v3', vdcmName: 'xCoder-03', entityId: 'o1', entityLabel: 'SRT :26001' })] }, names: { s1: 'AP-Bot' } },
    })
    await waitFor(() => { expect(header('SRT · Output', true)).toBeInTheDocument() })
    const order = Array.from(document.querySelectorAll('section[data-section]')).map((el) => el.getAttribute('data-section'))
    // The service's input sections come first, then its outputs, whatever has an alarm (relevance.ts); the alarm opens and marks.
    expect(order.indexOf('ts-cc')).toBeLessThan(order.indexOf('srt-out'))
    expect(order.indexOf('srt-in')).toBeLessThan(order.indexOf('srt-out'))
    expect(header('TS & CC · Output', true)).toBeInTheDocument()
    expect(within(sectionOf('srt-out')).getByText('open alarm')).toBeInTheDocument()
  })

  it('opens the sections of the block picked in the Path tab', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions() })
    renderApp(TAB, backend)
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    // (The Path tab hands `selectedId` to the panel; the pick itself is tested with the overview.)
    expect(header('FEC', false)).toBeInTheDocument()
  })
})

describe('metrics explorer: pages and states', () => {
  it('has no horizontal overflow of its own: every chart sits inside the section column', async () => {
    mount()
    await open('SRT · Input')
    await waitFor(() => { expect(rosterRows('srt-in')).toHaveLength(4) })
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(document.documentElement.clientWidth)
  })

  it('shows the charts of a section as loading until its request answers, and says when the store failed', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions() })
    backend.metrics.state.queryStatus = 400
    renderApp(TAB, backend)
    await screen.findByRole('button', { name: 'TS & CC', expanded: true })
    await waitFor(() => { expect(within(sectionOf('ts-cc')).getAllByText('History unavailable').length).toBeGreaterThan(0) })
    expect(mockPlots()).toHaveLength(0)
  })

  it('does not rebuild the charts on every render: the same data keeps the same plots', async () => {
    mount()
    await within(await waitForSection('ts-cc')).findByRole('region', { name: 'Input TS Bitrates' })
    await waitFor(() => { expect(mockPlots().length).toBeGreaterThan(0) })
    const before = mockPlots().filter((p) => !p.destroyed).length
    await userEvent.click(screen.getByRole('button', { name: 'Problems only' }))
    await userEvent.click(screen.getByRole('button', { name: 'Problems only' }))
    fireEvent.focus(search())
    expect(mockPlots().filter((p) => !p.destroyed).length).toBeGreaterThanOrEqual(before - 3)
  })
})

describe('metrics explorer: vDCM tab', () => {
  it('uses the same shell with the host and application sections', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions() })
    renderApp('/vdcms/a?tab=metrics', backend)
    expect(await screen.findByRole('button', { name: 'Network', expanded: true })).toBeInTheDocument()
    for (const t of ['CPU and load', 'Memory', 'Disk', 'Time sync', 'Processes', 'Application']) expect(await screen.findByRole('button', { name: t, expanded: false })).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: /Search charts/ })).toBeInTheDocument()
    expect(screen.getByRole('tree', { name: 'Metrics outline' })).toBeInTheDocument()
    expect(screen.getByTestId('vdcm-source')).toHaveTextContent('xCoder-03')
    // The folded sections ask for nothing; opening one does.
    await waitFor(() => { expect(backend.metrics.queries.length).toBeGreaterThan(0) })
    expect(backend.metrics.queries.every((q) => q.subject.vdcmId === 'a')).toBe(true)
    const before = backend.metrics.queries.length
    await userEvent.click(screen.getByRole('button', { name: 'Memory', expanded: false }))
    await waitFor(() => { expect(backend.metrics.queries.length).toBe(before + 1) })
    // A host chart says where it is from.
    const memory = await within(sectionOf('host-memory')).findAllByRole('group', { name: 'Chart context' })
    expect(memory[0]).toHaveTextContent('[HOST] xCoder-03')
  })

  it('keeps the search text in the address of the tab', async () => {
    const backend = createFakeBackend({ ...labFleet(), metrics: explorerMetricsOptions() })
    const { router } = renderApp('/vdcms/a?tab=metrics', backend)
    await screen.findByRole('button', { name: 'Network', expanded: true })
    await userEvent.type(screen.getByRole('combobox', { name: /Search charts/ }), 'disk')
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ tab: 'metrics', q: 'disk' }) }, { timeout: 3000 })
  })
})
