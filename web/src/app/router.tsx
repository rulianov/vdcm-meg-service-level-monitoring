import { useQuery, type QueryClient } from '@tanstack/react-query'
import { lazy } from 'react'
import {
  type ErrorComponentProps,
  type RouterHistory,
  Link,
  Outlet,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  lazyRouteComponent,
  isRedirect,
  redirect,
  retainSearchParams,
  useRouter,
} from '@tanstack/react-router'
import { isUnauthorized } from '@/api/client'
import { sessionQuery } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { hasRole, type Role } from '@/domain/roles'
import { validateAuditDetailSearch, validateAuditSearch, type AuditSearch } from '@/features/alarmAudit/search'
import { AlarmsPage } from '@/features/alarms/AlarmsPage'
import { legacyRangeRedirect, validateAlarmsSearch, type AlarmsSearch } from '@/features/alarms/search'
import { validateReportsSearch, type ReportsSearch } from '@/features/reports/search'
import { validateFocusSearch } from '@/features/metrics/chartFocus/search'
import { validateNotificationsSearch, type NotificationsSearch } from '@/features/notifications/search'
import { OverviewPage } from '@/features/overview/OverviewPage'
import { ServiceDetailPage } from '@/features/services/ServiceDetailPage'
import { ServicesPage } from '@/features/services/ServicesPage'
import { validateServiceDetailSearch, validateServicesSearch, type ServicesSearch } from '@/features/services/search'
import { validateDetailSearch, validateVdcmsSearch, type VdcmsSearch } from '@/features/vdcms/search'
import { resetActiveTags, setActiveTags } from '@/lib/deviceTags/active'
import { TAGS_KEY, parseTags, validateTagsSearch, type TagsSearch } from '@/lib/deviceTags/filter'
import { createTagsRestorer } from '@/lib/deviceTags/router'
import { createWindowRestorer, omitWindow, validateWindowSearch, type WindowSearch } from '@/lib/timeWindow/router'
import { PreferencesProvider } from '@/preferences/PreferencesProvider'
import { LoginPage } from './LoginPage'
import { ROUTE_MIN_ROLE, type NavPath } from './nav'
import { Shell } from './Shell'

interface RouterContext {
  queryClient: QueryClient
  /** One per router: restores the shared time window from the session mirror on the first page load only. */
  restoreWindow: ReturnType<typeof createWindowRestorer>
  /** The same for the device-tag filter, from the per-user localStorage (a standing preference). */
  restoreTags: ReturnType<typeof createTagsRestorer>
}

// Pages an operator does not open on every visit are separate chunks, so the sign-in page and the Overview, Alarms and Services
// pages load without them (audit 2026-11-13: the single bundle was 1.7 MB, 514 KB gzip). The Shell keeps a Suspense boundary
// around the outlet. The Services pages stay in the main chunk for now; moving them is the same change.
const AdminPage = lazyRouteComponent(() => import('@/features/admin/AdminPage'), 'AdminPage')
const AlarmAuditFleetPage = lazy(() => import('@/features/alarmAudit/AlarmAuditFleetPage').then((m) => ({ default: m.AlarmAuditFleetPage })))
const VdcmAlarmAuditPage = lazy(() => import('@/features/alarmAudit/VdcmAlarmAuditPage').then((m) => ({ default: m.VdcmAlarmAuditPage })))
const ReportsPage = lazy(() => import('@/features/reports/ReportsPage').then((m) => ({ default: m.ReportsPage })))
const NotificationsPage = lazy(() => import('@/features/notifications/NotificationsPage').then((m) => ({ default: m.NotificationsPage })))
const VdcmDetailPage = lazy(() => import('@/features/vdcms/VdcmDetailPage').then((m) => ({ default: m.VdcmDetailPage })))
const VdcmsPage = lazy(() => import('@/features/vdcms/VdcmsPage').then((m) => ({ default: m.VdcmsPage })))
const UpgradePage = lazy(() => import('@/features/upgrade/UpgradePage').then((m) => ({ default: m.UpgradePage })))
const FocusPage = lazy(() => import('@/features/metrics/chartFocus/FocusPage').then((m) => ({ default: m.FocusPage })))

