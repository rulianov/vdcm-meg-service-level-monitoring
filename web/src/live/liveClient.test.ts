import { FakeWebSocket } from '@/test/fakeWebSocket'
import type { LiveStatus } from '@/components/ui/LiveIndicator'
import { LiveClient, type LiveEvent } from './liveClient'

function setup(extra: Partial<ConstructorParameters<typeof LiveClient>[0]> = {}) {
  const events: LiveEvent[] = []
  const resyncs: string[] = []
  const statuses: LiveStatus[] = []
  const client = new LiveClient({
    url: 'ws://monitor.test/api/v1/ws',
    onEvent: (e) => events.push(e),
    onResync: (r) => resyncs.push(r),
    onStatus: (s) => statuses.push(s),
    createSocket: (url) => new FakeWebSocket(url),
    random: () => 0, // the shortest delay of the jitter range: half the ceiling
    ...extra,
  })
  return { client, events, resyncs, statuses }
}

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

describe('LiveClient handshake', () => {
  it('stays "polling" until the server has answered the resume', () => {
    const { client, statuses } = setup()
    client.start()
    expect(client.status).toBe('polling')
    FakeWebSocket.last.open()
    FakeWebSocket.last.receive({ op: 'hello', seq: 100, pingInterval: 20 })
    expect(client.status).toBe('polling')
    FakeWebSocket.last.receive({ op: 'resumed', seq: 100 })
    expect(client.status).toBe('live')
    expect(statuses).toEqual(['live'])
  })

  it('subscribes to the topics and resumes from the hello seq on the first connection', () => {
    const { client } = setup()
    client.start()
    const ws = FakeWebSocket.last
    ws.open()
    ws.receive({ op: 'hello', seq: 100 })
    expect(ws.url).toBe('ws://monitor.test/api/v1/ws')
    expect(ws.subscribed).toEqual(['alarms', 'services', 'incidents', 'vdcms'])
    expect(ws.resumes).toEqual([100])
    // subscriptions go first so that the replay is filtered by them
    expect(ws.sent.findIndex((m) => m.op === 'resume')).toBeGreaterThan(ws.sent.findLastIndex((m) => m.op === 'subscribe'))
  })

  it('drops a connection that never completes the handshake', () => {
    const { client } = setup({ handshakeTimeoutMs: 5000 })
    client.start()
    FakeWebSocket.last.open()
    vi.advanceTimersByTime(5001)
    expect(FakeWebSocket.last.closed?.code).toBe(4000)
  })
})

describe('LiveClient events', () => {
  it('delivers events and tracks the newest seq, including the one of pings', () => {
    const { client, events } = setup()
    client.start()
    FakeWebSocket.last.handshake(100)
    FakeWebSocket.last.receive({ op: 'event', seq: 101, topic: 'alarms', type: 'alarm.opened', at: '2026-11-06T12:00:00Z', data: { id: 'a1' } })
    FakeWebSocket.last.receive({ op: 'ping', seq: 150 })
    expect(events).toEqual([{ seq: 101, topic: 'alarms', type: 'alarm.opened', at: '2026-11-06T12:00:00Z', data: { id: 'a1' } }])

    FakeWebSocket.last.drop(1006)
    vi.advanceTimersByTime(500) // half of the 1 s base delay
    const next = FakeWebSocket.last
    expect(FakeWebSocket.instances).toHaveLength(2)
    next.open()
    next.receive({ op: 'hello', seq: 400 })
    expect(next.resumes).toEqual([150]) // where this client was, not where the server is
    next.receive({ op: 'resumed', seq: 400 })
    expect(client.status).toBe('live')
  })

  it('ignores malformed frames, unknown ops and binary data', () => {
    const { client, events } = setup()
    client.start()
    FakeWebSocket.last.handshake()
    FakeWebSocket.last.onmessage?.({ data: 'not json' })
    FakeWebSocket.last.onmessage?.({ data: new ArrayBuffer(4) })
    FakeWebSocket.last.receive({ op: 'something-new' })
    expect(events).toEqual([])
    expect(client.status).toBe('live')
  })

  it('reports a resync answer to the resume and is live afterwards', () => {
    const { client, resyncs } = setup()
    client.start()
    const ws = FakeWebSocket.last
    ws.open()
    ws.receive({ op: 'hello', seq: 100 })
    ws.receive({ op: 'resync', reason: 'gap' })
    expect(resyncs).toEqual(['gap'])
    expect(client.status).toBe('live')
  })

  it('treats the feed.resync event as a resync, not as a change', () => {
    const { client, events, resyncs } = setup()
    client.start()
    FakeWebSocket.last.handshake(100)
    FakeWebSocket.last.receive({ op: 'event', seq: 101, topic: 'feed', type: 'feed.resync', at: '' })
    expect(resyncs).toEqual(['feed'])
    expect(events).toEqual([])
    expect(client.status).toBe('live')
  })

  it('reports a resync from a live connection (slow consumer) and starts over at the next hello', () => {
    const { client, resyncs } = setup()
    client.start()
    FakeWebSocket.last.handshake(100)
    FakeWebSocket.last.receive({ op: 'event', seq: 120, topic: 'alarms', type: 'alarm.updated' })
    FakeWebSocket.last.receive({ op: 'resync', reason: 'slow' })
    FakeWebSocket.last.drop(1013)
    vi.advanceTimersByTime(500)
    const next = FakeWebSocket.last
    next.open()
    next.receive({ op: 'hello', seq: 300 })
    expect(resyncs).toEqual(['slow'])
    expect(next.resumes).toEqual([300])
  })
})

