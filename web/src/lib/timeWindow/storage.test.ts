import { createWindowRestorer, hasWindowKeys, omitWindow, validateWindowSearch, withoutUnreadableWindow, isAbsoluteValue, isDateValue } from './router'
import { liveSpec, absoluteSpec, formatWindow } from './spec'
import { RECENT_LIMIT, loadMirroredWindow, loadRecentWindows, rememberWindow, saveCurrentWindow, storageKey } from './storage'

afterEach(() => {
  sessionStorage.clear()
  vi.restoreAllMocks()
})

const key = (spec: ReturnType<typeof liveSpec> | undefined) => (spec ? JSON.stringify(formatWindow(spec)) : undefined)

describe('session mirror', () => {
  it('is per user and per tab (sessionStorage), under the documented key', () => {
    saveCurrentWindow('alice', liveSpec(3600))
    expect(sessionStorage.getItem('vdcm.window.v1.alice')).not.toBeNull()
    expect(storageKey('alice')).toBe('vdcm.window.v1.alice')
    expect(key(loadMirroredWindow('alice'))).toBe(key(liveSpec(3600)))
    expect(loadMirroredWindow('bob')).toBeUndefined()
    expect(localStorage.length).toBe(0)
  })

  it('remembers that the window was cleared', () => {
    saveCurrentWindow('alice', liveSpec(3600))
    saveCurrentWindow('alice', undefined)
    expect(loadMirroredWindow('alice')).toBeUndefined()
  })

  it('keeps the last 8 windows, newest first, without repeats', () => {
    for (let i = 1; i <= 10; i++) rememberWindow('alice', liveSpec(i * 60))
    rememberWindow('alice', liveSpec(600)) // a repeat moves to the front
    const recent = loadRecentWindows('alice')
    expect(recent).toHaveLength(RECENT_LIMIT)
    expect(key(recent[0])).toBe(key(liveSpec(600)))
    expect(new Set(recent.map(key)).size).toBe(RECENT_LIMIT)
    expect(key(recent.at(-1))).toBe(key(liveSpec(3 * 60)))
  })

  it('does not mix the list with the current window', () => {
    rememberWindow('alice', liveSpec(900))
    saveCurrentWindow('alice', liveSpec(3600))
    expect(loadRecentWindows('alice')).toHaveLength(1)
    expect(key(loadMirroredWindow('alice'))).toBe(key(liveSpec(3600)))
  })

  it('treats corrupt or foreign data as empty', () => {
    sessionStorage.setItem(storageKey('alice'), '{not json')
    expect(loadMirroredWindow('alice')).toBeUndefined()
    expect(loadRecentWindows('alice')).toEqual([])
    sessionStorage.setItem(storageKey('alice'), JSON.stringify({ current: { from: 'junk' }, recent: [{ from: 'now-1h' }, 7, { from: 'x' }] }))
    expect(loadMirroredWindow('alice')).toBeUndefined()
    expect(loadRecentWindows('alice')).toHaveLength(1)
  })

  it('survives storage that throws (private mode)', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('quota')
    })
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    expect(() => {
      saveCurrentWindow('alice', liveSpec(3600))
      rememberWindow('alice', liveSpec(3600))
    }).not.toThrow()
    expect(loadMirroredWindow('alice')).toBeUndefined()
    expect(loadRecentWindows('alice')).toEqual([])
  })
})

describe('restore on the first page load only', () => {
  const frozen = absoluteSpec(Date.parse('2026-11-07T09:00:00Z'), Date.parse('2026-11-07T10:00:00Z'))

  it('restores a mirrored window when the URL has none', () => {
    saveCurrentWindow('alice', frozen)
    const restore = createWindowRestorer()
    expect(restore('alice', { tab: 'metrics' })).toEqual({ tab: 'metrics', from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
  })

  it('leaves a URL that has a window alone, and spends the one chance', () => {
    saveCurrentWindow('alice', frozen)
    const restore = createWindowRestorer()
    expect(restore('alice', { from: 'now-1h' })).toBeUndefined()
    expect(restore('alice', {})).toBeUndefined()
  })

  it('never restores after the first load (Back to an address without a window stays without one)', () => {
    saveCurrentWindow('alice', frozen)
    const restore = createWindowRestorer()
    expect(restore('alice', {})).toBeDefined()
    expect(restore('alice', {})).toBeUndefined()
  })

  it('restores nothing for a user without a mirror, or after the window was cleared, and not another user\'s', () => {
    saveCurrentWindow('alice', frozen)
    expect(createWindowRestorer()('bob', {})).toBeUndefined()
    saveCurrentWindow('alice', undefined)
    expect(createWindowRestorer()('alice', {})).toBeUndefined()
  })

  it('a junk window in the URL counts as none', () => {
    saveCurrentWindow('alice', liveSpec(900))
    expect(createWindowRestorer()('alice', { from: 'junk' })).toEqual({ from: 'now-15m', to: undefined })
  })
})

describe('search helpers', () => {
  it('validateWindowSearch passes a usable window through as typed and drops junk', () => {
    expect(validateWindowSearch({ from: 'now-6h' })).toEqual({ from: 'now-6h', to: undefined })
    expect(validateWindowSearch({ from: 'now-6h', to: 'now' })).toEqual({ from: 'now-6h', to: undefined })
    expect(validateWindowSearch({ from: '2026-11-01', to: '2026-11-07' })).toEqual({ from: '2026-11-01', to: '2026-11-07' })
    expect(validateWindowSearch({ from: 'nope', to: '2026-11-07T00:00:00Z' })).toEqual({ from: undefined, to: undefined })
    expect(validateWindowSearch({})).toEqual({ from: undefined, to: undefined })
    expect(hasWindowKeys({ from: 'now-6h' })).toBe(true)
    expect(hasWindowKeys({ to: '2026-11-07T00:00:00Z' })).toBe(false)
  })

  it('hides a window the page cannot read', () => {
    expect(withoutUnreadableWindow<{ q: string; from?: string; to?: string }>({ from: 'now-6h', q: 'x' }, isAbsoluteValue)).toEqual({ from: undefined, to: undefined, q: 'x' })
    const abs = { from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' }
    expect(withoutUnreadableWindow(abs, isAbsoluteValue)).toBe(abs)
    expect(withoutUnreadableWindow({ from: '2026-11-01T00:00:00Z' }, isDateValue)).toEqual({ from: undefined, to: undefined })
    expect(withoutUnreadableWindow({ from: '2026-11-01', to: '2026-11-07' }, isDateValue)).toEqual({ from: '2026-11-01', to: '2026-11-07' })
    expect(withoutUnreadableWindow<{ q: string; from?: string }>({ q: 'x' }, isAbsoluteValue)).toEqual({ q: 'x' })
  })

  it('omitWindow gives a page its own keys only', () => {
    expect(omitWindow({ from: 'now-1h', to: 'x', q: 'a', state: ['ALARM'] })).toEqual({ q: 'a', state: ['ALARM'] })
  })
})
