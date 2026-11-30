// THROWAWAY: the REAL PID window (features/pids) on fixtures, to compare with docs/mockups/pid_window_*.png.
//   /pid-real.html?case=owner|alarm|mpts|states-error &theme=dark|light
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { PreferencesProvider } from '@/preferences/PreferencesProvider'
import { PidDrawer } from '@/features/pids/PidDrawer'
import { EP } from '@/test/endpointFixtures'
import { mptsStructure, ownerBitrates, ownerStructure } from '@/test/pidFixtures'

const q = new URLSearchParams(window.location.search)
const theme = q.get('theme') ?? 'dark'
document.documentElement.setAttribute('data-theme', theme)
const kase = q.get('case') ?? 'owner'

const alarmed = ownerStructure({
  programmes: [{
    inputSID: 1, serviceName: 'ULTRA Champions League', pmt: 480, pcr: 481,
    streams: [
      { pid: 201, streamType: 129, typeText: 'DolbyDigital audio', role: 'audio', language: [{ langCode: 'ENG' }], scrambled: false },
      { pid: 202, streamType: 129, typeText: 'DolbyDigital audio', role: 'audio', language: [{ langCode: 'SPA' }], scrambled: false },
      { pid: 481, streamType: 2, typeText: 'MPEG-2 video', role: ['pcr', 'video'], scrambled: false, alarmIds: ['a-77'] },
    ],
  }],
  alarms: [{ id: 'a-77', name: 'CC Error', severity: 'major', state: 'open', since: '2026-11-12T11:21:00Z', pids: ['481'] }],
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
window.fetch = ((input: RequestInfo | URL) => {
  const path = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, location.href).pathname
  if (path.endsWith('/pids/bitrates')) return Promise.resolve(kase === 'bitrate-error' ? json({ error: { code: 'device_unreachable', message: 'xCoder 03 is not reachable.' } }, 502) : json(ownerBitrates()))
  if (kase === 'error') return Promise.resolve(json({ error: { code: 'timeout', message: 'xCoder 03 did not answer within 8 s. Nothing was changed on it.' } }, 504))
  if (kase === 'notsupported') return Promise.resolve(json({ error: { code: 'not_supported', message: 'no' } }, 404))
  return Promise.resolve(json(kase === 'mpts' ? mptsStructure() : kase === 'alarm' ? alarmed : kase === 'endpoint' ? ownerStructure({ side: 'output', protocol: 'RIST', endpoint: EP.ristListenerOut }) : ownerStructure()))
}) as typeof fetch

const client = new QueryClient()
const root = createRootRoute({ component: () => <PreferencesProvider scope="h" applyToDocument={false}><Outlet /></PreferencesProvider> })
const index = createRoute({
  getParentRoute: () => root,
  path: '/',
  component: () => (
    <div className="p-6">
      <h1 className="text-title font-semibold">The Gold Plaza</h1>
      <PidDrawer target={{ entityId: 'e-in', side: 'input', label: 'IN RTP 233.31.1.11:50000', vdcmName: 'xCoder 03', protocol: 'RTP' }} onClose={() => undefined} />
    </div>
  ),
})
const router = createRouter({ routeTree: root.addChildren([index]), history: createMemoryHistory({ initialEntries: ['/'] }) })
createRoot(document.getElementById('root') as HTMLElement).render(
  <QueryClientProvider client={client}>
    <RouterProvider router={router} />
  </QueryClientProvider>,
)
