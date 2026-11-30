// The service identity and protection mockups (docs/UI_DESIGN.md "Service identity and protection"): the REAL components
// (ChannelTable rows, ServiceHeader, TrailBar) on fixtures of the five states, so what is drawn is what ships.
//   /identity.html?view=list|headers|recent|popover|sheet &theme=dark|light
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { useEffect } from 'react'
import type { ServiceGroup, ServiceSummary } from '@/api/services'
import { serviceFixture } from '@/test/fakeVdcmApi'
import { IDENTITY_STATES } from '@/test/redundancyFixtures'
import { relationFixture } from '@/test/relationFixtures'
import { ChannelTable } from '@/features/services/ChannelTable'
import { ServiceHeader } from '@/features/services/ServiceHeader'
import { TrailBar } from '@/features/trail/Trail'
import type { Trail } from '@/features/trail/useTrail'

;(globalThis as unknown as { vi: unknown }).vi = { fn: (impl: unknown) => impl }

const q = new URLSearchParams(window.location.search)
const theme = q.get('theme') ?? 'dark'
document.documentElement.setAttribute('data-theme', theme)
const view = q.get('view') ?? 'sheet'
const now = new Date('2026-11-12T11:38:00.000Z')
const since = '2026-11-12T07:30:00.000Z'

const mux = { vdcms: [{ id: 'm1', name: 'MUX 01' }, { id: 'm2', name: 'MUX 02' }, { id: 's', name: 'Source' }] }
const STATES: { key: keyof typeof IDENTITY_STATES; caption: string; svc: ServiceSummary }[] = [
  {
    key: 'mainOnAir',
    caption: 'Main on air, protected (both legs OK)',
    svc: serviceFixture({ id: 'a', name: 'HD MPEG4 02', channelId: 'Wickmar', health: 'OK', healthSince: since, functions: ['passthrough', 'protocol_conversion'], ...mux, redundancy: IDENTITY_STATES.mainOnAir }),
  },
  {
    key: 'onBackup',
    caption: 'On backup (NonRevertive, MUX 01 on its backup input)',
    svc: serviceFixture({
      id: 'b', name: 'HD MPEG4 02', channelId: 'Wickmar', health: 'WARNING', healthSince: since, alarmCount: 3, functions: ['passthrough', 'protocol_conversion'], ...mux,
      redundancy: IDENTITY_STATES.onBackup, relations: [relationFixture({ serviceId: 'bk', name: 'Wickmart', active: true })],
    }),
  },
  {
    key: 'standbyWarning',
    caption: 'On main, only MUX 02 (standby) has a warning',
    svc: serviceFixture({ id: 'c', name: 'Skiff Action HD', channelId: 'skiff-action', health: 'OK', healthSince: since, functions: ['transcode'], ...mux, redundancy: IDENTITY_STATES.standbyWarning }),
  },
  {
    key: 'unprotected',
    caption: 'Unprotected service (no backup)',
    svc: serviceFixture({ id: 'd', name: 'Halcyon Channel', channelId: 'halcyon', health: 'OK', healthSince: since, functions: ['transcode', 'abr', 'hls'], vdcms: [{ id: 'm1', name: 'MUX 01' }], redundancy: IDENTITY_STATES.unprotected }),
  },
  {
    key: 'bothLost',
    caption: 'Both legs lost',
    svc: serviceFixture({ id: 'e', name: 'ULTRA Champions League', health: 'ALARM', healthSince: since, alarmCount: 2, functions: ['transcode'], ...mux, redundancy: IDENTITY_STATES.bothLost }),
  },
]
const legacy = serviceFixture({ id: 'f', name: 'Legacy row (server does not say)', health: 'WARNING', healthSince: since, protected: true, vdcms: [{ id: 'm1', name: 'MUX 01' }] })

const group = (s: ServiceSummary): ServiceGroup => ({
  key: s.id, name: s.name, ...(s.channelId && { channelId: s.channelId }), health: s.health, healthSince: s.healthSince, functions: s.functions, vdcms: s.vdcms,
  alarmCount: s.alarmCount, count: 1, services: [s],
})

