import { withAlpha } from './chartTheme'

describe('withAlpha', () => {
  it('turns a hex colour into the same colour at an alpha', () => {
    expect(withAlpha('#3987e5', 0.5)).toBe('rgba(57, 135, 229, 0.5)')
    expect(withAlpha('#fff', 0.25)).toBe('rgba(255, 255, 255, 0.25)')
  })
  it('does the same for rgb() and keeps anything else as it came', () => {
    expect(withAlpha('rgb(1, 2, 3)', 0.4)).toBe('rgba(1, 2, 3, 0.4)')
    expect(withAlpha('currentColor', 0.4)).toBe('currentColor')
  })
  it('keeps the alpha between 0 and 1', () => {
    expect(withAlpha('#000000', 2)).toBe('rgba(0, 0, 0, 1)')
    expect(withAlpha('#000000', -1)).toBe('rgba(0, 0, 0, 0)')
  })
})
