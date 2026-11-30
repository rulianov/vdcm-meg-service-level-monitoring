import { useQuery } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useSyncExternalStore } from 'react'
import { sessionQuery } from '@/api/session'
import type { TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import {
  backToLiveSpec,
  clampWindow,
  makeAbsoluteSpec,
  shiftSpec,
  zoomOutSpec,
  type ClampResult,
} from '@/lib/timeWindow/ops'
import { calendarSpec, presetSpec, type RelativePresetId } from '@/lib/timeWindow/presets'
import {
  checkAbsolute,
  formatWindow,
  isLive,
  liveSpec,
  parseWindow,
  resolveSpec,
  specKey,
  type TimeSpec,
  type WindowParams,
} from '@/lib/timeWindow/spec'
import { rememberWindow, saveCurrentWindow } from '@/lib/timeWindow/storage'
import type { CalendarId } from '@/lib/timeWindow/zone'
import { pageTime, type TimeSupport } from './timeSupport'

/** How often a live window re-reads "now" (pages that poll do so on their own clock). */
const LIVE_TICK_MS = 30_000

type Router = ReturnType<typeof useRouter>

/** The parts of the location the window depends on, as one string so that a snapshot is stable between changes. */
function locationKey(router: Router | undefined): string {
  if (!router) return '[]'
  const { pathname, search } = router.state.location as { pathname: string; search: Record<string, unknown> }
  const text = (v: unknown) => (typeof v === 'string' ? v : undefined)
  return JSON.stringify([pathname, text(search.from) ?? null, text(search.to) ?? null, text(search.tab) ?? null])
}

/** The location the window lives in. Works without a router (a component rendered alone): then there is no window. */
export function useLocationParts(router: Router | undefined) {
  const subscribe = useCallback(
    (notify: () => void) => (router ? router.subscribe('onResolved', notify) : () => undefined),
    [router],
  )
  const key = useSyncExternalStore(
    subscribe,
    () => locationKey(router),
    () => '[]',
  )
  return useMemo(() => {
    const [pathname, from, to, tab] = JSON.parse(key) as [string?, string?, string?, string?]
    return { pathname: pathname ?? '', from: from ?? undefined, to: to ?? undefined, tab: tab ?? undefined }
  }, [key])
}

export interface TimeWindowActions {
  /** A preset that ends now: `'now-6h'` or a length in seconds. */
  setPreset: (preset: RelativePresetId | number) => void
  /** Today, Yesterday, This month, Last month in `zone`; fixed to instants. */
  setCalendar: (id: CalendarId, zone: TimeZoneMode) => boolean
  /**
   * A frozen window between two instants (ms). `push` (default true) adds a history entry, so Back undoes it; pass false to
   * replace the current one. Returns false, and changes nothing, for a window the pages cannot show (see checkAbsolute).
   */
  setAbsolute: (fromMs: number, toMs: number, opts?: { push?: boolean }) => boolean
  /** Any window, e.g. one from the list of previous windows or pasted text. */
  setWindow: (spec: TimeSpec, opts?: { push?: boolean }) => void
  /** Half a window back (-1) or forward (+1). Forward from a live window does nothing. */
  shift: (direction: -1 | 1) => void
  zoomOut: () => void
  /** A live window becomes the instants it shows now. */
  makeAbsolute: () => void
  /** A frozen window becomes a live one of the same length. */
  backToLive: () => void
  /** `makeAbsolute` for a live window, `backToLive` for a frozen one (the `t a` shortcut). */
  toggleAbsolute: () => void
  /** Release the window: pages use their own defaults again. */
  clear: () => void
}

function createWindowActions(router: Router | undefined, user: string): TimeWindowActions {
    // A navigation lands a moment after navigate() returns. Actions called in quick succession (a shortcut chord pressed
    // twice) must build on the window just chosen, not on the URL that is still the old one.
    let pending: { base: string; at: number; spec: TimeSpec | undefined } | null = null
    const PENDING_MS = 500

    const current = () => {
      if (!router) return undefined
      const { href, search } = router.state.location as { href: string; search: Record<string, unknown> }
      if (pending && pending.base === href && performance.now() - pending.at < PENDING_MS) return pending.spec
      pending = null
      return parseWindow(search)
    }

    const commit = (spec: TimeSpec | undefined, push = true) => {
      if (!router) return
      const params: Partial<WindowParams> = spec ? formatWindow(spec) : {}
      const now = current()
      const same = spec === undefined ? now === undefined : now !== undefined && specKey(now) === specKey(spec)
      if (same) return
      if (spec) rememberWindow(user, spec)
      pending = { base: (router.state.location as { href: string }).href, at: performance.now(), spec }
      void router.navigate({
        to: '.',
        search: ((prev: Record<string, unknown>) => ({ ...prev, from: params.from, to: params.to })) as never,
        replace: !push,
        resetScroll: false,
      })
    }

    const apply = (next: (spec: TimeSpec, nowMs: number) => TimeSpec | null) => () => {
      const spec = current()
      if (!spec) return
      const result = next(spec, Date.now())
      if (result) commit(result)
    }

    return {
      setPreset: (preset) => {
        commit(typeof preset === 'number' ? liveSpec(preset) : presetSpec(preset))
      },
      setCalendar: (id, zone) => {
        const spec = calendarSpec(id, Date.now(), zone)
        const check = spec.from.kind === 'abs' && spec.to.kind === 'abs' ? checkAbsolute(spec.from.ms, spec.to.ms, Date.now()) : null
        if (!check?.ok) return false
        commit(check.spec)
        return true
      },
      setAbsolute: (fromMs, toMs, opts) => {
        const check = checkAbsolute(fromMs, toMs, Date.now())
        if (!check.ok) return false
        commit(check.spec, opts?.push ?? true)
        return true
      },
      setWindow: (spec, opts) => {
        commit(spec, opts?.push ?? true)
      },
      shift: (direction) => {
        apply((spec, now) => shiftSpec(spec, direction, now))()
      },
      zoomOut: apply(zoomOutSpec),
      makeAbsolute: apply(makeAbsoluteSpec),
      backToLive: apply(backToLiveSpec),
      toggleAbsolute: apply((spec, now) => (isLive(spec) ? makeAbsoluteSpec(spec, now) : backToLiveSpec(spec, now))),
      clear: () => {
        commit(undefined)
      },
    }
}

/**
 * The actions on the shared window, without subscribing to it. Each one reads the URL and the clock when it is called, so
 * it never works on stale state and the identities are stable. Window changes push history, so Back undoes them.
 */
export function useTimeWindowActions(): TimeWindowActions {
  const router = useRouter({ warn: false }) as Router | undefined
  const user = useQuery({ ...sessionQuery, enabled: false }).data?.user.username ?? 'anonymous'
  return useMemo(() => createWindowActions(router, user), [router, user])
}

export interface TimeWindowState {
  /** The window in the URL; undefined when there is none and each page uses its own default. */
  spec: TimeSpec | undefined
  /** The window ends now: it slides and pages poll. */
  live: boolean
  /** Both ends are fixed instants: pages do not poll. */
  frozen: boolean
  /** Start and end in ms after the page's maximum is applied (see `limitSeconds`); undefined without a window. */
  from: number | undefined
  to: number | undefined
  /** The same before the maximum. */
  requested: { fromMs: number; toMs: number } | undefined
  /** The window is longer than this page can show; `from` was moved up and `to` kept. */
  clipped: boolean
  /** The page's longest range in seconds, if it has one. */
  limitSeconds: number | undefined
  support: TimeSupport
  /** The URL parameters of the window in canonical form. */
  params: WindowParams | undefined
  /** Current time in ms, re-read every 30 s. */
  nowMs: number
  pathname: string
  tab: string | undefined
}

/** The shared time window of the URL with its actions. For the actions alone use `useTimeWindowActions`. */
export function useTimeWindow(): TimeWindowState & TimeWindowActions {
  const router = useRouter({ warn: false }) as Router | undefined
  const { pathname, from, to, tab } = useLocationParts(router)
  const actions = useTimeWindowActions()
  const nowMs = useNow(LIVE_TICK_MS).getTime()

  const spec = useMemo(() => parseWindow({ from, to }), [from, to])
  const page = pageTime(pathname, tab)

  return useMemo(() => {
    const requested = spec ? resolveSpec(spec, nowMs) : undefined
    const limitSeconds = page?.maxSeconds
    const effective: ClampResult | undefined = requested ? clampWindow(requested, page?.support === 'window' ? limitSeconds : undefined) : undefined
    return {
      ...actions,
      spec,
      live: spec ? isLive(spec) : false,
      frozen: spec ? !isLive(spec) : false,
      from: effective?.fromMs,
      to: effective?.toMs,
      requested,
      clipped: effective?.clipped ?? false,
      limitSeconds,
      support: page?.support ?? 'none',
      params: spec ? formatWindow(spec) : undefined,
      nowMs,
      pathname,
      tab,
    }
  }, [actions, spec, nowMs, page, pathname, tab])
}

/**
 * Keeps the sessionStorage mirror in step with the URL (a cleared window is remembered as cleared, so it does not come
 * back on reload). Mounted once, in the shell. Only the router's first page load reads the mirror (lib/timeWindow/router.ts).
 */
export function useWindowMirror(): void {
  const router = useRouter({ warn: false }) as Router | undefined
  const { from, to } = useLocationParts(router)
  const user = useQuery({ ...sessionQuery, enabled: false }).data?.user.username ?? 'anonymous'
  useEffect(() => {
    saveCurrentWindow(user, parseWindow({ from, to }))
  }, [user, from, to])
}
