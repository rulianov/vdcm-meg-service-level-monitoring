import { MAX_URL_LENGTH, TRAIL_LIMIT, neighbour, parseEntries, removeEntry, sanitizeUrl, upsert, type TrailEntry } from './store'

const entry = (id: string, url = id, title = id, summary = ''): TrailEntry => ({ id, url, title, summary, at: 1 })
const ids = (entries: readonly TrailEntry[]) => entries.map((e) => e.id)

describe('upsert', () => {
  it('adds new places at the end', () => {
    let trail: readonly TrailEntry[] = []
    for (const id of ['/a', '/b', '/c']) trail = upsert(trail, entry(id))
    expect(ids(trail)).toEqual(['/a', '/b', '/c'])
  })

  it('pushes the oldest out beyond five', () => {
    let trail: readonly TrailEntry[] = []
    for (const id of ['/1', '/2', '/3', '/4', '/5', '/6', '/7']) trail = upsert(trail, entry(id))
    expect(TRAIL_LIMIT).toBe(5)
    expect(ids(trail)).toEqual(['/3', '/4', '/5', '/6', '/7'])
  })

  it('updates a known place where it stands: new filters, same position, nothing evicted', () => {
    let trail: readonly TrailEntry[] = []
    for (const id of ['/1', '/2', '/3', '/4', '/5']) trail = upsert(trail, entry(id))
    trail = upsert(trail, entry('/2', '/2?state=open', 'Two · open', 'State: open'))
    expect(ids(trail)).toEqual(['/1', '/2', '/3', '/4', '/5'])
    expect(trail[1]).toMatchObject({ url: '/2?state=open', title: 'Two · open', summary: 'State: open' })
  })

  it('returns the same array when the visit changes nothing', () => {
    const trail = upsert(upsert([], entry('/a')), entry('/b'))
    expect(upsert(trail, { ...entry('/a'), at: 999 })).toBe(trail)
  })

  it('leaves an unknown place out when asked only to refresh', () => {
    const trail = upsert([], entry('/a'))
    expect(upsert(trail, entry('/b'), TRAIL_LIMIT, false)).toBe(trail)
    expect(upsert(trail, entry('/a', '/a?q=1'), TRAIL_LIMIT, false)[0]?.url).toBe('/a?q=1')
  })

  it('does not reorder when an earlier place is visited again (back and forth)', () => {
    let trail: readonly TrailEntry[] = []
    for (const id of ['/a', '/b', '/c']) trail = upsert(trail, entry(id))
    for (const id of ['/a', '/c', '/a', '/b']) trail = upsert(trail, entry(id))
    expect(ids(trail)).toEqual(['/a', '/b', '/c'])
  })
})

describe('removeEntry and neighbour', () => {
  const trail = ['/a', '/b', '/c'].map((id) => entry(id))

  it('removes one place and keeps the rest in order', () => {
    expect(ids(removeEntry(trail, '/b'))).toEqual(['/a', '/c'])
    expect(removeEntry(trail, '/zzz')).toBe(trail)
  })

  it('steps to the neighbours of the current place, and stops at the ends', () => {
    expect(neighbour(trail, '/b', -1)?.id).toBe('/a')
    expect(neighbour(trail, '/b', 1)?.id).toBe('/c')
    expect(neighbour(trail, '/a', -1)).toBeUndefined()
    expect(neighbour(trail, '/c', 1)).toBeUndefined()
  })

  it('goes to the newest place from one that is not in the trail, and nowhere forward', () => {
    expect(neighbour(trail, '/other', -1)?.id).toBe('/c')
    expect(neighbour(trail, undefined, -1)?.id).toBe('/c')
    expect(neighbour(trail, '/other', 1)).toBeUndefined()
    expect(neighbour([], '/a', -1)).toBeUndefined()
  })
})

