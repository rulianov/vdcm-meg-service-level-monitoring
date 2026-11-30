import { SERVICE_TAG_LIMITS, addTag, cleanTag, normaliseTags, sameTagList, tagsProblem } from './serviceTags'

describe('service tag normalisation (the same as the server)', () => {
  it('trims and collapses runs of spaces', () => {
    expect(cleanTag('  Prime   time \t HD ')).toBe('Prime time HD')
  })

  it('drops empties and repeats in any case, keeping the first spelling and the order', () => {
    expect(normaliseTags(['Sports', '  ', 'news', 'SPORTS', 'sports ', 'News  ', 'Premium'])).toEqual(['Sports', 'news', 'Premium'])
  })

  it('treats spaces inside as part of the tag, collapsed', () => {
    expect(normaliseTags(['Prime  time', 'prime time'])).toEqual(['Prime time'])
  })

  it('adds a tag, ignores one that is empty or already there, and says what limit it breaks', () => {
    expect(addTag(['Sports'], ' News ')).toEqual({ tags: ['Sports', 'News'] })
    expect(addTag(['Sports'], 'SPORTS')).toEqual({ tags: ['Sports'] })
    expect(addTag(['Sports'], '   ')).toEqual({ tags: ['Sports'] })
    expect(addTag([], 'x'.repeat(SERVICE_TAG_LIMITS.length))).toEqual({ tags: ['x'.repeat(40)] })
    expect(addTag([], 'x'.repeat(41))).toHaveProperty('problem', expect.stringMatching(/at most 40 characters/))
    const full = Array.from({ length: 20 }, (_, i) => `t${String(i)}`)
    expect(addTag(full, 'one more')).toHaveProperty('problem', expect.stringMatching(/at most 20 tags/))
    expect(addTag(full, 'T3')).toEqual({ tags: full }) // a repeat is not "one more"
  })

  it('counts characters, not bytes', () => {
    expect(addTag([], 'é'.repeat(40))).toHaveProperty('tags')
    expect(addTag([], '🎬'.repeat(40))).toHaveProperty('tags')
    expect(addTag([], '🎬'.repeat(41))).toHaveProperty('problem')
  })

  it('finds the problem of a whole list', () => {
    expect(tagsProblem(['a', 'b'])).toBeNull()
    expect(tagsProblem(Array.from({ length: 21 }, (_, i) => `t${String(i)}`))).toMatch(/at most 20 tags/)
    expect(tagsProblem(['x'.repeat(41)])).toMatch(/at most 40 characters/)
  })

  it('compares lists by order and spelling', () => {
    expect(sameTagList(['a', 'b'], ['a', 'b'])).toBe(true)
    expect(sameTagList(['a', 'b'], ['b', 'a'])).toBe(false)
    expect(sameTagList(['a'], ['A'])).toBe(false)
  })
})
