import type { SocketLike } from '@/live/liveClient'

/**
 * A WebSocket the test drives by hand: nothing connects by itself. `FakeWebSocket.instances` lists every
 * socket the code under test created, in order. Installed as the global WebSocket by test/setup.ts, so a
 * component that opens the live feed in any test stays "polling" until a test opens the socket.
 */
export class FakeWebSocket implements SocketLike {
  static instances: FakeWebSocket[] = []
  static reset(): void {
    FakeWebSocket.instances = []
  }
  static get last(): FakeWebSocket {
    const ws = FakeWebSocket.instances.at(-1)
    if (!ws) throw new Error('no FakeWebSocket was created')
    return ws
  }

  onopen: ((ev: unknown) => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  onclose: ((ev: { code: number }) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  sent: Record<string, unknown>[] = []
  closed: { code?: number; reason?: string } | null = null

  constructor(readonly url: string) {
    FakeWebSocket.instances.push(this)
  }

  send(data: string): void {
    this.sent.push(JSON.parse(data) as Record<string, unknown>)
  }

  close(code?: number, reason?: string): void {
    this.closed = { code, reason }
    // Like a browser, closing from our side ends in a close event.
    queueMicrotask(() => this.onclose?.({ code: code ?? 1005 }))
  }

  /** The socket connects. */
  open(): void {
    this.onopen?.({})
  }

  /** The server sends a frame. */
  receive(frame: Record<string, unknown>): void {
    this.onmessage?.({ data: JSON.stringify(frame) })
  }

  /** The connection is lost (the server went away: 1006) or the server closes it. */
  drop(code = 1006): void {
    this.onclose?.({ code })
  }

  /** Server side of a successful handshake: hello, then the answer to the client's resume. */
  handshake(seq = 100, pingInterval = 20): void {
    this.open()
    this.receive({ op: 'hello', seq, pingInterval })
    this.receive({ op: 'resumed', seq })
  }

  get subscribed(): string[] {
    return this.sent.filter((m) => m.op === 'subscribe').map((m) => String(m.topic))
  }

  get resumes(): number[] {
    return this.sent.filter((m) => m.op === 'resume').map((m) => Number(m.lastSeq))
  }
}