const noop = () => undefined
const trail = (titles: [string, string][], current: number): Trail => ({
  entries: titles.map(([title, summary], i) => ({ id: `/p${String(i)}`, url: '/', title, summary, at: i })),
  currentId: `/p${String(current)}`,
  go: noop, remove: noop, clear: noop,
  shortcuts: { step: () => false, open: noop },
})

function Caption({ children }: { children: string }) {
  return <p className="section-label mb-1.5 uppercase">{children}</p>
}

function List({ withLegacy = false }: { withLegacy?: boolean }) {
  const groups = [...STATES.map((s) => group(s.svc)), ...(withLegacy ? [group(legacy)] : [])]
  return (
    <div style={{ height: 40 + 38 * groups.length }}>
      <ChannelTable label="Services" groups={groups} expanded={new Set()} onToggle={noop} onOpen={noop} now={now} zone="utc" rowHeight={38} />
    </div>
  )
}

function Headers() {
  return (
    <div className="flex flex-col gap-5">
      {STATES.map((s) => (
        <section key={s.key} aria-label={s.caption}>
          <Caption>{s.caption}</Caption>
          <div className="flex flex-col gap-2 rounded-card border border-line bg-canvas p-3">
            <ServiceHeader service={s.svc} deviceTags={undefined} now={now} zone="utc" {...(q.get('popover') === s.key && { onOpenPath: noop })} />
          </div>
        </section>
      ))}
    </div>
  )
}

function Recent() {
  return (
    <div className="flex flex-col gap-4">
      <section>
        <Caption>Before: the tab is named after whoever carries (the reported bug)</Caption>
        <TrailBar trail={trail([['Services', ''], ['HD MPEG4 02 › Path', ''], ['Wickmart › Issues', ''], ['Wickmart › Path', ''], ['Wickmart › Thumbnails', '']], 3)} />
      </section>
      <section>
        <Caption>After: the main name, whichever leg carries (the bar is navigation: the state is on the page)</Caption>
        <TrailBar trail={trail([['Services', ''], ['HD MPEG4 02 › Path', ''], ['HD MPEG4 02 › Issues', ''], ['HD MPEG4 02 › Path', ''], ['HD MPEG4 02 › Thumbnails', '']], 3)} />
      </section>
    </div>
  )
}

function Page() {
  useEffect(() => {
    if (q.get('open') === '1') {
      const t = setInterval(() => {
        const b = document.querySelector<HTMLElement>('[data-testid="protection-chip"][aria-label]')
        if (b) {
          b.click()
          clearInterval(t)
        }
      }, 150)
      return () => { clearInterval(t) }
    }
    return undefined
  }, [])
  const body =
    view === 'list' ? <List withLegacy /> : view === 'headers' ? <Headers /> : view === 'recent' ? <Recent /> : view === 'one' ? <div className="rounded-card border border-line bg-canvas p-3"><ServiceHeader service={STATES[1]?.svc as ServiceSummary} deviceTags={undefined} now={now} zone="utc" onOpenPath={noop} /></div> : (
      <div className="flex flex-col gap-8">
        <section><Caption>Services list</Caption><List withLegacy /></section>
        <section><Caption>Service header</Caption><Headers /></section>
        <section><Caption>RECENT bar</Caption><Recent /></section>
      </div>
    )
  return <div id="canvas" className="bg-canvas p-3 text-body text-fg" style={{ width: '100%' }}>{body}</div>
}

const root = createRootRoute({ component: Page })
const svc = createRoute({ getParentRoute: () => root, path: '/services/$id', component: () => null })
const dev = createRoute({ getParentRoute: () => root, path: '/devices/$id', component: () => null })
const router = createRouter({ routeTree: root.addChildren([svc, dev]), history: createMemoryHistory({ initialEntries: ['/'] }) })
const queryClient = new QueryClient()
createRoot(document.getElementById('root') as HTMLElement).render(
  <QueryClientProvider client={queryClient}>
    <RouterProvider router={router} />
  </QueryClientProvider>,
)
