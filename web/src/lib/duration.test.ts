import { formatAvailability, formatDuration } from './duration'

describe('formatDuration', () => {
  it.each([
    [0, '0 s'],
    [45, '45 s'],
    [60, '1 min'],
    [90, '1 min 30 s'],
    [600, '10 min'],
    [3599, '59 min'],
    [3600, '1 h 00 min'],
    [3 * 3600 + 5 * 60, '3 h 05 min'],
    [2 * 86400 + 4 * 3600 + 59, '2 d 4 h'],
    [-5, '0 s'],
  ])('%s s is %s', (seconds, text) => {
    expect(formatDuration(seconds)).toBe(text)
  })
})

describe('formatAvailability', () => {
  it('shows four decimals and a dash without a figure', () => {
    expect(formatAvailability(0.999871)).toBe('99.9871 %')
    expect(formatAvailability(0.5)).toBe('50.0000 %')
    expect(formatAvailability(null)).toBe('–')
    expect(formatAvailability(undefined)).toBe('–')
  })
  it('shows 100 % only for exactly 100 %', () => {
    expect(formatAvailability(1)).toBe('100 %')
    expect(formatAvailability(0.9999999)).toBe('99.9999 %')
  })
})
