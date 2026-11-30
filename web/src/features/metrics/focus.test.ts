import { scrollToElement } from './focus'

afterEach(() => {
  vi.unstubAllGlobals()
})

const media = (reduce: boolean) =>
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: reduce && query.includes('prefers-reduced-motion'), media: query }))

describe('scrollToElement', () => {
  it('scrolls smoothly by default', () => {
    media(false)
    const el = document.createElement('div')
    const spy = vi.fn()
    el.scrollIntoView = spy
    scrollToElement(el)
    expect(spy).toHaveBeenCalledWith({ block: 'start', behavior: 'smooth' })
  })

  it('jumps without animation when the system asks for reduced motion', () => {
    media(true)
    const el = document.createElement('div')
    const spy = vi.fn()
    el.scrollIntoView = spy
    scrollToElement(el)
    expect(spy).toHaveBeenCalledWith({ block: 'start', behavior: 'auto' })
  })

  it('still scrolls where matchMedia does not exist', () => {
    vi.stubGlobal('matchMedia', undefined)
    const el = document.createElement('div')
    const spy = vi.fn()
    el.scrollIntoView = spy
    scrollToElement(el)
    expect(spy).toHaveBeenCalledTimes(1)
  })
})
