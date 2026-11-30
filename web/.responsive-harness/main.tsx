// The REAL app on the fake backend with the synthetic fixtures of data.ts, for the responsive review.
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'

;(globalThis as unknown as { vi: unknown }).vi = { fn: (impl: unknown) => impl }

async function main() {
  const q = new URLSearchParams(window.location.search)
  const theme = q.get('theme') ?? 'dark'
  document.documentElement.setAttribute('data-theme', theme)
  const { createQueryClient } = await import('@/api/queryClient')
  const { createAppRouter } = await import('@/app/router')
  const { createFakeBackend } = await import('@/test/fakeVdcmApi')
  const { buildFixtures } = await import('./data')
  const { installAudit } = await import('./audit')
  const set = (q.get('data') ?? 'varied') as 'varied' | 'few' | 'many' | 'empty'
  // preferences come from the URL: ?theme=light|dark&density=compact|comfortable|wall&rail=collapsed
  for (const scope of ['alice', 'anonymous']) {
    localStorage.setItem(`vdcm.preferences.v1.${scope}`, JSON.stringify({ theme, density: q.get('density') ?? 'compact', timeZone: 'local', railCollapsed: q.get('rail') === 'collapsed', pathView: 'flow' }))
  }
  const backend = createFakeBackend({ ...buildFixtures(set), role: (q.get('role') ?? 'admin') as 'admin' })
  // Routes the shared fake backend does not have (the correlation admin pages) answer here; every other failing call is logged in window.__failed.
  const failed: string[] = []
  ;(window as unknown as { __failed: string[] }).__failed = failed
  const names = ['OCI', 'Program 7 @ transport-stream-a-very-long-file-name-from-the-ingest-share.ts', 'Jackpot', 'FIESTA World Cup 2026 Match 64 Final Host Broadcast Clean Feed']
  window.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    if (url.includes('/correlation/identity')) {
      const items = Array.from({ length: set === 'empty' ? 0 : set === 'many' ? 300 : 40 }, (_, i) => ({ anchor: `a${String(i)}`, serviceId: `s${String(i)}`, name: names[i % names.length]!, basis: (['channel_id', 'name', 'generic_name', 'sync_id'] as const)[i % 4]!, confidence: 0.2 + (i % 8) * 0.1, reliable: i % 3 === 0, generated: i % 5 === 0, reasons: ['the channel ID is set on a whole transport stream, so every programme of it would be one service and the monitor cannot tell them apart'], vdcms: ['Alpha', 'edge-transcoder-frankfurt-rack-12-slot-4-primary', 'Bravo'] }))
      return Response.json({ counts: { channel_id: 10, name: 5 }, unreliable: items.length, services: items.length + 5, total: items.length, items })
    }
    if (url.includes('/correlation/overrides')) {
      const items = Array.from({ length: set === 'empty' ? 0 : 12 }, (_, i) => ({ id: `o${String(i)}`, type: (['different_programme', 'one_programme', 'same_service', 'never_merge'] as const)[i % 4]!, entities: [{ entityId: 'e1', kind: 'source', name: names[i % names.length]!, vdcmId: 'v1', vdcmName: 'Alpha' }, { entityId: 'e2', kind: 'output_service', name: names[(i + 1) % names.length]!, vdcmId: 'v2', vdcmName: 'edge-transcoder-frankfurt-rack-12-slot-4-primary' }], createdBy: 'a.very.long.user.name.from.the.directory@broadcaster.example.org', createdAt: '2026-11-18T10:00:00.000Z', result: 'applied', reason: 'Two different programmes carried on one transport stream by the contribution encoder, confirmed by the owner of the channel' }))
      return Response.json({ items, total: items.length })
    }
    const res = await backend.fetch(input, init)
    if (res.status >= 400) failed.push(`${init?.method ?? 'GET'} ${url.replace(location.origin, '')} ${String(res.status)}`)
    return res
  }) as typeof fetch
  installAudit()
  const queryClient = createQueryClient(() => undefined)
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [q.get('route') ?? '/overview'] }))
  ;(window as unknown as { __go: (r: string) => void }).__go = (r) => router.history.push(r)
  createRoot(document.getElementById('root') as HTMLElement).render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}
void main()
