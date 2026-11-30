import '@testing-library/jest-dom/vitest'
import { cleanup, configure } from '@testing-library/react'
import { afterEach, beforeEach } from 'vitest'
import { resetSwitches } from '@/features/actions/switchSync'
import { resetActiveTags } from '@/lib/deviceTags/active'
import { FakeWebSocket } from './fakeWebSocket'

afterEach(() => {
  cleanup()
  localStorage.clear()
  sessionStorage.clear() // the shared time window is mirrored there (lib/timeWindow/storage.ts)
  resetActiveTags() // the tags the API client applies are module state (lib/deviceTags/active.ts)
  resetSwitches() // so is the switch a page has confirmed and its lists have not shown yet (features/actions/switchSync.ts)
})

// jsdom lacks the browser APIs below; Radix and TanStack Virtual call them.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = ResizeObserverStub

// jsdom has no layout: give scroll containers a viewport so TanStack Virtual renders a window of rows.
Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 400 })
Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 800 })

Element.prototype.hasPointerCapture = () => false
Element.prototype.setPointerCapture = () => undefined
Element.prototype.releasePointerCapture = () => undefined
Element.prototype.scrollIntoView = () => undefined

// uPlot draws on a canvas as soon as it is imported (it reads matchMedia) and jsdom has none:
// every test gets the recording stand-in from test/mockUplot.ts.
vi.mock('uplot', async () => ({ default: (await import('./mockUplot')).MockUPlot }))

// ELK layout and lazy chunks take longer than the 1 s default when the whole suite runs in parallel.
configure({ asyncUtilTimeout: 5000 })

// The live feed (src/live) opens a WebSocket in the signed-in shell. jsdom's would try to reach a server; this
// one never connects, so pages stay in the "polling" state unless a test drives the socket (test/fakeWebSocket.ts).
beforeEach(() => {
  FakeWebSocket.reset()
  vi.stubGlobal('WebSocket', FakeWebSocket)
})
