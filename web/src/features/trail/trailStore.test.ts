import { storageKey, readTrail } from './storage'
import { createTrailStore } from './trailStore'
import type { TrailEntry } from './store'

const entry = (url: string, title = url): TrailEntry => {
  const path = url.split('?')[0] ?? url
  return { id: path, url, title, summary: '', at: 1 }
}
const urls = (s: { getEntries: () => readonly TrailEntry[] }) => s.getEntries().map((e) => e.url)

afterEach(() => {
  vi.restoreAllMocks()
})

describe('the trail store', () => {
  it('writes every change through to localStorage under the user key', () => {
    const store = createTrailStore('alice', 'viewer')
    store.record(entry('/alarms?state=open'))
    store.record(entry('/services'))
    expect(JSON.parse(localStorage.getItem('vdcm.trail.v1.alice') ?? '{}')).toMatchObject({
      entries: [{ url: '/alarms?state=open' }, { url: '/services' }],
    })
    expect(storageKey('alice')).toBe('vdcm.trail.v1.alice')
  })

  it('survives a reload: a new store reads what the old one wrote', () => {
    createTrailStore('alice', 'viewer').record(entry('/alarms?severity=critical'))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/alarms?severity=critical'])
  })

  it('keeps each user their own trail', () => {
    createTrailStore('alice', 'viewer').record(entry('/alarms'))
    const bob = createTrailStore('bob', 'viewer')
    expect(urls(bob)).toEqual([])
    bob.record(entry('/services'))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/alarms'])
    expect(urls(createTrailStore('bob', 'viewer'))).toEqual(['/services'])
  })

  it('updates in place, evicts the oldest and notifies listeners once per change', () => {
    const store = createTrailStore('alice', 'admin')
    const listener = vi.fn()
    store.subscribe(listener)
    for (const u of ['/', '/services', '/alarms', '/devices', '/reports']) store.record(entry(u))
    expect(listener).toHaveBeenCalledTimes(5)
    store.record(entry('/alarms?state=open'))
    expect(urls(store)).toEqual(['/', '/services', '/alarms?state=open', '/devices', '/reports'])
    store.record(entry('/alarms?state=open')) // nothing changed
    expect(listener).toHaveBeenCalledTimes(6)
    store.record(entry('/notifications'))
    expect(urls(store)).toEqual(['/services', '/alarms?state=open', '/devices', '/reports', '/notifications'])
  })

  it('refreshes a known place without bringing back one that is gone', () => {
    const store = createTrailStore('alice', 'viewer')
    store.record(entry('/alarms'))
    store.record(entry('/alarms?q=a', 'Alarms · a'), { add: false })
    expect(urls(store)).toEqual(['/alarms?q=a'])
    store.remove('/alarms')
    store.record(entry('/alarms?q=b'), { add: false })
    expect(urls(store)).toEqual([])
  })

  it('removes one place and clears all', () => {
    const store = createTrailStore('alice', 'viewer')
    for (const u of ['/', '/services', '/alarms']) store.record(entry(u))
    store.remove('/services')
    expect(urls(store)).toEqual(['/', '/alarms'])
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/', '/alarms'])
    store.clear()
    expect(urls(store)).toEqual([])
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual([])
  })

  it('starts empty from corrupt storage and repairs it on the next visit', () => {
    localStorage.setItem('vdcm.trail.v1.alice', '{not json')
    const store = createTrailStore('alice', 'viewer')
    expect(urls(store)).toEqual([])
    store.record(entry('/alarms'))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/alarms'])
    localStorage.setItem('vdcm.trail.v1.alice', JSON.stringify({ entries: [{ url: 'https://evil.example' }, 7] }))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual([])
  })

  it('drops stored places the role cannot see', () => {
    createTrailStore('alice', 'admin').record(entry('/admin?tab=users'))
    createTrailStore('alice', 'admin').record(entry('/services'))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/services'])
  })

  it('works from memory when storage cannot be read or written', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('quota')
    })
    expect(readTrail('alice', 'viewer')).toBeUndefined()
    const store = createTrailStore('alice', 'viewer')
    store.record(entry('/alarms'))
    store.record(entry('/services'))
    expect(urls(store)).toEqual(['/alarms', '/services'])
    store.remove('/alarms')
    expect(urls(store)).toEqual(['/services'])
  })

  it('adds to what another tab wrote instead of overwriting it, and refresh picks it up', () => {
    const tabA = createTrailStore('alice', 'viewer')
    const tabB = createTrailStore('alice', 'viewer')
    tabA.record(entry('/alarms'))
    tabB.record(entry('/services'))
    expect(urls(createTrailStore('alice', 'viewer'))).toEqual(['/alarms', '/services'])
    expect(urls(tabA)).toEqual(['/alarms'])
    const listener = vi.fn()
    tabA.subscribe(listener)
    tabA.refresh()
    expect(urls(tabA)).toEqual(['/alarms', '/services'])
    expect(listener).toHaveBeenCalledTimes(1)
    tabA.refresh()
    expect(listener).toHaveBeenCalledTimes(1)
  })
})