describe('sanitizeUrl', () => {
  it('keeps the path, the whole search and the hash as written', () => {
    const raw = '/services/s1?tab=metrics&from=now-6h&tags=lab%2Cdallas&m=srt_rtt&dev=v1&sec=srt-in#chart-2'
    expect(sanitizeUrl(raw)).toMatchObject({ url: raw, pathname: '/services/s1', route: { kind: 'service', id: 's1' } })
    expect(sanitizeUrl(raw)?.search).toMatchObject({ tab: 'metrics', from: 'now-6h', tags: 'lab,dallas', m: 'srt_rtt' })
  })

  it('collects repeated keys into a list', () => {
    expect(sanitizeUrl('/alarms?severity=critical&severity=major')?.search.severity).toEqual(['critical', 'major'])
  })

  it.each([
    ['https://evil.example/alarms'],
    ['//evil.example/alarms'],
    ['/\\evil.example/alarms'],
    ['alarms'],
    ['javascript:alert(1)'],
    [''],
    ['/alarms\n?x=1'],
  ])('rejects %s', (raw) => {
    expect(sanitizeUrl(raw)).toBeUndefined()
  })

  it.each([[42], [null], [undefined], [{}]])('rejects a value that is not text (%s)', (raw) => {
    expect(sanitizeUrl(raw)).toBeUndefined()
  })

  it('rejects places that are not recorded: login, old /vdcms paths, unknown routes', () => {
    for (const raw of ['/login', '/login?redirect=%2F', '/vdcms', '/vdcms/abc?tab=alarms', '/nope', '/dev/components']) {
      expect(sanitizeUrl(raw), raw).toBeUndefined()
    }
  })

  it('strips token, password and code keys, and state only next to code', () => {
    expect(sanitizeUrl('/alarms?q=x&token=abc&password=p&code=1&state=xyz&from=now-1h')?.url).toBe('/alarms?q=x&from=now-1h')
    expect(sanitizeUrl('/alarms?access_token=a&api_key=k&client_secret=s&q=x')?.url).toBe('/alarms?q=x')
  })

  it('keeps state when it is a filter (no code beside it)', () => {
    expect(sanitizeUrl('/services?state=ALARM&tags=lab')?.url).toBe('/services?state=ALARM&tags=lab')
  })

  it('strips an encoded key and leaves the other pairs byte for byte', () => {
    expect(sanitizeUrl('/alarms?from=2026-11-07T09%3A00%3A00Z&%74oken=abc&q=a%20b')?.url).toBe('/alarms?from=2026-11-07T09%3A00%3A00Z&q=a%20b')
  })

  it('drops a hash that carries a credential', () => {
    expect(sanitizeUrl('/alarms#access_token=abc')?.url).toBe('/alarms')
    expect(sanitizeUrl('/alarms#row-4')?.url).toBe('/alarms#row-4')
  })

  it('drops a search value over 2 KB and refuses an address over 2 KB', () => {
    expect(sanitizeUrl(`/alarms?q=${'x'.repeat(MAX_URL_LENGTH + 10)}&state=open`)?.url).toBe('/alarms?state=open')
    const many = Array.from({ length: 30 }, (_, i) => `k${String(i)}=${'y'.repeat(100)}`).join('&')
    expect(sanitizeUrl(`/alarms?${many}`)).toBeUndefined()
  })
})

describe('parseEntries', () => {
  const stored = (...items: unknown[]) => ({ entries: items })
  const item = (url: string, title = 'T') => ({ id: 'forged', url, title, summary: 's', at: 5 })

  it('reads good entries and recomputes the id from the address', () => {
    const [first] = parseEntries(stored(item('/services/s1?tab=metrics')), 'viewer')
    expect(first).toEqual({ id: '/services/s1?metrics', url: '/services/s1?tab=metrics', title: 'T', summary: 's', at: 5 })
  })

  it('returns nothing for anything that is not a stored trail', () => {
    for (const raw of [null, undefined, 'x', 42, [], {}, { entries: 'no' }, { entries: {} }]) {
      expect(parseEntries(raw, 'viewer')).toEqual([])
    }
  })

  it('drops entries that are not valid: bad address, not a route, not text', () => {
    const result = parseEntries(
      stored(item('https://evil.example/'), item('//evil.example'), item('/vdcms'), item('/nope'), null, 'text', { url: 5 }, item('/alarms')),
      'viewer',
    )
    expect(result.map((e) => e.url)).toEqual(['/alarms'])
  })

  it('drops places the role cannot open (ROUTE_MIN_ROLE)', () => {
    const all = stored(item('/'), item('/notifications'), item('/admin?tab=users'), item('/alarm-audit'), item('/devices/v1/alarm-audit'))
    expect(parseEntries(all, 'viewer').map((e) => e.url)).toEqual(['/', '/devices/v1/alarm-audit'])
    expect(parseEntries(all, 'operator').map((e) => e.url)).toEqual(['/', '/notifications', '/devices/v1/alarm-audit'])
    expect(parseEntries(all, 'engineer')).toHaveLength(5)
  })

  it('strips secrets that were stored by an older build', () => {
    expect(parseEntries(stored(item('/alarms?q=x&token=abc')), 'viewer')[0]?.url).toBe('/alarms?q=x')
  })

  it('keeps one entry per place (the later wins) and at most five', () => {
    const many = ['/1', '/alarms', '/services', '/devices', '/reports', '/notifications', '/admin'].map((u) => item(u))
    const result = parseEntries(stored(...many, item('/alarms?state=open')), 'admin')
    expect(result).toHaveLength(5)
    expect(result.find((e) => e.id === '/alarms')?.url).toBe('/alarms?state=open')
    const dup = parseEntries(stored(item('/alarms?q=1'), item('/services'), item('/alarms?q=2')), 'viewer')
    expect(dup.map((e) => e.url)).toEqual(['/alarms?q=2', '/services'])
  })

  it('gives a missing title the path and clips long text', () => {
    const [a] = parseEntries(stored({ url: '/reports', title: '  ', summary: 'z'.repeat(5000), at: 'x' }), 'viewer')
    expect(a).toMatchObject({ title: '/reports', at: 0 })
    expect(a?.summary).toHaveLength(600)
  })
})
