import { DEFAULT_PREFERENCES, loadPreferences, savePreferences, storageKey } from './preferences'

describe('preferences storage', () => {
  it('returns defaults when nothing is stored (dark, compact)', () => {
    expect(loadPreferences('alice')).toEqual(DEFAULT_PREFERENCES)
    expect(DEFAULT_PREFERENCES.theme).toBe('dark')
    expect(DEFAULT_PREFERENCES.density).toBe('compact')
  })

  it('round-trips per user', () => {
    savePreferences('alice', { ...DEFAULT_PREFERENCES, density: 'wall', theme: 'light', timeZone: 'utc' })
    expect(loadPreferences('alice')).toMatchObject({ density: 'wall', theme: 'light', timeZone: 'utc' })
    expect(loadPreferences('bob')).toEqual(DEFAULT_PREFERENCES)
  })

  it('ignores corrupt JSON and invalid values', () => {
    localStorage.setItem(storageKey('alice'), '{nope')
    expect(loadPreferences('alice')).toEqual(DEFAULT_PREFERENCES)
    localStorage.setItem(storageKey('alice'), JSON.stringify({ density: 'huge', theme: 3, timeZone: 'mars' }))
    expect(loadPreferences('alice')).toEqual(DEFAULT_PREFERENCES)
    localStorage.setItem(storageKey('alice'), 'null')
    expect(loadPreferences('alice')).toEqual(DEFAULT_PREFERENCES)
  })

  it('keeps the Path view per user, flow by default, and ignores an unknown value', () => {
    expect(DEFAULT_PREFERENCES.pathView).toBe('flow')
    savePreferences('alice', { ...DEFAULT_PREFERENCES, pathView: 'table' })
    expect(loadPreferences('alice').pathView).toBe('table')
    expect(loadPreferences('bob').pathView).toBe('flow')
    localStorage.setItem(storageKey('alice'), JSON.stringify({ pathView: 'cube' }))
    expect(loadPreferences('alice').pathView).toBe('flow')
    // Preferences saved before the view existed read as the default.
    localStorage.setItem(storageKey('alice'), JSON.stringify({ theme: 'light' }))
    expect(loadPreferences('alice')).toMatchObject({ theme: 'light', pathView: 'flow' })
  })

  it('survives storage that throws on read and write', () => {
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError')
    })
    expect(loadPreferences('alice')).toEqual(DEFAULT_PREFERENCES)
    expect(() => { savePreferences('alice', DEFAULT_PREFERENCES) }).not.toThrow()
    get.mockRestore()
    set.mockRestore()
  })
})
