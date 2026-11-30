import { EMPTY_STORED, parseStored, storageKey } from './state'

describe('stored explorer state', () => {
  it('reads what was written', () => {
    expect(parseStored({ open: { 'srt-in': true, fec: false }, filter: { 'srt-in': 'i1|in|x||' } })).toEqual({ open: { 'srt-in': true, fec: false }, filter: { 'srt-in': 'i1|in|x||' } })
  })

  it('trusts nothing: wrong types, extra fields and non-objects are dropped', () => {
    expect(parseStored(null)).toBe(EMPTY_STORED)
    expect(parseStored('open')).toBe(EMPTY_STORED)
    expect(parseStored([1])).toBe(EMPTY_STORED)
    expect(parseStored({ open: { a: 'yes', b: true, c: 1 }, filter: { a: 5, b: '', c: 'k' }, junk: 1 })).toEqual({ open: { b: true }, filter: { c: 'k' } })
    expect(parseStored({ open: 'x', filter: [] })).toEqual({ open: {}, filter: {} })
  })

  it('keeps at most a few hundred entries', () => {
    const open = Object.fromEntries(Array.from({ length: 1000 }, (_, i) => [`s${String(i)}`, true]))
    expect(Object.keys(parseStored({ open }).open)).toHaveLength(300)
  })

  it('keys the state by user and by service or vDCM', () => {
    expect(storageKey('alice', 'service', 's1')).not.toBe(storageKey('bob', 'service', 's1'))
    expect(storageKey('alice', 'service', 's1')).not.toBe(storageKey('alice', 'vdcm', 's1'))
  })
})
