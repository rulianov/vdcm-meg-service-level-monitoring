import { ApiError, apiFetch, isUnauthorized } from './client'
import { safeRedirect } from './session'

function mockFetch(response: Response) {
  const fn = vi.fn<typeof fetch>(() => Promise.resolve(response))
  vi.stubGlobal('fetch', fn)
  return fn
}

afterEach(() => { vi.unstubAllGlobals() })

describe('apiFetch', () => {
  it('GETs JSON under /api/v1 with same-origin credentials', async () => {
    const fn = mockFetch(Response.json({ ok: true }))
    await expect(apiFetch('/auth/session')).resolves.toEqual({ ok: true })
    const [url, init] = fn.mock.calls[0] ?? []
    expect(url).toBe('/api/v1/auth/session')
    expect(init).toMatchObject({ method: 'GET', credentials: 'same-origin' })
  })

  it('sends JSON bodies and the CSRF token on mutations', async () => {
    const fn = mockFetch(new Response(null, { status: 204 }))
    await expect(apiFetch('/auth/logout', { method: 'POST', body: { a: 1 }, csrfToken: 'tok' })).resolves.toBeUndefined()
    const init = fn.mock.calls[0]?.[1]
    expect(init?.body).toBe('{"a":1}')
    expect(init?.headers).toMatchObject({ 'Content-Type': 'application/json', 'X-CSRF-Token': 'tok' })
  })

  it('throws ApiError carrying the RFC 9457 problem', async () => {
    mockFetch(Response.json({ title: 'Unauthorized', status: 401, detail: 'Session expired' }, { status: 401 }))
    const error = await apiFetch('/x').catch((e: unknown) => e)
    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 401, message: 'Session expired' })
    expect(isUnauthorized(error)).toBe(true)
  })

  it('still throws ApiError when the error body is not JSON', async () => {
    mockFetch(new Response('<html>bad gateway</html>', { status: 502 }))
    const error = await apiFetch('/x').catch((e: unknown) => e)
    expect(error).toMatchObject({ status: 502, message: 'Request failed with status 502' })
    expect(isUnauthorized(error)).toBe(false)
  })
})

describe('safeRedirect', () => {
  it.each([
    ['/services?state=ALARM', '/services?state=ALARM'],
    ['https://evil.example', '/'],
    ['//evil.example', '/'],
    ['/\\evil.example', '/'],
    [undefined, '/'],
  ])('%s -> %s', (input, expected) => {
    expect(safeRedirect(input)).toBe(expected)
  })
})
