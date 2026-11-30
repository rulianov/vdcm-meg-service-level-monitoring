import { useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { fetchThumbnail, ThumbError, type ThumbFrame } from '@/api/thumbnails'

export interface ThumbFailure {
  status: number
  code: string | undefined
  message: string
}

export interface ThumbState {
  /** `idle`: nothing asked yet (paused, hidden or off screen). */
  phase: 'idle' | 'loading' | 'ok' | 'error'
  /** The latest picture. It stays on screen while the next one is fetched and after a failure. */
  frame: ThumbFrame | undefined
  error: ThumbFailure | undefined
  /** A request is in flight. */
  busy: boolean
  /** When the next automatic refresh is due (ms since the epoch); undefined while paused or idle. */
  nextAt: number | undefined
}

const IDLE: ThumbState = { phase: 'idle', frame: undefined, error: undefined, busy: false, nextAt: undefined }

/** After a failure the vDCM is asked again no sooner than this; a busy device sooner. */
const RETRY_MS = 15_000
const BUSY_RETRY_MS = 5_000

interface Options {
  serviceId: string
  positionId: string
  /** False for a position the server says has no picture: nothing is requested. */
  supported: boolean
  intervalMs: number
  /** A number that grows when the page asks for every tile to be captured again ("Refresh all"). */
  refreshToken?: number
  /** False while paused, off screen or in a hidden tab: nothing is requested and nothing is scheduled. */
  active: boolean
}

/**
 * Keeps one tile's picture current: fetches when the tile becomes active, then again every `intervalMs`, and stops
 * the moment it is not active. The previous picture stays until the next arrives. `refresh()` asks for a new capture
 * now.
 */
export function useThumbnail({ serviceId, positionId, supported, intervalMs, active, refreshToken = 0 }: Options) {
  const [state, setState] = useState<ThumbState>(IDLE)
  const [kick, setKick] = useState(0)
  const forced = useRef(false)
  const frameRef = useRef<ThumbFrame | undefined>(undefined)
  const lastAt = useRef(0)
  const seenToken = useRef(refreshToken)

  useEffect(() => {
    if (seenToken.current !== refreshToken) {
      seenToken.current = refreshToken
      forced.current = true
    }
    // A manual refresh fetches once even while paused; only an active tile keeps going.
    if (!supported || (!active && !forced.current)) return
    const auto = active
    let stopped = false
    let timer: number | undefined
    const ctrl = new AbortController()

    const schedule = (ms: number) => {
      if (!auto) return
      setState((s) => ({ ...s, nextAt: Date.now() + ms }))
      timer = window.setTimeout(() => void run(false), ms)
    }
    const run = async (fresh: boolean) => {
      setState((s) => ({ ...s, busy: true, phase: s.frame ? s.phase : 'loading', nextAt: undefined }))
      try {
        const frame = await fetchThumbnail(serviceId, positionId, { fresh, signal: ctrl.signal })
        if (stopped) {
          URL.revokeObjectURL(frame.url)
          setState((s) => ({ ...s, busy: false }))
          return
        }
        if (frameRef.current) URL.revokeObjectURL(frameRef.current.url)
        frameRef.current = frame
        lastAt.current = Date.now()
        setState({ phase: 'ok', frame, error: undefined, busy: false, nextAt: undefined })
        schedule(intervalMs)
      } catch (e) {
        if (stopped) {
          // Cancelled because the tile was paused, hidden or left: nothing is in flight any more.
          setState((s) => ({ ...s, busy: false }))
          return
        }
        const failure: ThumbFailure =
          e instanceof ThumbError
            ? { status: e.status, code: e.code, message: e.message }
            : { status: 0, code: undefined, message: e instanceof Error ? e.message : 'The picture could not be loaded.' }
        lastAt.current = Date.now()
        setState((s) => ({ ...s, phase: 'error', error: failure, busy: false }))
        schedule(Math.max(intervalMs, failure.code === 'busy' ? BUSY_RETRY_MS : RETRY_MS))
      }
    }

    // A tile that comes back into view shows what it has and fetches only once the picture is due.
    const wait = forced.current ? 0 : Math.max(0, lastAt.current + intervalMs - Date.now())
    const fresh = forced.current
    forced.current = false
    timer = window.setTimeout(() => void run(fresh), wait)
    return () => {
      stopped = true
      ctrl.abort()
      window.clearTimeout(timer)
    }
  }, [serviceId, positionId, supported, active, intervalMs, kick, refreshToken])

  // The object URL of the last picture goes when the tile goes.
  useEffect(
    () => () => {
      if (frameRef.current) URL.revokeObjectURL(frameRef.current.url)
    },
    [],
  )

  const refresh = useCallback(() => {
    forced.current = true
    setKick((k) => k + 1)
  }, [])

  return { state: supported ? state : IDLE, refresh }
}

/** True while the browser tab is visible. */
export function useDocumentVisible(): boolean {
  const [visible, setVisible] = useState(() => document.visibilityState !== 'hidden')
  useEffect(() => {
    const on = () => { setVisible(document.visibilityState !== 'hidden') }
    document.addEventListener('visibilitychange', on)
    return () => { document.removeEventListener('visibilitychange', on) }
  }, [])
  return visible
}

/** True while the element is on screen or close to it. Without IntersectionObserver (old browsers, tests) it is always true. */
export function useInView(ref: RefObject<Element | null>): boolean {
  const [inView, setInView] = useState(typeof IntersectionObserver === 'undefined')
  useEffect(() => {
    const el = ref.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver((entries) => {
      for (const e of entries) setInView(e.isIntersecting)
    }, { rootMargin: '200px' })
    io.observe(el)
    return () => { io.disconnect() }
  }, [ref])
  return inView
}