function RootLayout() {
  // Preferences are stored per user; before sign-in they live under "anonymous".
  const { data } = useQuery({ ...sessionQuery, enabled: false })
  return (
    <PreferencesProvider scope={data?.user.username ?? 'anonymous'}>
      <Outlet />
    </PreferencesProvider>
  )
}

function RootError({ error }: ErrorComponentProps) {
  const router = useRouter()
  return (
    <EmptyState
      tone="error"
      title="Something went wrong"
      description={error instanceof Error ? error.message : 'Unexpected error'}
      action={
        <Button
          onClick={() => {
            void router.invalidate()
          }}
        >
          Retry
        </Button>
      }
      className="min-h-dvh"
    />
  )
}

function NotFound() {
  return (
    <EmptyState
      title="Page not found"
      description="This address does not match any page."
      action={<Link to="/">Go to Overview</Link>}
      className="min-h-dvh"
    />
  )
}

const rootRoute = createRootRouteWithContext<RouterContext>()({
  component: RootLayout,
  errorComponent: RootError,
  notFoundComponent: NotFound,
})

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  validateSearch: (search: Record<string, unknown>): { redirect: string | undefined } => ({
    redirect: typeof search.redirect === 'string' ? search.redirect : undefined,
  }),
  component: function Login() {
    const { redirect: redirectTo } = loginRoute.useSearch()
    return <LoginPage redirectTo={redirectTo} />
  },
})

/** Layout route: everything below needs a valid session and renders inside the shell. */
const authedRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'authed',
  // The shared time window (`from`, `to`) and the device-tag filter (`tags`) stay in the URL through every link, tab change and
  // navigate() call that does not set them itself (docs/UI_DESIGN.md "Global time window", "Device tags"). validateSearch
  // drops unusable values.
  validateSearch: (search: Record<string, unknown>): WindowSearch & TagsSearch => ({
    ...validateWindowSearch(search),
    ...validateTagsSearch(search),
  }),
  search: { middlewares: [retainSearchParams<WindowSearch & TagsSearch>(['from', 'to', 'tags'])] },
  beforeLoad: async ({ context, location, preload }) => {
    try {
      const session = await context.queryClient.query({ ...sessionQuery, staleTime: 'static' })
      if (!preload) {
        const user = session.user.username
        const windowed = context.restoreWindow(user, location.search)
        const search = context.restoreTags(user, windowed ?? location.search) ?? windowed
        // eslint-disable-next-line @typescript-eslint/only-throw-error -- TanStack Router redirects are thrown
        if (search) throw redirect({ to: location.pathname, search, replace: true })
        // What the API client applies from now on; a change resets the tag-scoped queries (lib/deviceTags/active.ts).
        setActiveTags(context.queryClient, parseTags((location.search as Record<string, unknown>)[TAGS_KEY]), location.pathname)
      }
      return { role: session.role }
    } catch (error) {
      if (isRedirect(error)) throw error
      if (isUnauthorized(error)) {
        // eslint-disable-next-line @typescript-eslint/only-throw-error -- TanStack Router redirects are thrown
        throw redirect({ to: '/login', search: { redirect: location.href }, replace: true })
      }
      throw error
    }
  },
  component: Shell,
})

/** Send users who lack the role for this page back to Overview (the nav already hides it). */
function guard(path: NavPath) {
  return ({ context }: { context: { role: Role } }) => {
    if (!hasRole(context.role, ROUTE_MIN_ROLE[path])) {
      // eslint-disable-next-line @typescript-eslint/only-throw-error -- TanStack Router redirects are thrown
      throw redirect({ to: '/', replace: true })
    }
  }
}

const page = (path: NavPath, component: () => React.JSX.Element) =>
  createRoute({ getParentRoute: () => authedRoute, path, component, beforeLoad: guard(path) })

