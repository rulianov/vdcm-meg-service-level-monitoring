import { useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query'
import { Outlet, useNavigate, useRouter } from '@tanstack/react-router'
import { Suspense, useCallback, useMemo } from 'react'
import { logout, sessionQuery } from '@/api/session'
import { overviewQuery } from '@/api/overview'
import { vdcmsQuery } from '@/api/vdcms'
import { ToastProvider } from '@/components/ui/Toast'
import { HealthBanner } from '@/features/admin/HealthBanner'
import { isUnreachable } from '@/domain/vdcm'
import { TIME_WINDOW_BUTTON_ID, WindowStrip, useTimeWindowActions, useWindowMirror } from '@/features/timeWindow'
import { TrailBar, useTrail } from '@/features/trail'
import { useLiveFeed } from '@/live/useLiveFeed'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { NavPath } from './nav'
import { Rail } from './Rail'
import { useGlobalShortcuts } from './shortcuts'
import { TopBar } from './TopBar'
import { useDocumentTitle } from './useDocumentTitle'

/** Authenticated application frame: top bar, left rail, main content (M1-12). */
export function Shell() {
  const { data: session } = useSuspenseQuery(sessionQuery)
  const { preferences } = usePreferences()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const router = useRouter()
  useLiveFeed() // the WebSocket: refreshes the caches, drives the header indicator and the polling pace
  // Unreachable devices for the rail badge. Same query (and cache entry) as the unfiltered device list; never narrowed by the tag filter.
  const vdcms = useQuery(vdcmsQuery({}))
  const unreachable = vdcms.data?.items.filter(isUnreachable).length
  // Open alarms and services in ALARM for the rail badges; the Overview page reads the same query.
  const overview = useQuery(overviewQuery())

  const go = useCallback(
    (to: NavPath) => {
      void navigate({ to })
    },
    [navigate],
  )
  useWindowMirror() // sessionStorage follows the URL's time window (a reload without one restores it)
  const windowActions = useTimeWindowActions()
  const timeShortcuts = useMemo(
    () => ({
      zoomOut: windowActions.zoomOut,
      shift: windowActions.shift,
      toggleAbsolute: windowActions.toggleAbsolute,
      openPicker: () => document.getElementById(TIME_WINDOW_BUTTON_ID)?.click(),
    }),
    [windowActions],
  )
  const trail = useTrail(session.user.username, session.role) // recent places: records the visits, feeds the bar and alt+←/→
  useGlobalShortcuts(go, timeShortcuts, trail.shortcuts)
  useDocumentTitle() // "<page> · <tags> · Service Health Monitor"

  const signOut = useCallback(() => {
    void logout(queryClient, session.csrfToken)
      .catch(() => undefined) // the cache is cleared either way; the login page shows the real state
      .then(() => router.navigate({ to: '/login', search: { redirect: undefined } }))
  }, [queryClient, router, session.csrfToken])

  return (
    <ToastProvider>
    <div className="flex h-dvh flex-col bg-canvas text-fg">
      <a
        href="#main"
        className="sr-only focus:not-sr-only focus:absolute focus:z-50 focus:bg-raised focus:p-2"
      >
        Skip to content
      </a>
      <TopBar session={session} onSignOut={signOut} />
      <HealthBanner />
      <WindowStrip />
      <TrailBar trail={trail} />
      <div className="flex min-h-0 flex-1">
        <Rail role={session.role} collapsed={preferences.railCollapsed} badges={{ devices: unreachable, alarms: overview.data?.alarms.open, services: overview.data?.services.ALARM }} />
        <main id="main" tabIndex={-1} className="min-w-0 flex-1 overflow-auto p-4">
          <Suspense fallback={<div role="status" aria-live="polite" className="text-sm text-text-muted">Loading</div>}>
            <Outlet />
          </Suspense>
        </main>
      </div>
    </div>
    </ToastProvider>
  )
}
