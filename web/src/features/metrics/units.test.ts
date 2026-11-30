import { eventsUnit, formatCount, formatEvents, formatNumber, formatStepLength, formatTick, formatValue, pickStep } from './units'

describe('formatValue', () => {
  it.each([
    ['bit/s', 4_780_000, '4.78 Mb/s'],
    ['bit/s', 192_000, '192 kb/s'],
    ['bit/s', 0, '0 b/s'],
    ['bit/s', 11_000_256, '11 Mb/s'],
    ['bytes', 6_170_000_000, '6.17 GB'],
    ['bytes/s', 2_500, '2.5 kB/s'],
    ['%', 61.234, '61.2 %'],
    ['ratio', 0.0125, '1.25 %'],
    ['s', 0.0004, '400 µs'],
    ['s', 0.25, '250 ms'],
    ['s', 90, '1.5 min'],
    ['ms', 1500, '1.5 s'],
    ['us', 800, '800 µs'],
    ['C', 58, '58 °C'],
    ['errors/s', 0.5, '0.5 errors/s'],
    ['errors/s', 2_400, '2.4 k errors/s'],
    ['', 3, '3'],
    ['clients', 4, '4 clients'],
  ])('%s %s -> %s', (unit, value, text) => {
    expect(formatValue(unit, value)).toBe(text)
  })

  it('shows a dash for a missing value', () => {
    expect(formatValue('bit/s', null)).toBe('–')
    expect(formatValue('bit/s', undefined)).toBe('–')
    expect(formatValue('bit/s', Number.NaN)).toBe('–')
  })
})

describe('axis steps', () => {
  it('picks the step from the largest value so ticks stay short', () => {
    const step = pickStep('bit/s', 12_000_000)
    expect(step.label).toBe('Mb/s')
    expect([0, 5e6, 10e6].map((v) => formatTick(v, step))).toEqual(['0', '5', '10'])
  })
  it('keeps the base unit for small values and for empty data', () => {
    expect(pickStep('bit/s', 800).label).toBe('b/s')
    expect(pickStep('bit/s', 0).label).toBe('b/s')
    expect(pickStep('s', 0).label).toBe('s')
  })
  it('formats numbers by size', () => {
    expect([123.456, 12.345, 1.2345, 0.12345, 100, 0].map(formatNumber)).toEqual(['123', '12.3', '1.23', '0.123', '100', '0'])
  })
})

describe('events', () => {
  it('names the step', () => {
    expect([15, 30, 60, 300, 3600, 7200, 86400, 172800, 90, 45].map(formatStepLength)).toEqual(['15 s', '30 s', '1 min', '5 min', '1 h', '2 h', '1 day', '2 days', '90 s', '45 s'])
    expect(formatStepLength(0)).toBe('')
  })
  it('counts whole events with the noun, singular for one', () => {
    expect(formatEvents('CC errors', 3)).toBe('3 CC errors')
    expect(formatEvents('CC errors', 1)).toBe('1 CC error')
    expect(formatEvents('CC errors', 0)).toBe('0 CC errors')
    expect(formatEvents('drops', 2.4)).toBe('2 drops')
    expect(formatEvents('CC errors', null)).toBe('–')
    expect(formatEvents('', 5)).toBe('5')
  })
  it('groups thousands', () => {
    expect(formatCount(1204)).toBe('1\u202f204')
    expect(formatCount(12)).toBe('12')
  })
})

describe('eventsUnit', () => {
  it('drops the per-second tail of a counter that is now counted per step', () => {
    expect(eventsUnit('packets/s')).toBe('packets')
    expect(eventsUnit('errors / s')).toBe('errors')
    expect(eventsUnit('CC errors')).toBe('CC errors')
    expect(eventsUnit('')).toBe('')
  })
})