/** Admin: the selected section is `?tab=` (AdminPage reads it; links such as the thumbnails shortcut set it). */
const adminRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/admin',
  component: AdminPage,
  beforeLoad: guard('/admin'),
  validateSearch: (search: Record<string, unknown>): { tab?: string; service?: string } => ({
    ...(typeof search.tab === 'string' && search.tab !== '' && { tab: search.tab }),
    // Programme overrides: the service a link (the service header, Service identity) wants the form to start from.
    ...(typeof search.service === 'string' && search.service !== '' && { service: search.service }),
  }),
})

/** Services (M1-14): list with URL-synchronised filters, and a detail page with the selected tab in the URL. */
const servicesRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/services',
  validateSearch: validateServicesSearch,
  beforeLoad: guard('/services'),
  component: function ServicesRoute() {
    const search = omitWindow<ServicesSearch>(servicesRoute.useSearch())
    const navigate = servicesRoute.useNavigate()
    return (
      <ServicesPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateServicesSearch(next as Record<string, unknown>), replace: true })
        }}
        onOpen={(id) => {
          void navigate({ to: '/services/$id', params: { id } })
        }}
      />
    )
  },
})

const serviceDetailRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/services/$id',
  validateSearch: validateServiceDetailSearch,
  beforeLoad: guard('/services'),
  component: function ServiceDetailRoute() {
    const { id } = serviceDetailRoute.useParams()
    const { tab } = serviceDetailRoute.useSearch()
    const navigate = serviceDetailRoute.useNavigate()
    return (
      <ServiceDetailPage
        id={id}
        tab={tab ?? 'issues'}
        onTabChange={(next) => {
          void navigate({ search: validateServiceDetailSearch({ tab: next }), replace: true })
        }}
        // A link to one of the services of a merged service opens the merged service: the URL becomes the canonical one.
        onCanonicalId={(canonical) => {
          void navigate({ to: '/services/$id', params: { id: canonical }, search: (prev) => validateServiceDetailSearch(prev), replace: true })
        }}
      />
    )
  },
})

/** Alarms (M1-14): filters and the open alarm (drawer) live in the URL. */
const alarmsRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/alarms',
  validateSearch: validateAlarmsSearch,
  beforeLoad: (args) => {
    guard('/alarms')(args)
    // Old links carry `range=24h`: the time filter is the shared window now, so they become `from=now-24h` (history replace).
    const search = legacyRangeRedirect(args.search)
    // eslint-disable-next-line @typescript-eslint/only-throw-error -- TanStack Router redirects are thrown
    if (search) throw redirect({ to: '/alarms', search, replace: true })
  },
  component: function AlarmsRoute() {
    // The page filters by the shared window (`useTimeWindow`); its own search is everything else.
    const search = omitWindow<AlarmsSearch>(alarmsRoute.useSearch())
    const navigate = alarmsRoute.useNavigate()
    return (
      <AlarmsPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateAlarmsSearch(next as Record<string, unknown>), replace: true })
        }}
      />
    )
  },
})

/**
 * Devices (M1-13; vDCM and MEG): list with URL-synchronised filters, and a detail page with the selected tab in the URL.
 * The page lists every device whatever the tag filter says (lib/deviceTags/router.ts isDevicesPath).
 */
const vdcmsRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/devices',
  validateSearch: validateVdcmsSearch,
  beforeLoad: guard('/devices'),
  component: function VdcmsRoute() {
    const search = omitWindow<VdcmsSearch>(vdcmsRoute.useSearch())
    const navigate = vdcmsRoute.useNavigate()
    return (
      <VdcmsPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateVdcmsSearch(next as Record<string, unknown>), replace: true })
        }}
        onOpen={(id) => {
          void navigate({ to: '/devices/$id', params: { id } })
        }}
      />
    )
  },
})

const vdcmDetailRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/devices/$id',
  validateSearch: validateDetailSearch,
  beforeLoad: guard('/devices'),
  component: function VdcmDetailRoute() {
    const { id } = vdcmDetailRoute.useParams()
    const { tab } = vdcmDetailRoute.useSearch()
    const navigate = vdcmDetailRoute.useNavigate()
    return (
      <VdcmDetailPage
        id={id}
        tab={tab ?? 'overview'}
        onTabChange={(next) => {
          void navigate({ search: validateDetailSearch({ tab: next }), replace: true })
        }}
        onOpenMetrics={(sec) => {
          void navigate({ search: validateDetailSearch({ tab: 'metrics', sec }) })
        }}
        onDeleted={() => {
          void navigate({ to: '/devices' })
        }}
      />
    )
  },
})

/**
 * One chart of a service or a device on a page of its own (docs/DESIGN_CHART_FOCUS_2026-11-17.md): the page "Open in new tab" of the
 * focus view opens. The subject (`service` or `device`, and its id) and the chart are in the path, the time window in the search like
 * on every page, so the address can be shared and reloaded. Reading is open to every role, like the pages it comes from.
 */
const chartFocusRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/chart/$kind/$id/$chartId',
  validateSearch: validateFocusSearch,
  beforeLoad: guard('/services'),
  component: function ChartFocusRoute() {
    const { kind, id, chartId } = chartFocusRoute.useParams()
    const { tab } = chartFocusRoute.useSearch()
    return <FocusPage kind={kind} id={id} chartId={chartId} tab={tab} />
  },
})

/** Alarm-settings audit (M6-09): the fleet, and one vDCM. Reading is open to every role; the page offers actions by role. */
const alarmAuditRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/alarm-audit',
  validateSearch: validateAuditSearch,
  beforeLoad: guard('/alarm-audit'),
  component: function AlarmAuditRoute() {
    const search = omitWindow<AuditSearch>(alarmAuditRoute.useSearch())
    const navigate = alarmAuditRoute.useNavigate()
    return (
      <AlarmAuditFleetPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateAuditSearch(next as Record<string, unknown>), replace: true })
        }}
        onOpen={(id, profile) => {
          void navigate({ to: '/devices/$id/alarm-audit', params: { id }, search: profile === undefined ? {} : { profile } })
        }}
      />
    )
  },
})

const vdcmAlarmAuditRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/devices/$id/alarm-audit',
  validateSearch: validateAuditDetailSearch,
  beforeLoad: guard('/devices'),
  component: function VdcmAlarmAuditRoute() {
    const { id } = vdcmAlarmAuditRoute.useParams()
    const { profile } = vdcmAlarmAuditRoute.useSearch()
    const navigate = vdcmAlarmAuditRoute.useNavigate()
    return (
      <VdcmAlarmAuditPage
        id={id}
        profileId={profile}
        onProfileChange={(next) => {
          void navigate({ search: validateAuditDetailSearch({ profile: next }), replace: true })
        }}
      />
    )
  },
})

/** Reports (M6-10): the period, grouping and filters live in the URL so that a report can be shared. */
const reportsRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/reports',
  validateSearch: validateReportsSearch,
  beforeLoad: guard('/reports'),
  component: function ReportsRoute() {
    // The period is the shared window, which the page reads itself; old `period=` links are rewritten by the page.
    const search = omitWindow<ReportsSearch>(reportsRoute.useSearch())
    const navigate = reportsRoute.useNavigate()
    return (
      <ReportsPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateReportsSearch(next as Record<string, unknown>), replace: true })
        }}
      />
    )
  },
})

/** Notifications (M6-05, M5-05): the tab and the delivery log filters live in the URL. */
const notificationsRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/notifications',
  validateSearch: validateNotificationsSearch,
  beforeLoad: guard('/notifications'),
  component: function NotificationsRoute() {
    const search = omitWindow<NotificationsSearch>(notificationsRoute.useSearch())
    const navigate = notificationsRoute.useNavigate()
    return (
      <NotificationsPage
        search={search}
        onSearchChange={(next) => {
          void navigate({ search: validateNotificationsSearch(next as Record<string, unknown>), replace: true })
        }}
      />
    )
  },
})

