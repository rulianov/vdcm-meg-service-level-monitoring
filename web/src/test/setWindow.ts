import { act } from '@testing-library/react'

/** Sets the shared time window of the page the test is on, as the header pill does (`from`, and `to` for a frozen one); pushes history. */
export async function setWindow(router: object, from: string | undefined, to?: string): Promise<void> {
  const nav = router as { navigate: (opts: { to: string; search: (prev: Record<string, unknown>) => Record<string, unknown> }) => Promise<unknown> }
  await act(async () => {
    await nav.navigate({ to: '.', search: (prev) => ({ ...prev, from, to }) })
  })
}
