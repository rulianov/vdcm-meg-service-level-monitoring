import { describeMode, matchModeArrays, matchModeKey, matchModeOf, matchModeParams, regexIsValid } from './matchMode'

describe('match mode', () => {
  it('reads the URL: nothing is a substring search, a regular expression wins over whole words', () => {
    expect(matchModeOf({})).toEqual({})
    expect(matchModeOf({ qWord: true })).toEqual({ qWord: true })
    expect(matchModeOf({ qWord: 'true' })).toEqual({ qWord: true })
    expect(matchModeOf({ qRegex: true })).toEqual({ qRegex: true })
    expect(matchModeOf({ qRegex: true, qWord: true })).toEqual({ qRegex: true })
    expect(matchModeOf({ qWord: false, qRegex: 'no' })).toEqual({})
  })

  it('sends nothing for a plain search', () => {
    expect(matchModeParams({})).toEqual({})
    expect(matchModeParams({ qWord: true })).toEqual({ qWord: 'true' })
    expect(matchModeParams({ qRegex: true })).toEqual({ qRegex: 'true' })
    expect(matchModeArrays({ qWord: true })).toEqual({ qWord: ['true'] })
    expect(matchModeArrays({})).toEqual({})
  })

  it('describes the mode for a filter summary and keys it', () => {
    expect(describeMode({})).toBe('')
    expect(describeMode({ qWord: true })).toBe(' as whole words')
    expect(describeMode({ qRegex: true })).toBe(' as a regular expression')
    expect(new Set([matchModeKey({}), matchModeKey({ qWord: true }), matchModeKey({ qRegex: true })]).size).toBe(3)
  })

  it('does not send a half-typed pattern', () => {
    expect(regexIsValid('ESPORT.*SDR')).toBe(true)
    expect(regexIsValid('(ab')).toBe(false)
    expect(regexIsValid('a**')).toBe(false)
    expect(regexIsValid('')).toBe(true)
  })
})
