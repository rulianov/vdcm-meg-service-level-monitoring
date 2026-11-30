import type { LiveStatus } from '@/components/ui/LiveIndicator'

/*
 * WebSocket client of the live feed (GET /api/v1/ws, API_SPEC §4). One instance serves the whole app.
 *
 * Handshake: the server sends `hello {seq}`; the client subscribes to its topics and sends
 * `resume {lastSeq}` (the seq it last saw, or the hello seq on the first connection, which closes the gap
 * between hello and the subscriptions). `resumed` means the missed events were replayed and the feed is live;
 * `resync` means the client must refetch what it shows.
 *
 * Status shown to the user, honestly:
 *   live          the socket is open and the resume was answered
 *   reconnecting  it was live and dropped; the first attempts to get it back are in progress
 *   polling       there is no live socket (never connected, refused, or several attempts failed): pages poll
 */

export interface LiveEvent {
  seq: number
  topic: string
  type: string
  at: string
  data?: unknown
}

/** The part of the browser WebSocket the client uses; tests supply a fake with this shape. */
export interface SocketLike {
  onopen: ((ev: unknown) => void) | null
  onmessage: ((ev: { data: unknown }) => void) | null
  onclose: ((ev: { code: number }) => void) | null
  onerror: ((ev: unknown) => void) | null
  send(data: string): void
  close(code?: number, reason?: string): void
}

export interface LiveClientOptions {
  url: string
  onEvent: (event: LiveEvent) => void
  /** The server cannot replay what was missed: refetch everything shown. */
  onResync: (reason: string) => void
  onStatus: (status: LiveStatus) => void
  topics?: readonly string[]
  createSocket?: (url: string) => SocketLike
  /** 0..1, for the jitter of the reconnect delay. */
  random?: () => number
  baseDelayMs?: number
  maxDelayMs?: number
  /** A connection that has not completed the handshake after this long is dropped. */
  handshakeTimeoutMs?: number
  /** Consecutive failed attempts after which "Reconnecting…" turns into "Polling". */
  degradeAfter?: number
}

/** Topics the app listens to: they cover what the cached lists and detail pages show. */
export const DEFAULT_TOPICS = ['alarms', 'services', 'incidents', 'vdcms'] as const

const POLICY_VIOLATION = 1008 // the server ended the session

interface ServerFrame {
  op?: string
  seq?: number
  topic?: string
  type?: string
  at?: string
  data?: unknown
  reason?: string
  pingInterval?: number
}

export class LiveClient {
  private ws: SocketLike | null = null
  private lastSeq: number | null = null
  private failures = 0
  private everLive = false
  private handshaken = false
  private stopped = true
  private current: LiveStatus = 'polling'
  private reconnectTimer: ReturnType<typeof setTimeout> | undefined
  private handshakeTimer: ReturnType<typeof setTimeout> | undefined
  private watchdog: ReturnType<typeof setTimeout> | undefined
  private silenceMs = 60_000

  constructor(private readonly opts: LiveClientOptions) {}

  get status(): LiveStatus {
    return this.current
  }

  start(): void {
    if (!this.stopped) return
    this.stopped = false
    this.connect()
  }

  stop(): void {
    this.stopped = true
    this.clearTimers()
    const ws = this.ws
    this.ws = null
    if (ws) {
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null
      ws.close(1000)
    }
    this.handshaken = false
    this.setStatus('polling')
  }

