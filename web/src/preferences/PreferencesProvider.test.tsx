import { act, render, renderHook, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { loadPreferences, savePreferences, DEFAULT_PREFERENCES } from './preferences'
import { PreferencesProvider, usePreferences } from './PreferencesProvider'

function wrapper(scope: string, applyToDocument = false) {
  return ({ children }: { children: ReactNode }) => (
    <PreferencesProvider scope={scope} applyToDocument={applyToDocument}>
      {children}
    </PreferencesProvider>
  )
}

function Density() {
  return <p data-testid="density">{usePreferences().preferences.density}</p>
}

describe('PreferencesProvider', () => {
  it('persists updates under the user scope', () => {
    const { result } = renderHook(() => usePreferences(), { wrapper: wrapper('alice') })
    act(() => { result.current.update({ density: 'wall' }) })
    expect(result.current.preferences.density).toBe('wall')
    expect(loadPreferences('alice').density).toBe('wall')
    expect(loadPreferences('bob').density).toBe('compact')
  })

  it('applies theme and density to <html>', () => {
    const { result } = renderHook(() => usePreferences(), { wrapper: wrapper('alice', true) })
    act(() => { result.current.update({ theme: 'light', density: 'comfortable' }) })
    expect(document.documentElement.dataset.theme).toBe('light')
    expect(document.documentElement.dataset.density).toBe('comfortable')
  })

  it("loads the other user's preferences when the scope changes", () => {
    savePreferences('alice', { ...DEFAULT_PREFERENCES, density: 'wall' })
    savePreferences('bob', { ...DEFAULT_PREFERENCES, density: 'comfortable' })
    const ui = (scope: string) => (
      <PreferencesProvider scope={scope} applyToDocument={false}>
        <Density />
      </PreferencesProvider>
    )
    const { rerender } = render(ui('alice'))
    expect(screen.getByTestId('density')).toHaveTextContent('wall')
    rerender(ui('bob'))
    expect(screen.getByTestId('density')).toHaveTextContent('comfortable')
  })

  it('throws a clear error outside the provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    expect(() => render(<Density />)).toThrow(/PreferencesProvider/)
    spy.mockRestore()
  })
})
