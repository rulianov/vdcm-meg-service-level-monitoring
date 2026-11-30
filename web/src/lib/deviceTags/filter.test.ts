import { UNTAGGED, canonicalTag, describeSelection, displayTag, formatTags, isInside, listSelection, normalizeTag, parseTags, sameTag, titleScope, validateTagsSearch } from './filter'

describe('parseTags', () => {
  it('reads a tag, trims it and drops empties', () => {
    expect(parseTags('Dallas')).toEqual(['Dallas'])
    expect(parseTags('  Dallas  ')).toEqual(['Dallas'])
    expect(parseTags('')).toEqual([])
    expect(parseTags(undefined)).toEqual([])
    expect(parseTags(null)).toEqual([])
  })

  it('splits at commas', () => {
    expect(parseTags('lab,dallas')).toEqual(['lab', 'dallas'])
    expect(parseTags(' lab , dallas ,, ')).toEqual(['lab', 'dallas'])
  })

  it('reads what the router makes of a tag that looks like JSON', () => {
    expect(parseTags(2026)).toEqual(['2026'])
    expect(parseTags(true)).toEqual(['true'])
    expect(parseTags({ a: 1 })).toEqual([])
  })

  it('reads a list too, without repeats in any case, keeping the first spelling', () => {
    expect(parseTags(['Dallas', 'austin', ' DALLAS ', '', 'none'])).toEqual(['Dallas', 'austin', 'none'])
    expect(parseTags(['lab,Dallas', 'LAB'])).toEqual(['lab', 'Dallas'])
  })
})

describe('formatTags and validateTagsSearch', () => {
  it('is absent for All and a comma-separated string otherwise', () => {
    expect(formatTags([])).toBeUndefined()
    expect(formatTags(['Dallas'])).toBe('Dallas')
    expect(formatTags(['Dallas', 'Austin', 'none'])).toBe('Dallas,Austin,none')
  })

  it('keeps a usable value and drops the rest', () => {
    expect(validateTagsSearch({ tags: ' Dallas ' })).toEqual({ tags: 'Dallas' })
    expect(validateTagsSearch({ tags: 'lab,dallas' })).toEqual({ tags: 'lab,dallas' })
    expect(validateTagsSearch({ tags: ['lab', 'dallas'] })).toEqual({ tags: 'lab,dallas' })
    expect(validateTagsSearch({ tags: '' })).toEqual({ tags: undefined })
    expect(validateTagsSearch({})).toEqual({ tags: undefined })
    expect(validateTagsSearch({ tags: [] })).toEqual({ tags: undefined })
    expect(validateTagsSearch({ loc: 'Dallas' })).toEqual({ tags: undefined }) // the old key is not read
  })
})

describe('tags', () => {
  it('compares the way the server does', () => {
    expect(normalizeTag('  Dallas ')).toBe('dallas')
    expect(sameTag('Dallas', ' dallas ')).toBe(true)
    expect(sameTag('Dallas', 'Austin')).toBe(false)
  })

  it('reads none as Untagged', () => {
    expect(displayTag(UNTAGGED)).toBe('Untagged')
    expect(displayTag('Dallas')).toBe('Dallas')
  })

  it('describes the selection for the pill, a tooltip and a title', () => {
    expect(describeSelection([])).toBe('All tags')
    expect(describeSelection(['Dallas'])).toBe('Dallas')
    expect(describeSelection(['none'])).toBe('Untagged')
    expect(describeSelection(['lab', 'dallas'])).toBe('lab +1')
    expect(describeSelection(['lab', 'dallas', 'none'])).toBe('lab +2')
    expect(listSelection(['lab', 'dallas', 'none'])).toBe('lab, dallas, Untagged')
    expect(titleScope(['Lab'])).toBe('Lab')
    expect(titleScope(['Lab', 'Dallas'])).toBe('Lab, Dallas')
    expect(titleScope(['Lab', 'Dallas', 'Austin', 'none'])).toBe('Lab, Dallas +2')
  })

  it('tells whether an object is inside a selection', () => {
    expect(isInside([], [])).toBe(true)
    expect(isInside(['Dallas'], ['Austin', 'dallas'])).toBe(true)
    expect(isInside(['Dallas'], ['Austin'])).toBe(false)
    expect(isInside(['Dallas'], [])).toBe(false)
    expect(isInside(['none'], [])).toBe(true)
    expect(isInside(['none'], ['Austin'])).toBe(false)
  })

  it('takes the server spelling of a tag', () => {
    expect(canonicalTag('lab', ['Dallas', 'Lab'])).toBe('Lab')
    expect(canonicalTag('gone', ['Lab'])).toBe('gone')
  })
})
