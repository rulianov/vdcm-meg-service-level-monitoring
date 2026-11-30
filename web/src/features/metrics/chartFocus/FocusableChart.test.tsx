import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { useState } from 'react'
import { ChartFocusContext, ExpandButton, useChartFocus, type ChartFocusValue } from './context'
import { FocusableChart } from './FocusableChart'

/** A chart stand-in: a heading, its Expand button, and a note that says which copy it is (page or focus view). */
function Probe({ label = 'Bitrate' }: { label?: string }) {
  const focus = useChartFocus()
  const own = useState<Record<string, boolean>>({})
  const [hidden, setHidden] = focus?.legend ?? own
  return (
    <section aria-label={label} data-copy={focus?.focused ? 'focus' : 'page'}>
      <h4>{label}</h4>
      <ExpandButton />
      <button
        type="button"
        onClick={() => {
          setHidden((h) => ({ ...h, a: !h.a }))
        }}
      >
        Toggle line A
      </button>
      <span data-testid="line-a">{hidden.a ? 'hidden' : 'shown'}</span>
      <span data-testid="height">{String(focus?.height ?? 0)}</span>
    </section>
  )
}

const SUBJECT = { kind: 'service', id: 's1' } as const

/** The wrapper without a router: the state is local, and there is no address to link to. */
describe('FocusableChart without a router', () => {
  it('has an Expand button named after the chart, with a tooltip, reachable by keyboard', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    const button = screen.getByRole('button', { name: 'Expand Bitrate' })
    expect(button).toHaveAttribute('title', expect.stringMatching(/Expand/))
    expect(button.tagName).toBe('BUTTON')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await userEvent.tab()
    // The first stop in the chart is its Expand button (the probe puts it first).
    expect(button).toHaveFocus()
  })

  it('opens a dialog named by the chart with a second copy of it, marked as the focus view, taller than the page copy', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    const dialog = await screen.findByRole('dialog', { name: 'Bitrate' })
    const copy = within(dialog).getByRole('region', { name: 'Bitrate' })
    expect(copy).toHaveAttribute('data-copy', 'focus')
    // The page copy is still there behind it, and only it has the Expand button.
    expect(document.querySelectorAll('[data-copy="page"]')).toHaveLength(1)
    expect(within(dialog).queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
    // The plot height of the focus view follows the window.
    expect(Number(within(dialog).getByTestId('height').textContent)).toBe(window.innerHeight - 250)
  })

  it('is the whole window on a phone and nearly all of it above that, over a scrim, and says how to leave it', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    const dialog = await screen.findByRole('dialog', { name: 'Bitrate' })
    expect(dialog).toHaveClass('inset-0', 'sm:inset-4', 'sm:rounded-card')
    expect(dialog).toHaveAccessibleDescription(/Esc closes it/)
    expect(document.querySelector('.bg-scrim')).not.toBeNull()
    // The close button names its key.
    expect(within(dialog).getByRole('button', { name: 'Close' })).toHaveAttribute('title', 'Close (Esc)')
  })

  it('closes with Esc and puts the focus back on the Expand button', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    const expand = screen.getByRole('button', { name: 'Expand Bitrate' })
    await userEvent.click(expand)
    await screen.findByRole('dialog')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(expand).toHaveFocus() })
  })

  it('closes with the Close button and puts the focus back', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Expand Bitrate' })).toHaveFocus() })
  })

  it('keeps the focus inside the dialog while it is open, and makes the page behind it inert', async () => {
    render(
      <>
        <button type="button">Outside</button>
        <FocusableChart id="c1" title="Bitrate">
          <Probe />
        </FocusableChart>
      </>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    const dialog = await screen.findByRole('dialog')
    for (let i = 0; i < 6; i++) {
      await userEvent.tab()
      expect(dialog.contains(document.activeElement)).toBe(true)
    }
    expect(screen.queryByRole('button', { name: 'Outside' })).not.toBeInTheDocument() // hidden from assistive technology behind the modal
  })

  it('shares the hidden lines between the copy in the page and the focus view', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate">
        <Probe />
      </FocusableChart>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Toggle line A' }))
    expect(within(dialog).getByTestId('line-a')).toHaveTextContent('hidden')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(screen.getByTestId('line-a')).toHaveTextContent('hidden')
  })

  it('has no "Open in new tab" link without a router, whatever the subject', async () => {
    render(
      <FocusableChart id="c1" title="Bitrate" subject={SUBJECT}>
        <Probe />
      </FocusableChart>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Bitrate' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).queryByRole('link')).not.toBeInTheDocument()
  })

  it('draws a chart that is already in the focus view as it is: no second overlay, no Expand button', () => {
    const inFocus: ChartFocusValue = { focused: true, height: 400, title: 'Bitrate' }
    render(
      <ChartFocusContext.Provider value={inFocus}>
        <FocusableChart id="c1" title="Bitrate">
          <Probe />
        </FocusableChart>
      </ChartFocusContext.Provider>,
    )
    expect(screen.getByRole('region', { name: 'Bitrate' })).toHaveAttribute('data-copy', 'focus')
    expect(screen.queryByRole('button', { name: /Expand/ })).not.toBeInTheDocument()
  })

  it('opens only the chart that was asked for when there are several', async () => {
    render(
      <>
        <FocusableChart id="c1" title="Bitrate">
          <Probe label="Bitrate" />
        </FocusableChart>
        <FocusableChart id="c2" title="Latency">
          <Probe label="Latency" />
        </FocusableChart>
      </>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Expand Latency' }))
    const dialog = await screen.findByRole('dialog', { name: 'Latency' })
    expect(within(dialog).getByRole('region', { name: 'Latency' })).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })
})

