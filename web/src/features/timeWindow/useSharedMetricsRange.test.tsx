import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import { RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { rangeKey } from '@/api/metrics'
import { createQueryClient } from '@/api/queryClient'
import { retainSearchParams } from '@tanstack/react-router'
import { useSharedMetricsRange } from './useSharedMetricsRange'

const NOW = new Date('2026-11-07T10:00:00Z')

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(NOW)
})
afterEach(() => {
  vi.useRealTimers()
  sessionStorage.clear()
})

/** A bare router at /services/s1 (path matters: the Metrics tab has the 31 day maximum). */
async function mountHook(url: string) {
  const queryClient = createQueryClient(() => undefined)
  const result: { current: ReturnType<typeof useSharedMetricsRange> | undefined } = { current: undefined }
  function Probe() {
    result.current = useSharedMetricsRange()
    return <p>probe</p>
  }
  const root = createRootRoute({ component: Outlet, search: { middlewares: [retainSearchParams<{ from?: string; to?: string }>(['from', 'to'])] } })
  const page = createRoute({ getParentRoute: () => root, path: '/services/$id', component: Probe, validateSearch: (s: Record<string, unknown>) => ({ ...(typeof s.tab === 'string' && { tab: s.tab }) }) })
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [url] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await screen.findByText('probe')
  return { result, router }
}

describe('useSharedMetricsRange', () => {
  it('shows the Metrics default (1 h, same query key as before) when the URL has no window', async () => {
    const { result } = await mountHook('/services/s1?tab=metrics')
    expect(result.current?.range).toEqual({ kind: 'preset', id: '1h', seconds: 3600 })
    expect(rangeKey(result.current?.range as never)).toBe('preset:1h')
  })

  it('reads a live window as a preset with any number of seconds', async () => {
    const { result } = await mountHook('/services/s1?tab=metrics&from=now-3h')
    expect(result.current?.range).toEqual({ kind: 'preset', id: 'now-3h', seconds: 10_800 })
    expect(rangeKey(result.current?.range as never)).toBe('preset:now-3h')
  })

  it('reads a frozen window as a custom range in unix seconds', async () => {
    const { result } = await mountHook('/services/s1?tab=metrics&from=2026-11-07T08:00:00Z&to=2026-11-07T09:00:00Z')
    expect(result.current?.range).toEqual({ kind: 'custom', from: Date.parse('2026-11-07T08:00:00Z') / 1000, to: Date.parse('2026-11-07T09:00:00Z') / 1000 })
  })

  it('cuts a longer window to the 31 days the API accepts, keeping the newest end', async () => {
    const live = await mountHook('/services/s1?tab=metrics&from=now-90d')
    expect(live.result.current?.range).toEqual({ kind: 'preset', id: 'now-31d', seconds: 31 * 86_400 })
    const frozen = await mountHook('/services/s1?tab=metrics&from=2026-08-01T00:00:00Z&to=2026-11-01T00:00:00Z')
    const range = frozen.result.current?.range
    expect(range).toMatchObject({ kind: 'custom', to: Date.parse('2026-11-01T00:00:00Z') / 1000 })
    expect(range?.kind === 'custom' && range.to - range.from).toBe(31 * 86_400)
  })

  it('setRange writes the window to the URL: a preset live, a custom range frozen and pushed', async () => {
    const { result, router } = await mountHook('/services/s1?tab=metrics')
    act(() => {
      result.current?.setRange({ kind: 'preset', id: '6h', seconds: 6 * 3600 })
    })
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ tab: 'metrics', from: 'now-6h' }) })
    const before = router.history.length
    act(() => {
      result.current?.setRange({ kind: 'custom', from: Date.parse('2026-11-07T08:00:00Z') / 1000, to: Date.parse('2026-11-07T08:30:00Z') / 1000 })
    })
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ from: '2026-11-07T08:00:00Z', to: '2026-11-07T08:30:00Z' }) })
    expect(router.history.length).toBe(before + 1)
    expect(result.current?.range).toMatchObject({ kind: 'custom' })
  })

  it('refuses a range the pages cannot show instead of writing it', async () => {
    const { result, router } = await mountHook('/services/s1?tab=metrics')
    act(() => {
      result.current?.setRange({ kind: 'custom', from: 100, to: 120 }) // 20 s
    })
    await new Promise((r) => setTimeout(r, 50))
    expect(router.state.location.search).toEqual({ tab: 'metrics' })
  })
})

describe('without a router (a panel rendered on its own)', () => {
  it('falls back to local state with the Metrics default', () => {
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={createQueryClient(() => undefined)}>{children}</QueryClientProvider>
    const { result } = renderHook(() => useSharedMetricsRange(), { wrapper })
    expect(result.current.range).toEqual({ kind: 'preset', id: '1h', seconds: 3600 })
    act(() => {
      result.current.setRange({ kind: 'preset', id: '24h', seconds: 86_400 })
    })
    expect(result.current.range).toEqual({ kind: 'preset', id: '24h', seconds: 86_400 })
  })
})
