import { createTagsRestorer, isDevicesPath } from './router'
import { saveStoredTags } from './storage'

describe('createTagsRestorer', () => {
  it('adds the stored tags to an address that has none, once', () => {
    saveStoredTags('alice', ['Dallas'])
    const restore = createTagsRestorer()
    expect(restore('alice', { tab: 'x' })).toEqual({ tab: 'x', tags: 'Dallas' })
    expect(restore('alice', {})).toBeUndefined() // a later navigation never restores
  })

  it('leaves an address that has tags alone, and uses up the restore', () => {
    saveStoredTags('alice', ['Dallas'])
    const restore = createTagsRestorer()
    expect(restore('alice', { tags: 'Austin' })).toBeUndefined()
    expect(restore('alice', {})).toBeUndefined()
  })

  it('does nothing for nothing stored, a stored All, or another user', () => {
    saveStoredTags('alice', [])
    expect(createTagsRestorer()('alice', {})).toBeUndefined()
    expect(createTagsRestorer()('bob', {})).toBeUndefined()
  })

  it('restores several tags as one comma-separated value', () => {
    saveStoredTags('alice', ['Dallas', 'none'])
    expect(createTagsRestorer()('alice', {})).toEqual({ tags: 'Dallas,none' })
  })

  it('picks up the old location key when the new one is absent', () => {
    localStorage.setItem('vdcm.location.v1.alice', JSON.stringify({ names: ['Dallas'] }))
    expect(createTagsRestorer()('alice', {})).toEqual({ tags: 'Dallas' })
  })
})

describe('isDevicesPath', () => {
  it.each([
    ['/devices', true],
    ['/devices/abc', true],
    ['/devices/abc/alarm-audit', true],
    ['/vdcms', true],
    ['/vdcms/abc', true],
    ['/', false],
    ['/services/abc', false],
    ['/alarm-audit', false],
    ['/devicesx', false],
  ])('%s -> %s', (path, expected) => {
    expect(isDevicesPath(path)).toBe(expected)
  })
})
