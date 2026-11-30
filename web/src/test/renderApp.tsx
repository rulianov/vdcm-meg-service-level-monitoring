import { QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { RouterProvider, createMemoryHistory } from '@tanstack/react-router'
import { createQueryClient } from '@/api/queryClient'
import { createAppRouter } from '@/app/router'
import type { FakeBackend } from './fakeVdcmApi'

/** Mounts the whole application at `path` against a fake backend. */
export function renderApp(path: string, backend: Pick<FakeBackend, 'fetch'>, onUnauthorized: () => void = () => undefined) {
  vi.stubGlobal('fetch', backend.fetch)
  const queryClient = createQueryClient(onUnauthorized)
  const router = createAppRouter(queryClient, createMemoryHistory({ initialEntries: [path] }))
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return { router, queryClient }
}
