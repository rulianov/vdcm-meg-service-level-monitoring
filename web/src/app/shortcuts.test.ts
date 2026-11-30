import { createShortcutHandler } from './shortcuts'

function press(handler: (e: KeyboardEvent) => void, key: string, target: EventTarget = document.body) {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
  Object.defineProperty(event, 'target', { value: target })
  handler(event)
  return event
}

describe('keyboard shortcuts', () => {
  afterEach(() => { vi.useRealTimers() })

  it('/ focuses search and is consumed', () => {
    const focusSearch = vi.fn()
    const h = createShortcutHandler({ focusSearch, go: vi.fn() })
    expect(press(h, '/').defaultPrevented).toBe(true)
    expect(focusSearch).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['o', '/'],
    ['s', '/services'],
    ['a', '/alarms'],
    ['d', '/devices'],
  ])('g %s navigates to %s', (key, path) => {
    const go = vi.fn()
    const h = createShortcutHandler({ focusSearch: vi.fn(), go })
    press(h, 'g')
    press(h, key)
    expect(go).toHaveBeenCalledWith(path)
  })

  it('a bare second key does nothing', () => {
    const go = vi.fn()
    const h = createShortcutHandler({ focusSearch: vi.fn(), go })
    press(h, 's')
    expect(go).not.toHaveBeenCalled()
  })

  it('the g chord expires', () => {
    vi.useFakeTimers()
    const go = vi.fn()
    const h = createShortcutHandler({ focusSearch: vi.fn(), go })
    press(h, 'g')
    vi.advanceTimersByTime(1500)
    press(h, 'a')
    expect(go).not.toHaveBeenCalled()
  })

  it('is ignored while typing in a field', () => {
    const focusSearch = vi.fn()
    const go = vi.fn()
    const h = createShortcutHandler({ focusSearch, go })
    const input = document.createElement('input')
    press(h, '/', input)
    press(h, 'g', input)
    press(h, 'a', input)
    expect(focusSearch).not.toHaveBeenCalled()
    expect(go).not.toHaveBeenCalled()
  })

  it('is ignored inside an open dialog', () => {
    const focusSearch = vi.fn()
    const h = createShortcutHandler({ focusSearch, go: vi.fn() })
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    const button = document.createElement('button')
    dialog.append(button)
    document.body.append(dialog)
    press(h, '/', button)
    expect(focusSearch).not.toHaveBeenCalled()
    dialog.remove()
  })

  it('ignores modified keys (browser shortcuts)', () => {
    const focusSearch = vi.fn()
    const h = createShortcutHandler({ focusSearch, go: vi.fn() })
    h(new KeyboardEvent('keydown', { key: '/', ctrlKey: true }))
    expect(focusSearch).not.toHaveBeenCalled()
  })
})

describe('time window chord (t)', () => {
  afterEach(() => { vi.useRealTimers() })

  const time = () => ({ zoomOut: vi.fn(), shift: vi.fn(), toggleAbsolute: vi.fn(), openPicker: vi.fn() })
  const make = (t = time()) => ({ t, h: createShortcutHandler({ focusSearch: vi.fn(), go: vi.fn(), time: t }) })

  it('t z zooms out, t ← and t → shift, t a toggles absolute and t t opens the picker', () => {
    const { t, h } = make()
    press(h, 't')
    expect(press(h, 'z').defaultPrevented).toBe(true)
    press(h, 't')
    press(h, 'ArrowLeft')
    press(h, 't')
    press(h, 'ArrowRight')
    press(h, 't')
    press(h, 'a')
    press(h, 't')
    press(h, 't')
    expect(t.zoomOut).toHaveBeenCalledTimes(1)
    expect(t.shift.mock.calls).toEqual([[-1], [1]])
    expect(t.toggleAbsolute).toHaveBeenCalledTimes(1)
    expect(t.openPicker).toHaveBeenCalledTimes(1)
  })

  it('does nothing on a bare z, after another key, or after the chord expired', () => {
    vi.useFakeTimers()
    const { t, h } = make()
    press(h, 'z')
    press(h, 't')
    press(h, 'x')
    press(h, 'z')
    press(h, 't')
    vi.advanceTimersByTime(1500)
    press(h, 'z')
    expect(t.zoomOut).not.toHaveBeenCalled()
  })

  it('does not disturb the g chord, and is ignored while typing', () => {
    const go = vi.fn()
    const t = time()
    const h = createShortcutHandler({ focusSearch: vi.fn(), go, time: t })
    press(h, 'g')
    press(h, 'a')
    expect(go).toHaveBeenCalledWith('/alarms')
    const input = document.createElement('input')
    press(h, 't', input)
    press(h, 'z', input)
    expect(t.zoomOut).not.toHaveBeenCalled()
  })

  it('without time actions, t is not a shortcut', () => {
    const h = createShortcutHandler({ focusSearch: vi.fn(), go: vi.fn() })
    expect(press(h, 't').defaultPrevented).toBe(false)
  })
})

