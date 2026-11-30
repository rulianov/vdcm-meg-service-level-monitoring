import { byWave, formatBytes, uploadPackage, versionFromFileName, type UpgradePackage } from './upgrade'

/*
 * The chunked, resumable upload against a scripted server that behaves like internal/upgrade/http.go: it keeps what it
 * received, refuses a chunk that does not start at its offset with 409 and the offset, and can drop connections.
 */

function fakeServer(opts: { failAt?: number[]; lostAnswerAt?: number[] } = {}) {
  let received = new Uint8Array(0)
  let pkg: UpgradePackage | undefined
  const failAt = new Set(opts.failAt ?? [])
  const lostAt = new Set(opts.lostAnswerAt ?? [])
  const calls: string[] = []
  const answer = () => new Response(JSON.stringify({ ...pkg, receivedBytes: received.length }), { status: 200, headers: { 'Content-Type': 'application/json' } })
  const fetchMock = vi.fn<typeof fetch>((input, init) => Promise.resolve().then(() => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://localhost')
    const method = init?.method ?? 'GET'
    calls.push(`${method} ${url.pathname}${url.search}`)
    if (method === 'POST') {
      const b = JSON.parse(init?.body as string) as { fileName: string; sizeBytes: number }
      pkg = { id: 'p1', fileName: b.fileName, sizeBytes: b.sizeBytes, receivedBytes: 0, state: 'uploading', createdBy: 'a', createdAt: '' }
      return new Response(JSON.stringify(pkg), { status: 201 })
    }
    if (method === 'GET') return answer()
    const offset = Number(url.searchParams.get('offset'))
    if (failAt.has(offset)) {
      failAt.delete(offset)
      throw new TypeError('Failed to fetch')
    }
    if (offset !== received.length) {
      return new Response(JSON.stringify({ status: 409, errors: [{ field: 'offset', code: 'offset', message: String(received.length) }] }), { status: 409 })
    }
    const chunk = new Uint8Array(init?.body as ArrayBuffer)
    const next = new Uint8Array(received.length + chunk.length)
    next.set(received)
    next.set(chunk, received.length)
    received = next
    if (pkg && received.length === pkg.sizeBytes) pkg = { ...pkg, state: 'ready', sha256: 'f'.repeat(64) }
    if (lostAt.has(offset)) {
      lostAt.delete(offset)
      throw new TypeError('Failed to fetch') // the chunk arrived, the answer did not
    }
    return answer()
  }))
  return { fetchMock, calls, received: () => received }
}

function file(size: number): Blob & { name: string } {
  const data = new Uint8Array(size).map((_, i) => i % 251)
  return Object.assign(new Blob([data]), { name: 'vdcm-26.1.3.zip' })
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('uploadPackage', () => {
  it('sends the file in chunks, in order, and reports progress', async () => {
    const srv = fakeServer()
    vi.stubGlobal('fetch', srv.fetchMock)
    const progress: number[] = []
    const pkg = await uploadPackage(file(2500), { csrfToken: 'c', chunkBytes: 1000, onProgress: (p) => progress.push(p.sent) })
    expect(pkg.state).toBe('ready')
    expect(srv.calls.filter((c) => c.startsWith('PUT')).map((c) => c.split('offset=')[1])).toEqual(['0', '1000', '2000'])
    expect(progress).toEqual([0, 1000, 2000, 2500])
    expect(srv.received()).toEqual(new Uint8Array(2500).map((_, i) => i % 251))
  })

  it('retries after a dropped connection and asks where the upload stands', async () => {
    const srv = fakeServer({ failAt: [1000] })
    vi.stubGlobal('fetch', srv.fetchMock)
    let retries = 0
    const pkg = await uploadPackage(file(2500), { csrfToken: 'c', chunkBytes: 1000, sleep: () => Promise.resolve(), onProgress: (p) => (retries = p.retries) })
    expect(pkg.state).toBe('ready')
    expect(retries).toBe(1)
    expect(srv.calls).toContain('GET /api/v1/upgrade/packages/p1')
  })

  it('does not send a chunk twice when only its answer was lost', async () => {
    const srv = fakeServer({ lostAnswerAt: [1000] })
    vi.stubGlobal('fetch', srv.fetchMock)
    const pkg = await uploadPackage(file(2500), { csrfToken: 'c', chunkBytes: 1000, sleep: () => Promise.resolve() })
    expect(pkg.state).toBe('ready')
    expect(srv.received()).toHaveLength(2500)
    expect(srv.calls.filter((c) => c.includes('offset=1000'))).toHaveLength(1)
  })

  it('gives up after the retries and says where it stopped', async () => {
    const srv = fakeServer({ failAt: [0] })
    vi.stubGlobal('fetch', srv.fetchMock)
    await expect(uploadPackage(file(100), { csrfToken: 'c', chunkBytes: 50, maxRetries: 0, sleep: () => Promise.resolve() })).rejects.toThrow(/stopped at 0 of 100/)
  })

  it('resumes an upload with the same file and refuses another file', async () => {
    const srv = fakeServer()
    vi.stubGlobal('fetch', srv.fetchMock)
    const f = file(2000)
    await uploadPackage(Object.assign(f.slice(0, 2000), { name: f.name }), { csrfToken: 'c', chunkBytes: 1000 })
    await expect(uploadPackage(Object.assign(new Blob([new Uint8Array(10)]), { name: 'other.zip' }), { csrfToken: 'c', resumeId: 'p1' })).rejects.toThrow(/not the file/)
  })
})

describe('helpers', () => {
  it('reads the version from an installer file name', () => {
    expect(versionFromFileName('vdcm-installer-online-26.1.3-100.el9.zip')).toBe('26.1.3')
    expect(versionFromFileName('V26_01_02.zip')).toBe('26.01.02')
    expect(versionFromFileName('installer.zip')).toBe('')
  })

  it('groups targets by wave and formats bytes', () => {
    expect(byWave([{ wave: 1, n: 'b' }, { wave: 0, n: 'a' }, { wave: 1, n: 'c' }]).map((w) => w.map((t) => t.n))).toEqual([['a'], ['b', 'c']])
    expect(formatBytes(2_800_000_000)).toBe('2.80 GB')
    expect(formatBytes(1500)).toBe('2 kB')
  })
})