/** Upgrades (DESIGN_VDCM_UPGRADE): the open job (`?job=`) and devices to preselect (`?devices=`, from a device page). */
export interface UpgradesSearch {
  job?: string
  devices?: string[]
}

export function validateUpgradesSearch(search: Record<string, unknown>): UpgradesSearch {
  const job = typeof search.job === 'string' && /^[0-9a-f-]{36}$/i.test(search.job) ? search.job : undefined
  const raw = Array.isArray(search.devices) ? search.devices : typeof search.devices === 'string' ? [search.devices] : []
  const devices = raw.filter((d): d is string => typeof d === 'string' && /^[0-9a-f-]{36}$/i.test(d))
  return { ...(job !== undefined && { job }), ...(devices.length > 0 && { devices }) }
}

const upgradesRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/upgrades',
  validateSearch: validateUpgradesSearch,
  beforeLoad: guard('/upgrades'),
  component: function UpgradesRoute() {
    const search: UpgradesSearch = upgradesRoute.useSearch()
    const navigate = upgradesRoute.useNavigate()
    return (
      <UpgradePage
        jobId={search.job}
        devices={search.devices}
        onOpenJob={(id) => {
          void navigate({ search: id === undefined ? {} : { job: id } })
        }}
      />
    )
  },
})

/**
 * The Devices pages were called /vdcms. Old bookmarks, mails and notification links keep working: each old path redirects
 * (history replace) to the new one with its params, search and hash. The search passes through unvalidated; the new route
 * validates it.
 */
const passSearch = (search: Record<string, unknown>) => search
const redirectTo = (to: '/devices' | '/devices/$id' | '/devices/$id/alarm-audit') =>
  ({ params, location }: { params: unknown; location: { search: unknown; hash: string } }): never => {
    // eslint-disable-next-line @typescript-eslint/only-throw-error -- TanStack Router redirects are thrown
    throw redirect({ to, params: params as never, search: location.search as never, hash: location.hash, replace: true })
  }
const legacyDevicesRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/vdcms',
  validateSearch: passSearch,
  beforeLoad: redirectTo('/devices'),
  component: () => null,
})
const legacyDeviceRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/vdcms/$id',
  validateSearch: passSearch,
  beforeLoad: redirectTo('/devices/$id'),
  component: () => null,
})
const legacyDeviceAuditRoute = createRoute({
  getParentRoute: () => authedRoute,
  path: '/vdcms/$id/alarm-audit',
  validateSearch: passSearch,
  beforeLoad: redirectTo('/devices/$id/alarm-audit'),
  component: () => null,
})

const catalogueEnabled = import.meta.env.DEV || import.meta.env.VITE_ENABLE_CATALOGUE === 'true'

/** Visual catalogue of every component state: dev server only unless VITE_ENABLE_CATALOGUE=true. */
const catalogueRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/dev/components',
  component: catalogueEnabled ? lazyRouteComponent(() => import('@/dev/ComponentCatalogue'), 'ComponentCatalogue') : NotFound,
})

const routeTree = rootRoute.addChildren([
  loginRoute,
  catalogueRoute,
  authedRoute.addChildren([
    page('/', OverviewPage),
    servicesRoute,
    serviceDetailRoute,
    alarmsRoute,
    vdcmsRoute,
    vdcmDetailRoute,
    vdcmAlarmAuditRoute,
    chartFocusRoute,
    alarmAuditRoute,
    legacyDevicesRoute,
    legacyDeviceRoute,
    legacyDeviceAuditRoute,
    reportsRoute,
    upgradesRoute,
    notificationsRoute,
    adminRoute,
  ]),
])

export function createAppRouter(queryClient: QueryClient, history?: RouterHistory) {
  resetActiveTags() // a new router starts with no tags applied; its first navigation sets them
  return createRouter({
    routeTree,
    context: { queryClient, restoreWindow: createWindowRestorer(), restoreTags: createTagsRestorer() },
    history,
    defaultPreload: 'intent',
  })
}

export type AppRouter = ReturnType<typeof createAppRouter>

declare module '@tanstack/react-router' {
  interface Register {
    router: AppRouter
  }
}