describe('LiveClient reconnecting', () => {
  it('shows "reconnecting" after a drop, backs off with doubling delays and gives up to "polling" after 3 failures', () => {
    const { client, statuses } = setup()
    client.start()
    FakeWebSocket.last.handshake()
    FakeWebSocket.last.drop(1006)
    expect(client.status).toBe('reconnecting')

    // delays with random() = 0 are half the ceiling: 500 ms, 1 s, 2 s
    vi.advanceTimersByTime(499)
    expect(FakeWebSocket.instances).toHaveLength(1)
    vi.advanceTimersByTime(1)
    expect(FakeWebSocket.instances).toHaveLength(2)
    FakeWebSocket.last.drop(1006) // second failure
    expect(client.status).toBe('reconnecting')
    vi.advanceTimersByTime(999)
    expect(FakeWebSocket.instances).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(FakeWebSocket.instances).toHaveLength(3)
    FakeWebSocket.last.drop(1006) // third
    expect(client.status).toBe('polling')
    vi.advanceTimersByTime(2000)
    expect(FakeWebSocket.instances).toHaveLength(4) // it keeps trying in the background

    FakeWebSocket.last.handshake()
    expect(client.status).toBe('live')
    expect(statuses).toEqual(['live', 'reconnecting', 'polling', 'live'])
  })

  it('caps the delay and jitters it between half and the whole ceiling', () => {
    let r = 1
    const { client } = setup({ random: () => r, baseDelayMs: 1000, maxDelayMs: 4000, degradeAfter: 99 })
    client.start()
    FakeWebSocket.last.handshake()
    for (let i = 0; i < 6; i++) {
      FakeWebSocket.last.drop(1006)
      vi.advanceTimersByTime(4000)
    }
    // 6 failed attempts, each within the 4 s cap even with the maximum jitter (random = 1)
    expect(FakeWebSocket.instances).toHaveLength(7)
    r = 0
    FakeWebSocket.last.drop(1006)
    vi.advanceTimersByTime(1999)
    expect(FakeWebSocket.instances).toHaveLength(7)
    vi.advanceTimersByTime(1)
    expect(FakeWebSocket.instances).toHaveLength(8) // 4000 / 2
    expect(client.status).toBe('reconnecting')
  })

  it('never connected: stays "polling", also while it keeps retrying', () => {
    const { client, statuses } = setup()
    client.start()
    for (let i = 0; i < 6; i++) {
      FakeWebSocket.last.drop(1006)
      vi.advanceTimersByTime(30_000)
    }
    expect(FakeWebSocket.instances).toHaveLength(7) // it keeps trying, with a delay that stops growing
    expect(client.status).toBe('polling')
    expect(statuses).toEqual([]) // never changed from polling
  })

  it('treats a throwing WebSocket constructor like a failed attempt', () => {
    const { client } = setup({ createSocket: () => { throw new Error('blocked') } })
    expect(() => { client.start() }).not.toThrow()
    expect(client.status).toBe('polling')
  })

  it('does not reconnect after the server ended the session (1008)', () => {
    const { client } = setup()
    client.start()
    FakeWebSocket.last.handshake()
    FakeWebSocket.last.drop(1008)
    vi.advanceTimersByTime(120_000)
    expect(FakeWebSocket.instances).toHaveLength(1)
    expect(client.status).toBe('polling')
  })

  it('reconnects when the server falls silent for three ping intervals', () => {
    const { client } = setup()
    client.start()
    FakeWebSocket.last.handshake(100, 20)
    vi.advanceTimersByTime(59_000)
    expect(FakeWebSocket.last.closed).toBeNull()
    FakeWebSocket.last.receive({ op: 'ping', seq: 100 }) // any traffic resets the watchdog
    vi.advanceTimersByTime(59_000)
    expect(FakeWebSocket.last.closed).toBeNull()
    vi.advanceTimersByTime(2000)
    expect(FakeWebSocket.last.closed?.code).toBe(4001)
  })

  it('stop() closes the socket, cancels reconnecting and goes back to "polling"', () => {
    const { client } = setup()
    client.start()
    const ws = FakeWebSocket.last
    ws.handshake()
    client.stop()
    expect(ws.closed?.code).toBe(1000)
    expect(client.status).toBe('polling')
    vi.advanceTimersByTime(120_000)
    expect(FakeWebSocket.instances).toHaveLength(1)
  })
})
