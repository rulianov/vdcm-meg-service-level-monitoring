// The REAL flow view (production components) of a fixture, mounted the way the tests mount the app.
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
  const { createFakeBackend, serviceFixture } = await import('@/test/fakeVdcmApi')
  const { labFleet } = await import('@/test/readFixtures')
  const { withRelations } = await import('@/test/backupFixtures')
  const { CASES } = await import('./cases')
  const { preferPathView } = await import('@/test/pathView')
  const { actionFixture } = await import('@/test/fakeActionsApi')
  const caseId = q.get('case') ?? 'goldplaza'
  const c = (CASES[caseId] ?? CASES.goldplaza as () => never)()
  preferPathView(q.get('view') === 'table' ? 'table' : 'flow')
  {
    const k = Object.keys(localStorage).find((x) => x.startsWith('vdcm.preferences.v1.'))
    if (k) localStorage.setItem(k, JSON.stringify({ ...JSON.parse(localStorage.getItem(k) ?? '{}'), theme }))
  }
  const backend = createFakeBackend({
    ...labFleet(),
    // ?actions=1: the planner offers "Make active" on the standby legs of The Gold Plaza (engineer, the default role of the fake backend)
    // ?actions=outmain: the output group is on its backup and the planner offers the way back to the main (its target is the Transcode block)
    ...(q.get('actions') === 'outmain' && {
      actions: {
        actions: {
          gp: [
            actionFixture({
              id: 'act_out_main',
              kind: 'switch_leg',
              level: 'output',
              title: 'Switch output :26007 to main input Alt 0 on xCoder 01',
              vdcmId: 'v-xc',
              vdcmName: 'xCoder 01',
              entity: { entityId: 'o-26007', kind: 'output_service', label: 'OUT SRT :26007' },
              from: { role: 'backup', label: 'IN 233.31.1.8:50000', entityId: 'src-soccer' },
              to: { role: 'main', label: 'Alt 0', entityId: 'tc' },
            }),
          ],
        },
      },
    }),
    // ?actions=jackpot_stale|jackpot_fresh: the list the server computes while it lags the switch (main carries) and once it has caught up (backup carries)
    ...((q.get('actions') === 'jackpot_stale' || q.get('actions') === 'jackpot_fresh') && {
      actions: {
        actions: {
          gp: (() => {
            const carries = { currentlyActive: true, available: false, reasonCode: 'already_active', reason: 'This input already carries the service.' }
            const stale = q.get('actions') === 'jackpot_stale'
            const base = { level: 'input' as const, vdcmId: 'v-xc', vdcmName: 'xCoder 01', entity: { entityId: 'x-m', kind: 'source', label: 'IN UDP 233.30.1.3:50000' } }
            const main = { role: 'main' as const, label: 'IN UDP 233.30.1.3:50000', entityId: 'x-m' }
            const bak = { role: 'backup' as const, label: 'IN UDP 233.30.1.4:50000', entityId: 'x-b' }
            return [
              actionFixture({ ...base, id: 'act_main', title: 'Use input 233.30.1.3:50000 on xCoder 01', from: bak, to: main, ...(stale ? carries : {}) }),
              actionFixture({ ...base, id: 'act_backup', title: 'Use input 233.30.1.4:50000 on xCoder 01', from: main, to: bak, ...(stale ? {} : carries) }),
            ]
          })(),
        },
      },
    }),
    ...(q.get('actions') === '1' && {
      actions: {
        actions: {
          gp: (['x-b', 'x-c'] as const).map((to) =>
            actionFixture({
              id: `act_${to}`,
              title: `Use input ${to} on xCoder 01`,
              vdcmId: 'v-xc',
              vdcmName: 'xCoder 01',
              entity: { entityId: 'x-a', kind: 'source', label: 'IN SRT caller :25011' },
              from: { role: 'main', label: 'IN SRT caller :25011', entityId: 'x-a' },
              to: { role: 'backup', label: to === 'x-b' ? 'IN SRT caller :55012' : 'IN UDP 233.30.1.4:50000', entityId: to },
            }),
          ),
        },
      },
    }),
    ...(c.members && { members: { gp: c.members } }),
    ...(c.alarms && { alarms: c.alarms }),
    ...(c.thumbnails && { thumbnails: { positions: { gp: c.thumbnails } } }),
    services: [withRelations(serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], ...(c.shared && { memberCount: 6 }) }), c.rel)],
    path: {
      paths: { gp: c.path },
      shared: {
        gp: c.shared ?? { ...c.path, serviceId: 'gp', label: '', services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }], branches: 1, omitted: 0, skipped: [] },
      },
    },
  })
  window.fetch = backend.fetch as unknown as typeof fetch
  // ?focus=<row id>: focus that block once it is drawn (the Make active button shows on focus, as it does for the keyboard)
  const focusId = q.get('focus')
  // ?select=<row id>: click that block once it is drawn (opens the Selected block panel)
  const selectId = q.get('select')
  if (selectId) {
    const t = setInterval(() => {
      const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${selectId}"], [data-row-id="${selectId}"]`)
      if (el) {
        el.click()
        clearInterval(t)
      }
    }, 300)
  }
  if (focusId) {
    const t = setInterval(() => {
      const el = document.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${focusId}"]`)
      if (el) {
        el.focus()
        clearInterval(t)
      }
    }, 200)
  }
  // ?bare=1: only the flow (no app chrome), as wide as the window: for screenshots at a given container width.
  if (q.get('bare') === '1') {
    const st = document.createElement('style')
    st.textContent = `body *{visibility:hidden} [data-redview-flow],[data-redview-flow] *{visibility:visible} [data-redview-flow]{position:fixed!important;left:0;top:0;width:100vw;background:var(--bg-canvas);padding:8px;z-index:99999}`
    document.head.appendChild(st)
    new MutationObserver(() => {
      const el = document.querySelector('[aria-label="Service path flow"]')
      if (el && !el.hasAttribute('data-redview-flow')) el.setAttribute('data-redview-flow', '')
    }).observe(document.body, { childList: true, subtree: true })
    const measure = () => document.body.setAttribute('data-flow-h', String(Math.ceil(document.querySelector('[data-redview-flow]')?.getBoundingClientRect().height ?? 0)))
    for (const t of [1500, 3000, 5000]) setTimeout(measure, t)
  }
  const queryClient = createQueryClient(() => undefined)
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [q.get('route') ?? `/services/gp?tab=${q.get('tab') ?? 'path'}`] }))
  createRoot(document.getElementById('root') as HTMLElement).render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
}
void main()