  private connect(): void {
    if (this.stopped) return
    let ws: SocketLike
    try {
      ws = this.opts.createSocket ? this.opts.createSocket(this.opts.url) : (new WebSocket(this.opts.url) as unknown as SocketLike)
    } catch {
      this.failed()
      return
    }
    this.ws = ws
    this.handshaken = false
    ws.onopen = () => {
      this.handshakeTimer = setTimeout(() => {
        ws.close(4000, 'handshake timeout')
      }, this.opts.handshakeTimeoutMs ?? 10_000)
    }
    ws.onmessage = (ev) => {
      this.heard()
      if (typeof ev.data !== 'string') return
      let frame: ServerFrame
      try {
        frame = JSON.parse(ev.data) as ServerFrame
      } catch {
        return
      }
      this.handle(ws, frame)
    }
    ws.onerror = () => undefined // a close always follows
    ws.onclose = (ev) => {
      if (this.ws !== ws) return
      this.ws = null
      this.clearTimers()
      this.handshaken = false
      if (ev.code === POLICY_VIOLATION) {
        // The session ended: nothing to reconnect with. The REST calls will report the 401.
        this.stopped = true
        this.setStatus('polling')
        return
      }
      this.failed()
    }
  }

  private handle(ws: SocketLike, f: ServerFrame): void {
    switch (f.op) {
      case 'hello': {
        const topics = this.opts.topics ?? DEFAULT_TOPICS
        topics.forEach((topic, i) => {
          ws.send(JSON.stringify({ op: 'subscribe', id: i + 1, topic }))
        })
        ws.send(JSON.stringify({ op: 'resume', lastSeq: this.lastSeq ?? f.seq ?? 0 }))
        if (typeof f.pingInterval === 'number' && f.pingInterval > 0) this.silenceMs = Math.max(f.pingInterval * 3000, 15_000)
        this.heard()
        return
      }
      case 'resumed':
        this.becameLive()
        return
      case 'resync':
        this.opts.onResync(f.reason ?? 'gap')
        // After a resync the position is the server's: restart from the next hello.
        this.lastSeq = null
        if (!this.handshaken) this.becameLive()
        return
      case 'event':
        if (typeof f.seq === 'number' && typeof f.type === 'string') {
          this.lastSeq = Math.max(this.lastSeq ?? 0, f.seq)
          if (f.type === 'feed.resync') {
            // A feed started publishing: what changed while none ran was never announced.
            this.opts.onResync('feed')
            return
          }
          this.opts.onEvent({ seq: f.seq, topic: f.topic ?? '', type: f.type, at: f.at ?? '', data: f.data })
        }
        return
      case 'ping':
        // Nothing relevant to this client happened up to seq: resuming from there is enough.
        if (typeof f.seq === 'number' && this.handshaken) this.lastSeq = Math.max(this.lastSeq ?? 0, f.seq)
        return
      default:
    }
  }

  private becameLive(): void {
    clearTimeout(this.handshakeTimer)
    this.handshaken = true
    this.everLive = true
    this.failures = 0
    this.setStatus('live')
  }

  /** Any frame proves the connection is alive; silence for several ping intervals does not. */
  private heard(): void {
    clearTimeout(this.watchdog)
    this.watchdog = setTimeout(() => {
      this.ws?.close(4001, 'no traffic')
    }, this.silenceMs)
  }

  private failed(): void {
    this.failures += 1
    this.setStatus(this.everLive && this.failures < (this.opts.degradeAfter ?? 3) ? 'reconnecting' : 'polling')
    if (this.stopped) return
    const base = this.opts.baseDelayMs ?? 1000
    const max = this.opts.maxDelayMs ?? 30_000
    const ceiling = Math.min(max, base * 2 ** (this.failures - 1))
    // Equal jitter: half fixed, half random, so a restarted server is not hit by every tab at once.
    const delay = ceiling / 2 + (this.opts.random ?? Math.random)() * (ceiling / 2)
    this.reconnectTimer = setTimeout(() => {
      this.connect()
    }, delay)
  }

  private clearTimers(): void {
    clearTimeout(this.reconnectTimer)
    clearTimeout(this.handshakeTimer)
    clearTimeout(this.watchdog)
  }

  private setStatus(next: LiveStatus): void {
    if (next === this.current) return
    this.current = next
    this.opts.onStatus(next)
  }
}
