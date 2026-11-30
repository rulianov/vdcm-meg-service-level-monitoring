import { QueryClientProvider, useQuery, type QueryClient } from '@tanstack/react-query'
import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { createQueryClient } from '@/api/queryClient'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { FakeWebSocket } from '@/test/fakeWebSocket'
import { renderApp } from '@/test/renderApp'
import { SAFETY_NET_MS } from './polling'
import { getLiveStatus, setLiveStatus } from './liveStatus'
import { liveUrl, useLiveFeed } from './useLiveFeed'

afterEach(() => {
  setLiveStatus('polling')
  vi.unstubAllGlobals()
})

function wrapperFor(client: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>
  }
}

/** A query like the lists: polls every 15 s, counts its fetches. */
function Probe({ queryKey, hit }: { queryKey: string[]; hit: (name: string) => number }) {
  const name = queryKey.join('/')
  useQuery({
    queryKey,
    queryFn: () => Promise.resolve(hit(name)),
    refetchInterval: 15_000,
  })
  return null
}

function Feed() {
  useLiveFeed()
  return null
}

function mount(keys: string[][]) {
  const calls: Record<string, number> = {}
  const hit = (name: string) => (calls[name] = (calls[name] ?? 0) + 1)
  const client = createQueryClient(() => undefined)
  render(
    <QueryClientProvider client={client}>
      <Feed />
      {keys.map((k) => (
        <Probe key={k.join('/')} queryKey={k} hit={hit} />
      ))}
    </QueryClientProvider>,
  )
  return { calls, client }
}

describe('liveUrl', () => {
  it('uses ws on http and wss on https, on the host that served the page', () => {
    expect(liveUrl({ protocol: 'http:', host: 'monitor.lab:8080' })).toBe('ws://monitor.lab:8080/api/v1/ws')
    expect(liveUrl({ protocol: 'https:', host: 'monitor.example.com' })).toBe('wss://monitor.example.com/api/v1/ws')
  })
})

describe('useLiveFeed', () => {
  it('opens one socket, goes live after the handshake and back to polling when unmounted', async () => {
    const client = createQueryClient(() => undefined)
    const { unmount } = renderHook(() => { useLiveFeed() }, { wrapper: wrapperFor(client) })
    expect(FakeWebSocket.instances).toHaveLength(1)
    expect(FakeWebSocket.last.url).toMatch(/^ws:\/\/.*\/api\/v1\/ws$/)
    expect(getLiveStatus()).toBe('polling')
    act(() => { FakeWebSocket.last.handshake() })
    expect(getLiveStatus()).toBe('live')
    const ws = FakeWebSocket.last
    unmount()
    expect(ws.closed?.code).toBe(1000)
    expect(getLiveStatus()).toBe('polling')
    await Promise.resolve()
  })

  it('refetches the affected lists once for a burst of events, and nothing else', async () => {
    const { calls } = mount([['alarms', 'list'], ['incidents', 'list'], ['metrics', 'range']])
    await waitFor(() => { expect(calls['alarms/list']).toBe(1) })
    act(() => { FakeWebSocket.last.handshake() })
    act(() => {
      for (let i = 0; i < 20; i++) {
        FakeWebSocket.last.receive({ op: 'event', seq: 101 + i, topic: 'alarms', type: 'alarm.opened', at: '', data: {} })
      }
    })
    expect(calls['alarms/list']).toBe(1) // debounced
    await waitFor(() => { expect(calls['alarms/list']).toBe(2) })
    await waitFor(() => { expect(calls['incidents/list']).toBe(1) }) // an alarm event does not refresh incidents
    expect(calls['metrics/range']).toBe(1)
    expect(calls['alarms/list']).toBe(2) // one refetch for 20 events
  })

  it('a resync refetches everything on screen, including what events do not cover', async () => {
    const { calls } = mount([['alarms', 'list'], ['metrics', 'range']])
    await waitFor(() => { expect(calls['metrics/range']).toBe(1) })
    act(() => { FakeWebSocket.last.open(); FakeWebSocket.last.receive({ op: 'hello', seq: 5 }); FakeWebSocket.last.receive({ op: 'resync', reason: 'gap' }) })
    await waitFor(() => { expect(calls['alarms/list']).toBe(2) })
    await waitFor(() => { expect(calls['metrics/range']).toBe(2) })
    expect(getLiveStatus()).toBe('live')
  })

  it('polls slowly while live and fast again, at once, when the socket drops', async () => {
    const { calls, client } = mount([['alarms', 'list'], ['metrics', 'range']])
    await waitFor(() => { expect(calls['alarms/list']).toBe(1) })
    const intervalOf = (key: string[]) => {
      const query = client.getQueryCache().find({ queryKey: key })
      const ri = query?.observers[0]?.options.refetchInterval
      return typeof ri === 'function' && query ? ri(query) : ri
    }
    expect(intervalOf(['alarms', 'list'])).toBe(15_000)

    act(() => { FakeWebSocket.last.handshake() })
    expect(intervalOf(['alarms', 'list'])).toBe(SAFETY_NET_MS)
    expect(intervalOf(['metrics', 'range'])).toBe(15_000) // not announced by events: unchanged

    act(() => { FakeWebSocket.last.drop(1006) })
    expect(getLiveStatus()).toBe('reconnecting')
    expect(intervalOf(['alarms', 'list'])).toBe(15_000)
    await waitFor(() => { expect(calls['alarms/list']).toBe(2) }) // refetched right away, not after the old 60 s timer
    expect(calls['metrics/range']).toBe(1)
  })
})

describe('header indicator', () => {
  it('shows Polling, then Live, then Reconnecting… from the real socket state', async () => {
    renderApp('/', createFakeBackend())
    const status = () => document.querySelector('[data-status]')?.getAttribute('data-status')
    await waitFor(() => { expect(status()).toBe('polling') })
    await waitFor(() => { expect(FakeWebSocket.instances.length).toBeGreaterThan(0) })

    act(() => { FakeWebSocket.last.handshake() })
    await waitFor(() => { expect(status()).toBe('live') })
    expect(screen.getAllByText('Live').length).toBeGreaterThan(0)

    act(() => { FakeWebSocket.last.drop(1006) })
    await waitFor(() => { expect(status()).toBe('reconnecting') })
    expect(screen.getAllByText('Reconnecting…').length).toBeGreaterThan(0)
  }, 20_000)
})