describe('recent places (g r, alt+← / alt+→)', () => {
  afterEach(() => { vi.useRealTimers() })

  const trail = (stepResult = true) => ({ step: vi.fn(() => stepResult), open: vi.fn() })
  const make = (t = trail()) => ({ t, h: createShortcutHandler({ focusSearch: vi.fn(), go: vi.fn(), trail: t }) })
  const alt = (h: (e: KeyboardEvent) => void, key: string, init: KeyboardEventInit = {}, target: EventTarget = document.body) => {
    const event = new KeyboardEvent('keydown', { key, altKey: true, bubbles: true, cancelable: true, ...init })
    Object.defineProperty(event, 'target', { value: target })
    h(event)
    return event
  }

  it('g r opens the list', () => {
    const { t, h } = make()
    press(h, 'g')
    expect(press(h, 'r').defaultPrevented).toBe(true)
    expect(t.open).toHaveBeenCalledTimes(1)
  })

  it('g r does nothing without a trail, and a bare r does nothing', () => {
    const h = createShortcutHandler({ focusSearch: vi.fn(), go: vi.fn() })
    press(h, 'g')
    expect(press(h, 'r').defaultPrevented).toBe(false)
    const { t, h: h2 } = make()
    press(h2, 'r')
    expect(t.open).not.toHaveBeenCalled()
  })

  it('alt+← steps back and alt+→ forward, and the key is consumed', () => {
    const { t, h } = make()
    expect(alt(h, 'ArrowLeft').defaultPrevented).toBe(true)
    expect(alt(h, 'ArrowRight').defaultPrevented).toBe(true)
    expect(t.step.mock.calls).toEqual([[-1], [1]])
  })

  it('leaves the key to the browser when there is no place to step to', () => {
    const { t, h } = make(trail(false))
    expect(alt(h, 'ArrowLeft').defaultPrevented).toBe(false)
    expect(t.step).toHaveBeenCalledTimes(1)
  })

  it('is ignored while typing, inside a dialog, and with other modifiers', () => {
    const { t, h } = make()
    alt(h, 'ArrowLeft', {}, document.createElement('input'))
    alt(h, 'ArrowLeft', { ctrlKey: true })
    alt(h, 'ArrowLeft', { metaKey: true })
    alt(h, 'ArrowLeft', { shiftKey: true })
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    const button = document.createElement('button')
    dialog.append(button)
    document.body.append(dialog)
    alt(h, 'ArrowLeft', {}, button)
    dialog.remove()
    expect(t.step).not.toHaveBeenCalled()
  })

  it('does not take the arrows of the t chord (no alt) or other alt keys', () => {
    const { t, h } = make()
    press(h, 'ArrowLeft')
    alt(h, 'a')
    expect(t.step).not.toHaveBeenCalled()
  })
})