/** The wrapper in a router: the focus state is the address, so Back closes it and a reload brings it back. */
describe('FocusableChart in a router', () => {
  function mount(url: string, subject: typeof SUBJECT | null = SUBJECT, extra: { range?: Parameters<typeof FocusableChart>[0]['range'] } = {}) {
    const root = createRootRoute({
      validateSearch: (search: Record<string, unknown>) => search,
      component: () => (
        <FocusableChart id="panel:ts-cc-bitrate" title="Input TS Bitrates" subject={subject ?? undefined} range={extra.range}>
          <Probe label="Input TS Bitrates" />
        </FocusableChart>
      ),
    })
    const chartPage = createRoute({ getParentRoute: () => root, path: '/chart/$kind/$id/$chartId', component: () => <p>the page of a chart</p> })
    const router = createRouter({ routeTree: root.addChildren([chartPage]), history: createMemoryHistory({ initialEntries: [url] }) })
    render(<RouterProvider router={router} />)
    return router
  }
  const search = (router: ReturnType<typeof mount>) => router.state.location.search as Record<string, unknown>

  it('puts the chart in the address when it opens (a new entry), and takes it out when it closes', async () => {
    const router = mount('/')
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    await screen.findByRole('dialog', { name: 'Input TS Bitrates' })
    expect(search(router).focus).toBe('panel:ts-cc-bitrate')
    expect(router.history.length).toBe(2)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(router).focus).toBeUndefined()
    // Closing went back over the entry that opening pushed: nothing is left to go forward to.
    expect(router.history.canGoBack()).toBe(false)
  })

  it('is closed by the browser Back button, and opened again by Forward', async () => {
    const router = mount('/')
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    await screen.findByRole('dialog')
    act(() => {
      router.history.back()
    })
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(router).focus).toBeUndefined()
    act(() => {
      router.history.forward()
    })
    expect(await screen.findByRole('dialog', { name: 'Input TS Bitrates' })).toBeInTheDocument()
  })

  it('opens at once for an address that carries the chart (a reload, a shared link), and Close then only removes it from the address', async () => {
    const router = mount('/?focus=panel%3Ats-cc-bitrate')
    expect(await screen.findByRole('dialog', { name: 'Input TS Bitrates' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(router).focus).toBeUndefined()
    // The entry was replaced, not pushed: the page the link opened is still the only one.
    expect(router.history.length).toBe(1)
    expect(screen.getByRole('button', { name: 'Expand Input TS Bitrates' })).toBeInTheDocument()
  })

  it('does not open for an address that names another chart', async () => {
    mount('/?focus=panel%3Aother')
    await screen.findByRole('button', { name: 'Expand Input TS Bitrates' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('removes only the focus from the address when the reader has moved on in the focus view (a zoom pushed an entry)', async () => {
    const router = mount('/?from=now-6h')
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    await screen.findByRole('dialog')
    // A drag-zoom in the focus view pushes the zoomed window; Back would undo that, so Close must not use it.
    await act(async () => {
      await router.navigate({ to: '.', search: (prev: Record<string, unknown>) => ({ ...prev, from: '2026-11-17T08:00:00Z', to: '2026-11-17T09:00:00Z' }) })
    })
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(search(router)).toMatchObject({ from: '2026-11-17T08:00:00Z', to: '2026-11-17T09:00:00Z' })
    expect(search(router).focus).toBeUndefined()
  })

  it('offers "Open in new tab": a link to the page of the chart, for this subject, in a new tab that cannot reach back', async () => {
    mount('/')
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    const link = within(await screen.findByRole('dialog')).getByRole('link', { name: 'Open in new tab' })
    expect(link).toHaveAttribute('href', '/chart/service/s1/panel%3Ats-cc-bitrate')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', expect.stringContaining('noopener'))
  })

  it('carries the tab, the alarm marker and a range of its own in the link', async () => {
    mount('/?tab=health&at=2026-11-17T08%3A00%3A00Z&alarm=a1', { kind: 'service', id: 's1' }, { range: { kind: 'preset', id: '6h', seconds: 6 * 3600 } })
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    const link = within(await screen.findByRole('dialog')).getByRole('link', { name: 'Open in new tab' })
    const href = new URL(link.getAttribute('href') ?? '', 'http://x')
    expect(href.pathname).toBe('/chart/service/s1/panel%3Ats-cc-bitrate')
    expect(Object.fromEntries(href.searchParams)).toEqual({ from: 'now-6h', tab: 'health', at: '2026-11-17T08:00:00Z', alarm: 'a1' })
  })

  it('names a frozen range as instants in the link', async () => {
    mount('/', SUBJECT, { range: { kind: 'custom', from: 1_794_000_000, to: 1_794_003_600 } })
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    const link = within(await screen.findByRole('dialog')).getByRole('link', { name: 'Open in new tab' })
    const params = new URL(link.getAttribute('href') ?? '', 'http://x').searchParams
    expect(Date.parse(params.get('from') ?? '')).toBe(1_794_000_000_000)
    expect(Date.parse(params.get('to') ?? '')).toBe(1_794_003_600_000)
  })

  it('has no link when the chart does not say whose it is', async () => {
    mount('/', null)
    await userEvent.click(await screen.findByRole('button', { name: 'Expand Input TS Bitrates' }))
    expect(within(await screen.findByRole('dialog')).queryByRole('link')).not.toBeInTheDocument()
  })
})
