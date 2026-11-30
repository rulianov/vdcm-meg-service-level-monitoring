import { legacyStorageKey, loadStoredTags, saveStoredTags, storageKey } from './storage'

describe('the stored tags', () => {
  it('are nothing until something is stored, and All is stored as an empty list', () => {
    expect(loadStoredTags('alice')).toBeUndefined()
    saveStoredTags('alice', [])
    expect(loadStoredTags('alice')).toEqual([])
    saveStoredTags('alice', ['Dallas', 'lab'])
    expect(loadStoredTags('alice')).toEqual(['Dallas', 'lab'])
  })

  it('are per user and live in localStorage, not sessionStorage', () => {
    saveStoredTags('alice', ['Dallas'])
    expect(loadStoredTags('bob')).toBeUndefined()
    expect(localStorage.getItem(storageKey('alice'))).not.toBeNull()
    expect(sessionStorage.getItem(storageKey('alice'))).toBeNull()
    expect(storageKey('alice')).toBe('vdcm.tags.v1.alice')
  })

  it.each(['{not json', 'null', '"text"', '{"tags": 5}', '{"tags": [{"a":1}]}'])('treat %s as nothing useful', (raw) => {
    localStorage.setItem(storageKey('alice'), raw)
    const stored = loadStoredTags('alice')
    expect(stored === undefined || stored.length === 0).toBe(true)
  })

  it('survive storage that throws', () => {
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked') })
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    try {
      expect(loadStoredTags('alice')).toBeUndefined()
      expect(() => { saveStoredTags('alice', ['Dallas']) }).not.toThrow()
    } finally {
      get.mockRestore()
      set.mockRestore()
    }
  })
})

describe('the old location key', () => {
  const old = (user: string, names: unknown) => { localStorage.setItem(legacyStorageKey(user), JSON.stringify({ names })) }

  it('is read as one tag when the new key is absent, and written under the new key', () => {
    old('alice', ['Dallas'])
    expect(loadStoredTags('alice')).toEqual(['Dallas'])
    expect(JSON.parse(localStorage.getItem(storageKey('alice')) ?? '{}')).toEqual({ tags: ['Dallas'] })
  })

  it('reads the old Unassigned as Untagged', () => {
    old('alice', ['none'])
    expect(loadStoredTags('alice')).toEqual(['none'])
  })

  it('is not read when the new key exists, even for a stored All', () => {
    old('alice', ['Dallas'])
    saveStoredTags('alice', [])
    expect(loadStoredTags('alice')).toEqual([])
    saveStoredTags('alice', ['lab'])
    expect(loadStoredTags('alice')).toEqual(['lab'])
  })

  it('is ignored when it is empty or unreadable', () => {
    old('alice', [])
    expect(loadStoredTags('alice')).toEqual([])
    localStorage.setItem(legacyStorageKey('bob'), '{nope')
    expect(loadStoredTags('bob')).toBeUndefined()
  })
})
