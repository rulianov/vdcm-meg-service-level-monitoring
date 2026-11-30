import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'
import type { IdentityReport, ServiceIdentity } from '@/api/correlation'

afterEach(() => {
  vi.unstubAllGlobals()
})

const item = (o: Partial<ServiceIdentity>): ServiceIdentity => ({
  anchor: 'a1', name: 'OCI', basis: 'channel_id', confidence: 0.55, reliable: false, generated: false, reasons: ['the channel ID OCI is set on a whole transport stream'], vdcms: ['Source'], ...o,
})

function backendWith(report: (unreliable: boolean) => IdentityReport) {
  const inner = createFakeBackend({ role: 'engineer' })
  const urls: string[] = []
  const fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    if (url.includes('/correlation/identity')) {
      urls.push(url)
      return Promise.resolve(new Response(JSON.stringify(report(url.includes('unreliable=true'))), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    }
    return inner.fetch(input, init)
  }
  return { fetch: vi.fn(fetch) as unknown as typeof inner.fetch, urls }
}

describe('Service identity panel', () => {
  it('lists the services without a reliable identity with the basis, the confidence and the reason', async () => {
    const backend = backendWith((only) => ({
      counts: { channel_id: 2, name: 1 }, unreliable: 2, services: 3, total: only ? 2 : 3,
      items: [item({}), item({ anchor: 'a2', name: 'Program 7 @ a.ts', basis: 'generic_name', confidence: 0.4, generated: true, reasons: ['composed'] })].concat(only ? [] : [item({ anchor: 'a3', name: 'Jackpot', basis: 'name', confidence: 0.8, reliable: true, reasons: ['a name that no other service has'] })]),
    }))
    renderApp('/admin?tab=identity', backend)
    expect(await screen.findByRole('heading', { name: 'Services without a reliable identity' })).toBeInTheDocument()
    expect(screen.getByText(/2 of 3 services/)).toBeInTheDocument()
    const rows = document.querySelectorAll('[data-identity-row]')
    expect(rows).toHaveLength(2)
    const first = rows[0] as HTMLElement
    expect(within(first).getByText('OCI')).toBeInTheDocument()
    expect(within(first).getByText('Channel ID')).toBeInTheDocument()
    expect(within(first).getByText('55 %')).toBeInTheDocument()
    expect(first).toHaveTextContent('whole transport stream')
    expect(rows[1]).toHaveTextContent('Program 7 @ a.ts')
    expect(rows[1]).toHaveTextContent('(generated name)')
    expect(backend.urls[0]).toContain('unreliable=true')
    await userEvent.click(screen.getByRole('checkbox', { name: 'Show every service' }))
    expect(await screen.findByText('Jackpot')).toBeInTheDocument()
    expect(document.querySelectorAll('[data-identity-row]')).toHaveLength(3)
  })

  it('says so when every service is reliable', async () => {
    const backend = backendWith(() => ({ counts: { name: 1 }, unreliable: 0, services: 1, total: 0, items: [] }))
    renderApp('/admin?tab=identity', backend)
    expect(await screen.findByText('Every service has a reliable identity.')).toBeInTheDocument()
  })
})
