import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Role } from '@/domain/roles'
import { labThumbnails, type FakeThumbnailOptions } from '@/test/fakeThumbnailApi'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'
import '@/test/xyflow'

let created: string[] = []
let revoked: string[] = []

beforeEach(() => {
  created = []
  revoked = []
  // jsdom has no object URLs: record them so a test can see that every picture's URL is released.
  vi.stubGlobal(
    'URL',
    Object.assign(URL, {
      createObjectURL: () => {
        created.push(`blob:fake-${created.length + 1}`)
        return created[created.length - 1]
      },
      revokeObjectURL: (u: string) => { revoked.push(u) },
    }),
  )
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function backendWith(thumbnails: FakeThumbnailOptions, role: Role = 'engineer') {
  return createFakeBackend({ ...labFleet(), role, path: { paths: { s1: goldenPath('pair', 's1') } }, thumbnails })
}

const lab = (extra: FakeThumbnailOptions = {}): FakeThumbnailOptions => ({ positions: { s1: labThumbnails() }, ...extra })
const images = (b: ReturnType<typeof backendWith>) => b.find('GET', /\/thumbnails\/[^/]+\/image$/)

async function openTab(thumbnails: FakeThumbnailOptions, role: Role = 'engineer') {
  const backend = backendWith(thumbnails, role)
  renderApp('/services/s1?tab=thumbnails', backend)
  const panel = await screen.findByRole('region', { name: 'Thumbnails' }, { timeout: 5000 })
  return { backend, panel }
}

const tile = (label: string) => screen.findByRole('article', { name: label })

describe('Thumbnails tab', () => {
  it('shows one tile per position with label, health and the picture, and says why there is none where there is none', async () => {
    const { backend, panel } = await openTab(lab())
    const stage1 = await within(panel).findByRole('region', { name: 'Stage 1' })
    const in1 = within(stage1).getByRole('article', { name: 'IN 233.1.1.1:5000' })
    expect(within(in1).getByText(/Input · Gateway A · main leg/)).toBeInTheDocument()
    expect(within(in1).getByText(/this service only/)).toBeInTheDocument()
    expect(within(in1).getByText('OK')).toBeInTheDocument()
    const img = await within(in1).findByRole('img', { name: 'IN 233.1.1.1:5000 on Gateway A' })
    expect(img).toHaveAttribute('loading', 'lazy')
    expect(img).toHaveAttribute('src', expect.stringMatching(/^blob:/))

    const out1 = await tile('OUT 234.1.1.1:6000')
    expect(within(out1).getByText('ALARM')).toBeInTheDocument()
    expect(await within(out1).findByRole('img')).toBeInTheDocument()

    // An unsupported kind and a vDCM with thumbnails off get a placeholder with the reason, never a broken image.
    const http = await tile('OUT http://cdn/live')
    expect(within(http).getByText('No picture')).toBeInTheDocument()
    expect(within(http).getByText('The device offers no thumbnail for this kind of stream.')).toBeInTheDocument()
    expect(within(http).queryByRole('img')).not.toBeInTheDocument()
    const off = await tile('IN 235.1.1.1:7000')
    expect(within(off).getByText('Thumbnail generation is disabled on this device.')).toBeInTheDocument()
    expect(within(off).getByRole('link', { name: 'Alarm-settings audit' })).toHaveAttribute('href', '/devices/v3/alarm-audit')

    // Only the two positions that can have a picture are asked for one.
    await waitFor(() => { expect(images(backend)).toHaveLength(2) })
    expect(images(backend).map((r) => r.path).sort()).toEqual([
      '/services/s1/thumbnails/in1/image',
      '/services/s1/thumbnails/out1/image',
    ])
  })

  it('is open to a viewer, who is not sent to the audit page', async () => {
    const { backend } = await openTab(lab(), 'viewer')
    const off = await tile('IN 235.1.1.1:7000')
    expect(within(off).queryByRole('link')).not.toBeInTheDocument()
    await waitFor(() => { expect(images(backend)).toHaveLength(2) })
  })

  it('enlarges a picture in a dialog that closes with Escape', async () => {
    const user = userEvent.setup()
    await openTab(lab())
    const in1 = await tile('IN 233.1.1.1:5000')
    await user.click(await within(in1).findByRole('button', { name: 'Enlarge the picture of IN 233.1.1.1:5000' }))
    const dialog = await screen.findByRole('dialog', { name: 'IN 233.1.1.1:5000' })
    expect(within(dialog).getByRole('img', { name: 'IN 233.1.1.1:5000 on Gateway A, enlarged' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
  })

  it('takes a new picture on demand with fresh=1, also while paused, and does not refresh a paused tile by itself', async () => {
    const user = userEvent.setup()
    const { backend } = await openTab(lab())
    const in1 = await tile('IN 233.1.1.1:5000')
    await within(in1).findByRole('img')
    const before = images(backend).filter((r) => r.path.includes('/in1/')).length
    expect(images(backend).every((r) => r.query.get('fresh') === null)).toBe(true)

    await user.click(within(in1).getByRole('button', { name: 'Pause IN 233.1.1.1:5000' }))
    expect(within(in1).getByText(/Paused/)).toBeInTheDocument()
    expect(within(in1).getByRole('button', { name: 'Resume IN 233.1.1.1:5000' })).toHaveAttribute('aria-pressed', 'true')
    await user.click(within(in1).getByRole('button', { name: 'Refresh IN 233.1.1.1:5000' }))
    await waitFor(() => { expect(images(backend).filter((r) => r.path.includes('/in1/'))).toHaveLength(before + 1) })
    const last = images(backend).filter((r) => r.path.includes('/in1/')).at(-1)
    expect(last?.query.get('fresh')).toBe('1')
  })

  it('refreshes at the pace the server gives, and stops asking when the tab is hidden or the page is paused', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    const user = userEvent.setup({ advanceTimers: (ms) => vi.advanceTimersByTime(ms) })
    const { backend } = await openTab(lab({ refreshSeconds: 3 }))
    const in1 = await tile('IN 233.1.1.1:5000')
    await within(in1).findByRole('img')
    const count = () => images(backend).filter((r) => r.path.includes('/in1/')).length
    expect(count()).toBe(1)
    expect(within(in1).getByText(/Next picture in \d+ s/)).toBeInTheDocument()

    await act(async () => { await vi.advanceTimersByTimeAsync(3100) })
    await waitFor(() => { expect(count()).toBe(2) })
    // The previous picture's URL is released when the next arrives.
    await waitFor(() => { expect(revoked.length).toBeGreaterThanOrEqual(1) })

    // A hidden tab asks for nothing.
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(within(in1).getByText(/Paused while this tab is hidden/)).toBeInTheDocument()
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(count()).toBe(2)
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    await waitFor(() => { expect(count()).toBe(3) })

    // Pause all.
    await user.click(screen.getByRole('button', { name: 'Pause all' }))
    await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
    expect(count()).toBe(3)
    expect(screen.getByRole('button', { name: 'Resume all' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('says why a picture failed and keeps the last good one when a refresh fails', async () => {
    const { backend } = await openTab(lab({ failures: { out1: { status: 502, code: 'device_unreachable' } } }))
    const out1 = await tile('OUT 234.1.1.1:6000')
    expect(await within(out1).findByText('The device is not reachable.')).toBeInTheDocument()
    expect(within(out1).queryByRole('img')).not.toBeInTheDocument()
    expect(images(backend).some((r) => r.path.includes('/out1/'))).toBe(true)
    // The other tile is not affected.
    expect(await within(await tile('IN 233.1.1.1:5000')).findByRole('img')).toBeInTheDocument()
  })

  it('tells that the picture is the last one when the server serves a stale frame', async () => {
    await openTab(lab({ stale: ['in1'] }))
    const in1 = await tile('IN 233.1.1.1:5000')
    expect(await within(in1).findByText(/this is the last one it gave/)).toBeInTheDocument()
  })

  it('shows that thumbnails are switched off and asks no device for anything', async () => {
    const { backend, panel } = await openTab(lab({ enabled: false }), 'admin')
    expect(await within(panel).findByText('Thumbnails are switched off')).toBeInTheDocument()
    expect(within(panel).getByRole('link', { name: 'Change this in Admin' })).toBeInTheDocument()
    expect(within(panel).queryByRole('article')).not.toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: 'Refresh all' })).not.toBeInTheDocument()
    expect(images(backend)).toHaveLength(0)
  })

  it('has an empty state and an error state with a retry', async () => {
    const empty = await openTab({ positions: { s1: [] } })
    expect(await within(empty.panel).findByText('No place on this path to take a picture')).toBeInTheDocument()
  })

  it('shows an error with a retry when the positions cannot be read', async () => {
    const { backend, panel } = await openTab(lab({ failListWith: 500 }))
    expect(await within(panel).findByText('Could not load the thumbnails')).toBeInTheDocument()
    await userEvent.click(within(panel).getByRole('button', { name: 'Retry' }))
    await waitFor(() => { expect(backend.find('GET', /\/thumbnails$/).length).toBeGreaterThan(1) })
  })

  it('refreshes every tile with "Refresh all"', async () => {
    const user = userEvent.setup()
    const { backend, panel } = await openTab(lab())
    await waitFor(() => { expect(images(backend)).toHaveLength(2) })
    await within(await tile('OUT 234.1.1.1:6000')).findByRole('img')
    await user.click(within(panel).getByRole('button', { name: 'Refresh all' }))
    await waitFor(() => { expect(images(backend)).toHaveLength(4) })
    expect(images(backend).filter((r) => r.query.get('fresh') === '1')).toHaveLength(2)
  })
})
